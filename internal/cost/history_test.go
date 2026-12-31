package cost

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestDatedReceiptsDeltaAndHistoricalPrices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cost.json")
	old := Empty()
	old.Sessions["one"] = SessionCost{Input: 900, Provider: "p", Model: "before"}
	require.NoError(t, old.Save(path))
	tracker, err := NewTracker(path, func(_, model string) (float64, float64) {
		if model == "a" {
			return 10, 20
		}
		return 0, 0
	})
	require.NoError(t, err)
	require.Empty(t, tracker.History(time.Now(), 7).Models)
	tracker.SetCacheRates(func(_, _ string) (float64, float64) { return .2, 1.5 })
	for range 2 {
		require.NoError(t, tracker.RecordUsageWithCache("one", "p", "a", 1000, 10, 10, 20))
	}
	require.NoError(t, tracker.RecordReceipt("one", "p", "b", 4, 3, 0, 1))
	reopened, err := NewTracker(path, func(_, _ string) (float64, float64) { return 400, 500 })
	require.NoError(t, err)
	h := reopened.History(time.Now(), 7)
	require.Len(t, h.Days, 7)
	require.Len(t, h.Models, 2)
	require.Equal(t, "a", h.Models[0].Model)
	require.Equal(t, 104, h.Total.Input)
	require.Equal(t, 13, h.Total.Output)
	require.Equal(t, 21, h.Total.CacheRead)
	require.Equal(t, 10, h.Total.CacheCreation)
	require.InDelta(t, 0.00109, h.Total.USD, 1e-10)
	require.True(t, h.Total.Unpriced)
	require.True(t, h.Models[1].Unpriced)
	require.NoError(t, reopened.Reset())
	require.Empty(t, reopened.History(time.Now(), 7).Models)
}

func TestDatedHistoryRetentionUTC(t *testing.T) {
	tr := &Tracker{tally: Empty()}
	now := time.Date(2026, 10, 31, 23, 5, 0, 0, time.FixedZone("local", -6*3600))
	for i := 100; i >= 0; i-- {
		tr.tally.addDay(now.AddDate(0, 0, -i), ModelUsage{Provider: "p", Model: "a", Input: 1}, provider.Quote{})
	}
	h := tr.History(now, 1000)
	require.Len(t, tr.tally.Daily, HistoryDays)
	require.Len(t, h.Days, HistoryDays)
	require.Equal(t, HistoryDays, h.Total.Input)
	require.Equal(t, "2026-11-01", h.Days[HistoryDays-1].Date)
	require.Equal(t, 1, tr.History(now, now.UTC().Day()).Total.Input)
}
