package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestInteractiveDefaultAndChatChanges(t *testing.T) {
	r := newTestApp(t)
	a, err := New(r.app.deps)
	require.NoError(t, err)
	require.Equal(t, modeAuto, a.currentPermMode())
	a.handleTrustCommand([]string{"on"})
	require.Equal(t, modeBypass, a.currentPermMode())
	a.handleTrustCommand([]string{"off"})
	require.Equal(t, modeAuto, a.currentPermMode())
	a.handlePlanCommand([]string{"on"})
	a.handlePlanCommand([]string{"off"})
	require.Equal(t, modeAuto, a.currentPermMode())

	a.setSessionPermissionPolicy(a.sessionPermissionPolicy().
		WithRule("agent", permissions.DecisionAllow).
		WithRule("write_file", permissions.DecisionDeny))
	a.resetChatState(nil, "next")
	require.Equal(t, modeAuto, a.currentPermMode())
	require.Len(t, a.sessionPermissionPolicy().Rules(), 1)
	require.Equal(t, permissions.DecisionDeny, a.sessionPermissionPolicy().Rules()[0].Decision)
	a.applyPermMode(modeNormal)
	a.resetChatState(nil, "manual")
	require.Equal(t, modeNormal, a.currentPermMode())
	a.handlePermissionsCommand([]string{"reset"})
	require.Equal(t, modeAuto, a.currentPermMode())
	a.applyPermMode(modeBypass)
	a.resetChatState(nil, "safe")
	require.Equal(t, modeNormal, a.currentPermMode())

	deps := newTestApp(t).app.deps
	deps.RemoteWorkspace = true
	remote, err := New(deps)
	require.NoError(t, err)
	require.Equal(t, modeNormal, remote.currentPermMode())
}

func TestPermissionFooterStaysVisibleDuringWorkAndRetry(t *testing.T) {
	r := newTestApp(t)
	a, err := New(r.app.deps)
	require.NoError(t, err)
	a.resize(72, 24)
	require.Contains(t, a.View(), "auto mode on")
	require.Contains(t, a.View(), "edits + shell")
	require.NotContains(t, a.View(), "← for agents")
	a.streaming = true
	a.spinner.Start("Working…")
	require.Contains(t, a.View(), "Working")
	require.Contains(t, a.View(), "auto mode on")
	a.cyclePermissionMode()
	require.Contains(t, a.View(), "plan mode on")
	a.cancelTurn = func() {}
	a.retryAt, a.retryReason = time.Now().Add(time.Minute), "Provider overloaded"
	a.resize(40, 24)
	require.Contains(t, a.View(), "Ctrl+C cancel")
	require.Contains(t, a.View(), "plan mode on")
	require.LessOrEqual(t, lipgloss.Width(a.retryHint(time.Now())), 40)
	a.cyclePermissionMode()
	require.Contains(t, a.View(), "manual mode on")
	require.Contains(t, a.View(), "shift+tab")
}

func TestReadOnlyIsDistinctFromManualAndPlan(t *testing.T) {
	r := newTestApp(t)
	r.cfg.Permissions.Profile = "read_only"
	a, err := New(r.app.deps)
	require.NoError(t, err)
	a.resize(72, 24)
	require.Equal(t, modeReadOnly, a.currentPermMode())
	require.Contains(t, a.View(), "read-only mode on")
	a.cyclePermissionMode()
	require.Equal(t, modeNormal, a.currentPermMode())
}

func TestPermissionHintFitsNarrowTerminals(t *testing.T) {
	for mode := modeNormal; mode <= modeReadOnly; mode++ {
		for _, width := range []int{0, 8, 18, 32, 38, 70, 98} {
			hint := renderPermModeHint(mode, width, true)
			require.LessOrEqual(t, lipgloss.Width(hint), width)
			if width >= 38 {
				require.Contains(t, hint, "shift+tab")
			}
			if width >= 70 {
				require.Contains(t, hint, "← for agents")
			}
		}
	}
}

