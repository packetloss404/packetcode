package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/packetcode/packetcode/internal/diaglog"
)

var (
	configuredRetryMu sync.RWMutex
	configuredRetry   = DefaultRetryConfig()
)

// ConfiguredRetry returns the process-wide retry policy applied to provider
// streaming requests. Adapters pass it to DoWithRetry as their default.
func ConfiguredRetry() RetryConfig {
	configuredRetryMu.RLock()
	defer configuredRetryMu.RUnlock()
	return configuredRetry
}

// SetConfiguredRetry sets the process-wide retry policy. BuildRegistry calls
// it once at startup from config; it is safe for concurrent use.
func SetConfiguredRetry(c RetryConfig) {
	configuredRetryMu.Lock()
	defer configuredRetryMu.Unlock()
	configuredRetry = c.normalized()
}

// RetryConfig governs transient-failure retries for streaming provider
// requests. A request is retried only before its response stream begins —
// a mid-stream failure is surfaced to the caller, never silently replayed.
type RetryConfig struct {
	// MaxAttempts is the total number of attempts including the first.
	// Values < 1 are treated as 1 (no retry).
	MaxAttempts int
	// BaseDelay is the backoff before the second attempt; it grows
	// exponentially (with jitter) up to MaxDelay.
	BaseDelay time.Duration
	// MaxDelay caps the exponential backoff. A server-supplied Retry-After
	// hint is honored even when it exceeds MaxDelay.
	MaxDelay time.Duration
}

// DefaultRetryConfig is the retry policy used when none is configured:
// three total attempts with exponential backoff and jitter.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxAttempts: 3,
		BaseDelay:   500 * time.Millisecond,
		MaxDelay:    8 * time.Second,
	}
}

// RetryConfigForAttempts returns the default-timed policy with the given
// attempt budget. attempts < 1 is clamped to 1 (retries disabled).
func RetryConfigForAttempts(attempts int) RetryConfig {
	c := DefaultRetryConfig()
	if attempts < 1 {
		attempts = 1
	}
	c.MaxAttempts = attempts
	return c
}

// normalized fills zero-value fields with defaults so a zero RetryConfig
// behaves like DefaultRetryConfig rather than disabling backoff timing.
func (c RetryConfig) normalized() RetryConfig {
	if c.MaxAttempts < 1 {
		c.MaxAttempts = 1
	}
	if c.BaseDelay <= 0 {
		c.BaseDelay = 500 * time.Millisecond
	}
	if c.MaxDelay <= 0 {
		c.MaxDelay = 8 * time.Second
	}
	return c
}

// isRetryableStatus reports whether an HTTP status is worth retrying:
// rate limiting (429) and transient upstream failures (5xx).
func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	}
	return false
}

// ErrDeliveryUncertain means a generation could already have started.
var ErrDeliveryUncertain = errors.New("generation delivery uncertain, check provider activity before retrying")

// A generation POST can only be repeated on proof of non-delivery or an
// explicit rejection. An empty response is not proof of an unsent request.
func generationAttempt(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	req = req.WithContext(httptrace.WithClientTrace(ctx, trace))
	req.GetBody = nil
	// Do not follow a redirect or let an intermediary replay a generation.
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := clientCopy.Do(req)
	if err != nil {
		var op *net.OpError
		if !connected.Load() && errors.As(err, &op) && op.Op == "dial" {
			return nil, err
		}
		return nil, errors.Join(ErrDeliveryUncertain, ctx.Err())
	}
	if code := resp.StatusCode; code == http.StatusRequestTimeout || (code >= http.StatusInternalServerError && code != 529) {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d: %w", code, ErrDeliveryUncertain)
	}
	return resp, nil
}

// Retry overload responses only when they carry no sign of generation,
// exhausted credit, or an incomplete rejection body.
func retryOverload(resp *http.Response) (safe, quota bool) {
	const maxBody = 32 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(data))
	if err != nil || len(data) > maxBody || strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return false, false
	}
	lower := strings.ToLower(string(data))
	for _, marker := range []string{"data:", `"choices"`, `"usage"`, `"output"`} {
		if strings.Contains(lower, marker) {
			return false, false
		}
	}
	return true, QuotaRejection(lower)
}

