// Package agent is the orchestrator that drives a conversation forward:
// user message → LLM stream → tool calls → approval → tool execution →
// LLM stream → … until the LLM returns no more tool calls.
//
// The agent emits a typed channel of AgentEvent values that the TUI (or
// any other consumer) renders. It deliberately knows nothing about the
// terminal — Approver and the event channel are the only seams.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/diaglog"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/provider/sugar"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

// EventType discriminates AgentEvent payloads.
type EventType int

const (
	EventTextDelta        EventType = iota
	EventReasoningDelta             // streaming chunk of the model's reasoning summary
	EventToolCallProposed           // LLM emitted a complete tool call (pre-approval)
	EventToolCallApproved           // approver accepted the requested call
	EventToolCallRejected           // policy, hook or approver rejected the call
	EventToolOutputChunk            // incremental, live stdout/stderr from a running tool
	EventToolCallExecuted           // tool finished, result available
	EventUsageUpdate                // usage tokens recorded
	EventUsageUnconfirmed
	EventSteered               // user correction saved between complete tool groups
	EventDone                  // turn complete (no more tool calls)
	EventError                 // unrecoverable error; channel about to close
	EventQuestion              // a validated ask_user request awaits a human reply
	EventToolApprovalRequested // policy and hooks passed the call to the approver
)

// AgentEvent is the unified message the agent emits to the TUI.
//
// EventToolOutputChunk uses CallID + Chunk to carry one incremental piece of a
// running tool's combined stdout/stderr, tagged with the tool call it belongs
// to. Zero or more chunks are emitted on this same channel between the tool's
// EventToolCallProposed/Approved and its EventToolCallExecuted, all sharing the
// same CallID (== provider.ToolCall.ID). These chunks are for live display
// ONLY: they are not persisted and are not the model-facing result. The bounded
// final output still arrives exactly once as EventToolCallExecuted's
// ToolResult. The UI buffers chunks per CallID and, on EventToolCallExecuted,
// drops the live preview in favor of the authoritative result.
type AgentEvent struct {
	Summary    bool // True only for a provider-generated summary delta.
	Type       EventType
	Text       string            // EventTextDelta
	ToolCall   provider.ToolCall // EventToolCall* and EventToolApprovalRequested
	ToolResult tools.ToolResult  // EventToolCallExecuted
	Usage      provider.Usage    // EventUsageUpdate
	Quote      *provider.Quote   // Single-request estimate captured alongside Usage.
	Error      error             // EventError
	CallID     string            // EventToolOutputChunk: provider.ToolCall.ID of the running tool
	Chunk      string            // EventToolOutputChunk: raw output bytes (may span partial/multiple lines)

	// Only the initial user message failed to save. A later conflict may
	// follow a paid request or tool execution and must never requeue it.
	PromptConflict bool
}

// Agent owns the long-lived dependencies required to run a turn.
// Run() is safe to call repeatedly but not concurrently — the conversation
// is intrinsically serial.
type Agent struct {
	observeUsage  func(*provider.Usage)
	requireUsage  bool
	registry      *provider.Registry
	toolRegistry  *tools.Registry
	session       *session.Manager
	costTracker   *cost.Tracker
	approverMu    sync.RWMutex
	approver      Approver
	policyMu      sync.RWMutex
	policy        *permissions.Policy
	systemPrompt  string
	projectPrompt atomic.Pointer[string]
	generation    sync.Map // generationKey -> Generation, local to this agent
	hooks         *hooks.Runner
	tokenBudget   int
	contextMgr    *ContextManager
	sugarCache    SugarCacheConfig
	pinnedReview  bool
	conduitShadow ConduitShadowConfig
	loopDetection LoopDetectionConfig
	toolOutput    ToolOutputStore
}

// ToolOutputStore bounds what a single tool result contributes to model
// context. *toolout.Store implements it; the agent keeps the dependency as an
// interface so the loop is testable without touching disk.
type ToolOutputStore interface {
	// Capture returns the model-facing text for a tool result and whether it
	// was replaced by a bounded excerpt. Implementations must return content
	// unchanged (and false) when it is already within the limit.
	Capture(toolName, content string) (string, bool)
}

// Config bundles the agent's required dependencies.
type Config struct {
	// ObserveUsage runs synchronously before any tool can start work based on
	// this response. A nil receipt means the provider did not confirm usage.
	ObserveUsage func(*provider.Usage)

	RequireUsage         bool // an outer budget (e.g. a workflow) requires receipts
	Registry             *provider.Registry
	Tools                *tools.Registry
	Session              *session.Manager
	CostTracker          *cost.Tracker
	Approver             Approver
	Policy               *permissions.Policy
	SystemPrompt         string
	Hooks                *hooks.Runner
	AutoCompactThreshold int
	TokenBudget          int // input+output tokens; zero disables the boundary check
	SugarCache           SugarCacheConfig
	PinnedReview         bool
	ConduitShadow        ConduitShadowConfig
	LoopDetection        LoopDetectionConfig // zero value enables detection with the defaults
	// ToolOutput bounds oversized tool results at the one chokepoint every
	// native, MCP, and skill result passes through. Nil leaves results
	// untouched, which is the pre-existing behavior.
	ToolOutput ToolOutputStore
}

