package workflow

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
)

func TestSharedWorktreeReadersAndVerifierInspectSameCandidate(t *testing.T) {
	root := initWorkflowGitRepo(t)
	mgr := newTestManager(t, &fakeProvider{}, func(cfg *jobs.Config) {
		cfg.Root = root
		cfg.WorktreesDir = t.TempDir()
		cfg.Tools = workflowToolRegistry(root)
	})
	wf := Workflow{Name: "shared", Phases: []Phase{{Name: "work", Steps: []Step{
		{Name: "make", Bind: "patch", Agent: AgentSpec{Prompt: "WRITE_CANDIDATE", AllowWrite: true}},
		{Name: "read", ReadWorktreeOf: "patch", Mode: StepParallel, FanOut: []string{"one", "two"},
			Agent:  AgentSpec{Prompt: "VERIFY_WORKTREE {{.item}}"},
			Verify: &VerifySpec{Prompt: "VERIFY_WORKTREE", Provider: "fake", Model: "fake-model", PassContract: PassContractV1}},
	}}}}
	e := NewEngine(mgr)
	run, err := e.Start(t.Context(), wf)
	require.NoError(t, err)
	snap := waitRun(t, e, run.ID, RunCompleted, 20*time.Second)
	readers := snap.Phases[0].Steps[1]
	require.Len(t, readers.Agents, 3)
	for _, r := range readers.Agents {
		require.Contains(t, r.Job.Summary, "read the change in the worktree")
	}
	require.Equal(t, VerificationPassed, readers.Verification)
	require.NoFileExists(t, filepath.Join(root, "candidate.txt"))
}

func TestSharedWorktreeRejectsInvalidBindings(t *testing.T) {
	writer := Step{Name: "make", Agent: AgentSpec{Prompt: "write", AllowWrite: true}}
	parallel := writer
	parallel.Mode = StepParallel
	parallel.FanOut = []string{"a", "b"}
	reader := Step{Name: "inspect", ReadWorktreeOf: "make", Agent: AgentSpec{Prompt: "inspect"}}
	writable := reader
	writable.Agent.AllowWrite = true
	for _, steps := range [][]Step{
		{reader}, {reader, writer}, {writer, writable}, {writer, writer, reader}, {parallel, reader},
		{{Name: "make", Agent: AgentSpec{Prompt: "read"}}, reader},
	} {
		require.ErrorContains(t, Validate(Workflow{Name: "test", Phases: []Phase{{Name: "p", Steps: steps}}}), "read_worktree_of")
	}
}

func TestFailedWriterDoesNotFallBackToProjectCheckout(t *testing.T) {
	root := initWorkflowGitRepo(t)
	mgr := newTestManager(t, &fakeProvider{}, func(cfg *jobs.Config) {
		cfg.Root = root
		cfg.WorktreesDir = t.TempDir()
		cfg.Tools = workflowToolRegistry(root)
	})
	e := NewEngine(mgr)
	wf := Workflow{Name: "shared", Phases: []Phase{{Name: "work", ContinueOnError: true, Steps: []Step{
		{Name: "make", Agent: AgentSpec{Prompt: "FAIL", AllowWrite: true}},
		{Name: "read", ReadWorktreeOf: "make", Agent: AgentSpec{Prompt: "inspect"}},
	}}}}
	run, err := e.Start(t.Context(), wf)
	require.NoError(t, err)
	snap := waitRun(t, e, run.ID, RunFailed, 20*time.Second)
	require.Contains(t, snap.Phases[0].Steps[1].Err, "no successful worktree")
	require.Len(t, mgr.List(), 1)
}
