package jobs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/session"
)

func TestMissingOutputRateKeepsOnlyJobSubtotal(t *testing.T) {
	p := &scriptedProvider{
		pricing: func(string) (float64, float64) { return 1, 0 },
		turns: [][]provider.StreamEvent{{
			{Type: provider.EventTextDelta, TextDelta: "response"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1000, OutputTokens: 10}},
		}},
	}
	mgr, ledger := newTestManager(t, p)
	snap, issue := mgr.Spawn(SpawnRequest{Provider: p.Slug(), Model: "scripted-model", Prompt: "test"})
	require.Nil(t, issue)
	waitTerminal(t, mgr, snap.ID, StateCompleted)
	result, ok := mgr.WaitForJobContext(t.Context(), snap.ID)
	require.True(t, ok)
	require.True(t, result.CostUnpriced)
	require.InDelta(t, .001, result.CostUSD, 1e-12)
	require.True(t, ledger.Breakdown()[0].Unpriced)
}

// Synthetic MiniMax chat frames. The first request lands on the threshold,
// the tool follow-up one token above it. The shared ledger has a deliberately
// different fallback price, so independently repricing any total fails.
func TestMiniMaxJobRequestReceipts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := calls.Add(1)
		switch n {
		case 1:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call1","function":{"name":"list_directory","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		case 2:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\n")
		default:
			http.Error(w, "unexpected retry", http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `data: {"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":2000,"prompt_tokens_details":{"cached_tokens":%d},"completion_tokens_details":{"reasoning_tokens":100}}}`+"\n\ndata: [DONE]\n\n", 511999+n, 99999+n)
	}))
	defer srv.Close()
	p := minimax.NewWithBaseURL(srv.URL, "synthetic")
	mgr, ledger := newTestManager(t, &scriptedProvider{}, func(c *Config) {
		c.Registry.Register(p)
		c.Registry.SetCachedModels(p.Slug(), []provider.Model{{ID: minimax.DefaultModel}})
		c.Tools = makeMainRegistry(t, c.Root)
	})
	snap, issue := mgr.Spawn(SpawnRequest{Provider: p.Slug(), Model: minimax.DefaultModel, Prompt: "list files"})
	require.Nil(t, issue)
	waitTerminal(t, mgr, snap.ID, StateCompleted)
	result, ok := mgr.WaitForJobContext(t.Context(), snap.ID)
	require.True(t, ok)
	require.EqualValues(t, 2, calls.Load())
	cur, err := session.NewManager(mgr.cfg.SessionsDir).Load(result.SessionID)
	require.NoError(t, err)
	require.Equal(t, 1_024_001, result.InputTokens)
	require.Equal(t, 200_001, cur.TokenUsage.TotalCacheRead)
	rows := ledger.Receipts(5)
	require.Len(t, rows, 2)
	require.Equal(t, 512_000, rows[0].Quote.AboveTokens)
	require.Equal(t, 0, rows[1].Quote.AboveTokens)
	require.Equal(t, 100, rows[0].Reasoning)
	require.InDelta(t, .132, rows[1].Quote.USD, 1e-10)
	require.InDelta(t, .26400012, rows[0].Quote.USD, 1e-10)
	for _, usd := range []float64{result.CostUSD, cur.Cost.TotalUSD, ledger.TotalCost(), ledger.History(time.Now(), 2).Total.USD} {
		require.InDelta(t, .39600012, usd, 1e-10)
	}
}
