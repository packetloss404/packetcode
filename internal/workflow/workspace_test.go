package workflow

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/jobs"
)

func workflowTarget() jobs.Workspace {
	return jobs.Workspace{
		ComputerID: "pc_build", ComputerName: "build", WorkingDir: "/srv/app",
		Identity: "original-endpoint", Kind: computers.KindSSH,
	}
}

func routedManager(t *testing.T, prov *fakeProvider, resolve jobs.WorkspaceResolver, inherit bool) *jobs.Manager {
	t.Helper()
	root := t.TempDir()
	return newTestManager(t, prov, func(cfg *jobs.Config) {
		if inherit {
			cfg.DefaultWorkspace = workflowTarget()
		}
		cfg.ResolveWorkspace = resolve
		// Each scripted job owns a backend with the resolved target's
		// metadata. The provider needs no SSH connection or remote tools.
		cfg.OpenBackend = func(_ context.Context, ws jobs.Workspace) (computers.RuntimeBackend, error) {
			local, err := computers.NewLocalBackend(root)
			if err != nil {
				return nil, err
			}
			return &routedTestBackend{RuntimeBackend: local, computerID: ws.ComputerID, root: ws.WorkingDir}, nil
		}
	})
}

func TestPipelineRejectsChangedWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stage   int
		inherit bool
		change  func(*jobs.Workspace)
	}{
		{"shell trust before confirmation", 1, false, func(w *jobs.Workspace) {
			w.Policy.Shell = computers.PolicyAllow
			w.Policy.Approval = computers.ApprovalTrustWorkspace
		}},
		{"write trust between stages", 2, false, func(w *jobs.Workspace) {
			w.Policy.Write = computers.PolicyAllow
			w.Policy.Approval = computers.ApprovalTrustComputer
		}},
		{"inherited trust between stages", 2, true, func(w *jobs.Workspace) { w.Policy.Secrets = computers.PolicyAllow }},
		{"endpoint before first confirmation", 1, false, func(w *jobs.Workspace) { w.Identity = "new-endpoint" }},
		{"computer between stages", 2, false, func(w *jobs.Workspace) { w.ComputerID = "pc_other" }},
		{"root between stages", 2, false, func(w *jobs.Workspace) { w.WorkingDir = "/srv/other" }},
		{"endpoint between stages", 2, false, func(w *jobs.Workspace) { w.Identity = "new-endpoint" }},
		{"inherited computer between stages", 2, true, func(w *jobs.Workspace) { w.Identity = "new-endpoint" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prov := &fakeProvider{}
			var changed atomic.Bool
			mgr := routedManager(t, prov, func(string) (jobs.Workspace, error) {
				ws := workflowTarget()
				if changed.Load() {
					tc.change(&ws)
				}
				return ws, nil
			}, tc.inherit)
			e := NewEngine(mgr)
			defer e.CancelAll()
			opts := RunOptions{Computer: "build"}
			if tc.inherit {
				opts.Computer = ""
			}
			wf := pipeline(Step{Name: "work", Agent: AgentSpec{Prompt: "inspect"}})
			run, err := e.StartWithOptions(t.Context(), wf, opts)
			require.NoError(t, err)
			first, ok := e.Get(run.ID)
			require.True(t, ok)
			require.Equal(t, "pc_build", first.ComputerID)
			require.Equal(t, "build", first.ComputerName)
			require.Equal(t, "/srv/app", first.WorkingDir)
			require.Empty(t, mgr.List())
			if tc.stage == 2 {
				require.NoError(t, e.Confirm(run.ID, 1))
				next := waitRun(t, e, run.ID, RunWaiting, 5*time.Second)
				require.Equal(t, 2, next.Confirmation.Stage)
			}

			changed.Store(true)
			require.NoError(t, e.Confirm(run.ID, tc.stage))
			done := waitRun(t, e, run.ID, RunFailed, 5*time.Second)
			require.Contains(t, done.Err, "workspace_identity_mismatch")
			require.Len(t, mgr.List(), tc.stage-1, "no job may queue for the replacement")
			require.EqualValues(t, tc.stage-1, atomic.LoadInt32(&prov.spawns))
			require.Equal(t, first.ComputerID, done.ComputerID)
			require.Equal(t, first.ComputerName, done.ComputerName)
			require.Equal(t, first.WorkingDir, done.WorkingDir)
		})
	}
}

