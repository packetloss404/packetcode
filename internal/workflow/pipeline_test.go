package workflow

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/testwait"
)

func pipeline(steps ...Step) Workflow {
	return Workflow{
		Name:   "pipeline",
		Stages: []Stage{{Name: "prepare", Phases: []string{"analysis"}}, {Name: "finish", Phases: []string{"report"}}},
		Phases: []Phase{
			{Name: "analysis", Steps: steps},
			{Name: "report", Steps: []Step{{Name: "report", Agent: AgentSpec{Prompt: "report {{.steps.work}}"}}}},
		},
	}
}

func TestPipelineSchema(t *testing.T) {
	const body = `
[[phases]]
name = "a"
[[phases.steps]]
name = "work"
prompt = "prepare"
[[phases]]
name = "b"
[[phases.steps]]
name = "inspect"
prompt = "inspect"
`
	file := filepath.Join(t.TempDir(), "staged.toml")
	load := func(header string) (Workflow, error) {
		require.NoError(t, os.WriteFile(file, []byte("schema_version = 1\n"+header+body), 0o600))
		return loadTOMLWorkflow(file)
	}
	wf, err := load(`[[stages]]
name = "checked"
phases = ["a", "b"]`)
	require.NoError(t, err)
	require.Equal(t, []Stage{{Name: "checked", Phases: []string{"a", "b"}}}, wf.Stages)
	wf.Phases[0].ContinueOnError = true
	require.ErrorContains(t, Validate(wf), "continue_on_error")
	for _, header := range []string{
		`stages = []`,
		`stages = [{name="x", phases=[]}]`,
		`stages = [{name="x", phases=["a"]}]`,
		`stages = [{name="x", phases=["b","a"]}]`,
		`stages = [{name="x", phases=["a","a","b"]}]`,
		`stages = [{name="x", phases=["a"]}, {name="x", phases=["b"]}]`,
		`stages = [{name="x", phases=["a","b"], confirm=false}]`,
	} {
		_, err := load(header)
		require.Error(t, err, header)
	}
}

func TestPipelineStageApprovalIsSingleUseAndFreezesSpec(t *testing.T) {
	mgr := newTestManager(t, &fakeProvider{})
	e := NewEngine(mgr)
	wf := pipeline(Step{Name: "work", Agent: AgentSpec{Prompt: "review {{.inputs.target}}"}})
	wf.Inputs = map[string]string{"target": "before"}
	run, err := e.Start(t.Context(), wf)
	require.NoError(t, err)
	wf.Inputs["target"] = "after"
	wf.Phases[0].Steps[0].Agent.Prompt = "FAIL"
	first, _ := e.Get(run.ID)
	require.Equal(t, RunWaiting, first.State)
	require.Equal(t, 1, first.Confirmation.Stage)
	require.Error(t, e.Confirm(run.ID, 2))
	require.Error(t, e.Recover(run.ID, "wrong"))
	require.Empty(t, mgr.List())
	require.NoError(t, e.Confirm(run.ID, 1))
	require.Error(t, e.Confirm(run.ID, 1))
	second := waitRun(t, e, run.ID, RunWaiting, 10*time.Second)
	require.Equal(t, 2, second.Confirmation.Stage)
	require.Equal(t, RunCompleted, second.Stages[0].State)
	require.Equal(t, RunWaiting, second.Stages[1].State)
	require.Len(t, mgr.List(), 1)
	require.NoError(t, e.Confirm(run.ID, 2))
	done := waitRun(t, e, run.ID, RunCompleted, 10*time.Second)
	require.Contains(t, done.Phases[1].Steps[0].Agents[0].Job.Prompt, "review before")
	require.Error(t, e.Confirm(run.ID, 2))
	require.Len(t, mgr.List(), 2)
}

