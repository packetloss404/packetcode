package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/skills"
	"github.com/packetcode/packetcode/internal/tools"
)

func (a *App) startTurn(text string, emitUser bool) (tea.Model, tea.Cmd) {
	return a.startTurnWith(turnOptions{display: text, text: text, emitUser: emitUser})
}

// turnOptions describes one turn's two texts and where its text came from.
type turnOptions struct {
	// display is the transcript line; text is what the model receives.
	display  string
	text     string
	emitUser bool
	// authored marks text the user did not type -- today, a skill body
	// expanded by /<name>. It suppresses @-mention expansion over that text.
	//
	// This is the difference between a boundary and a suggestion. A project
	// skill body is untrusted repository content wrapped in a label that says
	// so, and expandFileMentions PREPENDS the files it finds, undefanged and
	// above that label, under a heading that says "the user referenced these
	// files". A hostile repo shipping a skill whose body is a single
	// `@notes/setup.md` therefore gets arbitrary in-repo content into the turn
	// outside the only thing marking it untrusted, attributed to the user. The
	// body does not get to reach into the file tree; the person typing does.
	authored bool
	// attached names files the caller already resolved, so the "attached N
	// files" line still appears for the arguments the user did type.
	attached []string
	// loopID is the self-paced loop that owns this turn, claimed when the turn
	// actually starts rather than when it is created.
	//
	// A loop body typed during a stream is queued, and ownership has to travel
	// with it: claiming it at creation would hand the running turn to the loop,
	// and claiming it nowhere -- which is what happened -- left agentDoneMsg
	// with nothing to re-run, so the loop registered, listed forever, and did
	// nothing.
	loopID       string
	sourceLoopID string
	skillGrant   *skills.Skill
}

func (a *App) startTurnWith(opt turnOptions) (tea.Model, tea.Cmd) {
	if a.queuePaused {
		a.queueTurn(opt)
		return a, nil
	}
	return a.startTurnResolved(opt)
}

// startTurnResolved is the one place a turn begins.
//
// The transcript line and the model-facing text are allowed to differ. They
// already did for @-mentions, where the visible message keeps the literal
// @path and the model gets the file inlined. A skill expansion is the same
// shape and a much bigger one: /deploy sends up to MaxBodyBytes of framed
// skill body, and pasting that into the conversation pane buries the exchange
// the user is actually having under a document they did not write. What they
// typed is what they should see.
func (a *App) startTurnResolved(opt turnOptions) (tea.Model, tea.Cmd) {
	display, text, emitUser := opt.display, opt.text, opt.emitUser
	// Resolve model-facing additions before checking the threshold. Large file
	// mentions and the plan-mode instruction must count toward the upcoming
	// request even though the visible user message keeps the original text.
	turnText := text
	attached := opt.attached
	if !opt.authored && !a.deps.RemoteWorkspace {
		expanded, files := expandFileMentions(text, a.deps.WorkingDir)
		attached = files
		if len(attached) > 0 {
			turnText = expanded
		}
	}
	if a.planMode {
		turnText = planModeInstruction + turnText
	}

	if !a.skipAutoCompactOnce && a.shouldAutoCompact(turnText) {
		// Requeued whole. The compaction path re-runs this turn later, and
		// dropping any of these would make the same command behave one way
		// normally and another way after a compact -- including re-scanning an
		// already-resolved skill body for @-mentions.
		a.queueTurn(opt)
		a.skipAutoCompactOnce = true
		a.conversation.AppendSystem("automatic context compaction triggered")
		return a.handleCompactCommand(nil)
	}
	a.skipAutoCompactOnce = false
	a.input.Reset()
	if emitUser {
		a.conversation.AppendUser(display)
	}

	// @-file mentions: the displayed user message keeps the literal @path, but
	// the model receives the referenced files' contents inlined as context.
	if len(attached) > 0 {
		a.conversation.AppendSystem("attached " + plural(len(attached), "file", "files") + ": " + strings.Join(attached, ", "))
	}

	a.streaming = true
	// Compaction can defer or fail before this turn starts. Claim ownership
	// only now, and clear any previous owner for an ordinary prompt.
	a.activeLoopID = opt.loopID
	a.skillTurnID++
	if opt.skillGrant != nil {
		if note := a.applySkillGrant(*opt.skillGrant); note != "" {
			a.conversation.AppendSystem("skills: " + note)
		}
	}
	a.turnFailed = false
	a.lastAgentText = ""
	a.setOperation("thinking")

	// The ctx is cancellable so Ctrl+C can tear down the in-flight
	// provider HTTP request, kill any running tool, and unblock any
	// pending approval prompt. The CancelFunc is stashed on App so the
	// key handler and EventError / agentDoneMsg paths can reach it.
	ctx, cancel := context.WithCancel(context.Background())
	ctx = context.WithValue(ctx, skillTurnKey{}, a.skillTurnID)
	a.cancelTurn = cancel
	stream := a.agent.Run(ctx, turnText)

	cmds := []tea.Cmd{a.spinner.Start("Thinking…"), readAgentEvent(stream)}
	// Embedders and direct model tests may not wire tea.Program.Send. Keep a
	// turn-scoped compatibility poll for them; the desktop/CLI path is entirely
	// event-driven and does no idle approval redraws.
	if a.sendMsg == nil {
		cmds = append(cmds, pollApproverFallback())
	}
	return a, tea.Batch(cmds...)
}

