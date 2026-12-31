package cost

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestReceiptPricesStayWithRequestsAcrossReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	tr, err := NewTracker(path, fixedPricing)
	require.NoError(t, err)
	u := provider.Usage{InputTokens: 300_000, OutputTokens: 50, CacheReadInputTokens: 100_000, ReasoningTokens: 25}
	q := provider.Quote{USD: .14, Known: true, InputPer1M: .6, Source: "fixture", Tier: "standard"}
	for range 2 {
		require.NoError(t, tr.RecordQuote("chat", "api", "same", u, q))
	}
	q.USD, q.Tier, q.AboveTokens = .4, "long context", 512_000
	u.InputTokens = 600_000
	require.NoError(t, tr.RecordQuote("chat", "api", "same", u, q))
	require.NoError(t, tr.RecordQuote("chat", "api", "unknown", u, provider.Quote{Source: "unknown"}))
	// A receipt never needs the provider (or a network connection) again.
	tr, err = NewTracker(path, func(_, _ string) (float64, float64) {
		t.Fatal("attempted to reprice a captured request")
		return 0, 0
	})
	require.NoError(t, err)
	require.InDelta(t, .68, tr.TotalCost(), 1e-12)
	require.InDelta(t, .68, tr.SessionCost("chat"), 1e-12)
	require.InDelta(t, .68, tr.SessionCostsForIDs([]string{"chat", "missing"}), 1e-12)
	require.True(t, tr.Breakdown()[0].Unpriced)
	require.Equal(t, 2, tr.Breakdown()[0].ModelCount)
	h := tr.History(time.Now(), 2)
	require.True(t, h.Total.Unpriced)
	require.InDelta(t, .68, h.Total.USD, 1e-12)
	require.Equal(t, 1_800_000, h.Total.Input)
	rows := tr.Receipts(10)
	require.Len(t, rows, 4)
	require.False(t, rows[0].Quote.Known)
	require.Equal(t, q, rows[1].Quote)
	require.Equal(t, 25, rows[2].Reasoning)
	rows[0].Model = "changed outside"
	require.Equal(t, "unknown", tr.Receipts(1)[0].Model)
	require.NoError(t, tr.Reset())
	require.Empty(t, tr.Receipts(1))
	require.Zero(t, tr.TotalCost())
}

func TestReceiptAlongsideLegacyTotalsAndRetention(t *testing.T) {
	tr, err := NewTracker(filepath.Join(t.TempDir(), "ledger"), fixedPricing)
	require.NoError(t, err)
	require.NoError(t, tr.RecordUsage("session", "api", "m", 1_000_000, 0))
	// Expiring a visible row must not affect the aggregated estimate.
	require.NoError(t, tr.commitLocked(func(y *Tally) {
		for i := range ReceiptLimit + 1 {
			y.appendReceipt(Receipt{Input: i})
		}
	}))
	rows := tr.Receipts(ReceiptLimit + 10)
	require.Len(t, rows, ReceiptLimit)
	require.Equal(t, ReceiptLimit, rows[0].Input)
	require.Equal(t, 1, rows[len(rows)-1].Input)
	require.Empty(t, tr.Receipts(-1))
	u := provider.Usage{InputTokens: 1_000_000, CacheReadInputTokens: 250_000}
	q := provider.Quote{USD: 3, Known: true, Source: "fixture"}
	require.NoError(t, tr.RecordQuote("session", "api", "m", u, q))
	require.NoError(t, tr.RecordUsage("session", "api", "m", 2_000_000, 0))
	require.InDelta(t, 5, tr.TotalCost(), 1e-10)
	require.Len(t, tr.Receipts(ReceiptLimit), ReceiptLimit)
	require.Equal(t, 1, tr.Breakdown()[0].ModelCount)
	require.Error(t, tr.RecordQuote("session", "api", "m", provider.Usage{InputTokens: -1}, q))
	require.Error(t, tr.RecordQuote("session", "api", "m", provider.Usage{InputTokens: 9, CacheReadInputTokens: 10}, q))
	require.Error(t, tr.RecordQuote("session", "api", "m", provider.Usage{OutputTokens: 2, ReasoningTokens: 3}, q))
	require.InDelta(t, 5, tr.TotalCost(), 1e-10)
}
