package provider

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RateLimitNotice carries timing, classification and parsed counters. No upstream error
// text, account identifiers, headers or credentials cross this boundary.
type RateLimitNotice struct {
	Requests, Tokens LimitWindow
	Observed         time.Time
	Status           int
	Quota            bool
	RetryAt          time.Time // zero if the request will not be retried
	AllowedAt        time.Time // server-supplied Retry-After, when known
}
type limitObserverKey struct{}

func WithRateLimitObserver(ctx context.Context, observe func(RateLimitNotice)) context.Context {
	return context.WithValue(ctx, limitObserverKey{}, observe)
}

func (notice RateLimitNotice) publish(ctx context.Context) {
	if fn, _ := ctx.Value(limitObserverKey{}).(func(RateLimitNotice)); fn != nil && ctx.Err() == nil {
		fn(notice)
	}
}

// QuotaRejection uses the same conservative markers for both transports.
func QuotaRejection(lower string) bool {
	for _, marker := range []string{"quota", "billing", "credit", "insufficient", "payment", "balance", "spend_limit", "budget"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func retryTime(hint string, now time.Time) time.Time {
	hint = strings.TrimSpace(hint)
	if secs, err := strconv.ParseUint(hint, 10, 64); err == nil {
		if secs <= 365*24*60*60 {
			return now.Add(time.Duration(secs) * time.Second)
		}
		return time.Time{}
	}
	if at, err := http.ParseTime(hint); err == nil && at.After(now) {
		return at
	}
	return time.Time{}
}

// ReportLimit is called only for a rejected request, after the adapter has
// ruled out a stream or partial generation. Preserve the transport's limits.
func (cfg RetryConfig) ReportLimit(ctx context.Context, attempt int, resp *http.Response, quota bool) (bool, error) {
	now := time.Now()
	hint := resp.Header.Get("Retry-After")
	notice := responseLimits(resp, now)
	notice.Quota = quota
	if quota || attempt >= cfg.MaxAttempts {
		notice.publish(ctx)
		return false, nil
	}
	delay := cfg.boundedDelay(attempt, hint)
	notice.RetryAt = now.Add(delay)
	notice.publish(ctx)
	return true, waitDelay(ctx, delay)
}

// LimitWindow retains only validated numeric headers. Missing values remain
// distinct from an account reporting zero tokens or requests remaining.
type LimitWindow struct {
	Limit, Remaining       int64
	HasLimit, HasRemaining bool
	Reset                  time.Time
}

func (w LimitWindow) Known() bool { return w.HasLimit || w.HasRemaining || !w.Reset.IsZero() }

func readWindow(header http.Header, kind string, now time.Time) LimitWindow {
	number := func(name string) (int64, bool) {
		n, err := strconv.ParseInt(strings.TrimSpace(header.Get("X-RateLimit-"+name+"-"+kind)), 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	}
	var w LimitWindow
	w.Limit, w.HasLimit = number("Limit")
	w.Remaining, w.HasRemaining = number("Remaining")
	reset := strings.TrimSpace(header.Get("X-RateLimit-Reset-" + kind))
	if d, err := time.ParseDuration(reset); err == nil && d > 0 && d <= 365*24*time.Hour {
		w.Reset = now.Add(d)
	} else if at, err := http.ParseTime(reset); err == nil && at.After(now) {
		w.Reset = at
	}
	return w
}

func responseLimits(resp *http.Response, now time.Time) RateLimitNotice {
	return RateLimitNotice{Status: resp.StatusCode, Observed: now,
		Requests: readWindow(resp.Header, "Requests", now), Tokens: readWindow(resp.Header, "Tokens", now),
		AllowedAt: retryTime(resp.Header.Get("Retry-After"), now)}
}

type successfulLimitKey struct{}

// WithSuccessfulLimitObserver subscribes to successful responses separately
// so retry observers continue to receive rejections only.
func WithSuccessfulLimitObserver(ctx context.Context, observe func(RateLimitNotice)) context.Context {
	return context.WithValue(ctx, successfulLimitKey{}, observe)
}

// ObserveSuccessfulLimits clears a stale throttle notice on the next success.
func ObserveSuccessfulLimits(ctx context.Context, resp *http.Response) {
	fn, _ := ctx.Value(successfulLimitKey{}).(func(RateLimitNotice))
	if resp.StatusCode/100 == 2 && fn != nil && ctx.Err() == nil {
		fn(responseLimits(resp, time.Now()))
	}
}