// New constructs an Agent. Approver defaults to AutoReject if omitted —
// the safer default; production code must supply a real one.
func New(cfg Config) *Agent {
	if cfg.Approver == nil {
		cfg.Approver = AutoReject("no approver configured")
	}
	if cfg.Policy == nil {
		cfg.Policy = permissions.DefaultPolicy()
	}
	if cfg.SugarCache.Enabled && cfg.SugarCache.Mode == "" {
		cfg.SugarCache.Mode = provider.SugarCacheAuto
	}
	if cfg.SugarCache.Enabled && cfg.SugarCache.Retention == "" {
		cfg.SugarCache.Retention = provider.SugarCacheProviderDefault
	}
	if cfg.SugarCache.Enabled && cfg.SugarCache.Privacy == "" {
		cfg.SugarCache.Privacy = provider.SugarPrivacyStandard
	}
	return &Agent{
		observeUsage:  cfg.ObserveUsage,
		requireUsage:  cfg.RequireUsage,
		registry:      cfg.Registry,
		toolRegistry:  cfg.Tools,
		session:       cfg.Session,
		costTracker:   cfg.CostTracker,
		approver:      cfg.Approver,
		policy:        cfg.Policy,
		systemPrompt:  cfg.SystemPrompt,
		hooks:         cfg.Hooks,
		tokenBudget:   cfg.TokenBudget,
		contextMgr:    NewContextManager(cfg.AutoCompactThreshold),
		sugarCache:    cfg.SugarCache,
		pinnedReview:  cfg.PinnedReview,
		conduitShadow: cfg.ConduitShadow,
		loopDetection: cfg.LoopDetection,
		toolOutput:    cfg.ToolOutput,
	}
}

// SetApprover swaps the approver at runtime — used by /trust to flip
// between user-prompted and auto-approve modes mid-conversation. The swap
// therefore races the running turn's read in handleToolCall, so it is
// guarded the same way SetPolicy is.
func (a *Agent) SetApprover(approver Approver) {
	if approver == nil {
		approver = AutoReject("no approver configured")
	}
	a.approverMu.Lock()
	a.approver = approver
	a.approverMu.Unlock()
}

func (a *Agent) currentApprover() Approver {
	a.approverMu.RLock()
	approver := a.approver
	a.approverMu.RUnlock()
	if approver == nil {
		return AutoReject("no approver configured")
	}
	return approver
}

func (a *Agent) SetPolicy(policy *permissions.Policy) {
	if policy == nil {
		policy = permissions.DefaultPolicy()
	}
	a.policyMu.Lock()
	a.policy = policy
	a.policyMu.Unlock()
}

// SetProjectGuidance installs a reviewed block between foreground turns.
// An empty block restores the runtime prompt exactly. Return the effective
// prompt so local context estimates and provider preflight agree.
func (a *Agent) SetProjectGuidance(block string) string {
	if block == "" {
		a.projectPrompt.Store(nil)
		return a.systemPrompt
	}
	prompt := block
	if a.systemPrompt != "" {
		prompt = a.systemPrompt + "\n\n" + block
	}
	a.projectPrompt.Store(&prompt)
	return prompt
}

func (a *Agent) effectiveSystemPrompt() string {
	if p := a.projectPrompt.Load(); p != nil {
		return *p
	}
	return a.systemPrompt
}

func (a *Agent) currentPolicy() *permissions.Policy {
	a.policyMu.RLock()
	policy := a.policy
	a.policyMu.RUnlock()
	if policy == nil {
		return permissions.DefaultPolicy()
	}
	return policy
}

// Run processes a single user message through the full agentic loop.
// The returned channel is closed once the turn completes (or errors).
// Cancelling ctx interrupts streaming and any in-flight approval.
func (a *Agent) Run(ctx context.Context, userMessage string) <-chan AgentEvent {
	return a.RunWithSteering(ctx, userMessage, nil)
}

// RunWithSteering accepts additional user instructions only at completed
// response boundaries, after every matching tool result is on the transcript.
func (a *Agent) RunWithSteering(ctx context.Context, userMessage string, steering *Steering) <-chan AgentEvent {
	return a.RunWithAttachments(ctx, userMessage, steering, nil)
}

// RunWithAttachments limits the supplied images to this foreground turn.
func (a *Agent) RunWithAttachments(ctx context.Context, userMessage string, steering *Steering, images *ImageTurn) <-chan AgentEvent {
	events := make(chan AgentEvent, 16)
	go a.run(ctx, userMessage, events, steering, images)
	return events
}

func (a *Agent) submitPrompt(ctx context.Context, userMessage string) error {
	submittedMessage := userMessage
	if a.hooks != nil {
		cur := a.session.Current()
		sessionID := ""
		if cur != nil {
			sessionID = cur.ID
		}
		out, err := a.hooks.RunUserPromptSubmit(ctx, hooks.PromptPayload{
			SessionID: sessionID,
			Prompt:    userMessage,
		})
		if err != nil {
			return fmt.Errorf("user prompt hook: %w", err)
		}
		if out != "" {
			submittedMessage += "\n\n[UserPromptSubmit hook output]\n" + out
		}
	}

	msg := provider.Message{Role: provider.RoleUser, Content: submittedMessage}
	if data := contentFor(ctx); data != nil && (data.images != nil || data.evidence != nil) && data.attachmentID == 0 {
		data.attachmentID = nextPayloadID.Add(1)
		msg.TransientID = data.attachmentID
	}
	if err := a.session.AddMessage(msg); err != nil {
		return fmt.Errorf("save user message: %w", err)
	}
	return nil
}

