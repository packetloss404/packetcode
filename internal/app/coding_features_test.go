package app

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/git"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
	"github.com/packetcode/packetcode/internal/workflow"
)

func newReviewProject(t *testing.T, r *testAppRig) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	dir := t.TempDir()
	r.app.deps.WorkingDir = dir
	r.app.resize(104, 36)
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "code.txt"), []byte("review this {{.item}} sk-test\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.local"), []byte("never-preview"), 0600))
	git("add", "code.txt", ".env.local")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("untracked content"), 0600))
	return dir
}

func TestDiffNavigationAndProtection(t *testing.T) {
	r := newTestApp(t)
	newReviewProject(t, r)
	a := r.app
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/diff"})
	require.NotNil(t, cmd)
	a.updateInner(cmd())
	require.Contains(t, a.View(), "code.txt")
	require.Contains(t, a.View(), "untracked")
	open := func() tea.Cmd {
		selection := routeKey(t, a, "enter")
		require.NotNil(t, selection)
		_, openCmd := a.updateInner(selection())
		require.NotNil(t, openCmd)
		return openCmd
	}
	require.Contains(t, a.picker.CursorID(), ".env.local")
	a.updateInner(open()())
	require.Contains(t, a.View(), "credential file")
	require.NotContains(t, a.View(), "never-preview")
	routeKey(t, a, "esc")
	typeRunes(t, a, "code")
	stale := open()()
	routeKey(t, a, "esc")
	require.Contains(t, a.picker.CursorID(), "code.txt")
	a.updateInner(stale)
	require.False(t, a.jobsPanel.Visible())
	a.updateInner(open()())
	require.Contains(t, a.View(), "review this")
	require.NotContains(t, a.View(), "sk-test")
	routeKey(t, a, "esc")
	routeKey(t, a, "esc")
	require.False(t, a.modalOwnsKeyboard())
	require.Empty(t, r.sessions.Current().Messages)
}

func TestReviewUsesActualPatchAndLocalBuiltin(t *testing.T) {
	r := newTestApp(t)
	dir := newReviewProject(t, r)
	req := reviewRequest{slug: "fake", model: "fake-model", scope: git.Staged}
	ready := req.prepare(t.Context(), dir, r.cfg.OutputFilter())
	require.NoError(t, ready.err)
	patch := ready.spec.Inputs["patch"]
	require.Contains(t, patch, "review this {{.item}}")
	require.NotContains(t, patch, "sk-test")
	require.NotContains(t, patch, "never-preview")
	require.NotContains(t, patch, "untracked content")
	require.Contains(t, ready.note, "omitted")
	require.Len(t, ready.spec.Phases[0].Steps[0].FanOut, 4)
	for _, phase := range ready.spec.Phases {
		for _, step := range phase.Steps {
			require.False(t, step.Agent.AllowWrite)
			require.Equal(t, "fake-model", step.Agent.Model)
			require.Contains(t, step.Agent.Prompt, "Omit style nits")
		}
	}
	req.scope, req.nits = includeUntracked, true
	ready = req.prepare(t.Context(), dir, r.cfg.OutputFilter())
	require.NoError(t, ready.err)
	require.Contains(t, ready.spec.Inputs["patch"], "untracked content")
	require.Contains(t, ready.spec.Phases[1].Steps[0].Agent.Prompt, "minor findings")
}

func TestReviewCancellationAndSynthesis(t *testing.T) {
	r := newTestApp(t)
	newReviewProject(t, r)
	a := r.app
	for i := 0; i < 5; i++ {
		r.prov.turns = append(r.prov.turns, []provider.StreamEvent{{Type: provider.EventTextDelta, TextDelta: "Focused findings"}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 10, OutputTokens: 2}}})
	}
	r.reg.SetCachedModels("fake", r.prov.models)
	mgr := wireJobsWithLimit(t, r, 5)
	t.Cleanup(func() { require.NoError(t, mgr.Shutdown(testwait.Timeout(4*time.Second))) })
	a.workflow = workflow.NewEngine(mgr)
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/review --staged"})
	require.NotNil(t, cmd)
	reply := cmd()
	routeKey(t, a, "esc")
	a.updateInner(reply)
	require.Empty(t, mgr.List())
	_, cmd = a.updateInner(input.SubmitMsg{Text: "/review --staged"})
	a.updateInner(cmd())
	runs := a.workflow.List()
	require.Len(t, runs, 1, convText(a))
	var run workflow.RunSnapshot
	require.Eventually(t, func() bool {
		run, _ = a.workflow.Get(runs[0].ID)
		return run.State.IsTerminal()
	}, testwait.Timeout(10*time.Second), 20*time.Millisecond)
	require.Equal(t, workflow.RunCompleted, run.State, run.Err)
	require.Len(t, mgr.List(), 5)
	for _, snap := range mgr.List() {
		require.True(t, snap.Summarized)
		a.handleJobUpdate(snap)
	}
	require.NotContains(t, convText(a), "Focused findings")
	a.handleWorkflowUpdate(run)
	convContains(t, a, "Focused findings")
	require.Empty(t, r.sessions.Current().Messages)
}

