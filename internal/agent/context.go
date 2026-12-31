package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"strings"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

// DefaultCompactKeep is the usual tail size for a summary.
// A tool call and all its results always stay together.
const DefaultCompactKeep = 10

// charsPerToken is the heuristic the context manager uses to estimate
// tokens from string lengths. Three bytes per token is intentionally more
// conservative than the common four-characters English-prose heuristic:
// source code, JSON schemas, and non-ASCII text often tokenize more densely.
const charsPerToken = 3.0

// ContextManager handles token estimation and conversation compaction.
// It's stateless — methods operate on the messages and config the caller
// passes in.
type ContextManager struct {
	threshold int // percent at which auto-compaction fires (e.g. 80)
}

// RequestTokens breaks a deterministic request estimate into the major wire
// contributions. It is intentionally provider-neutral and suitable for
// before/after benchmarks; providers may tokenize the same bytes differently.
type RequestTokens struct {
	SystemPrompt int
	Transcript   int
	ToolSchemas  int
	Total        int
}

func NewContextManager(threshold int) *ContextManager {
	if threshold <= 0 || threshold > 100 {
		threshold = 80
	}
	return &ContextManager{threshold: threshold}
}

// EstimateTokens returns an approximate token count for a slice of
// messages. Counts content + tool call arguments + tool result strings.
//
// This is a local fallback for compaction and requests without provider
// counts. It never supplies billable usage.
func (cm *ContextManager) EstimateTokens(messages []provider.Message) int {
	return estimateChars(messageChars(messages))
}

// EstimateRequest reports the complete model-facing request contribution,
// including tool schemas (which are resent even though they are not stored in
// the transcript). systemPrompt should only be supplied when it is not already
// present as a system message in messages.
func (cm *ContextManager) EstimateRequest(systemPrompt string, messages []provider.Message, definitions []provider.ToolDefinition) RequestTokens {
	system := estimateChars(len(systemPrompt))
	transcript := estimateChars(messageChars(messages))
	schemas := tools.EstimateSchemaTokens(definitions)
	return RequestTokens{SystemPrompt: system, Transcript: transcript, ToolSchemas: schemas, Total: system + transcript + schemas}
}

// EstimateProviderRequest includes provider-specific assistant history
// that the neutral estimate intentionally leaves out.
func (cm *ContextManager) EstimateProviderRequest(p provider.Provider, modelID, system string, history []provider.Message, tools []provider.ToolDefinition) RequestTokens {
	est := cm.EstimateRequest(system, history, tools)
	if replay, ok := p.(interface {
		ReasoningReplayBytes(string, []provider.Message) int
	}); ok {
		added := estimateChars(replay.ReasoningReplayBytes(modelID, history))
		est.Transcript += added
		est.Total += added
	}
	return est
}

// Estimate only missing counts on a completed turn. The assembled request
// already includes system messages, projected results and the active schemas.
func estimateMissingCounts(prov provider.Provider, req provider.ChatRequest, reply provider.Message, usage *provider.Usage) session.RequestContext {
	var cm ContextManager
	var counts session.RequestContext
	if usage == nil || usage.InputTokens == 0 {
		counts.EstimatedInput = cm.EstimateProviderRequest(prov, req.Model, "", req.Messages, req.Tools).Total
	}
	if (usage == nil || usage.OutputTokens == 0) && (reply.Content != "" || len(reply.ToolCalls) > 0 || reply.ReasoningOrigin != "") {
		counts.EstimatedOutput = cm.EstimateProviderRequest(prov, req.Model, "", []provider.Message{reply}, nil).Total
	}
	return counts
}

func messageChars(messages []provider.Message) int {
	chars := 0
	for _, m := range messages {
		// A tool result with a projection is sent as ModelContent, not
		// Content: counting the full local copy would report context the
		// request never carries and trigger compaction that is not needed —
		// most visibly once large results are spilled to disk and the model
		// only ever sees a 32 KiB excerpt of them.
		body := m.Content
		if m.ModelContent != "" {
			body = m.ModelContent
		}
		chars += len(body) + len(m.Name) + len(m.ToolCallID)
		// Local fallback only. Reserve one unit per 32x32 patch plus
		// framing. Native provider counts and usage receipts take priority.
		for _, img := range m.Images {
			if size, _, err := image.DecodeConfig(bytes.NewReader(img.Data)); err == nil {
				chars += int(charsPerToken) * (256 + ((size.Width+31)/32)*((size.Height+31)/32))
			}
		}
		for _, tc := range m.ToolCalls {
			chars += len(tc.ID) + len(tc.Name) + len(tc.Arguments)
		}
		chars += 8 // role and wire structure
	}
	return chars
}

func estimateChars(chars int) int {
	if chars == 0 {
		return 0
	}
	return int(float64(chars)/charsPerToken) + 1
}

// Threshold returns the configured compaction percentage.
func (cm *ContextManager) Threshold() int { return cm.threshold }