func (a *Agent) run(ctx context.Context, userMessage string, events chan<- AgentEvent, steering *Steering, images *ImageTurn) {
	defer close(events)
	defer steering.close()
	evidence, _ := ctx.Value(evidenceKey{}).(*EvidenceTurn)
	data := &turnContent{images: images, evidence: evidence}
	if evidence != nil {
		p, model := a.registry.Active()
		if !evidence.Matches(p, model, a.currentSessionID()) {
			events <- AgentEvent{Type: EventError, Error: errors.New("evidence destination changed. Preview again")}
			return
		}
	}
	defer func() { *data = turnContent{} }()
	ctx = context.WithValue(ctx, turnContentKey{}, data)
	if images != nil {
		p, model := a.registry.Active()
		if !images.Matches(p, model, a.currentSessionID()) {
			events <- AgentEvent{Type: EventError, Error: provider.ErrUnsupportedImages}
			return
		}
	}
	finishFiles := a.session.BeginFileCheckpoint(ctx)
	defer func() { finishFiles() }()
	if err := a.submitPrompt(ctx, userMessage); err != nil {
		events <- AgentEvent{Type: EventError, Error: err, PromptConflict: errors.Is(err, session.ErrSessionChanged)}
		return
	}
	var shadow *conduitShadowState
	if a.conduitShadow.Enabled && !a.pinnedReview && images == nil && evidence == nil {
		shadow = newConduitShadowState(a.conduitShadow, a.session, userMessage)
	}

	// Keep one detector across all corrections to the same task. A tool
	// result requires a follow-up even when the task has taken many rounds.
	loop := newLoopDetector(a.loopDetection)

	for {
		if err := ctx.Err(); err != nil {
			events <- AgentEvent{Type: EventError, Error: err}
			return
		}
		more, err := a.oneTurn(ctx, events, shadow, loop)
		if err != nil {
			events <- AgentEvent{Type: EventError, Error: err}
			return
		}
		for _, text := range steering.take(!more) {
			if err := ctx.Err(); err != nil {
				events <- AgentEvent{Type: EventError, Error: err}
				return
			}
			finishFiles()
			finishFiles = a.session.BeginFileCheckpoint(ctx)
			if err := a.submitPrompt(ctx, text); err != nil {
				events <- AgentEvent{Type: EventError, Error: err}
				return
			}
			events <- AgentEvent{Type: EventSteered, Text: text}
			more = true
		}
		if !more {
			events <- AgentEvent{Type: EventDone}
			return
		}
		if err := a.prepareContinuation(ctx, events); err != nil {
			events <- AgentEvent{Type: EventError, Error: err}
			return
		}
	}
}

// PreflightRequest previews a pending user message without saving it, running
// hooks or starting tools. Never send text ahead of a prompt submission hook.
func (a *Agent) PreflightRequest(prov provider.Provider, modelID, text string) (provider.ChatRequest, bool) {
	if a.hooks.HasPromptSubmit() || a.session == nil || prov == nil {
		return provider.ChatRequest{}, false
	}
	cur := a.session.Current()
	if cur == nil {
		return provider.ChatRequest{}, false
	}
	req, _ := a.chatRequest(prov, modelID, cur)
	req.Messages = append(req.Messages, provider.Message{Role: provider.RoleUser, Content: text})
	for i := range req.Messages {
		req.Messages[i].TransientID = 0
	}
	return req, true
}

// Build the transcript and tool offer from the same session snapshot.
func (a *Agent) chatRequest(prov provider.Provider, modelID string, cur *session.Session) (provider.ChatRequest, tools.MCPExposure) {
	opts := a.Generation(cur.ID, prov, modelID)
	req := provider.ChatRequest{Model: modelID, Messages: a.messagesFor(cur), Stream: true,
		MaxTokens: opts.MaxTokens, ReasoningEffort: opts.Effort}
	// Filter the request copy before preflight or dispatch. Switching back
	// can still use the original messages in the local session.
	origin := provider.ReasoningOrigin(prov, modelID)
	for i := range req.Messages {
		m := &req.Messages[i]
		if !m.CanReplayReasoning(origin) {
			m.Reasoning, m.ReasoningOrigin = "", ""
		}
	}
	if a.toolRegistry == nil {
		return req, tools.MCPExposure{}
	}
	defs, exposure := a.toolRegistry.Offer(cur.MCPPolicy)
	if prov.SupportsTools(modelID) {
		req.Tools = defs
		return req, exposure
	}
	if len(defs) > 0 {
		req.Messages = append([]provider.Message{{
			Role:    provider.RoleSystem,
			Content: unsupportedToolsMessage(prov.Name(), modelID),
		}}, req.Messages...)
	}
	return req, tools.MCPExposure{}
}

