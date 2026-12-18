package app

import (
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/tools"
)

// The UI owns this state. A request can race with buffered provider
// events, so only the agent's terminal event determines the outcome.
type turnProgress struct {
	draft      *queuedInput
	tool       string
	stopTarget string
	terminal   agent.EventType
	cancelled  bool
}

func (a *App) requestTurnStop() {
	a.turnFailed = true // Never restart a loop, even if success was buffered.
	if a.cancelTurn == nil {
		return
	}
	a.cancelTurn()
	a.cancelTurn = nil
	a.spinner.Stop()
	target := "operation"
	switch a.operationLabel {
	case "working":
		target = "provider"
		if a.turnProgress.tool == "execute_command" {
			target = "command cleanup"
		} else if a.turnProgress.tool != "" {
			target = "tool"
		}
	case "verifying plan":
		target = "verification"
	case "counting tokens":
		target = "token count"
	case "compacting":
		target = "compaction"
	case "loading models":
		target = "model list"
	}
	a.turnProgress.stopTarget = target
	a.operationLabel = "cancelling"
	if a.operationStarted.IsZero() {
		a.operationStarted = time.Now()
	}
	a.refreshTopBar()
}

func (a *App) stopHint() string {
	target := a.turnProgress.stopTarget
	if target == "" {
		return ""
	}
	hint := "Stop requested · waiting for " + target
	if a.width > 0 && ansi.StringWidth(hint) > a.width {
		return ansi.Truncate("Stopping · "+target, a.width, "…")
	}
	return hint
}

// Called on channel close, after the last tool result (including any
// process-tree teardown report) has had a chance to reach the display.
func (a *App) finishTurnProgress() {
	p := a.turnProgress
	if p.tool != "" && p.tool != "ask_user" {
		a.discardBufferedToolOutput()
		a.conversation.CompleteToolCall(p.tool, tools.ToolResult{IsError: true, Content: "interrupted · no tool result reported"})
	}
	switch {
	case p.cancelled:
		a.conversation.AppendSystem("turn cancelled")
	case p.stopTarget != "" && p.terminal == agent.EventDone:
		a.conversation.AppendSystem("turn finished before cancellation took effect")
	case p.stopTarget != "" && p.terminal != agent.EventError:
		a.conversation.AppendSystem("turn ended · cancellation unconfirmed")
	}
}