func TestResumeDoesNotReplayQuestionPayloads(t *testing.T) {
	a := newTestApp(t).app
	a.appendSessionTranscript("fake", "fake-model", []provider.Message{
		{Role: provider.RoleTool, Name: "ask_user", Content: "private orphan"},
		{Role: provider.RoleAssistant, Content: "visible text", ToolCalls: []provider.ToolCall{
			{ID: "q", Name: "ask_user", Arguments: "private question"},
			{ID: "other", Name: "read_file", Arguments: `{"path":"test.txt"}`},
			{ID: "pending", Name: "ask_user", Arguments: "private pending"},
		}},
		{Role: provider.RoleTool, ToolCallID: "q", Content: "private answer"},
		{Role: provider.RoleTool, ToolCallID: "other", Name: "read_file", Content: "read OK"},
	})
	text := convText(a)
	require.Contains(t, text, "visible text")
	require.NotContains(t, text, "private")
}

func TestNextPermMode_CycleOrder(t *testing.T) {
	// normal → accept-edits → auto → plan → normal
	if got := nextPermMode(modeNormal); got != modeAcceptEdits {
		t.Fatalf("normal → %v, want accept-edits", got)
	}
	if got := nextPermMode(modeAcceptEdits); got != modeAuto {
		t.Fatalf("accept-edits → %v, want auto", got)
	}
	if got := nextPermMode(modeAuto); got != modePlan {
		t.Fatalf("auto → %v, want plan", got)
	}
	if got := nextPermMode(modePlan); got != modeNormal {
		t.Fatalf("plan → %v, want normal", got)
	}
}

func TestCyclePermissionMode_WalksProfilesAndPlan(t *testing.T) {
	r := newTestApp(t)

	r.app.applyPermMode(modeNormal)
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileAsk {
		t.Fatalf("normal profile = %v, want ask", got)
	}

	// normal → accept-edits (profile "edit").
	r.app.cyclePermissionMode()
	if got := r.app.currentPermMode(); got != modeAcceptEdits {
		t.Fatalf("after 1st cycle = %v, want accept-edits", got)
	}
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileEdit {
		t.Fatalf("accept-edits profile = %v, want edit", got)
	}

	// accept-edits → auto (profile "auto").
	r.app.cyclePermissionMode()
	if got := r.app.currentPermMode(); got != modeAuto {
		t.Fatalf("after 2nd cycle = %v, want auto", got)
	}
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileAuto {
		t.Fatalf("auto profile = %v, want auto", got)
	}

	// auto → plan (planMode on, profile "safe").
	r.app.cyclePermissionMode()
	if got := r.app.currentPermMode(); got != modePlan {
		t.Fatalf("after 3rd cycle = %v, want plan", got)
	}
	if !r.app.planMode {
		t.Fatal("plan mode flag should be set")
	}
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileSafe {
		t.Fatalf("plan profile = %v, want safe", got)
	}

	// plan → normal (flag cleared, profile "ask").
	r.app.cyclePermissionMode()
	if got := r.app.currentPermMode(); got != modeNormal {
		t.Fatalf("after 4th cycle = %v, want normal", got)
	}
	if r.app.planMode {
		t.Fatal("plan mode flag should be cleared")
	}
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileAsk {
		t.Fatalf("normal profile = %v, want ask", got)
	}
}

func TestCyclePermissionMode_WhileStreamingUpdatesLivePolicy(t *testing.T) {
	r := newTestApp(t)
	r.app.applyPermMode(modeNormal)
	r.app.streaming = true

	r.app.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := r.app.currentPermMode(); got != modeAcceptEdits {
		t.Fatalf("first streaming cycle = %v, want accept-edits", got)
	}
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := r.app.currentPermMode(); got != modeAuto {
		t.Fatalf("second streaming cycle = %v, want auto", got)
	}
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileAuto {
		t.Fatalf("live profile = %v, want auto", got)
	}
}

