package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func planRig(t *testing.T) *testAppRig {
	t.Helper()
	r := newTestApp(t)
	a := r.app
	a.deps.Tools.Register(tools.NewExecuteCommandTool(r.tmp))
	tools.SetShellOutputFilter(a.deps.Tools, r.cfg.OutputFilter())
	a.agent = agent.New(agent.Config{Registry: r.reg, Session: r.sessions, Tools: a.deps.Tools, Approver: a.approver, CostTracker: r.tracker})
	a.setSessionPermissionPolicy(permissions.DefaultPolicy())
	return r
}

func runPlanInput(t *testing.T, a *App, text string) {
	t.Helper()
	_, cmd := a.updateInner(input.SubmitMsg{Text: text})
	if a.streaming {
		require.NotNil(t, cmd)
		newDrainPump(t, a, cmd).RunUntil(10*time.Second, func() bool { return !a.streaming })
		require.False(t, a.streaming)
	}
}

func planResponse(text string) []provider.StreamEvent {
	return []provider.StreamEvent{{Type: provider.EventTextDelta, TextDelta: text}, {Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 11, OutputTokens: 6}}}
}

func TestPlanReviewApproveReviseImplement(t *testing.T) {
	r := planRig(t)
	a := r.app
	r.prov.turns = [][]provider.StreamEvent{planResponse("1. Review foo.go"), planResponse("1. Check @private.txt\n2. Run tests"), planResponse("All tests passed.")}
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "private.txt"), []byte("never-inline-this"), 0600))
	send := func(text string) { runPlanInput(t, a, text) }
	send("/plan on")
	send("prepare the migration")
	require.Equal(t, "1. Review foo.go", a.plan.text)
	require.NotEmpty(t, a.plan.revision)
	first := a.plan.revision
	send("/plan approve " + first)
	require.False(t, a.plan.approved)
	send("/plan review")
	convContains(t, a, "/plan approve "+first)
	send("/plan approve " + first)
	require.True(t, a.plan.approved)
	require.True(t, a.planMode)
	require.Equal(t, permissions.ProfileSafe, a.currentPermissionPolicy().Profile())
	send("/plan implement")
	require.EqualValues(t, 1, r.prov.turnIdx)
	send("/plan off")
	send("/plan revise add tests")
	require.True(t, a.planMode)
	require.False(t, a.plan.approved)
	require.NotEqual(t, first, a.plan.revision)
	require.Contains(t, a.plan.text, "@private.txt")
	send("/plan review")
	send("/plan approve " + first)
	require.False(t, a.plan.approved)
	send("/plan approve " + a.plan.revision)
	send("/plan off")
	require.Equal(t, permissions.ProfileAsk, a.currentPermissionPolicy().Profile())
	require.EqualValues(t, 2, r.prov.turnIdx)
	send("/plan implement")
	require.EqualValues(t, 3, r.prov.turnIdx)
	s := r.sessions.Current()
	require.Contains(t, s.Messages[4].Content, "@private.txt")
	require.NotContains(t, s.Messages[4].Content, "never-inline-this")
	require.True(t, a.plan.approved)
	send("/plan review")
	convContains(t, a, "no local check recorded")
	send("/new")
	require.Empty(t, a.plan.text)
	require.False(t, a.plan.approved)
}

func TestPlanCaptureRequiresSuccessfulReadOnlyAnswer(t *testing.T) {
	r := planRig(t)
	a := r.app
	r.prov.turns = [][]provider.StreamEvent{{{Type: provider.EventTextDelta, TextDelta: "partial"}, {Type: provider.EventError, Error: errors.New("offline")}}}
	runPlanInput(t, a, "/plan on")
	runPlanInput(t, a, "research")
	require.Empty(t, a.plan.text)
	a.turnFailed = false
	a.beginPlanTurn(turnOptions{})
	a.lastAgentText = "preamble"
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "preamble", ToolCalls: []provider.ToolCall{{Name: "lookup"}}}))
	a.finishPlanTurn()
	require.Empty(t, a.plan.text)
	a.beginPlanTurn(turnOptions{})
	a.streaming = true
	a.applyPermMode(modeNormal)
	a.applyPermMode(modePlan)
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "preamble"}))
	a.finishPlanTurn()
	require.Empty(t, a.plan.text)
	a.streaming = false
	a.beginPlanTurn(turnOptions{loopID: "loop1"})
	a.finishPlanTurn()
	require.Empty(t, a.plan.text)
}