// oneTurn streams one assistant response and processes any tool calls.
// Returns (true, nil) if more turns are needed (i.e. tool calls were
// executed and the LLM should respond to their results), (false, nil) if
// the LLM emitted no tool calls (turn complete), or (_, err) on failure.
func (a *Agent) oneTurn(ctx context.Context, events chan<- AgentEvent, shadow *conduitShadowState, loop *loopDetector) (bool, error) {
	prov, modelID := a.registry.Active()
	if prov == nil {
		return false, errors.New("no active provider")
	}
	// A resumed Sugar or OpenRouter session may not have opened the picker in this
	// process. Resolve explicit tool support before building the request
	// and its cache fingerprint, on the agent goroutine only.
	if active, ok := prov.(provider.ModelPreparer); ok {
		active.PrepareModel(ctx, modelID)
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}

	cur := a.session.Current()
	if cur == nil {
		return false, errors.New("no active session")
	}
	req, exposure := a.chatRequest(prov, modelID, cur)
	if data := contentFor(ctx); data != nil {
		data.mcpOffer = exposure
	}
	req.SessionID = cur.ID
	if a.sugarCache.Enabled && prov.Slug() == sugar.Slug {
		stablePrefixMessages := 0
		systemPrompt := a.effectiveSystemPrompt()
		if systemPrompt != "" {
			stablePrefixMessages = 1
		}
		req.SugarCache = &provider.SugarCacheMetadata{
			ConversationID:       cur.ID,
			PrefixFingerprint:    provider.CachePrefixFingerprint(systemPrompt, req.Tools),
			StablePrefixMessages: stablePrefixMessages,
			CompactionGeneration: cur.Cache.CompactionGeneration,
			Mode:                 a.sugarCache.Mode,
			Retention:            a.sugarCache.Retention,
			Privacy:              a.sugarCache.Privacy,
		}
	}
	_, savant := prov.(*subq.Provider)
	if a.needsReceipt() && cur.TokenUsage.UnconfirmedRequests > 0 {
		return false, ErrUnconfirmedUsage
	}
	if err := checkGoalBudget(ctx, cur); err != nil {
		return false, err
	}
	shadow.start(ctx, prov, req)
	if data := contentFor(ctx); data != nil && data.evidence != nil && a.currentPolicy().Decide(permissions.Request{ToolName: "read_file"}).Decision != permissions.DecisionAllow {
		return false, errors.New("read policy changed. Preview again")
	}
	if err := contentFor(ctx).prepareRequest(prov, &req); err != nil {
		return false, err
	}

	if data := contentFor(ctx); a.pinnedReview || (data != nil && data.evidence != nil) {
		if err := a.checkSourceWindow(prov, req); err != nil {
			return false, err
		}
	}
	stream, err := prov.ChatCompletion(ctx, req)
	if err != nil {
		shadow.providerFailure(ctx, err)
		if errors.Is(err, provider.ErrDeliveryUncertain) || errors.Is(err, openaicompat.ErrSavantUncertain) {
			err = errors.Join(err, a.recordTurnUsage(prov, modelID, req.SessionID, nil, session.RequestContext{Unconfirmed: true}, events))
		}
		return false, fmt.Errorf("chat completion: %w", err)
	}

	asm := newCallAssembler()
	var fullText, fullReasoning strings.Builder
	var hasSummary bool
	var lastUsage *provider.Usage
	var completed bool

	for ev := range stream {
		switch ev.Type {
		case provider.EventTextDelta:
			fullText.WriteString(ev.TextDelta)
			events <- AgentEvent{Type: EventTextDelta, Text: ev.TextDelta}

		case provider.EventReasoningDelta:
			// Reasoning is never part of fullText — it must not render as
			// ordinary assistant output. It is recorded separately so
			// interleaved-thinking models can be handed their own chain back on
			// the next request; providers that expose only reasoning summaries
			// store it for display and never echo it.
			hasSummary = hasSummary || ev.Summary
			fullReasoning.WriteString(ev.TextDelta)
			events <- AgentEvent{Type: EventReasoningDelta, Summary: ev.Summary, Text: ev.TextDelta}

		case provider.EventToolCallStart:
			asm.start(ev.ToolCall)

		case provider.EventToolCallDelta:
			asm.append(ev.ToolCall)

		case provider.EventToolCallEnd:
			asm.end(ev.ToolCall)

		case provider.EventDone:
			completed = true
			if ev.Usage != nil && ev.Usage.Valid() {
				lastUsage = ev.Usage
			}

		case provider.EventError:
			if ev.Error == nil {
				ev.Error = errors.New("provider stream error")
			}
			shadow.providerFailure(ctx, ev.Error)
			if ev.Usage != nil && ev.Usage.Valid() {
				lastUsage = ev.Usage
			}
			err = a.recordTurnUsage(prov, modelID, req.SessionID, lastUsage, session.RequestContext{Unconfirmed: lastUsage == nil}, events)
			return false, errors.Join(ev.Error, err)
		}
	}

	calls := asm.finalize()
	// Savant replays visible preambles, never reasoning. Other providers
	// retain the existing interleaved-thinking transcript convention.
	content := fullText.String()
	if len(calls) > 0 && !savant {
		content = ""
	}
	assistantMsg := provider.Message{Role: provider.RoleAssistant, Content: content, Reasoning: fullReasoning.String(), ToolCalls: calls}
	if assistantMsg.Reasoning != "" && !hasSummary {
		assistantMsg.ReasoningOrigin = provider.ReasoningOrigin(prov, modelID)
	}
	request := session.RequestContext{}
	if completed && ctx.Err() == nil && (!savant || lastUsage == nil) {
		request = estimateMissingCounts(prov, req, assistantMsg, lastUsage)
	}
	request.Unconfirmed = lastUsage == nil
	if err := a.recordTurnUsage(prov, modelID, req.SessionID, lastUsage, request, events); err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !completed {
		return false, errors.New("interrupted provider stream")
	}
	if active := a.session.Current(); active == nil || active.ID != req.SessionID {
		return false, errors.New("session changed during generation")
	}
	if _, budgeted := ctx.Value(goalBudgetKey{}).(goalBudget); budgeted && (lastUsage == nil || *lastUsage == (provider.Usage{})) {
		return false, ErrUnconfirmedUsage
	}
	if a.needsReceipt() && lastUsage == nil {
		return false, ErrUnconfirmedUsage
	}
	if err := asm.validate(); err != nil {
		return false, err
	}
	for _, call := range calls {
		if err := validateToolCall(call); err != nil {
			return false, err
		}
	}
	if fullText.Len() != 0 || fullReasoning.Len() != 0 || len(calls) > 0 {
		if err := a.session.AddMessage(assistantMsg); err != nil {
			return false, fmt.Errorf("save assistant message: %w", err)
		}
	}
	if len(calls) == 0 {
		return false, nil
	}

	observed := make([]toolObservation, 0, len(calls))
	for i, call := range calls {
		obs, err := a.handleToolCall(ctx, call, events, shadow, exposure)
		if err != nil {
			return false, err
		}
		if call.Name == "ask_user" && obs.failed {
			// A timeout or skip must release this worker immediately. Fill
			// the remaining result slots without executing dependent actions.
			for _, pending := range calls[i+1:] {
				if _, err := a.rejected(pending, "not run because a question went unanswered"); err != nil {
					return false, err
				}
			}
			reason, _, _ := strings.Cut(obs.content, "\n")
			if !strings.HasPrefix(reason, "ask_user: ") {
				reason = "ask_user: no answer received"
			}
			return false, errors.New(reason)
		}
		observed = append(observed, obs)
	}
	// Judge the entire batch after every parallel call has settled.
	if err := loop.observe(observed); err != nil {
		return false, err
	}
	return true, nil
}