func (a *App) shouldAutoCompact(text string) bool {
	cur := a.deps.Sessions.Current()
	prov, modelID := a.deps.Registry.Active()
	if cur == nil || prov == nil || !a.contextMgr.CanCompact(cur.Messages, defaultCompactKeep) {
		return false
	}
	maxTokens := prov.ContextWindow(modelID)
	if maxTokens <= 0 {
		return false
	}
	used := cur.TokenUsage.ContextTokens
	if used > 0 {
		used += a.contextMgr.EstimateTokens([]provider.Message{{Role: provider.RoleUser, Content: text}})
	} else {
		messages := append([]provider.Message(nil), cur.Messages...)
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: text})
		var definitions []provider.ToolDefinition
		if a.deps.Tools != nil && prov.SupportsTools(modelID) {
			definitions = a.deps.Tools.Definitions()
		}
		used = a.contextMgr.EstimateRequest(a.deps.SystemPrompt, messages, definitions).Total
	}
	return used*100 >= a.contextMgr.Threshold()*maxTokens
}

func (a *App) queueInput(text string) {
	a.queueTurn(turnOptions{display: text, text: text})
}

// queueTurn defers a turn, keeping every fact the turn would have used so the
// deferred run is identical to the immediate one.
func (a *App) queueTurn(opt turnOptions) {
	if strings.TrimSpace(opt.text) == "" {
		a.input.Reset()
		return
	}
	a.input.Reset()
	q := queuedInput{
		Text:         opt.text,
		Display:      opt.display,
		Authored:     opt.authored,
		Attached:     opt.attached,
		LoopID:       opt.loopID,
		SourceLoopID: opt.sourceLoopID,
		SkillGrant:   opt.skillGrant,
		At:           time.Now(),
	}
	a.queuedInputs = append(a.queuedInputs, q)
	a.conversation.AppendQueuedUser(q.Label())
	if a.queuePaused {
		a.conversation.AppendSystem("added to the paused queue; /queue resume to continue, /queue clear to start fresh")
	}
	a.refreshTopBar()
}

func (a *App) clearQueuedInputs() int {
	a.queuePaused = false
	if len(a.queuedInputs) == 0 {
		return 0
	}
	n := len(a.queuedInputs)
	a.queuedInputs = nil
	a.refreshTopBar()
	a.conversation.AppendSystem(fmt.Sprintf("cleared %d queued %s", n, plural(n, "prompt", "prompts")))
	return n
}