func TestWorkflowRejectsChangedWorkspaceBeforeVerifierAndRetry(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after int32
	}{
		{"verifier", 1},
		{"retry", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prov := &fakeProvider{}
			mgr := routedManager(t, prov, func(string) (jobs.Workspace, error) {
				ws := workflowTarget()
				if atomic.LoadInt32(&prov.spawns) >= tc.after {
					ws.Identity = "new-endpoint"
				}
				return ws, nil
			}, false)
			e := NewEngine(mgr)
			wf := Workflow{Name: "check", Phases: []Phase{{Name: "p", Steps: []Step{verifiedStep("VERIFY_FAIL_ONCE", 1)}}}}
			run, err := e.StartWithOptions(t.Context(), wf, RunOptions{Computer: "build"})
			require.NoError(t, err)
			done := waitRun(t, e, run.ID, RunFailed, 5*time.Second)
			require.Contains(t, done.Err, "workspace_identity_mismatch")
			require.EqualValues(t, tc.after, done.Phases[0].Steps[0].Attempts)
			require.Len(t, mgr.List(), int(tc.after))
			require.Equal(t, tc.after, atomic.LoadInt32(&prov.spawns))
		})
	}
}

func TestPipelineRejectsChangedWorkspaceOnRecovery(t *testing.T) {
	for _, tc := range []struct {
		prompt       string
		verifierOnly bool
	}{
		{"VERIFY_MALFORMED", true},
		{"VERIFY_FAIL", false},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			var changed atomic.Bool
			mgr := routedManager(t, &fakeProvider{}, func(string) (jobs.Workspace, error) {
				ws := workflowTarget()
				if changed.Load() {
					ws.Identity = "new-endpoint"
				}
				return ws, nil
			}, false)
			e := NewEngine(mgr)
			defer e.CancelAll()
			run, err := e.StartWithOptions(t.Context(), pipeline(verifiedStep(tc.prompt, 1)), RunOptions{Computer: "build"})
			require.NoError(t, err)
			require.NoError(t, e.Confirm(run.ID, 1))
			waiting := waitRun(t, e, run.ID, RunWaiting, 5*time.Second)
			require.Equal(t, tc.verifierOnly, waiting.Confirmation.VerifierOnly)
			changed.Store(true)
			require.NoError(t, e.Recover(run.ID, waiting.Confirmation.RecoveryCode))
			done := waitRun(t, e, run.ID, RunFailed, 5*time.Second)
			require.Contains(t, done.Err, "workspace_identity_mismatch")
			require.Len(t, mgr.List(), 2, "only the original work and verifier may queue")
		})
	}
}

func TestWorkflowStopsPartialFanOutWhenRegistrationDisappears(t *testing.T) {
	var lookups atomic.Int32
	mgr := routedManager(t, &fakeProvider{}, func(string) (jobs.Workspace, error) {
		// Bind the run, queue the first sibling, then lose the registration
		// for one lookup. Even if it returns, later steps must not start.
		if lookups.Add(1) == 3 {
			return jobs.Workspace{}, errors.New("registration removed")
		}
		return workflowTarget(), nil
	}, false)
	e := NewEngine(mgr)
	wf := Workflow{Name: "fan", Phases: []Phase{{
		Name: "p", ContinueOnError: true, Steps: []Step{
			{Name: "parallel", Mode: StepParallel, FanOut: []string{"HOLD", "second"}, Agent: AgentSpec{Prompt: "{{.item}}"}},
			{Name: "later", Agent: AgentSpec{Prompt: "must not run"}},
		},
	}}}
	run, err := e.StartWithOptions(t.Context(), wf, RunOptions{Computer: "build"})
	require.NoError(t, err)
	done := waitRun(t, e, run.ID, RunFailed, 5*time.Second)
	require.Contains(t, done.Err, "registration removed")
	queued := mgr.List()
	require.Len(t, queued, 1)
	require.Equal(t, jobs.StateCancelled, queued[0].State)
}

func TestWorkflowUnavailableWorkspaceFailsBeforePreview(t *testing.T) {
	mgr := routedManager(t, &fakeProvider{}, func(string) (jobs.Workspace, error) {
		return jobs.Workspace{}, errors.New("computer is no longer registered")
	}, false)
	e := NewEngine(mgr)
	defer e.CancelAll()
	run, err := e.StartWithOptions(t.Context(), pipeline(verifiedStep("VERIFY_PASS", 0)), RunOptions{Computer: "build"})
	require.ErrorContains(t, err, "no longer registered")
	require.Nil(t, run)
	require.Empty(t, e.List())
	require.Empty(t, mgr.List())
}