// UsagePercent returns current context usage as a percentage of the
// model's window. Returns 0 if maxTokens is 0 (unknown — e.g. Ollama).
func (cm *ContextManager) UsagePercent(messages []provider.Message, maxTokens int) int {
	if maxTokens <= 0 {
		return 0
	}
	used := cm.EstimateTokens(messages)
	pct := used * 100 / maxTokens
	if pct > 100 {
		pct = 100
	}
	return pct
}

// ShouldSuggestCompact reports whether the running conversation has
// crossed the auto-suggest threshold.
func (cm *ContextManager) ShouldSuggestCompact(messages []provider.Message, maxTokens int) bool {
	return cm.UsagePercent(messages, maxTokens) >= cm.threshold
}

// Compact summarises the middle of the conversation into a single
// assistant message, keeping the system prompt and the last keepRecent
// messages verbatim.
//
// The summary itself is generated by asking the active LLM to summarise
// the messages-to-be-collapsed in 200 words or so. That round-trip is
// expensive, so callers should only invoke this when explicitly asked
// (the /compact command) or when a hard context limit is imminent.
func (cm *ContextManager) Compact(
	ctx context.Context,
	prov provider.Provider,
	modelID string,
	messages []provider.Message,
	keepRecent int,
) ([]provider.Message, error) {
	out, _, err := cm.CompactWithUsage(ctx, prov, modelID, messages, keepRecent)
	return out, err
}

var ErrUnconfirmedUsage = errors.New("provider usage unconfirmed, check provider activity before retrying")

// CompactWithUsage is Compact plus the provider-reported usage of the
// summarization request. App-level callers use it to keep cumulative token and
// cost accounting honest while still resetting live occupancy to the compacted
// transcript size.
func (cm *ContextManager) CompactWithUsage(
	ctx context.Context,
	prov provider.Provider,
	modelID string,
	messages []provider.Message,
	keepRecent int,
) ([]provider.Message, *provider.Usage, error) {
	return cm.CompactSession(ctx, prov, modelID, "", messages, keepRecent)
}

// CompactSession supplies cache affinity when the caller owns a session.
func (cm *ContextManager) CompactSession(ctx context.Context, prov provider.Provider, modelID, sessionID string, messages []provider.Message, keepRecent int) ([]provider.Message, *provider.Usage, error) {
	// Summarization is another model request. Use the same persisted immutable
	// projection as normal turns; never re-expand full local/UI tool output.
	modelMessages := session.ModelMessages(messages)
	// Identify the system prompt (if any) and the tail to preserve.
	var systemMsgs []provider.Message
	body := messages
	modelBody := modelMessages
	if len(messages) > 0 && messages[0].Role == provider.RoleSystem {
		systemMsgs = []provider.Message{messages[0]}
		body = messages[1:]
		modelBody = modelMessages[1:]
	}
	if len(body) <= keepRecent {
		return normalizeToolTranscript(messages), nil, nil
	}
	// Never split an assistant tool-call message from its tool results: the
	// cut moves back to the start of the group that would be straddled.
	tailStart := compactTailStart(modelBody, len(modelBody)-keepRecent)
	if tailStart == 0 {
		// The cut landed inside the first tool group, so the whole body is
		// the tail. Sending an empty summarisation request would insert a
		// summary of nothing and advance the compaction generation for no
		// benefit.
		return normalizeToolTranscript(messages), nil, nil
	}
	toSummarize := modelBody[:tailStart]
	tail := body[tailStart:]

	prompt := buildSummaryPrompt(toSummarize)

	req := provider.ChatRequest{
		Model:  modelID,
		Stream: true,
		Messages: []provider.Message{
			{Role: provider.RoleUser, Content: prompt},
		},
	}
	_, native := prov.(*subq.Provider)
	if native {
		req.SessionID = sessionID
	}
	stream, err := prov.ChatCompletion(ctx, req)
	if err != nil {
		if errors.Is(err, provider.ErrDeliveryUncertain) || errors.Is(err, openaicompat.ErrSavantUncertain) {
			err = errors.Join(ErrUnconfirmedUsage, err)
		}
		return nil, nil, fmt.Errorf("compact: request: %w", err)
	}
	var summary strings.Builder
	var done bool
	var usage *provider.Usage
	for ev := range stream {
		switch ev.Type {
		case provider.EventTextDelta:
			summary.WriteString(ev.TextDelta)
		case provider.EventDone:
			done = true
			if ev.Usage != nil {
				copy := *ev.Usage
				usage = &copy
			}
		case provider.EventError:
			if ev.Usage != nil {
				usage = ev.Usage
			}
			if usage == nil {
				ev.Error = errors.Join(ErrUnconfirmedUsage, ev.Error)
			}
			return nil, usage, fmt.Errorf("compact: stream: %w", ev.Error)
		}
	}

	if usage == nil && (!done || ctx.Err() != nil) {
		return nil, nil, errors.Join(ErrUnconfirmedUsage, ctx.Err())
	}
	if ctx.Err() != nil {
		return nil, usage, ctx.Err()
	}
	if !done {
		return nil, usage, fmt.Errorf("compact: interrupted stream")
	}
	if strings.TrimSpace(summary.String()) == "" {
		err := errors.New("compact: empty summary")
		if usage == nil {
			return nil, nil, errors.Join(ErrUnconfirmedUsage, err)
		}
		return nil, usage, err
	}
	summaryMsg := provider.Message{
		Role:    provider.RoleAssistant,
		Content: "[Conversation summary so far]\n" + strings.TrimSpace(summary.String()),
	}
	out := append([]provider.Message{}, systemMsgs...)
	out = append(out, summaryMsg)
	out = append(out, tail...)
	return normalizeToolTranscript(out), usage, nil
}