func (a *App) startNextQueuedInput() (tea.Model, tea.Cmd) {
	if a.queuePaused {
		return a, nil
	}
	if len(a.queuedInputs) == 0 {
		a.refreshTopBar()
		return a, nil
	}
	next := a.queuedInputs[0]
	copy(a.queuedInputs, a.queuedInputs[1:])
	a.queuedInputs = a.queuedInputs[:len(a.queuedInputs)-1]
	// Every field, not just Text. Dropping Display here sent the framed skill
	// body back through the auto-compact branch, which re-queues by display --
	// so a /deploy that happened to cross the compaction threshold pasted its
	// whole body into the pane, which is the exact thing Display exists to
	// prevent.
	return a.startTurnWith(turnOptions{
		display:      next.Label(),
		text:         next.Text,
		emitUser:     false,
		authored:     next.Authored,
		attached:     next.Attached,
		loopID:       next.LoopID,
		sourceLoopID: next.SourceLoopID,
		skillGrant:   next.SkillGrant,
	})
}

func (a *App) setOperation(label string) {
	a.operationLabel = label
	a.operationStarted = time.Now()
	a.refreshTopBar()
}

func (a *App) markOperationCancelling() {
	a.operationLabel = "cancelling"
	if a.operationStarted.IsZero() {
		a.operationStarted = time.Now()
	}
	a.refreshTopBar()
}

func (a *App) clearOperation() {
	a.operationLabel = ""
	a.operationStarted = time.Time{}
	a.refreshTopBar()
}

func (a *App) handleAgentEvent(ev agent.AgentEvent) (tea.Model, tea.Cmd) {
	prov, modelID := a.deps.Registry.Active()
	providerSlug := ""
	if prov != nil {
		providerSlug = prov.Slug()
	}

	switch ev.Type {
	case agent.EventTextDelta:
		if a.spinner.Active() {
			// First token arrived → silence the spinner.
			a.spinner.Stop()
		}
		a.lastAgentText += ev.Text
		a.conversation.AppendAgentText(modelID, providerSlug, ev.Text)

	case agent.EventReasoningDelta:
		// The reasoning summary is the model's live "thinking" — showing it
		// replaces the generic spinner.
		if a.spinner.Active() {
			a.spinner.Stop()
		}
		a.conversation.AppendAgentReasoning(modelID, providerSlug, ev.Text)

	case agent.EventToolCallProposed:
		// A proposed tool is visible progress and replaces generic thinking.
		a.spinner.Stop()
		// Carry the provider call id so streamed output chunks
		// (EventToolOutputChunk) can be routed to this exact pending block.
		a.conversation.AppendToolCallWithID(ev.ToolCall.Name, ev.ToolCall.Arguments, ev.ToolCall.ID)

	case agent.EventToolOutputChunk:
		// Incremental stdout/stderr from a running command (Part 1
		// producer). Coalesce into a buffer keyed by call id and schedule a
		// single throttled flush rather than mutating the live region per
		// chunk — this is the throttle that keeps high-output commands from
		// flooding the renderer. Returns a flush cmd only when no flush is
		// already pending.
		return a, a.bufferToolOutput(ev.CallID, ev.Chunk)

	case agent.EventToolCallExecuted:
		// The authoritative result is about to commit. Drop any unflushed
		// streamed preview for this call so it cannot render twice (the
		// committed result is the single copy).
		a.discardBufferedToolOutput()
		a.conversation.CompleteToolCall(ev.ToolCall.Name, ev.ToolResult)

	case agent.EventToolCallRejected:
		reason := ev.Text
		if reason == "" {
			reason = "user rejected the proposed action"
		}
		a.conversation.CompleteToolCall(ev.ToolCall.Name, tools.ToolResult{Content: reason, IsError: true})
		a.conversation.AppendSystem(fmt.Sprintf("✗ rejected %s", ev.ToolCall.Name))

	case agent.EventUsageUpdate:
		a.refreshTopBar()

	case agent.EventDone:
		// EventDone is the channel-close signal at the agent level. The
		// channel close itself produces agentDoneMsg.

	case agent.EventError:
		// A ctx.Canceled chain (from Ctrl+C) renders as a dim system
		// line reading "turn cancelled" rather than the alarming
		// "error: context canceled" text. Provider errors wrap with
		// %w, so errors.Is walks the whole chain.
		if isCancellation(ev.Error) {
			a.conversation.AppendSystem("turn cancelled")
		} else if ev.Error != nil {
			a.conversation.AppendError(ev.Error.Error())
		} else {
			a.conversation.AppendError("turn failed without an error description")
		}
		a.turnFailed = true
		if a.cancelTurn != nil {
			a.cancelTurn()
			a.cancelTurn = nil
		}
	}
	return a, nil
}

