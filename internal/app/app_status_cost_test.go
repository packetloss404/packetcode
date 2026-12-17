package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

func TestStatusLineFlagsPartialCost(t *testing.T) {
	r := newTestApp(t)
	r.prov.pricing = func(string) (float64, float64) { return 1, 0 }
	require.NoError(t, agent.RecordReceipt(r.sessions, r.sessions.Current().ID, r.tracker,
		r.prov, "fake-model", provider.Usage{InputTokens: 1000, OutputTokens: 10}, session.RequestContext{}))
	snap := r.app.statusLineSnapshot()
	require.True(t, snap.Cost.Unpriced)
	require.InDelta(t, .001, snap.Cost.TotalCostUSD, 1e-10)
}

func TestStatusLineTracksOnlyCurrentChat(t *testing.T) {
	r := newTestApp(t)
	r.prov.pricing = func(model string) (float64, float64) {
		if model == "fake-mini" {
			return 1, 2
		}
		return 10, 20
	}
	tracker, err := cost.NewTracker(filepath.Join(r.tmp, "costs.json"), func(_, model string) (float64, float64) {
		return r.prov.Pricing(model)
	})
	require.NoError(t, err)
	require.NoError(t, tracker.RecordUsage("other-chat", "fake", "fake-model", 1_000_000, 0))
	r.app.deps.CostTracker = tracker
	r.app.agent = agent.New(agent.Config{
		Registry: r.reg, Session: r.sessions, Tools: r.app.deps.Tools, CostTracker: tracker,
	})
	r.app.resize(72, 24)
	chatID := r.sessions.Current().ID
	check := func(want float64) {
		t.Helper()
		snap := r.app.statusLineSnapshot()
		require.InDelta(t, want, snap.Cost.TotalCostUSD, 1e-10)
		require.NotContains(t, r.app.topbar.View(), "$")
	}
	check(0)

	turn := func(usage provider.Usage) {
		t.Helper()
		r.prov.turns = append(r.prov.turns, []provider.StreamEvent{
			{Type: provider.EventTextDelta, TextDelta: "response"},
			{Type: provider.EventDone, Usage: &usage},
		})
		_, cmd := r.app.startTurn("hello", true)
		newDrainPump(t, r.app, cmd).RunUntil(3*time.Second, func() bool { return !r.app.streaming })
		require.False(t, r.app.streaming)
		require.False(t, r.app.turnFailed)
	}
	// 9,000 cached, 1,000 fresh and 1,000 output tokens.
	turn(provider.Usage{InputTokens: 10_000, CacheReadInputTokens: 9_000, OutputTokens: 1_000})
	check(0.039)
	require.NoError(t, r.reg.SetActive("fake", "fake-mini"))
	turn(provider.Usage{InputTokens: 10_000, OutputTokens: 1_000})
	check(0.051)
	require.InDelta(t, 10.051, tracker.TotalCost(), 1e-10)

	_, err = r.sessions.New("fake", "fake-model")
	require.NoError(t, err)
	r.app.refreshTopBar()
	check(0)
	r.app.resumeSessionByID(chatID, "resume")
	check(0.051)
}

func TestStatusLineIncludesCompactionUsage(t *testing.T) {
	r := newTestApp(t)
	r.prov.pricing = func(string) (float64, float64) { return 10, 20 }
	r.app.resize(80, 24)
	for range 6 {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "hello"}))
	}
	// A previous provider used a different cache rate.
	r.sessions.SetCacheMultipliers(0.5, 1)
	require.NoError(t, r.sessions.UpdateUsage(provider.Usage{InputTokens: 1000}, 10, 20))
	r.prov.turns = [][]provider.StreamEvent{{
		{Type: provider.EventTextDelta, TextDelta: "summary"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 10_000, CacheReadInputTokens: 10_000}},
	}}
	_, cmd := r.app.handleCompactCommand([]string{"--keep", "2"})
	newDrainPump(t, r.app, cmd).RunUntil(3*time.Second, func() bool { return !r.app.streaming })
	require.False(t, r.app.streaming)
	require.InDelta(t, 0.02, r.app.statusLineSnapshot().Cost.TotalCostUSD, 1e-10)
	require.NotContains(t, r.app.topbar.View(), "$")
}
