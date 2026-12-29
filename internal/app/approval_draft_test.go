package app

import (
	"context"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/agentview"
)

// queueApproval blocks a caller on an approval and waits until it is queued,
// without giving the App a chance to display it.
func queueApproval(t *testing.T, a *App, id string) <-chan agent.ApprovalDecision {
	t.Helper()
	out := make(chan agent.ApprovalDecision, 1)
	queued := func() int {
		a.approver.mu.Lock()
		defer a.approver.mu.Unlock()
		return len(a.approver.queue)
	}
	before := queued()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { out <- a.approver.PromptApproval(ctx, approvalReq(id)) }()
	testwait.For(t, time.Second, "approval queued", func() bool { return queued() > before })
	return out
}

// typeLive sends one key per character through Update. A key taken by an open
// approval has its command run too, which is how a decision reaches the
// approver in the real loop. Composer keys only return cursor blink timers.
func typeLive(a *App, text string) {
	for _, r := range text {
		open := a.approval.Visible()
		_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if cmd == nil || !open {
			continue
		}
		if msg := cmd(); msg != nil {
			a.Update(msg)
		}
	}
}

func requireUndecided(t *testing.T, decisions <-chan agent.ApprovalDecision) {
	t.Helper()
	select {
	case d := <-decisions:
		t.Fatalf("typing decided an approval: approved=%v reason=%q", d.Approved, d.Reason)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestApprovalArrivingMidDraftNeverTakesTypedKeys(t *testing.T) {
	for _, rest := range []string{"yes add a test", "add another test", "no, 1 or 2 is fine"} {
		t.Run(rest, func(t *testing.T) {
			a := newTestApp(t).app
			a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			rules := a.currentPermissionPolicy().Rules()
			typeLive(a, "please ")
			decisions := queueApproval(t, a, "mid-draft")
			a.Update(approvalPendingMsg{})

			typeLive(a, rest)

			requireUndecided(t, decisions)
			require.Equal(t, "please "+rest, a.input.Value())
			require.Equal(t, rules, a.currentPermissionPolicy().Rules(), "typing must not install a session rule")
		})
	}
}

// idleKeyboard makes the last keypress old enough for an approval to open.
func idleKeyboard(a *App) { a.lastKey = time.Now().Add(-2 * approvalKeyGrace) }

func TestHeldApprovalOpensOnTabAndKeepsDraft(t *testing.T) {
	a := newTestApp(t).app
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeLive(a, "half a thought")
	first := queueApproval(t, a, "first")
	second := queueApproval(t, a, "second")
	idleKeyboard(a)
	a.Update(approvalPendingMsg{})

	// A long pause is not permission to take over a draft.
	require.False(t, a.approval.Visible())
	require.Contains(t, a.View(), "2 approvals waiting · Tab to review")
	require.Contains(t, a.View(), "half a thought")

	a.Update(tea.KeyMsg{Type: tea.KeyTab})
	require.True(t, a.approval.Visible())
	require.NotContains(t, a.View(), "Tab to review")
	requireUndecided(t, first)

	typeLive(a, "y")
	require.True(t, waitDecision(t, first).Approved)
	// The user is answering now, so the next request follows without Tab.
	require.True(t, a.approval.Visible())
	typeLive(a, "n")
	require.False(t, waitDecision(t, second).Approved)
	require.False(t, a.approval.Visible())
	require.Equal(t, "half a thought", a.input.Value())
}

func TestHeldApprovalOpensOnceDraftIsGoneAndKeyboardIdle(t *testing.T) {
	a := newTestApp(t).app
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeLive(a, "ab")
	decisions := queueApproval(t, a, "cleared")
	a.Update(approvalPendingMsg{})

	// Deleting a draft to retype it must not hand the new text to the modal.
	a.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	a.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	require.Empty(t, a.input.Value())
	a.Update(approvalPendingMsg{})
	typeLive(a, "yes")
	requireUndecided(t, decisions)
	require.Equal(t, "yes", a.input.Value())

	a.input.Reset()
	a.Update(approvalPendingMsg{})
	require.False(t, a.approval.Visible(), "opened inside the typing grace period")
	idleKeyboard(a)
	a.Update(tickTopbarMsg{})
	require.True(t, a.approval.Visible())
	typeLive(a, "y")
	require.True(t, waitDecision(t, decisions).Approved)
}

func TestHeldApprovalFollowsPolicyChangesAndCancellation(t *testing.T) {
	a := newTestApp(t).app
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	typeLive(a, "draft")

	// A foreground request the new policy allows is released while held.
	allowed := make(chan agent.ApprovalDecision, 1)
	go func() { allowed <- a.approver.Approve(t.Context(), approvalReq("allowed")) }()
	testwait.For(t, time.Second, "held request counted", func() bool {
		a.Update(approvalPendingMsg{})
		return a.approvalsWaiting == 1
	})
	a.approver.SetPermissionPolicy(permissions.DefaultPolicy().WithRule("test_tool", permissions.DecisionAllow))
	a.Update(approvalPendingMsg{})
	require.True(t, waitDecision(t, allowed).Approved)
	require.Empty(t, a.approvalWaitingHint())

	// A cancelled request takes its hint with it.
	ctx, cancel := context.WithCancel(t.Context())
	cancelled := make(chan agent.ApprovalDecision, 1)
	go func() { cancelled <- a.approver.PromptApproval(ctx, approvalReq("cancelled")) }()
	testwait.For(t, time.Second, "second request held", func() bool {
		a.Update(approvalPendingMsg{})
		return a.approvalsWaiting == 1
	})
	cancel()
	require.False(t, waitDecision(t, cancelled).Approved)
	a.Update(tea.KeyMsg{Type: tea.KeyTab})
	require.False(t, a.approval.Visible())
	require.Empty(t, a.approvalWaitingHint())
	require.Equal(t, "draft", a.input.Value())
}

func TestHeldApprovalHintFitsAgentTaskComposer(t *testing.T) {
	a := newTestApp(t).app
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	a.agentView.Show([]agentview.Job{{ID: "one", State: "running"}})
	typeLive(a, "n")
	require.True(t, a.agentDispatchFocused)
	typeLive(a, "audit the parser")
	before := lipgloss.Height(a.View())
	decisions := queueApproval(t, a, "agent-view")
	a.Update(approvalPendingMsg{})
	require.Contains(t, a.View(), "1 approval waiting")
	require.LessOrEqual(t, lipgloss.Height(a.View()), max(before, 24))
	typeLive(a, " and add tests")
	requireUndecided(t, decisions)
	require.Equal(t, "audit the parser and add tests", a.input.Value())
}