const UnconfirmedUsage = "Provider usage unconfirmed. Check provider activity before retrying."

func (a *Agent) needsReceipt() bool { return a.requireUsage || a.tokenBudget > 0 }

func (a *Agent) recordTurnUsage(prov provider.Provider, modelID, sessionID string, u *provider.Usage, request session.RequestContext, events chan<- AgentEvent) error {
	request.Window = prov.ContextWindow(modelID)
	_, native := prov.(*subq.Provider)
	if u == nil || (!native && *u == (provider.Usage{})) {
		if request.Unconfirmed {
			if a.observeUsage != nil {
				a.observeUsage(nil)
			}
			events <- AgentEvent{Type: EventUsageUnconfirmed, Text: UnconfirmedUsage}
		}
		target, err := a.session.UsageTarget(sessionID)
		if err == nil {
			err = target.RecordEstimatedContext(request)
		}
		if err != nil {
			return fmt.Errorf("persist usage state: %w", err)
		}
		return nil
	}
	quote, err := recordQuotedReceipt(a.session, sessionID, a.costTracker, prov, modelID, *u, request)
	if a.observeUsage != nil {
		a.observeUsage(u)
	}
	events <- AgentEvent{Type: EventUsageUpdate, Usage: *u, Quote: &quote}
	return err
}

// RecordReceipt records one validated terminal report, including failed turns.
// Try both stores even when one fails. Never replay generation to repair a save.
func RecordReceipt(sm *session.Manager, sessionID string, tracker *cost.Tracker, prov provider.Provider, model string, u provider.Usage, request session.RequestContext) error {
	_, err := recordQuotedReceipt(sm, sessionID, tracker, prov, model, u, request)
	return err
}

// Resolve the rate once. A refresh on a different goroutine must never
// split the estimate between the chat, job, daily history and progress log.
func recordQuotedReceipt(sm *session.Manager, sessionID string, tracker *cost.Tracker, prov provider.Provider, model string, u provider.Usage, request session.RequestContext) (provider.Quote, error) {
	quote := provider.QuoteUsage(prov, model, u)
	request.Quote = &quote
	request.Window = prov.ContextWindow(model)
	_, request.Measured = prov.(*subq.Provider)
	target, err := sm.UsageTarget(sessionID)
	if err == nil {
		err = target.UpdateRequestUsage(u, quote.InputPer1M, quote.OutputPer1M, request)
	}
	if tracker != nil {
		err = errors.Join(err, tracker.RecordQuote(sessionID, prov.Slug(), model, u, quote))
	}
	if err != nil {
		return quote, fmt.Errorf("persist usage receipt (check session and cost ledger): %w", err)
	}
	return quote, nil
}

func unsupportedToolsMessage(providerName, modelID string) string {
	return fmt.Sprintf("Native tool calling is unavailable for %s model %q. Do not claim to use tools or request file/command actions; explain the limitation and ask the user to switch to a tool-capable model if tool access is required.", providerName, modelID)
}

