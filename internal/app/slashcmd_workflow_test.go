package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/workflow"
)

const pipelineTOML = `schema_version = 1
[inputs]
target = "default"
[[stages]]
name = "inspect"
phases = ["check"]
[[stages]]
name = "apply"
phases = ["change"]
[[phases]]
name = "check"
[[phases.steps]]
name = "review"
prompt = "inspect {{.inputs.target}}"
[phases.steps.verify]
provider = "fake"
model = "fake-model"
pass_contract = "packetcode-workflow-verdict-v1"
prompt = "verify the review"
[phases.steps.retry]
max = 1
[[phases]]
name = "change"
[[phases.steps]]
name = "edit"
mode = "parallel"
fan_out = ["a", "b"]
allow_write = true
system_prompt = "follow scoped instructions"
prompt = "write {{.item}}"
`

func TestWorkflowStopReportsUnconfirmedJobs(t *testing.T) {
	a := newTestApp(t).app
	a.handleWorkflowUpdate(workflow.RunSnapshot{
		ID: "wf-one", Workflow: "review", State: workflow.RunCancelled,
		Err: "job exit unconfirmed for j1, j3", UnconfirmedJobIDs: []string{"j1", "j3"},
	})
	convContains(t, a, "review cancelled · job exit unconfirmed for j1, j3")
	a.handleWorkflowUpdate(workflow.RunSnapshot{
		ID: "wf-two", Workflow: "check", State: workflow.RunCancelled, Err: "context canceled",
	})
	convContains(t, a, "check cancelled]")
}

func TestWorkflowDecisionShowsBoundComputerAndRoot(t *testing.T) {
	r := newTestApp(t)
	run := workflow.RunSnapshot{
		SessionID: r.sessions.Current().ID, Computer: "alias", ComputerName: "build", WorkingDir: "/srv/app",
		Stages:       []workflow.StageSnapshot{{Name: "check"}},
		Confirmation: &workflow.Confirmation{Stage: 1},
	}
	require.Contains(t, r.app.workflowDecision(run), `target "build /srv/app"`)
	run.Computer = "" // inherited target
	require.Contains(t, r.app.workflowDecision(run), `target "build /srv/app"`)
}

