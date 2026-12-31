package workflow

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

// Each of the first two jobs issues a real spawn_agent call on its first turn.
// The work job and child each use 14 tokens, the grandchild uses 7.
type nestedProvider struct {
	fakeProvider
	wait bool
	leaf string
}

func (p *nestedProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	next := ""
	switch lastUserContent(req) {
	case "parent":
		next = "child"
	case "child":
		next = p.leaf
	}
	if next == "" || countToolMessages(req) != 0 {
		return p.fakeProvider.ChatCompletion(ctx, req)
	}
	ch := make(chan provider.StreamEvent, 4)
	emitToolCall(ch, "spawn_agent", fmt.Sprintf(`{"prompt":%q,"wait":%t}`, next, p.wait))
	close(ch)
	return ch, nil
}

func nestedManager(t *testing.T, p provider.Provider) *jobs.Manager {
	t.Helper()
	mgr := newTestManager(t, p, func(cfg *jobs.Config) { cfg.MaxDepth = 3 })
	mgr.SetSpawnToolFactory(func(id string, depth int, write bool) tools.Tool {
		return tools.NewBackgroundSpawnAgentTool(mgr.AsToolsSpawner(), id, depth, write)
	})
	return mgr
}

func nestedWorkflow() Workflow {
	return Workflow{Name: "nested", Phases: []Phase{{Name: "phase", Steps: []Step{
		{Name: "work", Agent: AgentSpec{Prompt: "parent"}},
		{Name: "next", Agent: AgentSpec{Prompt: "next"}},
	}}}}
}

func TestWorkflowNestedTokenBudget(t *testing.T) {
	for _, wait := range []bool{false, true} {
		t.Run(fmt.Sprintf("wait=%t", wait), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mgr := nestedManager(t, &nestedProvider{wait: wait, leaf: "grandchild"})
				e := NewEngine(mgr)
				e.SetTokenBudget(35)
				run, err := e.Start(t.Context(), nestedWorkflow())
				require.NoError(t, err)
				synctest.Wait()
				snap, _ := e.Get(run.ID)
				require.Equal(t, RunFailed, snap.State, "used %d tokens across %d jobs", workflowTokens(run), len(mgr.List()))
				require.Contains(t, snap.Err, "used 35 tokens")
				require.Equal(t, 35, workflowTokens(run))
				require.Len(t, mgr.List(), 3)
				require.Empty(t, snap.Phases[0].Steps[1].Agents)
				for _, job := range mgr.List() {
					if job.Depth > 0 {
						_, pending := mgr.Result(job.ID)
						require.Equal(t, !wait, pending, "observing usage must not consume another job's result")
					}
				}
			})
		})
	}
}

func TestWorkflowNestedStopAfterParentReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mgr := nestedManager(t, &nestedProvider{leaf: "HOLD grandchild"})
		defer mgr.CancelAll()
		e := NewEngine(mgr)
		run, err := e.Start(t.Context(), nestedWorkflow())
		require.NoError(t, err)
		synctest.Wait()
		snap, _ := e.Get(run.ID)
		require.Equal(t, jobs.StateCompleted, snap.Phases[0].Steps[0].Agents[0].Job.State)
		require.Equal(t, RunRunning, snap.State, "the grandchild is still working")
		require.Empty(t, snap.Phases[0].Steps[1].Agents)
		require.True(t, e.Cancel(run.ID))
		synctest.Wait()
		done, _ := e.Get(run.ID)
		require.Equal(t, RunCancelled, done.State)
		require.Len(t, mgr.List(), 3)
		for _, job := range mgr.List() {
			require.True(t, job.State.IsTerminal(), "job %s survived", job.ID)
			if job.Depth == 2 {
				require.Equal(t, jobs.StateCancelled, job.State)
			}
		}
	})
}

func TestWorkflowNestedLimits(t *testing.T) {
	for _, tc := range []struct {
		name              string
		budget, cap, jobs int
		leaf, reason      string
	}{
		{"agent cap", 0, 2, 2, "grandchild", "workflow agent cap reached"},
		{"token budget before nested spawn", 7, 16, 1, "grandchild", "workflow token budget exhausted"},
		{"missing grandchild receipt", 100, 16, 3, "NO_RECEIPT", "unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mgr := nestedManager(t, &nestedProvider{leaf: tc.leaf})
				e := NewEngine(mgr)
				e.SetTokenBudget(tc.budget)
				e.SetMaxAgents(tc.cap)
				run, err := e.Start(t.Context(), nestedWorkflow())
				require.NoError(t, err)
				synctest.Wait()
				done, _ := e.Get(run.ID)
				require.Equal(t, RunFailed, done.State)
				require.Contains(t, done.Err, tc.reason)
				require.Len(t, mgr.List(), tc.jobs)
				require.Empty(t, done.Phases[0].Steps[1].Agents)
				for _, job := range mgr.List() {
					if job.Depth == tc.jobs-1 {
						if tc.leaf == "NO_RECEIPT" {
							require.Equal(t, jobs.StateFailed, job.State)
							require.Contains(t, done.Err, job.ID)
						} else {
							transcript, ok := mgr.Transcript(job.ID)
							require.True(t, ok)
							require.Contains(t, lastToolMessage(provider.ChatRequest{Messages: transcript}), tc.reason)
						}
					}
				}
			})
		})
	}
}

func TestWorkflowNestedFailureSharesCancellationDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &stuckProvider{release: make(chan struct{}), fail: make(chan struct{})}
		mgr := nestedManager(t, p)
		defer mgr.CancelAll()
		defer close(p.release)
		e := NewEngine(mgr)
		wf := Workflow{Name: "fan", Phases: []Phase{{Name: "p", Steps: []Step{{
			Name: "work", Mode: StepParallel, FanOut: []string{"HOLD parent", "FAIL"}, Agent: AgentSpec{Prompt: "{{.item}}"},
		}}}}}
		run, err := e.Start(t.Context(), wf)
		require.NoError(t, err)
		synctest.Wait()
		first, _ := e.Get(run.ID)
		parent := first.Phases[0].Steps[0].Agents[0].JobID
		spawn := func(parent string, depth int, prompt string) string {
			snap, err := mgr.Spawn(jobs.SpawnRequest{ParentJobID: parent, ParentDepth: depth, Prompt: prompt})
			require.Nil(t, err)
			return snap.ID
		}
		child := spawn(parent, 0, "STUCK child")
		grandchild := spawn(child, 1, "STUCK grandchild")
		unrelated := spawn("", 0, "HOLD unrelated")
		synctest.Wait()
		close(p.fail)
		synctest.Wait()
		require.EqualValues(t, 2, p.stopping.Load())
		_, denied := mgr.Spawn(jobs.SpawnRequest{ParentJobID: child, ParentDepth: 1, Prompt: "late"})
		require.NotNil(t, denied)
		require.Equal(t, "workflow_stopped", denied.Code)
		time.Sleep(terminalDrainTimeout)
		synctest.Wait()
		done, _ := e.Get(run.ID)
		require.Equal(t, RunFailed, done.State)
		require.Equal(t, []string{child, grandchild}, done.UnconfirmedJobIDs)
		require.Contains(t, done.Err, "scripted failure")
		other, _ := mgr.Get(unrelated)
		require.Equal(t, jobs.StateRunning, other.State)
	})
}