// handleToolCall runs the approval flow and either executes the tool or
// records a rejection message. Either way a tool-role message is appended
// to the session so the LLM has full visibility into what happened.
//
// The returned toolObservation is what the loop detector signs: the call as it
// actually ran and the content the model was actually shown. Rejections and
// unknown tools are observed too — a model that keeps re-proposing a call the
// policy keeps refusing is looping just as surely as one re-reading a missing
// file.
func (a *Agent) handleToolCall(ctx context.Context, call provider.ToolCall, events chan<- AgentEvent, shadow *conduitShadowState, exposure tools.MCPExposure) (_ toolObservation, err error) {
	events <- AgentEvent{Type: EventToolCallProposed, ToolCall: call}

	var tool tools.Tool
	if a.toolRegistry != nil {
		tool, _ = a.toolRegistry.Get(call.Name)
	}
	if tool == nil {
		// Unknown tool — feed the error back to the LLM and continue.
		unknown := fmt.Sprintf("unknown tool: %s", call.Name)
		if call.Name == "ask_user" {
			unknown = tools.ErrQuestionUnavailable.Error()
		}
		events <- AgentEvent{Type: EventToolCallExecuted, ToolCall: call, ToolResult: tools.ToolResult{
			Content: unknown,
			IsError: true,
		}}
		shadow.toolResult(ctx, call, tools.ToolResult{Content: "unknown tool", IsError: true})
		return toolObservation{name: call.Name, arguments: call.Arguments, content: unknown, failed: true},
			a.session.AddMessage(provider.Message{
				Role:       provider.RoleTool,
				ToolCallID: call.ID,
				Name:       call.Name,
				Content:    unknown,
			})
	}

	reject := func(reason string) (toolObservation, error) {
		events <- AgentEvent{Type: EventToolCallRejected, ToolCall: call, Text: reason}
		shadow.blocked(ctx, call, reason)
		return a.rejected(call, reason)
	}
	// A hidden MCP tool must never reach hooks or approval.
	_, mcp := tool.(tools.MCPTool)
	const unavailable = "MCP tool unavailable for this request. Check /mcp select and /mcp budget."
	if mcp && !a.toolRegistry.MCPAvailable(call.Name, a.session.MCPPolicy(), exposure) {
		return reject(unavailable)
	}
	// Policy and hooks check the same arguments that the tool will receive.
	request := permissions.Request{
		Remote:           permissions.RemoteTargetFor(tool),
		ToolName:         call.Name,
		RequiresApproval: tool.RequiresApproval(),
		Params:           json.RawMessage(call.Arguments),
	}
	policyResult := a.currentPolicy().Decide(request)
	diaglog.L().Info("policy.decision",
		"session", a.currentSessionID(), "tool", diaglog.PermissionTool(call.Name),
		"decision", string(policyResult.Decision), "profile", string(policyResult.Profile), "matched_rule", policyResult.Rule != nil)
	if policyResult.Decision == permissions.DecisionDeny {
		return reject("permission denied: " + policyResult.Reason)
	}
	if reason := a.preToolRejection(ctx, call.ID, request); reason != "" {
		return reject(reason)
	}
	// A clarification always requires an explicit answer. Even an ask rule
	// cannot convert it into a tool grant. Explicit denies applied above.
	_, question := tool.(*tools.AskUserTool)
	if policyResult.Decision == permissions.DecisionAsk && !question {
		events <- AgentEvent{Type: EventToolApprovalRequested, ToolCall: call}
		// Keep the checked proposal intact even if the approver edits in place.
		decision := a.currentApprover().Approve(ctx, ApprovalRequest{
			Tool:     tool,
			ToolCall: call,
			Params:   bytes.Clone(request.Params),
		})
		edited := len(decision.EditedParams) > 0 && !bytes.Equal(decision.EditedParams, request.Params)
		diaglog.L().Info("approval",
			"session", a.currentSessionID(), "tool", diaglog.PermissionTool(call.Name),
			"approved", decision.Approved, "edited", edited)
		if !decision.Approved {
			rejection := decision.Reason
			if rejection == "" {
				rejection = "user rejected the proposed action"
			}
			return reject(rejection)
		}
		if err := ctx.Err(); err != nil {
			return toolObservation{}, err
		}
		if edited {
			call.Arguments = string(decision.EditedParams)
			request.Params = json.RawMessage(call.Arguments)
		}
		if len(decision.EditedParams) > 0 {
			editedPolicyResult := a.currentPolicy().Decide(request)
			if editedPolicyResult.Decision == permissions.DecisionDeny {
				return reject("permission denied after approval edit: " + editedPolicyResult.Reason)
			}
		}
		// Approvers often echo the proposal. Only changed arguments need
		// a second pass through hooks, which may have side effects.
		if edited {
			if reason := a.preToolRejection(ctx, call.ID, request); reason != "" {
				return reject(reason)
			}
		}
		events <- AgentEvent{Type: EventToolCallApproved, ToolCall: call}
	}

	if err := ctx.Err(); err != nil {
		return toolObservation{}, err
	}
	// A reconnect or selection change during hooks/approval invalidates
	// this request's offer. Wait for a new request with the updated schema.
	if mcp && !a.toolRegistry.MCPAvailable(call.Name, a.session.MCPPolicy(), exposure) {
		return reject(unavailable)
	}
	remote := request.Remote.Origin != ""
	if remote {
		current := a.currentPolicy().Decide(request)
		if current.Decision == permissions.DecisionDeny ||
			(policyResult.Decision == permissions.DecisionAllow && current.Decision != permissions.DecisionAllow) {
			return reject(unavailable)
		}
	}
	params := request.Params
	var res tools.ToolResult
	var finish func(bool) error
	var delivered bool
	if collector, ok := tool.(*tools.CollectAgentResultsTool); ok {
		res, finish, err = collector.Prepare(ctx, params)
		if finish != nil {
			// A failed child or partial batch is still a delivered report
			// if the parent session accepts its tool message.
			defer func() {
				if finishErr := finish(delivered); finishErr != nil {
					err = errors.Join(err, finishErr)
				}
			}()
		}
	} else {
		res, err = a.executeTool(ctx, tool, call.ID, params, events)
	}
	if err != nil {
		if isContextCancellation(err) {
			return toolObservation{}, err
		}
		// Distinguish "tool returned an error result" (res.IsError) from
		// "tool itself failed to run" (err != nil). The latter still
		// becomes a tool-role message so the LLM can adapt.
		res = tools.ToolResult{Content: fmt.Sprintf("tool execution failed: %s", err), IsError: true}
	}
	if !res.IsError {
		a.appendLanguageDiagnostics(ctx, tool, params, &res)
	}
	if a.hooks != nil {
		hookOut, hookErr := a.hooks.RunPostToolUse(ctx, hooks.ToolPayload{
			SessionID:  a.currentSessionID(),
			ToolName:   call.Name,
			ToolCallID: call.ID,
			Arguments:  params,
			Result: &hooks.ToolResult{
				Content:  res.Content,
				IsError:  res.IsError,
				Metadata: res.Metadata,
			},
		})
		// Keep the remote adapter's credential-bound envelope and byte cap
		// intact. Never append unlabelled hook output to remote evidence.
		if !remote && (hookOut != "" || hookErr != nil) {
			res.Content = appendHookOutput(res.Content, hookOut, hookErr)
		}
	}
	if call.Name == "web_search" && !res.IsError {
		data := contentFor(ctx)
		if data == nil {
			return toolObservation{}, errors.New("web search requires an active turn")
		}
		id := data.rememberSearch(res.Content)
		events <- AgentEvent{Type: EventToolCallExecuted, ToolCall: call, ToolResult: searchPreview(res)}
		return toolObservation{name: call.Name, arguments: call.Arguments, content: res.Content},
			a.session.AddMessage(provider.Message{Role: provider.RoleTool, ToolCallID: call.ID, Name: call.Name,
				Content: "[Web search results were available only during the original turn. Search again for current evidence.]", TransientID: id})
	}
	events <- AgentEvent{Type: EventToolCallExecuted, ToolCall: call, ToolResult: res}
	shadow.toolResult(ctx, call, res)
	// HTTP MCP has its own bounded, labelled projection. Avoid issuing a
	// spill handle that could expose a fragment without the trust boundary.
	// The session's head/tail projection preserves both markers.
	modelContent := ""
	if !remote {
		if excerpt, capped := a.captureToolOutput(call.Name, res.Content); capped {
			modelContent = excerpt
		}
	}
	if finish != nil && ctx.Err() != nil {
		return toolObservation{}, ctx.Err()
	}
	err = a.session.AddMessage(provider.Message{
		Role:         provider.RoleTool,
		ToolCallID:   call.ID,
		Name:         call.Name,
		Content:      res.Content,
		ModelContent: modelContent,
	})
	delivered = err == nil
	return toolObservation{name: call.Name, arguments: call.Arguments, content: res.Content, failed: res.IsError}, err
}