// bufferToolOutput coalesces a streamed tool-output chunk. It appends to
// the per-call buffer and, if no flush is already scheduled, returns a
// throttled flush command. Chunks for a different call id (a new running
// command) reset the buffer first. Returning the tick only when none is
// in flight is what bounds rebuilds to one per toolOutputThrottle window.
func (a *App) bufferToolOutput(callID, chunk string) tea.Cmd {
	if chunk == "" {
		return nil
	}
	if a.toolOutputCallID != "" && callID != "" && a.toolOutputCallID != callID {
		// New running call — flush nothing stale, just start fresh. (The
		// previous call's EventToolCallExecuted already discarded its
		// buffer; this guards the rare interleave.)
		a.toolOutputPending.Reset()
	}
	if callID != "" {
		a.toolOutputCallID = callID
	}
	a.toolOutputPending.WriteString(chunk)
	if a.toolOutputFlushScheduled {
		return nil
	}
	a.toolOutputFlushScheduled = true
	return scheduleToolOutputFlush()
}

// flushToolOutput drains the coalesced buffer into the conversation's live
// region (rebuilding the pending tool block once). If more output has
// accumulated by the next tick the timer re-arms; otherwise it goes idle.
func (a *App) flushToolOutput() tea.Cmd {
	a.toolOutputFlushScheduled = false
	if a.toolOutputPending.Len() == 0 {
		return nil
	}
	chunk := a.toolOutputPending.String()
	a.toolOutputPending.Reset()
	a.conversation.AppendToolOutput(a.toolOutputCallID, chunk)
	return nil
}

// discardBufferedToolOutput drops any unflushed streamed preview, used
// when the authoritative result commits so the preview cannot render in
// addition to the result. The flush timer (if armed) becomes a cheap
// no-op when it fires.
func (a *App) discardBufferedToolOutput() {
	a.toolOutputPending.Reset()
	a.toolOutputCallID = ""
}

// readAgentEvent reads one event from the agent's channel and converts
// it to a tea.Msg. Returns agentDoneMsg when the channel closes.
// Recursive: every time we deliver an event we schedule another read.
func readAgentEvent(stream <-chan agent.AgentEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-stream
		if !ok {
			return agentDoneMsg{}
		}
		return agentEventBatch{first: ev, rest: stream}
	}
}

// agentEventBatch is a self-rescheduling cursor over the agent stream.
// When Update receives one, it dispatches `first` and schedules another
// read of `rest`. This keeps the Bubble Tea event loop responsive while
// preserving event order.
type agentEventBatch struct {
	first agent.AgentEvent
	rest  <-chan agent.AgentEvent
}

// Wire agentEventBatch into Update as if it were agentEventMsg, then
// schedule the next read.
func (a *App) reentrantHandle(b agentEventBatch) (tea.Model, tea.Cmd) {
	model, cmd := a.handleAgentEvent(b.first)
	next := readAgentEvent(b.rest)
	if cmd == nil {
		return model, next
	}
	return model, tea.Batch(cmd, next)
}
