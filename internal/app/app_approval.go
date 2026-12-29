package app

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/ui/components/approval"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// approvalKeyGrace is how long the keyboard must be idle before an approval
// may take it. It covers the gaps an unsent draft does not: the first letter
// of a message, a draft deleted to be retyped, and a second Enter.
const approvalKeyGrace = 750 * time.Millisecond

// showPendingApproval reconciles the modal with the approver queue. It is
// called on every approvalPendingMsg and on the top bar tick, so an approval
// that dies while it is displayed cannot hold the screen.
//
// The modal answers to single letters, so it must not open under someone who
// is typing: the next "y" or "a" of their message would approve a request
// they never read. While that is possible the request stays queued, and Tab
// opens it on purpose.
func (a *App) showPendingApproval() { a.reconcileApproval(true) }

// showNextApproval opens the next request even over a draft. Use it only
// when the user has just asked for approvals or answered one.
func (a *App) showNextApproval() { a.reconcileApproval(false) }

func (a *App) reconcileApproval(yieldToTyping bool) {
	a.announceQuestions()
	if a.approval.Visible() {
		// approvalID == 0 means the modal was raised outside the approver
		// (the --tui-fixture screens do this). There is no envelope to check
		// liveness against, and reclaiming it would erase a screen that is
		// doing exactly what it was asked to.
		if a.approvalID == 0 || a.approver.IsLive(a.approvalID) {
			a.approval.SetQueueDepth(a.approver.QueueDepth())
			return
		}
		// The job behind this prompt was cancelled or timed out. Nobody is
		// waiting for the answer any more, and leaving it up blocks the input
		// and every other job's request behind a dead question.
		a.hideApproval()
	}
	if yieldToTyping && (a.hasUnsentDraft() || time.Since(a.lastKey) < approvalKeyGrace) {
		a.approvalsWaiting = a.approver.Waiting()
		return
	}
	a.approvalsWaiting = 0
	next, ok := a.approver.Next()
	if !ok {
		return
	}
	a.autocomplete.Close()
	a.approvalID = next.id
	a.approvalOrigin = next.origin
	if a.width > 0 && a.height > 0 {
		a.approval.Resize(a.width, a.height)
	}
	a.approval.Show(next.req.Tool, next.req.ToolCall)
	a.approval.SetRequestID(next.id)
	a.approval.SetQueueDepth(a.approver.QueueDepth())
}

// hasUnsentDraft reports whether keys currently go to a composer that holds
// text. A draft parked behind a picker or a full-screen view does not count.
func (a *App) hasUnsentDraft() bool {
	if a.prompt.Visible() || a.picker.Visible() || a.jobsPanel.Visible() || a.workflowView.Visible() ||
		a.agentView.Visible() && !a.agentDispatchFocused {
		return false
	}
	return strings.TrimSpace(a.input.Value()) != ""
}

func (a *App) approvalHeldByDraft() bool {
	return a.approvalsWaiting > 0 && !a.approval.Visible() && a.hasUnsentDraft()
}

// approvalWaitingHint tells the user that work is blocked behind their draft
// and how to look at it.
func (a *App) approvalWaitingHint() string {
	if !a.approvalHeldByDraft() {
		return ""
	}
	text := fmt.Sprintf("  %d %s waiting · Tab to review · your draft is kept",
		a.approvalsWaiting, plural(a.approvalsWaiting, "approval", "approvals"))
	return theme.StyleWarning.Render(ansi.Truncate(text, a.width, "…"))
}

// hideApproval drops the modal and the identity it was bound to together.
// Clearing them separately is how a later decision finds a stale id to match.
func (a *App) hideApproval() {
	a.approval.Hide()
	a.approvalID = 0
	a.approvalOrigin = originForeground
}

// rejectVisibleApproval resolves the displayed envelope as rejected. The id is
// captured before the modal is hidden so the rejection cannot be delivered to
// a successor prompt.
func (a *App) rejectVisibleApproval(reason string) {
	id := a.approvalID
	a.hideApproval()
	a.approver.ResolveID(id, agent.ApprovalDecision{Approved: false, Reason: reason})
}

// resolveApprovalResult applies the user's answer to the envelope that answer
// was made about, and to no other.
func (a *App) resolveApprovalResult(msg approval.ResultMsg) {
	decision := agent.ApprovalDecision{Approved: false, Reason: "user rejected"}
	if msg.Result == approval.Approved {
		decision = agent.ApprovalDecision{Approved: true}
	}
	if msg.RequestID != a.approvalID {
		// The prompt the user answered is no longer the bound one. Drop the
		// decision rather than apply it to whatever took its place.
		a.showPendingApproval()
		return
	}
	resolved := a.approver.ResolveID(msg.RequestID, decision)
	// "Don't ask again" installs a standing session rule. It must only follow
	// a decision that actually reached a waiting caller: remembering on behalf
	// of an abandoned prompt grants authority nobody asked for.
	if resolved && msg.Result == approval.Approved && msg.Remember {
		if msg.Remote.Origin != "" {
			a.rememberRemoteApproval(msg.ToolCall.Name, msg.Remote)
		} else {
			a.rememberApproval(msg.ToolCall)
		}
	}
	a.approvalID = 0
	a.approvalOrigin = originForeground
	a.showNextApproval()
}

func pollApproverFallback() tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg {
		return approvalPendingMsg{}
	})
}