func (a *Agent) preToolRejection(ctx context.Context, callID string, request permissions.Request) string {
	if a.hooks == nil {
		return ""
	}
	out, err := a.hooks.RunPreToolUse(ctx, hooks.ToolPayload{
		SessionID:  a.currentSessionID(),
		ToolName:   request.ToolName,
		ToolCallID: callID,
		Arguments:  request.Params,
	})
	if err == nil {
		return ""
	}
	reason := "pre-tool hook blocked " + request.ToolName + ": " + err.Error()
	if out != "" {
		reason += "\n" + out
	}
	return reason
}

// captureToolOutput spills oversized output and returns the bounded excerpt the
// model should see. With no store configured the result passes through
// untouched and the session layer's projection remains the only bound.
func (a *Agent) captureToolOutput(toolName, content string) (string, bool) {
	if a.toolOutput == nil {
		return content, false
	}
	return a.toolOutput.Capture(toolName, content)
}

// rejected records a refusal as the tool-role message the LLM sees and reports
// that same text as the turn's observation, so a re-proposed and re-refused
// call still registers as the non-progress it is.
func (a *Agent) rejected(call provider.ToolCall, reason string) (toolObservation, error) {
	return toolObservation{name: call.Name, arguments: call.Arguments, content: reason, failed: true},
		a.session.AddMessage(provider.Message{
			Role:       provider.RoleTool,
			ToolCallID: call.ID,
			Name:       call.Name,
			Content:    reason,
		})
}

// executeTool runs a tool, preferring its streaming path so live output can be
// surfaced to the UI as EventToolOutputChunk events. Tools that do not
// implement tools.StreamingTool fall through to the plain Execute path with
// identical behavior. The returned ToolResult is the bounded, model-facing
// result in both cases.
func (a *Agent) executeTool(ctx context.Context, tool tools.Tool, callID string, params json.RawMessage, events chan<- AgentEvent) (tools.ToolResult, error) {
	if question, ok := tool.(*tools.AskUserTool); ok {
		return question.ExecuteQuestion(ctx, params, func(q tools.Question) {
			events <- AgentEvent{Type: EventQuestion, CallID: callID, Text: q.Text}
		})
	}
	if st, ok := tool.(tools.StreamingTool); ok {
		sink := &chunkSink{events: events, callID: callID}
		return st.ExecuteStreaming(ctx, params, sink)
	}
	return tool.Execute(ctx, params)
}