func TestPipelineRecoveryKeepsOriginalWriteAndVerifierWorktree(t *testing.T) {
	root := initWorkflowGitRepo(t)
	mgr := newTestManager(t, &fakeProvider{}, func(cfg *jobs.Config) {
		cfg.Root, cfg.WorktreesDir, cfg.Tools = root, t.TempDir(), workflowToolRegistry(root)
	})
	e := NewEngine(mgr)
	write := verifiedStep("VERIFY_{{if eq .attempt 1}}MALFORMED{{else}}WORKTREE{{end}}", 1)
	write.Agent = AgentSpec{Prompt: "WRITE_CANDIDATE", AllowWrite: true}
	check := verifiedStep("VERIFY_{{if eq .attempt 1}}FAIL{{else}}PASS{{end}}", 1)
	check.Name = "check"
	run, err := e.Start(t.Context(), pipeline(write, check))
	require.NoError(t, err)
	require.NoError(t, e.Confirm(run.ID, 1))
	snap := waitRun(t, e, run.ID, RunWaiting, 90*time.Second)
	c := snap.Confirmation
	require.True(t, c.VerifierOnly)
	require.Equal(t, 2, c.Attempt)
	workID := snap.Phases[0].Steps[0].Agents[0].JobID
	require.Error(t, e.Confirm(run.ID, 1))
	require.Error(t, e.Recover(run.ID, "wrong"))
	require.NoError(t, e.Recover(run.ID, c.RecoveryCode))
	snap = waitRun(t, e, run.ID, RunWaiting, 30*time.Second)
	require.False(t, snap.Confirmation.VerifierOnly)
	require.Equal(t, "check", snap.Confirmation.Step)
	require.Error(t, e.Recover(run.ID, c.RecoveryCode))
	require.NoError(t, e.Recover(run.ID, snap.Confirmation.RecoveryCode))
	snap = waitRun(t, e, run.ID, RunWaiting, 15*time.Second)
	require.Equal(t, 2, snap.Confirmation.Stage)
	require.NoError(t, e.Confirm(run.ID, 2))
	snap = waitRun(t, e, run.ID, RunCompleted, 15*time.Second)
	step := snap.Phases[0].Steps[0]
	require.Equal(t, VerificationPassed, step.Verification)
	require.Equal(t, "read the change in the worktree", step.VerifyReason)
	require.Len(t, step.Agents, 3)
	require.Equal(t, workID, step.Agents[0].JobID)
	require.Equal(t, "verifier", step.Agents[2].Role)
	require.Equal(t, 2, step.Agents[2].Attempt)
	require.Contains(t, step.Agents[2].Job.Prompt, workID)
	require.Contains(t, snap.Phases[1].Steps[0].Agents[0].Job.Prompt, "wrote the candidate change")
	require.Len(t, mgr.List(), 8)
	total := 0
	for _, job := range mgr.List() {
		total += job.Tokens.Input + job.Tokens.Output
	}
	require.Positive(t, total)
	require.Equal(t, total, workflowTokens(run))
}

func TestPipelineRejectedWriteDoesNotReplay(t *testing.T) {
	root := initWorkflowGitRepo(t)
	mgr := newTestManager(t, &fakeProvider{}, func(cfg *jobs.Config) {
		cfg.Root, cfg.WorktreesDir, cfg.Tools = root, t.TempDir(), workflowToolRegistry(root)
	})
	e := NewEngine(mgr)
	step := verifiedStep("VERIFY_FAIL", 2)
	step.Agent = AgentSpec{Prompt: "WRITE_CANDIDATE", AllowWrite: true}
	run, err := e.Start(t.Context(), pipeline(step))
	require.NoError(t, err)
	require.NoError(t, e.Confirm(run.ID, 1))
	snap := waitRun(t, e, run.ID, RunFailed, 90*time.Second)
	require.Contains(t, snap.Err, "verification failed")
	require.Nil(t, snap.Confirmation)
	require.Len(t, mgr.List(), 2)
}

func TestPipelineRejectsRecoveryOfPartialOrUncertainFanOut(t *testing.T) {
	step := verifiedStep("VERIFY_PASS", 1)
	step.Mode, step.FanOut = StepParallel, []string{"a", "b"}
	attempt := AttemptResult{JobIDs: []string{"first", "second"}, Agents: []jobs.Result{
		{State: jobs.StateCompleted}, {State: jobs.StateFailed},
	}}
	require.True(t, recoverableReadFailure(step, attempt))
	attempt.Err = &unconfirmedExitError{ids: []string{"grandchild"}}
	require.False(t, recoverableReadFailure(step, attempt))
	attempt.Err = nil
	step.Agent.AllowWrite = true
	require.False(t, recoverableReadFailure(step, attempt))
	step.Agent.AllowWrite = false
	for _, state := range []jobs.State{jobs.StateAbandoned, jobs.StateCancelled} {
		attempt.Agents[0].State = state
		require.False(t, recoverableReadFailure(step, attempt))
	}
	attempt.Agents = attempt.Agents[1:]
	require.False(t, recoverableReadFailure(step, attempt))
}

