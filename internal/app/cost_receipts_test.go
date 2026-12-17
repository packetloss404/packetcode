package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestCostReceiptsAndRefresh(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	send := func(line string) { a.updateInner(input.SubmitMsg{Text: line}) }
	send("/cost catalog")
	convContains(t, a, "models.dev snapshot")
	send("/cost receipts")
	convContains(t, a, "No recent request receipts")
	send("/cost receipts 129")
	convContains(t, a, "1 to 128")
	u := provider.Usage{InputTokens: 600000, OutputTokens: 200, CacheReadInputTokens: 1000}
	q := provider.QuoteUsage(minimax.New("fixture"), minimax.DefaultModel, u)
	require.NoError(t, r.tracker.RecordQuote("session", "minimax", minimax.DefaultModel, u, q))
	send("/cost receipts 1")
	convContains(t, a, "long context (> 512000 input tokens)")
	convContains(t, a, "1000 read")
	convContains(t, a, "models.dev/snapshot")
	require.NoError(t, r.tracker.RecordQuote("session", "p", "other", u, provider.Quote{Source: "unknown"}))
	send("/cost")
	convContains(t, a, "+ unpriced")
	send("/loop 30s /cost refresh")
	require.Empty(t, a.loops)
	require.Nil(t, a.catalogRefreshCancel)
	p := minimax.New("fixture")
	r.reg.Register(p)
	r.reg.SetCachedModels(p.Slug(), []provider.Model{{ID: "previous"}})
	_, cmd := a.refreshCatalog(func(context.Context) (int, error) { return 0, errors.New("private detail") })
	a.updateInner(cmd())
	require.NotContains(t, convText(a), "private detail")
	_, ok := r.reg.CachedModels(p.Slug())
	require.True(t, ok)
	_, cmd = a.refreshCatalog(func(context.Context) (int, error) { return 42, nil })
	a.updateInner(cmd())
	_, ok = r.reg.CachedModels(p.Slug())
	require.False(t, ok)
	require.Equal(t, q, r.tracker.Receipts(2)[1].Quote)
	send("/cost reset --yes")
	require.Empty(t, r.tracker.Receipts(10))
}

func TestPermissionInspectionAvoidsPromptRecall(t *testing.T) {
	a := newTestApp(t).app
	for _, s := range []string{"/permissions explain execute_command echo PRIVATE", "/loop 5s /permissions explain execute_command echo PRIVATE"} {
		a.updateInner(input.SubmitMsg{Text: s})
	}
	require.Empty(t, a.promptHistory)
	require.Empty(t, a.loops)
	require.NotContains(t, convText(a), "PRIVATE")
}