// CanCompact reports whether Compact has at least one older body message to
// summarize after preserving keepRecent messages. The App uses the same check
// before automatic compaction so a short but token-heavy conversation does not
// run a no-op summary request on every subsequent turn.
func (cm *ContextManager) CanCompact(messages []provider.Message, keepRecent int) bool {
	n, _ := cm.CompactionSplit(messages, keepRecent)
	return n > 0
}

// CompactionSplit previews the same group-aware cut as CompactSession.
// Neither count includes a leading system message, which is always retained.
func (cm *ContextManager) CompactionSplit(messages []provider.Message, keepRecent int) (summarized, kept int) {
	body := messages
	if len(body) > 0 && body[0].Role == provider.RoleSystem {
		body = body[1:]
	}
	if keepRecent <= 0 || len(body) <= keepRecent {
		return 0, len(body)
	}
	n := compactTailStart(body, len(body)-keepRecent)
	return n, len(body) - n
}

func buildSummaryPrompt(messages []provider.Message) string {
	var b strings.Builder
	b.WriteString("Summarise the following conversation between a user and an AI coding agent. ")
	b.WriteString("Capture: the user's overall goal, key decisions, file paths touched, ")
	b.WriteString("commands run, and any open threads. Keep it under 250 words. ")
	b.WriteString("Output the summary as plain prose with no preamble.\n\n")
	b.WriteString("---\n\n")
	for _, m := range messages {
		b.WriteString(string(m.Role))
		b.WriteString(": ")
		b.WriteString(m.Content)
		for _, tc := range m.ToolCalls {
			fmt.Fprintf(&b, "\n  [tool call: %s(%s)]", tc.Name, tc.Arguments)
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

type toolGroup struct {
	start int
	end   int
}

func compactTailStart(messages []provider.Message, start int) int {
	if start <= 0 {
		return 0
	}
	if start >= len(messages) {
		return len(messages)
	}
	for _, group := range completeToolGroups(messages) {
		if start > group.start && start < group.end {
			return group.start
		}
	}
	return start
}

func completeToolGroups(messages []provider.Message) []toolGroup {
	var groups []toolGroup
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role != provider.RoleAssistant || len(msg.ToolCalls) == 0 {
			continue
		}
		_, next, ok := collectToolResults(messages, i)
		if !ok {
			continue
		}
		groups = append(groups, toolGroup{start: i, end: next})
		i = next - 1
	}
	return groups
}

func normalizeToolTranscript(messages []provider.Message) []provider.Message {
	if len(messages) == 0 {
		return messages
	}
	out := make([]provider.Message, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		switch {
		case msg.Role == provider.RoleTool:
			continue
		case msg.Role == provider.RoleAssistant && len(msg.ToolCalls) > 0:
			results, next, ok := collectToolResults(messages, i)
			if !ok {
				msg.ToolCalls = nil
				if msg.Content != "" {
					out = append(out, msg)
				}
				continue
			}
			out = append(out, msg)
			out = append(out, results...)
			i = next - 1
		default:
			out = append(out, msg)
		}
	}
	return out
}

func collectToolResults(messages []provider.Message, assistantIndex int) ([]provider.Message, int, bool) {
	if assistantIndex < 0 || assistantIndex >= len(messages) {
		return nil, assistantIndex + 1, false
	}
	calls := messages[assistantIndex].ToolCalls
	if len(calls) == 0 {
		return nil, assistantIndex + 1, true
	}

	matched := make([]bool, len(calls))
	results := make([]provider.Message, 0, len(calls))
	next := assistantIndex + 1
	for next < len(messages) && messages[next].Role == provider.RoleTool {
		result := messages[next]
		if callIdx := matchingToolCallIndex(calls, result, matched); callIdx >= 0 {
			call := calls[callIdx]
			if result.ToolCallID == "" && call.ID != "" {
				result.ToolCallID = call.ID
			}
			if result.Name == "" {
				result.Name = call.Name
			}
			matched[callIdx] = true
			results = append(results, result)
		}
		next++
	}
	if len(results) != len(calls) {
		return results, next, false
	}
	for _, ok := range matched {
		if !ok {
			return results, next, false
		}
	}
	return results, next, true
}

func matchingToolCallIndex(calls []provider.ToolCall, result provider.Message, matched []bool) int {
	for i, call := range calls {
		if matched[i] {
			continue
		}
		if call.ID != "" && result.ToolCallID == call.ID {
			return i
		}
	}
	for i, call := range calls {
		if matched[i] {
			continue
		}
		if call.Name != "" && result.Name == call.Name {
			return i
		}
	}
	return -1
}
