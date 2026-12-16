package provider

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLimitHeadersSanitizedAndScoped(t *testing.T) {
	resp := &http.Response{StatusCode: 200, Header: make(http.Header)}
	resp.Header.Set("X-Ratelimit-Limit-Requests", "60")
	resp.Header.Set("X-RateLimit-Remaining-Requests", "0")
	resp.Header.Set("X-RateLimit-Reset-Requests", "1m30s")
	resp.Header.Set("X-RateLimit-Remaining-Tokens", "-5")
	resp.Header.Set("X-RateLimit-Limit-Tokens", "secret-value")
	resp.Header.Set("X-RateLimit-Reset-Tokens", "nonsense")
	var events []RateLimitNotice
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = WithSuccessfulLimitObserver(ctx, func(n RateLimitNotice) { events = append(events, n) })
	ObserveSuccessfulLimits(ctx, resp)
	cancel()
	ObserveSuccessfulLimits(ctx, resp)
	require.Len(t, events, 1)
	n := events[0]
	require.False(t, n.Tokens.Known())
	require.True(t, n.Requests.HasRemaining)
	require.True(t, n.Requests.HasLimit)
	require.Equal(t, int64(60), n.Requests.Limit)
	require.Zero(t, n.Requests.Remaining)
	require.Equal(t, 90*time.Second, n.Requests.Reset.Sub(n.Observed))
}
