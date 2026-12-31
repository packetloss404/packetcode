package jobs

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/tools"
)

// The test owns the terminal transition so the collector can be cancelled
// while a child is still running, without racing a provider or a timer.
func collectionFixture(t *testing.T) (*Manager, tools.Tool) {
	t.Helper()
	m, _, err := NewManager(Config{})
	require.NoError(t, err)
	for _, id := range []string{"early", "late"} {
		m.jobs[id] = &Job{ID: id, ParentJobID: "parent", State: StateRunning}
		m.terminalCh[id] = make(chan struct{})
	}
	m.markTerminal(m.jobs["early"], StateCompleted, "first report", "", "", 0, 0, 0, nil, nil)
	return m, tools.NewCollectAgentResultsTool(m.AsToolsSpawner(), "parent", 1)
}

func TestCollectCancelledBeforeChildFinishes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, tool := collectionFixture(t)
		_, seen := m.MarkResultSeen("early")
		require.True(t, seen)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan tools.ToolResult, 1)
		go func() {
			result, err := tool.Execute(ctx, nil)
			if err != nil {
				t.Errorf("collect: %v", err)
			}
			done <- result
		}()
		synctest.Wait()
		require.Empty(t, done)
		cancel()
		synctest.Wait()
		require.Len(t, done, 1)
		cancelled := <-done
		require.True(t, cancelled.IsError)
		require.Contains(t, cancelled.Content, "cancelled")
		require.NotContains(t, cancelled.Content, "first report")

		m.markTerminal(m.jobs["late"], StateCompleted, "second report", "", "", 0, 0, 0, nil, nil)
		synctest.Wait()
		require.Len(t, m.PendingResults(0), 2)
		first, ok := m.Result("early")
		require.True(t, ok)
		require.Equal(t, ResultStatusSeen, first.Status)
		second, ok := m.Result("late")
		require.True(t, ok)
		require.Equal(t, ResultStatusPending, second.Status)

		other := tools.NewCollectAgentResultsTool(m.AsToolsSpawner(), "other", 1)
		ids := []byte(`{"job_ids":["late","early","late"],"scope":"descendants"}`)
		denied, err := other.Execute(t.Context(), ids)
		require.NoError(t, err)
		require.True(t, denied.IsError)
		require.NotContains(t, denied.Content, "report")
		got, err := tool.Execute(t.Context(), ids)
		require.NoError(t, err)
		require.False(t, got.IsError)
		require.Equal(t, 2, got.Metadata["count"])
		require.Contains(t, got.Content, "second report\n\n[job:early — completed] first report")
		require.Empty(t, m.PendingResults(0))
		again, err := tool.Execute(t.Context(), ids)
		require.NoError(t, err)
		require.True(t, again.IsError)
		require.NotContains(t, again.Content, "report")
	})
}

func TestCollectCancelledWhileReacquiringSlot(t *testing.T) {
	m, tool := collectionFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = tools.WithJobWait(ctx, func() func() { return cancel })
	got, err := tool.Execute(ctx, []byte(`{"job_ids":["early"]}`))
	require.NoError(t, err)
	require.True(t, got.IsError)
	require.NotContains(t, got.Content, "first report")
	require.Len(t, m.PendingResults(0), 1)
	retry, err := tool.Execute(t.Context(), []byte(`{"job_ids":["early"]}`))
	require.NoError(t, err)
	require.Contains(t, retry.Content, "first report")
}

func TestCollectTimeoutDeliversOnlyReadyResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, tool := collectionFixture(t)
		// Put the running job first. The shared timeout must still let
		// the parent receive the completed sibling.
		got, err := tool.Execute(t.Context(), []byte(`{"job_ids":["late","early"],"timeout_sec":1}`))
		require.NoError(t, err)
		require.True(t, got.IsError)
		require.Contains(t, got.Content, "first report")
		require.Equal(t, []string{"late"}, got.Metadata["missing_job_ids"])
		require.Empty(t, m.PendingResults(0))
		m.markTerminal(m.jobs["late"], StateCompleted, "second report", "", "", 0, 0, 0, nil, nil)
		retry, err := tool.Execute(t.Context(), nil)
		require.NoError(t, err)
		require.False(t, retry.IsError)
		require.Equal(t, 1, retry.Metadata["count"])
		require.Contains(t, retry.Content, "second report")
		require.NotContains(t, retry.Content, "first report")
	})
}

func TestCollectClaimsExcludeInjectionAndOtherCollectors(t *testing.T) {
	const id = "collect1"
	m, dir := managerOverAbandoned(t, id, "recover once")
	other, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) { c.JobsDir = dir })
	req := tools.JobCollectRequest{JobIDs: []string{id}}
	batch, err := m.AsToolsSpawner().CollectResults(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, batch.Results, 1)
	require.Len(t, m.PendingResults(0), 1)
	for _, manager := range []*Manager{m, other} {
		competing, err := manager.AsToolsSpawner().CollectResults(t.Context(), req)
		require.NoError(t, err)
		require.Empty(t, competing)
		_, injected, err := manager.InjectResult(id, func(Result) error {
			t.Fatal("injected while collection was in progress")
			return nil
		})
		require.False(t, injected)
		if manager == other {
			require.ErrorIs(t, err, errLeaseBusy)
		} else {
			require.NoError(t, err)
		}
	}
	require.NoError(t, batch.Finish(false))

	// Even a failed child is consumed once the parent receives its report.
	tool := tools.NewCollectAgentResultsTool(other.AsToolsSpawner(), "", 0)
	got, err := tool.Execute(t.Context(), nil)
	require.NoError(t, err)
	require.True(t, got.IsError)
	require.Contains(t, got.Content, "previous app exit")
	require.Empty(t, other.PendingResults(0))
	stale, err := m.AsToolsSpawner().CollectResults(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, stale)
	snap, ok := m.Get(id)
	require.True(t, ok)
	require.Equal(t, ResultStatusConsumed, snap.ResultStatus)
}