// chunkSink adapts a running tool's incremental output to the agent's event
// channel. It implements tools.OutputSink. Each chunk is published as an
// EventToolOutputChunk tagged with the originating tool call ID.
//
// The send is best-effort and non-blocking: if the event channel is momentarily
// full the chunk is dropped rather than stalling the tool's output-draining
// goroutine (which would risk back-pressuring, and ultimately blocking, the
// child process). Dropping a live-display chunk is safe — the complete, bounded
// output is still delivered once via EventToolCallExecuted.
type chunkSink struct {
	events chan<- AgentEvent
	callID string
}

func (s *chunkSink) WriteChunk(chunk string) {
	if chunk == "" {
		return
	}
	select {
	case s.events <- AgentEvent{
		Type:   EventToolOutputChunk,
		CallID: s.callID,
		Chunk:  chunk,
	}:
	default:
		// Channel full; drop this live chunk (final result still delivered).
	}
}

func isContextCancellation(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (a *Agent) currentSessionID() string {
	if a == nil || a.session == nil || a.session.Current() == nil {
		return ""
	}
	return a.session.Current().ID
}

func appendHookOutput(content, out string, err error) string {
	var b strings.Builder
	b.WriteString(content)
	if out != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("[PostToolUse hook output]\n")
		b.WriteString(out)
	}
	if err != nil {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("[PostToolUse hook error]\n")
		b.WriteString(err.Error())
	}
	return b.String()
}

func validateToolCall(call provider.ToolCall) error {
	if call.Name == "" {
		return fmt.Errorf("tool call missing name")
	}
	if !json.Valid([]byte(call.Arguments)) {
		return fmt.Errorf("tool call %q arguments are invalid JSON", call.Name)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(call.Arguments), &obj); err != nil {
		return fmt.Errorf("tool call %q arguments must be a JSON object", call.Name)
	}
	if obj == nil {
		return fmt.Errorf("tool call %q arguments must be a JSON object", call.Name)
	}
	return nil
}

// messagesFor assembles the message array sent to the provider. Persisted
// history remains complete; oversized tool results use the immutable bounded
// projection recorded when the result first entered the session.
func (a *Agent) messagesFor(cur *session.Session) []provider.Message {
	var msgs []provider.Message
	if prompt := a.effectiveSystemPrompt(); prompt != "" {
		msgs = append(msgs, provider.Message{
			Role:    provider.RoleSystem,
			Content: prompt,
		})
	}
	if cur != nil {
		transcript := normalizeToolTranscript(session.ModelMessages(cur.Messages))
		msgs = append(msgs, transcript...)
	}
	return msgs
}

// ────────────────────────────────────────────────────────────────────────────
// Tool call assembler
// ────────────────────────────────────────────────────────────────────────────

// callAssembler reassembles streaming tool-call deltas into complete
// provider.ToolCall values, indexed by the provider's `Index` field.
//
// Some providers stream tool calls token by token (OpenAI); some emit
// them whole (Gemini, Ollama). The assembler handles both — the only
// invariant is that each call gets a Start, zero-or-more Deltas, and an
// End at some point in the stream.
type callAssembler struct {
	calls   map[int]*provider.ToolCall
	closed  map[int]bool
	invalid bool
}

func newCallAssembler() *callAssembler {
	return &callAssembler{calls: map[int]*provider.ToolCall{}, closed: make(map[int]bool)}
}

func (a *callAssembler) start(d *provider.ToolCallDelta) {
	if d == nil || a.calls[d.Index] != nil {
		a.invalid = true
		return
	}
	a.append(d)
}

func (a *callAssembler) append(d *provider.ToolCallDelta) {
	if d == nil || d.Index < 0 || a.closed[d.Index] {
		a.invalid = true
		return
	}
	c := a.calls[d.Index]
	if c == nil {
		c = &provider.ToolCall{}
		a.calls[d.Index] = c
	}
	if d.ID != "" {
		if c.ID != "" && c.ID != d.ID {
			a.invalid = true
			return
		}
		c.ID = d.ID
	}
	if d.Name != "" {
		if c.Name != "" && c.Name != d.Name {
			a.invalid = true
			return
		}
		c.Name = d.Name
	}
	c.Arguments += d.ArgumentsDelta
}

func (a *callAssembler) end(d *provider.ToolCallDelta) {
	if d == nil || a.calls[d.Index] == nil {
		a.invalid = true
		return
	}
	a.append(d)
	a.closed[d.Index] = true
}

// Validate only after collecting usage. Output indices can be sparse for
// providers that number text or reasoning blocks alongside their calls.
func (a *callAssembler) validate() error {
	if a.invalid {
		return errors.New("invalid or conflicting tool call fragments")
	}
	ids := make(map[string]bool)
	for i, c := range a.calls {
		if !a.closed[i] || strings.TrimSpace(c.ID) == "" || ids[c.ID] {
			return errors.New("incomplete tool call or duplicate tool call ID")
		}
		ids[c.ID] = true
	}
	return nil
}

// finalize returns the assembled calls in Index order.
func (a *callAssembler) finalize() []provider.ToolCall {
	if len(a.calls) == 0 {
		return nil
	}
	indices := make([]int, 0, len(a.calls))
	for i := range a.calls {
		indices = append(indices, i)
	}
	sort.Ints(indices)
	out := make([]provider.ToolCall, len(indices))
	for i, idx := range indices {
		c := a.calls[idx]
		if c.Arguments == "" {
			c.Arguments = "{}"
		}
		out[i] = *c
	}
	return out
}
