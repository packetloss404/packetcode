package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/filelock"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

func TestSessionHealthHandlesConcurrentSaveAndFreshLedger(t *testing.T) {
	r := newTestApp(t)
	id := r.sessions.Current().ID
	health := func() string { return sessionHealth(r.sessions.Health(), r.tracker) }
	require.Contains(t, health(), "No saved ledger entry")
	quote := provider.Quote{Known: true}
	require.NoError(t, r.tracker.RecordQuote(id, "fake", "fake-model", provider.Usage{}, quote))
	require.Contains(t, health(), "Recorded token totals match")
	require.NoError(t, r.sessions.RecordEstimatedContext(session.RequestContext{Unconfirmed: true, EstimatedInput: 595}))
	r.app.handleSlashCommand("sessions", []string{"health"}, "/sessions health")
	for _, want := range []string{"unconfirmed requests 1", "estimated context excluded", "0 in / 0 out"} {
		convContains(t, r.app, want)
	}
	other := session.NewManager(filepath.Join(r.tmp, "sessions"))
	_, err := other.Load(id)
	require.NoError(t, err)
	u := provider.Usage{InputTokens: 100, OutputTokens: 3, CacheReadInputTokens: 70}
	require.NoError(t, other.UpdateRequestUsage(u, 1, 1, session.RequestContext{Quote: &quote, Measured: true}))
	require.Contains(t, health(), "Another writer changed")
	require.Contains(t, health(), "Token totals differ")
	require.Zero(t, r.sessions.Current().TokenUsage.TotalInput, "health must not resume or change this chat")
	second, err := cost.NewTracker(filepath.Join(r.tmp, "tally.json"), nil)
	require.NoError(t, err)
	quote.USD = .02
	require.NoError(t, second.RecordQuote(id, "fake", "model", u, quote))
	require.Contains(t, health(), "Recorded token totals match")
	require.Contains(t, health(), "Cost estimates differ")
	require.NoError(t, second.Reset())
	require.Contains(t, health(), "No saved ledger entry")
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "tally.json"), []byte("invalid"), 0600))
	require.Contains(t, health(), "ledger unreadable")
}

func TestSessionHealthLockInUse(t *testing.T) {
	r := newTestApp(t)
	id := r.sessions.Current().ID
	f, err := os.OpenFile(filepath.Join(r.tmp, "sessions", ".session."+id+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, filelock.TryExclusive(f))
	defer func() { require.NoError(t, filelock.Unlock(f)) }()
	require.Contains(t, sessionHealth(r.sessions.Health(), r.tracker), "Another writer holds")
}