func TestCyclePermissionMode_ReevaluatesVisibleApproval(t *testing.T) {
	r := newTestApp(t)
	r.app.applyPermMode(modeNormal)
	r.app.streaming = true
	tool := tools.NewExecuteCommandTool(r.tmp)
	call := provider.ToolCall{ID: "call-1", Name: tool.Name(), Arguments: `{"command":"go test ./..."}`}
	req := agent.ApprovalRequest{Tool: tool, ToolCall: call, Params: json.RawMessage(call.Arguments)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	decisionCh := make(chan agent.ApprovalDecision, 1)
	go func() { decisionCh <- r.app.approver.Approve(ctx, req) }()

	showApprovalWhenPending(t, r.app)
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab}) // manual -> accept edits; shell still asks
	if !r.app.approval.Visible() {
		t.Fatal("accept-edits should keep a shell approval visible")
	}
	r.app.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab}) // accept edits -> auto; shell is allowed
	if r.app.approval.Visible() {
		t.Fatal("auto mode should resolve and hide the existing shell approval")
	}
	decision := waitDecision(t, decisionCh)
	if !decision.Approved {
		t.Fatalf("live auto-mode decision = %+v, want approved", decision)
	}
}

func TestCyclePermissionMode_AdvancesToNextQueuedApproval(t *testing.T) {
	r := newTestApp(t)
	r.app.applyPermMode(modeNormal)
	r.app.streaming = true
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	writeTool := tools.NewWriteFileTool(r.tmp, nil)
	writeCall := provider.ToolCall{ID: "write-1", Name: writeTool.Name(), Arguments: `{"path":"a.txt","content":"x"}`}
	writeDecision := make(chan agent.ApprovalDecision, 1)
	go func() {
		writeDecision <- r.app.approver.Approve(ctx, agent.ApprovalRequest{
			Tool: writeTool, ToolCall: writeCall, Params: json.RawMessage(writeCall.Arguments),
		})
	}()
	showApprovalWhenPending(t, r.app)

	shellTool := tools.NewExecuteCommandTool(r.tmp)
	shellCall := provider.ToolCall{ID: "shell-2", Name: shellTool.Name(), Arguments: `{"command":"go test ./..."}`}
	shellDecision := make(chan agent.ApprovalDecision, 1)
	go func() {
		shellDecision <- r.app.approver.Approve(ctx, agent.ApprovalRequest{
			Tool: shellTool, ToolCall: shellCall, Params: json.RawMessage(shellCall.Arguments),
		})
	}()
	testwait.For(t, time.Second, "second approval reached the queue", func() bool {
		return r.app.approver.QueueDepth() == 2
	})

	r.app.handleKey(tea.KeyMsg{Type: tea.KeyShiftTab}) // manual -> accept edits
	if decision := waitDecision(t, writeDecision); !decision.Approved {
		t.Fatalf("write decision = %+v, want approved", decision)
	}
	if !r.app.approval.Visible() {
		t.Fatal("queued shell approval should become visible")
	}
	if view := r.app.approval.View(); !strings.Contains(view, "go test ./...") {
		t.Fatalf("next approval was not the queued shell command:\n%s", view)
	}

	r.app.approver.ResolveID(r.app.approvalID, agent.ApprovalDecision{Approved: false, Reason: "test cleanup"})
	if decision := waitDecision(t, shellDecision); decision.Approved {
		t.Fatalf("shell cleanup decision = %+v, want rejected", decision)
	}
}

func TestCyclePermissionMode_BypassIsOutOfCycleAndExitsToNormal(t *testing.T) {
	r := newTestApp(t)

	// Bypass is reached deliberately (as /trust on does) — full profile.
	r.app.applyPermMode(modeBypass)
	if got := r.app.currentPermMode(); got != modeBypass {
		t.Fatalf("mode = %v, want bypass", got)
	}
	if got := r.app.currentPermissionPolicy().Profile(); got != permissions.ProfileFull {
		t.Fatalf("bypass profile = %v, want full", got)
	}

	// The forward cycle never yields bypass.
	for m := modeNormal; m <= modePlan; m++ {
		if nextPermMode(m) == modeBypass {
			t.Fatalf("cycle from %v produced bypass; it must be out of the cycle", m)
		}
	}

	// Shift+Tab from bypass drops back to normal (never a trap).
	r.app.cyclePermissionMode()
	if got := r.app.currentPermMode(); got != modeNormal {
		t.Fatalf("bypass should cycle to normal, got %v", got)
	}
}
