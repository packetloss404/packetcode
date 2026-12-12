package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/codex"
	"github.com/packetcode/packetcode/internal/testwait"
)

// Use the real catalog and effort logic without sending a provider request.
type offlineJobCodex struct{ *codex.Provider }

func (offlineJobCodex) ChatCompletion(context.Context, provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 1)
	ch <- provider.StreamEvent{Type: provider.EventDone}
	close(ch)
	return ch, nil
}

func TestSpawnCodexModelNotices(t *testing.T) {
	r := newTestApp(t)
	r.app.conversation.Resize(160, 40)
	cache := `{"models":[
		{"slug":"current","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]},
		{"slug":"older","visibility":"hide","default_reasoning_level":"low",
		 "supported_reasoning_levels":[{"effort":"low"}],
		 "upgrade":{"model":"current","retirement_at":"2099-12-23T00:00:00Z"}}
	]}`
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "models_cache.json"), []byte(cache), 0o600))
	p := offlineJobCodex{codex.New(filepath.Join(r.tmp, "auth.json"))}
	p.SetConfiguredReasoningEffort("high")
	r.reg.Register(p)
	mgr := wireJobsManagerForSlashTest(t, r)
	defer func() { require.NoError(t, mgr.Shutdown(testwait.Timeout(2*time.Second))) }()

	r.app.handleSpawnCommand([]string{"--provider", "codex", "--model", "older", "inspect"})
	all := mgr.List()
	require.Len(t, all, 1, convText(r.app))
	snap := all[0]
	require.Len(t, snap.ModelNotices, 2)
	require.Contains(t, convText(r.app), "[job:"+snap.ID+" model]")
	warnings := []string{"retires on 2099-12-23", "/model current", `"high" is not supported by older`, `using "low"`}
	for _, warning := range warnings {
		require.Contains(t, convText(r.app), warning)
	}
	active, model := r.reg.Active()
	require.Equal(t, "fake", active.Slug())
	require.Equal(t, "fake-model", model)
	visible, ok := r.reg.CachedModels("codex")
	require.True(t, ok)
	require.Len(t, visible, 1)
	require.Equal(t, "current", visible[0].ID)

	r.app.handleJobUpdate(snap)
	r.app.handleJobUpdate(snap)
	r.app.handleSpawnCommand([]string{"--provider", "codex", "--model", "current", "inspect"})
	for _, warning := range warnings {
		require.Equal(t, 1, strings.Count(convText(r.app), warning))
	}
	r.app.handleSpawnCommand([]string{"--provider", "codex", "--model", "unknown", "inspect"})
	require.Len(t, mgr.List(), 2)
	require.Contains(t, convText(r.app), "spawn failed")

	// Jobs started by a workflow have no /spawn echo. A running update
	// can arrive before the queued update because delivery is asynchronous.
	queued, spawnErr := mgr.Spawn(jobs.SpawnRequest{Provider: "codex", Model: "older", Prompt: "review"})
	require.Nil(t, spawnErr)
	running := queued
	running.Seq++
	running.State = jobs.StateRunning
	r.app.handleJobUpdate(running)
	r.app.handleJobUpdate(queued)
	require.Contains(t, convText(r.app), "[job:"+queued.ID+" model]")
	for _, warning := range warnings {
		require.Equal(t, 2, strings.Count(convText(r.app), warning))
	}

	p.SetConfiguredReasoningEffort("low")
	snap.ModelNotices[0] = "changed by a snapshot consumer"
	r.app.jobsPanel.Resize(160, 30)
	r.app.handleAgentsCommand([]string{snap.ID})
	for _, warning := range warnings {
		require.Contains(t, r.app.jobsPanel.View(), warning)
	}
}