func TestSessionOnlyModelAndPickerScope(t *testing.T) {
	for _, kind := range []string{"cached", "async", "picker", "toggle"} {
		t.Run(kind, func(t *testing.T) {
			r := newTestApp(t)
			path, err := config.ConfigPath()
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			require.NoError(t, os.WriteFile(path, []byte("# keep\n"), 0600))
			if kind != "async" {
				r.reg.SetCachedModels("fake", r.prov.models)
			}
			a := r.app
			if kind == "picker" || kind == "toggle" {
				_ = a.openScopedModelPicker(kind == "picker")
				if kind == "toggle" {
					sendKey(t, a, tea.KeyCtrlT)
				}
				typeRunes(t, a, "fake-mini")
				a.updateInner(routeKey(t, a, "enter")())
			} else {
				_, cmd := a.updateInner(input.SubmitMsg{Text: "/model --session fake-mini"})
				if cmd != nil {
					newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
				}
			}
			_, model := r.reg.Active()
			require.Equal(t, "fake-mini", model)
			saved, err := r.sessions.Load(r.sessions.Current().ID)
			require.NoError(t, err)
			require.Equal(t, model, saved.Model)
			require.Equal(t, "fake-model", r.cfg.Providers["fake"].DefaultModel)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "# keep\n", string(data))
		})
	}
}

func TestSteerTabIsSeparateFromQueueAndCompletion(t *testing.T) {
	a := newTestApp(t).app
	a.streaming = true
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.cancelTurn = cancel
	a.steering = &agent.Steering{}
	typeRunes(t, a, "/provi")
	sendKey(t, a, tea.KeyTab)
	require.True(t, a.picker.Visible())
	require.Zero(t, a.pendingSteers)
	routeKey(t, a, "esc")
	typeRunes(t, a, "use the other file")
	sendKey(t, a, tea.KeyTab)
	require.Empty(t, a.input.Value())
	require.Equal(t, 1, a.pendingSteers)
	a.updateInner(input.SubmitMsg{Text: "/steer keep the tests"})
	a.updateInner(input.SubmitMsg{Text: "follow up later"})
	require.Equal(t, 2, a.pendingSteers)
	require.Len(t, a.queuedInputs, 1)
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventSteered, Text: "keep the tests"})
	require.Equal(t, 1, a.pendingSteers)
}

func TestCodingCommandsInvalidArgumentsAndRemote(t *testing.T) {
	a := newTestApp(t).app
	for _, text := range []string{"/review --write", "/review --staged --include-untracked", "/diff --bad", "/model --typo", "/steer"} {
		_, cmd := a.updateInner(input.SubmitMsg{Text: text})
		require.Nil(t, cmd, text)
		convContains(t, a, "usage:")
	}
	a.deps.RemoteWorkspace = true
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/diff"})
	require.Nil(t, cmd)
	convContains(t, a, "local Git worktree")
}

func TestRewindPickerAndFileChoice(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.resize(100, 32)
	original := r.sessions.Current()
	a.markTurn()
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "change a file"}))
	tool, ok := a.deps.Tools.Get("write_file")
	require.True(t, ok)
	res, err := tool.Execute(t.Context(), json.RawMessage(`{"path":"test.txt","content":"test"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	path := filepath.Join(r.tmp, "test.txt")
	require.FileExists(t, path)
	pick := func() {
		cmd := routeKey(t, a, "enter")
		require.NotNil(t, cmd)
		a.updateInner(cmd())
	}
	a.updateInner(input.SubmitMsg{Text: "/rewind"})
	pick()
	require.Equal(t, "cancel", a.picker.CursorID())
	pick()
	require.Equal(t, original.ID, r.sessions.Current().ID)
	require.FileExists(t, path)
	a.updateInner(input.SubmitMsg{Text: "/rewind"})
	pick()
	sendKey(t, a, tea.KeyDown)
	sendKey(t, a, tea.KeyDown)
	require.Equal(t, "files", a.picker.CursorID(), a.View())
	pick()
	require.NotEqual(t, original.ID, r.sessions.Current().ID, convText(a))
	require.NoFileExists(t, path)
	require.Empty(t, r.sessions.Current().Messages)
}

func TestRateLimitCountdownBelongsToCurrentTurn(t *testing.T) {
	a := newTestApp(t).app
	a.steering = &agent.Steering{}
	a.streaming = true
	a.skillTurnID = 22
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.cancelTurn = cancel
	now := time.Now()
	n := provider.RateLimitNotice{Status: 429, RetryAt: now.Add(2100 * time.Millisecond)}
	a.updateInner(rateLimitMsg{turn: 21, notice: n})
	require.Empty(t, a.retryHint(now))
	a.updateInner(rateLimitMsg{turn: 22, notice: n})
	require.Contains(t, a.retryHint(now), "3s")
	require.Empty(t, a.retryHint(now.Add(3*time.Second)))
	a.updateInner(rateLimitMsg{turn: 22, notice: provider.RateLimitNotice{Quota: true, AllowedAt: now.Add(time.Hour)}})
	require.Empty(t, a.retryHint(now))
	convContains(t, a, "quota or billing")
	convContains(t, a, "retrying at")
}