// DoWithRetry issues the request produced by newReq, retrying transient
// failures with exponential backoff and jitter. It returns the first
// response whose status is not retryable (including any 2xx) for the caller
// to handle, or the last transport error if every attempt failed before a
// response arrived.
//
// newReq must build a fresh *http.Request on each call because the request
// body is consumed per attempt. Generation POSTs retry only on a failed
// dial or an explicit overload rejection before generation. The returned
// response body is owned by the caller.
func DoWithRetry(ctx context.Context, client *http.Client, cfg RetryConfig, newReq func() (*http.Request, error)) (*http.Response, error) {
	cfg = cfg.normalized()
	var lastErr error
	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := newReq()
		if err != nil {
			// Request construction errors are deterministic, not transient.
			return nil, err
		}
		started := time.Now()
		var resp *http.Response
		generation := req.Method == http.MethodPost
		if generation {
			resp, err = generationAttempt(ctx, client, req)
		} else {
			resp, err = client.Do(req)
		}
		logAttempt(req, resp, err, attempt, cfg.MaxAttempts, time.Since(started))
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrDeliveryUncertain) {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt == cfg.MaxAttempts {
				return nil, err
			}
			if werr := waitBackoff(ctx, cfg, attempt, 0); werr != nil {
				return nil, werr
			}
			continue
		}
		if generation {
			ObserveSuccessfulLimits(ctx, resp)
			if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != 529 {
				return resp, nil
			}
			safe, quota := retryOverload(resp)
			if !safe {
				return resp, nil
			}
			retry, err := cfg.ReportLimit(ctx, attempt, resp, quota)
			if !retry {
				return resp, nil
			}
			_ = resp.Body.Close()
			if err != nil {
				return nil, err
			}
			continue
		}
		if isRetryableStatus(resp.StatusCode) && attempt < cfg.MaxAttempts {
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
			// Drain a bounded prefix and close so the connection can be
			// reused, then back off before the next attempt.
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			if werr := waitBackoff(ctx, cfg, attempt, retryAfter); werr != nil {
				return nil, werr
			}
			continue
		}
		// 2xx, a non-retryable status, or a retryable status on the final
		// attempt: hand the open response back for the caller to format.
		return resp, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("provider request failed after retries")
}

// logAttempt records one outbound provider request: method, redacted URL
// (no query string), attempt, and either the status or the transport error.
// Bodies and headers are never logged.
func logAttempt(req *http.Request, resp *http.Response, err error, attempt, max int, elapsed time.Duration) {
	logger := diaglog.L()
	if !diaglog.Enabled() || req == nil {
		return
	}
	attrs := []any{
		"method", req.Method,
		"url", diaglog.RedactURL(req.URL),
		"attempt", attempt,
		"max_attempts", max,
		"ms", elapsed.Milliseconds(),
	}
	if err != nil {
		logger.Warn("provider.http", append(attrs, "error", diaglog.ErrText(err))...)
		return
	}
	if resp.StatusCode >= 400 {
		logger.Warn("provider.http", append(attrs, "status", resp.StatusCode)...)
		return
	}
	logger.Info("provider.http", append(attrs, "status", resp.StatusCode)...)
}

// waitBackoff sleeps for the backoff appropriate to attempt n (1-based),
// honoring an explicit Retry-After hint when present. It returns ctx.Err()
// if the context is cancelled while waiting.
func waitBackoff(ctx context.Context, cfg RetryConfig, attempt int, retryAfter time.Duration) error {
	return waitDelay(ctx, backoffDelay(cfg, attempt, retryAfter))
}
func backoffDelay(cfg RetryConfig, attempt int, retryAfter time.Duration) time.Duration {
	delay := retryAfter
	if delay <= 0 {
		backoff := float64(cfg.BaseDelay) * math.Pow(2, float64(attempt-1))
		if backoff > float64(cfg.MaxDelay) {
			backoff = float64(cfg.MaxDelay)
		}
		delay = time.Duration(backoff)
		// Half jitter: sleep a random duration in [delay/2, delay].
		half := delay / 2
		if half > 0 {
			delay = half + time.Duration(rand.Int63n(int64(half)+1))
		}
	}
	return delay
}
func waitDelay(ctx context.Context, delay time.Duration) error {
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// WaitBounded applies the normal jitter and caps an untrusted retry hint.
func (cfg RetryConfig) WaitBounded(ctx context.Context, attempt int, hint string) error {
	return waitDelay(ctx, cfg.boundedDelay(attempt, hint))
}
func (cfg RetryConfig) boundedDelay(attempt int, hint string) time.Duration {
	cfg = cfg.normalized()
	cfg.MaxDelay = min(cfg.MaxDelay, 8*time.Second)
	hint = strings.TrimSpace(hint)
	var delay time.Duration
	if secs, err := strconv.ParseUint(hint, 10, 64); err == nil {
		delay = time.Duration(min(secs, uint64(8))) * time.Second
	} else if at, err := http.ParseTime(hint); err == nil {
		delay = time.Until(at)
	}
	return backoffDelay(cfg, attempt, min(delay, cfg.MaxDelay))
}

// parseRetryAfter parses an HTTP Retry-After header value in delta-seconds
// form. The HTTP-date form is not supported and yields 0.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}