func approvedPlanRig(t *testing.T) *testAppRig {
	t.Helper()
	r := planRig(t)
	r.app.plan = planState{session: r.sessions.Current().ID, revision: "r1", text: "A plan", reviewed: true, approved: true}
	return r
}

func TestPlanVerifyRequiresLocalOneUseConsent(t *testing.T) {
	r := approvedPlanRig(t)
	a := r.app
	send := func(text string) { runPlanInput(t, a, text) }
	path := filepath.Join(r.tmp, "verification.txt")
	cmd := "echo test  output > verification.txt"
	send("/plan verify " + cmd)
	require.NotNil(t, a.plan.pending)
	require.Equal(t, cmd, a.plan.pending.command)
	code := a.plan.pending.code
	require.NoFileExists(t, path)
	send("/plan verify --run invalid")
	send("/plan verify --run " + code)
	require.NoFileExists(t, path)
	send("/plan verify " + cmd)
	require.NotNil(t, a.plan.pending)
	code = a.plan.pending.code
	send("/plan verify --run " + code)
	require.FileExists(t, path)
	require.Len(t, a.plan.checks, 1)
	require.Equal(t, "passed", a.plan.checks[0].status)
	require.Equal(t, "0", a.plan.checks[0].exit)
	require.Empty(t, r.sessions.Current().Messages)
	require.Empty(t, a.currentPermissionPolicy().Rules())
	require.NoError(t, os.Remove(path))
	send("/plan verify --run " + code)
	require.NoFileExists(t, path)
	send("/plan verify " + cmd)
	require.Contains(t, a.plan.report(r.sessions.Current().UpdatedAt), "unverified · stale result")
	require.Contains(t, a.plan.report(r.sessions.Current().UpdatedAt), "awaiting confirmation")
	a.plan.pending.expires = time.Now().Add(-time.Second)
	send("/plan verify --run " + a.plan.pending.code)
	require.NoFileExists(t, path)
	failing := "exit 7"
	if runtime.GOOS == "windows" {
		failing = "cmd /C exit 7"
	}
	send("/plan verify " + failing)
	require.NotNil(t, a.plan.pending)
	send("/plan verify --run " + a.plan.pending.code)
	require.Len(t, a.plan.checks, 2)
	require.Equal(t, "failed", a.plan.checks[1].status)
	require.Equal(t, "7", a.plan.checks[1].exit)
	send("/plan review")
	convContains(t, a, "failed · exit 7")
	a.beginPlanTurn(turnOptions{})
	require.Contains(t, a.plan.report(r.sessions.Current().UpdatedAt), "unverified · stale result")
}