func TestWorkflowPipelinePreviewConfirmationAndRecovery(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	r.reg.SetCachedModels("fake", r.prov.models)
	for _, reply := range []string{"candidate", "malformed", `<packetcode-workflow-verdict>{"version":1,"verdict":"pass"}</packetcode-workflow-verdict>`} {
		r.prov.turns = append(r.prov.turns, []provider.StreamEvent{
			{Type: provider.EventTextDelta, TextDelta: reply},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 3, OutputTokens: 2}},
		})
	}
	mgr := wireJobsManagerForSlashTest(t, r)
	a.workflow = workflow.NewEngine(mgr)
	t.Cleanup(func() {
		a.workflow.CancelAll()
		require.NoError(t, mgr.Shutdown(testwait.Timeout(5*time.Second)))
	})
	dir := filepath.Join(r.tmp, ".packetcode", "workflows")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "checked.toml")
	require.NoError(t, os.WriteFile(path, []byte(pipelineTOML), 0o600))
	a.workflowLoader = workflow.NewLoader(r.tmp)
	a.handleWorkflowCommand([]string{"validate", "checked"})
	require.Empty(t, a.workflow.List())
	a.handleWorkflowCommand([]string{"run", "checked", "target=overridden", "secret=sk-test"})
	runs := a.workflow.List()
	require.Len(t, runs, 1)
	id := runs[0].ID
	a.handleWorkflowCommand([]string{"receipt", id})
	convContains(t, a, "Workflow "+id+" ·")
	require.Empty(t, mgr.List())
	require.False(t, a.workflowView.Visible())
	for _, detail := range []string{
		"overridden", "active workspace", "Stage 1", "Stage 2", "read-only", "fake-model",
		"retry cap 1", "parallel ×2", "isolated worktree", "follow scoped instructions",
		"/workflows confirm " + id + " 1", "/workflows stop " + id,
	} {
		convContains(t, a, detail)
	}
	require.NotContains(t, convText(a), "sk-test")
	a.handleWorkflowCommand([]string{"confirm", id, "2"})
	require.Empty(t, mgr.List())
	require.NoError(t, os.WriteFile(path, []byte("invalid workflow"), 0o600))
	a.handleWorkflowCommand([]string{"confirm", id, "1"})
	wait := func() workflow.RunSnapshot {
		var snap workflow.RunSnapshot
		testwait.For(t, 10*time.Second, "pipeline decision", func() bool {
			snap, _ = a.workflow.Get(id)
			return snap.Confirmation != nil || snap.State.IsTerminal()
		})
		require.NotNil(t, snap.Confirmation, snap.Err)
		a.handleWorkflowUpdate(snap)
		return snap
	}
	snap := wait()
	code := snap.Confirmation.RecoveryCode
	require.NotEmpty(t, code)
	require.Equal(t, "inspect overridden", snap.Phases[0].Steps[0].Agents[0].Job.Prompt)
	convContains(t, a, "retry only the read-only verifier")
	convContains(t, a, "/workflows recover "+id+" "+code)
	a.handleWorkflowCommand([]string{"recover", id, code})
	snap = wait()
	require.Equal(t, 2, snap.Confirmation.Stage)
	convContains(t, a, "2 write-enabled job(s)")
	convContains(t, a, "/workflows confirm "+id+" 2")
	_, err := r.sessions.New("fake", "fake-model")
	require.NoError(t, err)
	a.handleWorkflowCommand([]string{"confirm", id, "2"})
	convContains(t, a, "no pending confirmation for that run in this chat")
	a.handleWorkflowCommand([]string{"stop", "all"})
	convContains(t, a, "cancellation requested for 1 run")
	testwait.For(t, 5*time.Second, "cancelled pipeline", func() bool {
		snap, _ := a.workflow.Get(id)
		return snap.State == workflow.RunCancelled
	})
	require.Len(t, mgr.List(), 3)
}

func TestWorkflowPipelineCommandsRequireDirectInput(t *testing.T) {
	r := newTestApp(t)
	for _, cmd := range []string{"workflow", "workflows"} {
		for _, action := range []string{"confirm", "RECOVER"} {
			args := []string{action, "wf-id", "1"}
			require.True(t, literalCommandInput(cmd, args))
			r.app.handleLoopCommand(append([]string{"1m", "/" + cmd}, args...))
			require.Empty(t, r.app.loops)
		}
		require.False(t, literalCommandInput(cmd, []string{"run", "review"}))
	}
}

func TestWorkflowReceipt(t *testing.T) {
	run := workflow.RunSnapshot{ID: "wf-1", Workflow: "review", ComputerID: "bound-id", ComputerName: "dev", WorkingDir: "/srv/test", State: workflow.RunFailed,
		FirstFailure: "review / inspect · failed agent aa", UnconfirmedJobIDs: []string{"bb", "cc"},
		JobReceipts: []jobs.WorkflowReceipt{
			{JobID: "aa", State: jobs.StateFailed, Status: jobs.ResultStatusConsumed},
			{JobID: "bb", State: jobs.StateRunning, Stopping: true},
			{JobID: "cc", State: jobs.StateCancelled, Unsaved: true},
			{JobID: "dd", State: jobs.StateCompleted, ParentID: "aa", DeliveredTo: "aa"},
		}}
	text := formatWorkflowReceipt(run)
	for _, want := range []string{"bound-id", "/srv/test", "First failure · review / inspect · failed agent aa", "Unconfirmed at deadline · bb, cc", "Still stopping · bb\n", "dd · completed · parent aa · delivered to aa", "aa · failed · result consumed", "UNSAVED"} {
		require.Contains(t, text, want)
	}
}
