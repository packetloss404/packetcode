package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRateLimitNoticesAndCancellation(t *testing.T) {
	for _, kind := range []string{"quota", "retry", "terminal", "cancel", "uncertain"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					return
				}
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(429)
				switch kind {
				case "quota":
					_, _ = io.WriteString(w, `{"error":{"code":"insufficient_quota"}}`)
				case "uncertain":
					_, _ = io.WriteString(w, `{"usage":{}}`)
				default:
					_, _ = io.WriteString(w, "slow down")
				}
			}))
			defer srv.Close()
			var notices []RateLimitNotice
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = WithRateLimitObserver(ctx, func(n RateLimitNotice) {
				notices = append(notices, n)
				if kind == "cancel" {
					cancel()
				}
			})
			cfg := fastRetry(2)
			if kind == "terminal" {
				cfg.MaxAttempts = 1
			}
			start := time.Now()
			resp, err := DoWithRetry(ctx, srv.Client(), cfg, func() (*http.Request, error) {
				return http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader("demo"))
			})
			if resp != nil {
				_ = resp.Body.Close()
			}
			if kind == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.NoError(t, err)
			}
			if kind == "retry" {
				require.EqualValues(t, 2, calls.Load())
			} else {
				require.EqualValues(t, 1, calls.Load())
			}
			if kind == "uncertain" {
				require.Empty(t, notices)
				return
			}
			require.Len(t, notices, 1)
			require.Equal(t, kind == "quota", notices[0].Quota)
			require.Equal(t, kind == "terminal" || kind == "quota", notices[0].RetryAt.IsZero())
			require.False(t, notices[0].AllowedAt.Before(start.Add(2*time.Second)))
		})
	}
}
