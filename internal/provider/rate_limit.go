package provider

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RateLimitNotice carries timing and classification only. No upstream error
// text, account identifiers, headers or credentials cross this boundary.
type RateLimitNotice struct {
	Status    int
	Quota     bool
	RetryAt   time.Time // zero if the request will not be retried
	AllowedAt time.Time // server-supplied Retry-After, when known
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
	notice := RateLimitNotice{Status: resp.StatusCode, Quota: quota, AllowedAt: retryTime(hint, now)}
	if quota || attempt >= cfg.MaxAttempts {
		notice.publish(ctx)
		return false, nil
	}
	delay := cfg.boundedDelay(attempt, hint)
	notice.RetryAt = now.Add(delay)
	notice.publish(ctx)
	return true, waitDelay(ctx, delay)
}
