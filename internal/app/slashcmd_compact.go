package app

import (
	"context"
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
)

type compactDoneMsg struct {
	sessionID   string
	beforeTok   int
	keep        int
	after       []provider.Message
	usage       *provider.Usage
	prov        provider.Provider
	modelID     string
	unconfirmed bool
	err         error
}

// handleCompactCommand summarises the middle of the conversation via a
// single LLM round trip. The LLM call runs as a Bubble Tea command so
// the TUI can keep ticking and Ctrl+C can cancel the in-flight request.
func (a *App) handleCompactCommand(args []string) (tea.Model, tea.Cmd) {
	if a.streaming {
		a.conversation.AppendSystem("compact: turn already running; press Ctrl+C to cancel before compacting")
		return a, nil
	}

	keep, err := parseCompactFlags(args)
	if err != nil {
		a.conversation.AppendSystem("compact: " + err.Error())
		return a, nil
	}
	prov, modelID := a.deps.Registry.Active()
	if prov == nil {
		a.conversation.AppendSystem("compact: no active provider")
		return a, nil
	}
	cur := a.deps.Sessions.Current()
	if cur == nil {
		a.conversation.AppendSystem("compact: no session loaded")
		return a, nil
	}

	before := cur.Messages
	beforeTok := a.contextMgr.EstimateTokens(before)
	a.conversation.AppendSystem(fmt.Sprintf("compacting context... (~%d tokens)", beforeTok))

	ctx, cancel := context.WithCancel(context.Background())
	a.streaming = true
	a.cancelTurn = cancel
	a.setOperation("compacting")

	cmd := runCompact(ctx, a.contextMgr, prov, modelID, cur.ID, before, beforeTok, keep)
	return a, tea.Batch(a.spinner.Start("Compacting…"), cmd)
}

func runCompact(
	ctx context.Context,
	contextMgr *agent.ContextManager,
	prov provider.Provider,
	modelID string,
	sessionID string,
	before []provider.Message,
	beforeTok int,
	keep int,
) tea.Cmd {
	before = append([]provider.Message(nil), before...)
	return func() tea.Msg {
		after, usage, err := contextMgr.CompactSession(ctx, prov, modelID, sessionID, before, keep)

		return compactDoneMsg{
			sessionID:   sessionID,
			beforeTok:   beforeTok,
			keep:        keep,
			after:       after,
			usage:       usage,
			prov:        prov,
			modelID:     modelID,
			unconfirmed: usage == nil && (errors.Is(err, agent.ErrUnconfirmedUsage) || err == nil && contextMgr.CanCompact(before, keep)),
			err:         err,
		}
	}
}

func (a *App) handleCompactDone(msg compactDoneMsg) (tea.Model, tea.Cmd) {
	a.streaming = false
	a.spinner.Stop()
	a.clearOperation()
	if a.cancelTurn != nil {
		a.cancelTurn()
		a.cancelTurn = nil
	}

	// A failed summary may still have consumed tokens. Charge its original
	// model before replacing any history or handling a terminal error.
	if msg.usage != nil {
		msg.err = errors.Join(msg.err, agent.RecordReceipt(a.deps.Sessions, msg.sessionID, a.deps.CostTracker, msg.prov, msg.modelID, *msg.usage, session.RequestContext{}))
	} else if msg.unconfirmed {
		a.conversation.AppendSystem(agent.UnconfirmedUsage)
		target, err := a.deps.Sessions.UsageTarget(msg.sessionID)
		if err == nil {
			err = target.RecordEstimatedContext(session.RequestContext{Unconfirmed: true})
		}
		msg.err = errors.Join(msg.err, err)
	}
	if msg.err != nil {
		if errors.Is(msg.err, context.DeadlineExceeded) {
			a.conversation.AppendSystem("compact: provider deadline exceeded")
		} else if errors.Is(msg.err, context.Canceled) {
			a.conversation.AppendSystem("compact cancelled")
		} else {
			a.conversation.AppendSystem("compact: " + msg.err.Error())
		}
		if len(a.queuedInputs) > 0 && a.queuedInputs[0].CompactSessionID == msg.sessionID && msg.sessionID != "" {
			a.conversation.AppendSystem("/queue resume sends this prompt without repeating the summary. Use /compact --keep 4 first to shrink the history, or /queue drop 1 to discard the prompt.")
		}
		a.pauseQueuedInputs()
		return a, nil
	}

	if cur := a.deps.Sessions.Current(); cur == nil || cur.ID != msg.sessionID {
		a.conversation.AppendSystem("compact: session changed before save; discarded result")
		a.pauseQueuedInputs()
		return a, nil
	}
	if saveErr := a.deps.Sessions.ReplaceMessagesAfterCompaction(msg.after); saveErr != nil {
		a.conversation.AppendSystem("compact: save failed: " + saveErr.Error())
		a.pauseQueuedInputs()
		return a, nil
	}
	afterTok := a.contextMgr.EstimateRequest(a.deps.SystemPrompt, msg.after, a.activeToolDefinitions()).Total
	if usageErr := a.deps.Sessions.SetContextTokens(afterTok); usageErr != nil {
		a.conversation.AppendSystem("compact: context update failed: " + usageErr.Error())
	}
	a.conversation.AppendSystem(fmt.Sprintf(
		"compacted: %d -> %d tokens (kept %d recent messages)",
		msg.beforeTok, afterTok, msg.keep,
	))
	a.refreshTopBar()
	return a.startNextQueuedInput()
}

func (a *App) activeToolDefinitions() []provider.ToolDefinition {
	prov, modelID := a.deps.Registry.Active()
	if prov == nil || a.deps.Tools == nil || !prov.SupportsTools(modelID) {
		return nil
	}
	return a.deps.Tools.Definitions()
}