func TestPlanVerifyRefusesStaleUnsafeOrHiddenCommand(t *testing.T) {
	for _, mode := range []string{"deny", "same-decision-new-policy", "session", "revision", "new-turn", "root", "remote", "loop", "readonly", "prehook", "secret", "multiline"} {
		t.Run(mode, func(t *testing.T) {
			r := approvedPlanRig(t)
			a := r.app
			send := func(text string) { runPlanInput(t, a, text) }
			cmd := "echo bad > verification.txt"
			if mode == "secret" {
				send("/plan verify echo sk-test > verification.txt")
				require.Nil(t, a.plan.pending)
				return
			}
			if mode == "multiline" {
				send("/plan verify echo hello\n" + cmd)
				require.Nil(t, a.plan.pending)
				return
			}
			send("/plan verify " + cmd)
			require.NotNil(t, a.plan.pending)
			run := "/plan verify --run " + a.plan.pending.code
			switch mode {
			case "deny":
				a.setSessionPermissionPolicy(a.currentPermissionPolicy().WithCommandRule(cmd, permissions.DecisionDeny))
			case "same-decision-new-policy":
				a.setSessionPermissionPolicy(a.currentPermissionPolicy().WithProfile(permissions.ProfileFull))
			case "session":
				_, err := r.sessions.New("fake", "fake-model")
				require.NoError(t, err)
			case "revision":
				a.plan.revision = "different"
			case "new-turn":
				require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "change"}))
			case "root":
				a.deps.WorkingDir = t.TempDir()
			case "remote":
				a.deps.RemoteWorkspace = true
			case "loop":
				run = "/loop 30s " + run
			case "readonly":
				send("/plan on")
			case "prehook":
				a.deps.Hooks = hooks.New(config.HooksConfig{PreToolUse: []config.HookConfig{{Command: "exit 2", Matcher: "execute_command"}}}, r.tmp)
			}
			send(run)
			require.NoFileExists(t, filepath.Join(r.tmp, "verification.txt"))
			require.Zero(t, r.prov.turnIdx)
			if mode == "prehook" {
				require.Len(t, a.plan.checks, 1)
				require.Equal(t, "unverified", a.plan.checks[0].status)
				require.Contains(t, a.plan.checks[0].detail, "blocked")
			}
		})
	}
}

func TestPlanCheckCancellationAndSanitizedBoundedEvidence(t *testing.T) {
	r := approvedPlanRig(t)
	a := r.app
	runPlanInput(t, a, "/plan verify echo bad > verification.txt")
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/plan verify --run " + a.plan.pending.code})
	require.True(t, a.streaming)
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	newDrainPump(t, a, cmd).RunUntil(5*time.Second, func() bool { return !a.streaming })
	require.Len(t, a.plan.checks, 1)
	require.Equal(t, "unverified", a.plan.checks[0].status)
	require.NoFileExists(t, filepath.Join(r.tmp, "verification.txt"))
	require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "sample.txt"), []byte(strings.Repeat("str", 2600)+"\x1b[31m sk-test done"), 0600))
	show := "cat sample.txt"
	if runtime.GOOS == "windows" {
		show = "type sample.txt"
	}
	runPlanInput(t, a, "/plan verify "+show)
	runPlanInput(t, a, "/plan verify --run "+a.plan.pending.code)
	require.Len(t, a.plan.checks, 2)
	output := a.plan.checks[1].detail
	require.Contains(t, output, "done")
	require.NotContains(t, output, "sk-test")
	require.NotContains(t, output, "\x1b")
	require.LessOrEqual(t, len(output), 2048)
}

func TestPlanDeferredTurnIsBoundToChatRevisionAndMode(t *testing.T) {
	r := approvedPlanRig(t)
	a := r.app
	opt := turnOptions{plan: &planPrompt{session: a.plan.session, revision: a.plan.revision, policy: a.currentPermissionPolicy()}}
	require.True(t, a.validPlanTurn(opt))
	a.plan.revision = "r2"
	require.False(t, a.validPlanTurn(opt))
	a.plan.revision = opt.plan.revision
	a.setSessionPermissionPolicy(a.currentPermissionPolicy().WithProfile(permissions.ProfileFull))
	require.False(t, a.validPlanTurn(opt))
	opt.plan.revise = true
	require.False(t, a.validPlanTurn(opt))
	runPlanInput(t, a, "/plan on")
	opt.plan.policy = a.currentPermissionPolicy()
	require.True(t, a.validPlanTurn(opt))
	runPlanInput(t, a, "/plan off")
	require.False(t, a.validPlanTurn(opt))
}
