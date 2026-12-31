package jobs

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestWorkflowGroupConcurrentSpawnsShareLastSlot(t *testing.T) {
	mgr, _ := newTestManager(t, &scriptedProvider{holdOpen: true})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	group := mgr.NewWorkflowGroup(ctx, 2, 0)
	root, err := mgr.Spawn(SpawnRequest{Prompt: "root", Workflow: group})
	require.Nil(t, err)
	const competitors = 4
	results := make(chan *SpawnError, competitors)
	for range competitors {
		go func() {
			_, err := mgr.Spawn(SpawnRequest{Prompt: "child", ParentJobID: root.ID})
			results <- err
		}()
	}
	accepted := 0
	for range competitors {
		if err := <-results; err == nil {
			accepted++
		} else {
			require.Equal(t, "workflow_agent_limit", err.Code)
		}
	}
	require.Equal(t, 1, accepted)
	require.Zero(t, group.RemainingAgents())
	require.Len(t, mgr.List(), 2)

	cancel()
	group.CancelActive()
	waitFor(t, 2*time.Second, "all group members stopped", func() bool { return group.Idle() == nil })
	_, err = mgr.Spawn(SpawnRequest{Prompt: "late", ParentJobID: root.ID})
	require.NotNil(t, err)
	require.Equal(t, "workflow_stopped", err.Code)
}

func TestWorkflowGroupUsageRejectsInvalidTotals(t *testing.T) {
	for _, usage := range []*provider.Usage{nil, {InputTokens: -1}, {InputTokens: math.MaxInt}, {OutputTokens: math.MaxInt}} {
		group := new(Manager).NewWorkflowGroup(t.Context(), 3, 100)
		group.recordUsage("parent", &provider.Usage{InputTokens: 6, CacheReadInputTokens: 4, OutputTokens: 1})
		group.recordUsage("child", usage)
		tokens, err := group.Usage()
		require.Equal(t, 7, tokens)
		require.ErrorContains(t, err, "unconfirmed for job child")
		require.ErrorIs(t, group.BudgetError(), err)
	}
}