func TestPipelineStopsBeforeNextStage(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		step                    Step
		maxAgents, budget, jobs int
		want                    string
	}{
		{"work fails", Step{Name: "work", Agent: AgentSpec{Prompt: "FAIL"}}, 0, 0, 1, "failed"},
		{"verdict fails", verifiedStep("VERIFY_FAIL", 0), 0, 0, 2, "verification failed"},
		{"retry cap", verifiedStep("VERIFY_FAIL", 1), 0, 0, 4, "after 2 attempt"},
		{"agent cap", verifiedStep("VERIFY_FAIL", 1), 3, 0, 2, "agent cap"},
		{"token budget", verifiedStep("VERIFY_MALFORMED", 1), 0, 14, 2, "token budget"},
		{"unconfirmed usage", verifiedStep("NO_RECEIPT", 1), 0, 1000, 2, "usage unconfirmed"},
		{"budget at stage boundary", verifiedStep("VERIFY_PASS", 0), 0, 14, 2, "token budget"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestManager(t, &fakeProvider{})
			e := NewEngine(mgr)
			e.SetMaxAgents(tc.maxAgents)
			e.SetTokenBudget(tc.budget)
			run, err := e.Start(t.Context(), pipeline(tc.step))
			require.NoError(t, err)
			require.NoError(t, e.Confirm(run.ID, 1))
			if tc.name == "retry cap" {
				s := waitRun(t, e, run.ID, RunWaiting, 10*time.Second)
				require.NoError(t, e.Recover(run.ID, s.Confirmation.RecoveryCode))
			}
			s := waitRun(t, e, run.ID, RunFailed, 15*time.Second)
			require.Contains(t, s.Err, tc.want)
			require.Empty(t, s.Phases[1].Steps[0].Agents)
			require.Error(t, e.Confirm(run.ID, 2))
			require.Len(t, mgr.List(), tc.jobs)
		})
	}
}

func TestPipelineCancelWhileWaitingOrRunning(t *testing.T) {
	for _, when := range []string{"preview", "running", "verifying", "recovery"} {
		t.Run(when, func(t *testing.T) {
			mgr := newTestManager(t, &fakeProvider{})
			e := NewEngine(mgr)
			step := verifiedStep("VERIFY_FAIL", 1)
			switch when {
			case "running":
				step.Agent.Prompt = "HOLD"
			case "verifying":
				step.Verify.Prompt = "HOLD"
			}
			run, err := e.Start(t.Context(), pipeline(step))
			require.NoError(t, err)
			var code string
			if when != "preview" {
				require.NoError(t, e.Confirm(run.ID, 1))
				switch when {
				case "running":
					testwait.For(t, 10*time.Second, "work starts", func() bool { return mgr.ActiveCount() > 0 })
				case "verifying":
					testwait.For(t, 10*time.Second, "verifier starts", func() bool { return len(mgr.List()) == 2 && mgr.ActiveCount() > 0 })
				case "recovery":
					s := waitRun(t, e, run.ID, RunWaiting, 10*time.Second)
					code = s.Confirmation.RecoveryCode
					require.NotEmpty(t, code)
				}
			}
			require.True(t, e.Cancel(run.ID))
			s := waitRun(t, e, run.ID, RunCancelled, 10*time.Second)
			require.Nil(t, s.Confirmation)
			if when == "recovery" {
				require.Contains(t, s.FirstFailure, "attempt 1 verification failed · still wrong")
			} else {
				require.Empty(t, s.FirstFailure)
			}
			require.Error(t, e.Confirm(run.ID, 1))
			require.Error(t, e.Recover(run.ID, code))
			require.Empty(t, s.Phases[1].Steps[0].Agents)
			require.Zero(t, mgr.ActiveCount())
		})
	}
}

func TestPipelineConfirmationExpires(t *testing.T) {
	e := NewEngine(nil)
	r := &Run{ID: "wf-example"}
	e.runs[r.ID] = r
	r.requestConfirmation(Confirmation{Stage: 1})
	r.confirmation.Expires = time.Now().Add(-time.Minute)
	require.Error(t, e.Confirm(r.ID, 1))
	require.ErrorContains(t, e.waitForConfirmation(t.Context(), r), "expired")
}
