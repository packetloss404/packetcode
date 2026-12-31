package workflow

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
)

// A stuck request stays in the worker after its context is cancelled. Release
// it explicitly so the real jobs manager can shut down and reap the worker.
type stuckProvider struct {
	fakeProvider
	stopping atomic.Int32
	release  chan struct{}
	fail     chan struct{}
}

func (p *stuckProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	prompt := lastUserContent(req)
	switch {
	case strings.HasPrefix(prompt, "STUCK"):
		<-ctx.Done()
		p.stopping.Add(1)
		<-p.release
		return nil, context.Canceled
	case strings.HasPrefix(prompt, "FAIL"):
		select {
		case <-p.fail:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return p.fakeProvider.ChatCompletion(ctx, req)
}

func TestWorkflowBoundedCancellation(t *testing.T) {
	for _, cause := range []string{"stop", "sibling failure", "parent cancellation"} {
		t.Run(cause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				prov := &stuckProvider{release: make(chan struct{}), fail: make(chan struct{})}
				mgr := newTestManager(t, prov)
				e := NewEngine(mgr)
				defer e.CancelAll()
				release := sync.OnceFunc(func() { close(prov.release) })
				defer release()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				items := []string{"STUCK one", "HOLD", "STUCK two"}
				if cause == "sibling failure" {
					items[1] = "FAIL"
				}
				wf := Workflow{Name: "stop", Phases: []Phase{{
					Name: "p", ContinueOnError: true, Steps: []Step{
						{Name: "fan", Mode: StepParallel, FanOut: items, Agent: AgentSpec{Prompt: "{{.item}}"}},
						{Name: "later", Agent: AgentSpec{Prompt: "must not run"}},
					},
				}}}
				run, err := e.Start(ctx, wf)
				require.NoError(t, err)
				synctest.Wait()
				want := RunCancelled
				switch cause {
				case "stop":
					require.True(t, e.Cancel(run.ID))
				case "sibling failure":
					close(prov.fail)
					want = RunFailed
				case "parent cancellation":
					cancel()
				}
				synctest.Wait()
				require.EqualValues(t, 2, prov.stopping.Load())
				time.Sleep(5*time.Second - time.Millisecond)
				synctest.Wait()
				waiting, _ := e.Get(run.ID)
				require.Equal(t, RunRunning, waiting.State, "allow workers the full grace period")
				time.Sleep(time.Millisecond)
				synctest.Wait()
				done, _ := e.Get(run.ID)
				require.Equal(t, want, done.State, "still waiting after the cancellation deadline")
				step := done.Phases[0].Steps[0]
				require.Len(t, step.Agents, 3)
				require.Empty(t, done.Phases[0].Steps[1].Agents)
				require.Equal(t, []string{step.Agents[0].JobID, step.Agents[2].JobID}, done.UnconfirmedJobIDs)
				require.Contains(t, done.Err, "unconfirmed")
				require.Equal(t, done.Err, step.Err)
				for _, idx := range []int{0, 2} {
					child := step.Agents[idx]
					require.Contains(t, done.Err, child.JobID)
					require.Equal(t, "cancelling", child.Job.DisplayState())
				}
				if cause == "sibling failure" {
					require.Contains(t, done.Err, step.Agents[1].JobID)
					require.Contains(t, done.Err, "scripted failure")
					require.Contains(t, done.FirstFailure, step.Agents[1].JobID)
					require.NotContains(t, done.FirstFailure, step.Agents[0].JobID)
				} else {
					require.Equal(t, jobs.StateCancelled, step.Agents[1].Job.State)
					require.NotContains(t, done.Err, step.Agents[1].JobID)
				}

				release()
				synctest.Wait()
				for _, id := range done.UnconfirmedJobIDs {
					result, ok := mgr.Result(id)
					require.True(t, ok, "a late result must remain available")
					require.Equal(t, jobs.StateCancelled, result.State)
				}
				late, _ := e.Get(run.ID)
				require.Equal(t, done.Err, late.Err)
				require.Equal(t, done.UnconfirmedJobIDs, late.UnconfirmedJobIDs)
				require.Len(t, done.JobReceipts, 3)
				require.True(t, done.JobReceipts[0].Stopping)
				require.False(t, late.JobReceipts[0].Stopping)
			})
		})
	}
}

func TestWorkflowChildExitsDuringGracePeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prov := &stuckProvider{release: make(chan struct{})}
		mgr := newTestManager(t, prov)
		e := NewEngine(mgr)
		defer e.CancelAll()
		release := sync.OnceFunc(func() { close(prov.release) })
		defer release()
		wf := Workflow{Name: "stop", Phases: []Phase{{Name: "p", Steps: []Step{{
			Name: "work", Agent: AgentSpec{Prompt: "STUCK"},
		}}}}}
		run, err := e.Start(t.Context(), wf)
		require.NoError(t, err)
		synctest.Wait()
		require.True(t, e.Cancel(run.ID))
		synctest.Wait()
		time.Sleep(time.Second)
		release()
		synctest.Wait()
		done, _ := e.Get(run.ID)
		require.Equal(t, RunCancelled, done.State)
		require.Empty(t, done.UnconfirmedJobIDs)
		require.NotContains(t, done.Err, "unconfirmed")
		job := done.Phases[0].Steps[0].Agents[0].Job
		require.Equal(t, jobs.StateCancelled, job.State)
		require.Equal(t, jobs.ResultStatusConsumed, job.ResultStatus)
	})
}

func TestWorkflowStuckVerifierTimesOutWithoutRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prov := &stuckProvider{release: make(chan struct{})}
		mgr := newTestManager(t, prov)
		e := NewEngine(mgr)
		e.waitTimeout = time.Minute
		defer e.CancelAll()
		defer close(prov.release)
		wf := Workflow{Name: "check", Phases: []Phase{{Name: "p", Steps: []Step{verifiedStep("STUCK", 1)}}}}
		run, err := e.Start(t.Context(), wf)
		require.NoError(t, err)
		synctest.Wait()
		time.Sleep(e.waitTimeout)
		synctest.Wait()
		require.EqualValues(t, 1, prov.stopping.Load())
		time.Sleep(terminalDrainTimeout)
		synctest.Wait()
		done, _ := e.Get(run.ID)
		require.Equal(t, RunFailed, done.State)
		step := done.Phases[0].Steps[0]
		require.Len(t, step.Agents, 2)
		require.Equal(t, "verifier", step.Agents[1].Role)
		require.Equal(t, []string{step.Agents[1].JobID}, done.UnconfirmedJobIDs)
		require.Contains(t, done.Err, "timed out")
		require.Contains(t, done.Err, step.Agents[1].JobID)
		require.Equal(t, done.Err, step.VerifyReason)
		require.Len(t, mgr.List(), 2)
	})
}
