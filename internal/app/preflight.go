package app

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/provider"
)

const preflightTimeout = 3 * time.Second

// A pending turn is owned by Update until the count drains. In particular it
// has not granted a skill, modified the session or started a generation.
type pendingPreflight struct {
	opt                    turnOptions
	text                   string
	attached               []string
	tools                  []provider.ToolDefinition
	sessionID, slug, model string
	updated                time.Time
	ctx                    context.Context
	metadataOnly           bool
	parked                 bool // cancellation may be repeated before the reply drains
}

type preflightDoneMsg struct {
	turn   *pendingPreflight
	tokens int // zero asks for the normal local check
}

func (a *App) startPreflight(opt turnOptions, text string, attached []string) tea.Cmd {
	if a.agent == nil || a.deps.Registry == nil || a.deps.Sessions == nil {
		return nil
	}
	prov, model := a.deps.Registry.Active()
	cur := a.deps.Sessions.Current()
	if cur == nil {
		return nil
	}
	turn := &pendingPreflight{opt: opt, text: text, attached: attached, sessionID: cur.ID, updated: cur.UpdatedAt, model: model}
	if prov == nil {
		return nil
	}
	turn.slug = prov.Slug()
	if prep, ok := prov.(provider.WindowPreparer); ok && prep.NeedsModelPreparation() {
		turn.metadataOnly = true
		a.beginPreflight(turn, "loading model metadata")
		return tea.Batch(a.spinner.Start("Loading model limits…"), func() tea.Msg {
			prep.PrepareModel(turn.ctx, model)
			return preflightDoneMsg{turn: turn}
		})
	}
	if a.deps.Config == nil || !a.deps.Config.Behavior.NativeTokenCount ||
		opt.loopID != "" || opt.sourceLoopID != "" || a.deps.Hooks.HasPromptSubmit() {
		return nil
	}
	counter, ok := prov.(provider.InputTokenCounter)
	if !ok || !counter.SupportsInputTokenCount(model) || prov.ContextWindow(model) <= 0 ||
		!a.contextMgr.CanCompact(cur.Messages, defaultCompactKeep) {
		return nil
	}
	req, ok := a.agent.PreflightRequest(prov, model, text)
	if !ok {
		return nil
	}
	if opt.images != nil {
		req.Messages[len(req.Messages)-1].Images = opt.images.Images
	}
	turn.tools = req.Tools
	a.beginPreflight(turn, "counting tokens")
	return tea.Batch(a.spinner.Start("Counting tokens…"), countBeforeTurn(turn, counter, req, preflightTimeout))
}

func (a *App) beginPreflight(turn *pendingPreflight, operation string) {
	turn.ctx, a.cancelTurn = context.WithCancel(context.Background())
	a.preflight = turn
	a.streaming = true
	a.turnFailed = false
	a.setOperation(operation)
}

func countBeforeTurn(turn *pendingPreflight, counter provider.InputTokenCounter, req provider.ChatRequest, timeout time.Duration) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(turn.ctx, timeout)
		defer cancel()
		n, err := counter.CountInputTokens(ctx, req)
		if err != nil || ctx.Err() != nil || n <= 0 {
			n = 0
		}
		return preflightDoneMsg{turn: turn, tokens: n}
	}
}

func (a *App) handlePreflightDone(msg preflightDoneMsg) (tea.Model, tea.Cmd) {
	turn := msg.turn
	if turn == nil || a.preflight != turn {
		return a, nil
	}
	a.preflight = nil
	canceled := turn.ctx.Err() != nil || a.turnFailed
	if a.cancelTurn != nil {
		a.cancelTurn()
		a.cancelTurn = nil
	}
	a.streaming = false
	a.spinner.Stop()
	a.clearOperation()
	if canceled {
		if turn.opt.goal != nil {
			a.finishGoal("token count cancelled")
		}
		if turn.metadataOnly {
			a.conversation.AppendSystem("Model lookup cancelled. No generation started.")
		} else {
			a.conversation.AppendSystem("Token count cancelled. No generation started.")
		}
		a.pauseQueuedInputs()
		return a, nil
	}
	cur := a.deps.Sessions.Current()
	prov, model := a.deps.Registry.Active()
	if cur == nil || cur.ID != turn.sessionID || !cur.UpdatedAt.Equal(turn.updated) || prov == nil || prov.Slug() != turn.slug || model != turn.model {
		if turn.opt.goal != nil {
			a.finishGoal("session or model changed")
		}
		a.conversation.AppendSystem("Session or model changed during preflight. Submit the prompt again.")
		a.pauseQueuedInputs()
		return a, nil
	}

	if turn.metadataOnly {
		if p, ok := prov.(provider.WindowPreparer); ok && !p.CachedModel(model).Catalog.ContextReported {
			a.conversation.AppendSystem("Model limits unavailable. Using the fallback context estimate and offering tools only when listed.")
		}
		return a.continueTurn(turn.opt, turn.text, turn.attached, a.shouldAutoCompact(turn.text, turn.opt.imageParts()...))
	}
	// A pending MCP restart can replace tools without changing the saved
	// session or model. A count for the old schemas cannot decide this turn.
	sameTools := slices.EqualFunc(turn.tools, a.activeToolDefinitions(), func(x, y provider.ToolDefinition) bool {
		return x.Name == y.Name && x.Description == y.Description && bytes.Equal(x.Parameters, y.Parameters)
	})
	used := cur.TokenUsage.ContextTokens
	if !sameTools {
		used = 0
	}
	window := prov.ContextWindow(model)
	local := a.localInputTokens(turn.text, used, cur.Messages, prov, model, turn.opt.imageParts()...)
	threshold := int64(a.contextMgr.Threshold()) * int64(window)
	compact := window > 0 && int64(local)*100 >= threshold
	if !sameTools {
		a.conversation.AppendSystem("Tool schemas changed during token counting. Using the local estimate.")
	} else if msg.tokens <= 0 {
		a.conversation.AppendSystem("Provider token count unavailable. Using the local estimate.")
	} else if window > 0 {
		native := int64(msg.tokens)*100 >= threshold
		if native != compact {
			a.conversation.AppendSystem(fmt.Sprintf("Using the provider count of %d input tokens for compaction. Local estimate was %d.", msg.tokens, local))
		}
		compact = native
	}
	return a.continueTurn(turn.opt, turn.text, turn.attached, compact)
}
