package openaicompat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/provider"
)

const SavantWindow = 4_000_000

// maxSSELine bounds one SSE line. A frame carries one delta, which can be a
// whole escaped tool argument chunk, so allow twice the assembled tool bound:
// JSON escaping must never turn a valid call into a scanner error.
const maxSSELine = 2 * maxToolBytes

type savantStream struct {
	toolBatch
	finish       string
	answer       bool
	invalid      error
	receipt      *provider.Usage
	invalidUsage bool
}

func (s *savantStream) reject(reason string) {
	if s.invalid == nil {
		s.invalid = errors.New(reason)
	}
}

// A receipt is provisional until [DONE]. A partial or conflicting counter
// invalidates all observations for this request, even if a later one parses.
func (s *savantStream) observe(raw json.RawMessage) {
	if len(raw) == 0 || string(raw) == "null" || s.invalidUsage {
		return
	}
	u, ok := savantUsage(raw)
	if !ok || (s.receipt != nil && *s.receipt != u) {
		s.receipt = nil
		s.invalidUsage = true
		s.reject("invalid token usage or conflicting SubQ receipts")
		return
	}
	s.receipt = &u
}

func savantUsage(raw json.RawMessage) (provider.Usage, bool) {
	record := uniqueObject(raw)
	var u provider.Usage
	if record == nil {
		return u, false
	}
	count := func(raw json.RawMessage, n *int) bool {
		return string(raw) != "null" && json.Unmarshal(raw, n) == nil && *n >= 0
	}
	if !count(record["prompt_tokens"], &u.InputTokens) || !count(record["completion_tokens"], &u.OutputTokens) || u.InputTokens > SavantWindow || u.OutputTokens > SavantWindow-u.InputTokens {
		return u, false
	}
	if total, ok := record["total_tokens"]; ok {
		var n int
		if !count(total, &n) || n != u.InputTokens+u.OutputTokens {
			return u, false
		}
	}
	subset := func(field, key string, n *int, limit int) bool {
		data, ok := record[field]
		if !ok {
			return true
		}
		details := uniqueObject(data)
		if details == nil {
			return false
		}
		v, present := details[key]
		return !present || count(v, n) && *n <= limit
	}
	valid := subset("prompt_tokens_details", "cached_tokens", &u.CacheReadInputTokens, u.InputTokens) && subset("completion_tokens_details", "reasoning_tokens", &u.ReasoningTokens, u.OutputTokens)
	return u, valid
}

func (s *savantStream) frame(data string) bool {
	chunk := uniqueObject([]byte(data))
	if chunk == nil || !utf8.ValidString(data) {
		s.reject("parse SSE chunk: invalid SubQ JSON")
		return true
	}
	s.observe(chunk["usage"])
	if s.invalid != nil {
		return true
	}
	if raw := chunk["error"]; raw != nil && string(raw) != "null" {
		s.reject("failed SubQ stream")
		return true
	}
	var choices []json.RawMessage
	if raw, ok := chunk["choices"]; ok && (string(raw) == "null" || json.Unmarshal(raw, &choices) != nil) {
		s.reject("invalid SubQ choices")
		return true
	}
	if len(choices) == 0 && chunk["usage"] != nil && string(chunk["usage"]) != "null" {
		return true
	}
	if len(choices) != 1 || s.finish != "" {
		s.reject("invalid SubQ choice or delta after finish")
		return true
	}
	choice := uniqueObject(choices[0])
	// A sole choice can omit its redundant index. Tool indices are mandatory.
	if choice == nil || choice["index"] != nil && string(choice["index"]) != "0" {
		s.reject("invalid SubQ choice index")
		return true
	}
	var d struct {
		Content          string            `json:"content"`
		Reasoning        string            `json:"reasoning"`
		ReasoningContent string            `json:"reasoning_content"`
		Calls            []json.RawMessage `json:"tool_calls"`
	}
	if delta, ok := choice["delta"]; ok && (uniqueObject(delta) == nil || json.Unmarshal(delta, &d) != nil) {
		s.reject("invalid SubQ delta")
		return true
	}

	reasoning := d.ReasoningContent
	if reasoning == "" {
		reasoning = d.Reasoning
	}
	if !s.sink.Reasoning(reasoning) || !s.sink.Text(d.Content) {
		return false
	}
	s.answer = s.answer || strings.TrimSpace(d.Content) != ""
	for _, tc := range d.Calls {
		if !s.append(tc) {
			s.reject("invalid tool call delta")
			return true
		}
	}
	if raw := choice["finish_reason"]; raw != nil && string(raw) != "null" {
		if json.Unmarshal(raw, &s.finish) != nil {
			s.reject("invalid SubQ finish reason")
			return true
		}
		switch s.finish {
		case "length", "content_filter":
			s.reject("SubQ stopped with finish_reason " + s.finish)
		case "tool_calls":
			if len(s.calls) == 0 {
				s.reject("tool finish without a call")
			}
		case "stop":
			if len(s.calls) > 0 {
				s.reject("tool call batch with mismatched finish")
			}
		default:
			s.reject("invalid SubQ finish reason")
		}
	}
	return true
}

func (s *savantStream) complete(ctx context.Context) {
	if len(s.calls) > 0 && s.finish == "" {
		s.reject("incomplete tool batch: missing finish reason")
	}
	calls, err := s.batch()
	if err != nil {
		s.reject(err.Error())
	}
	if len(calls) == 0 && !s.answer {
		s.reject("SubQ stream completed without an answer or tool call")
	}
	if s.finish == "" {
		s.reject("incomplete tool or answer stream: missing finish reason")
	}
	if ctx.Err() != nil {
		s.invalid = ctx.Err()
	}
	if s.invalid != nil {
		s.sink.Send(provider.StreamEvent{Type: provider.EventError, Error: s.invalid, Usage: s.receipt})
		return
	}
	s.publish(calls, s.receipt)
}

func parseSavant(ctx, sctx context.Context, guard *provider.StallGuard, body io.ReadCloser, ch chan<- provider.StreamEvent, tools []provider.ToolDefinition, credentials ...string) {
	defer close(ch)
	defer body.Close()
	defer guard.Stop()
	s := savantStream{toolBatch: newToolBatch(provider.NewStreamSink(ctx, ch, credentials...), tools, true)}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), maxSSELine)
	dataLine := false
	for scanner.Scan() {
		if halt := provider.StreamHaltError(ctx, sctx); halt != nil {
			s.sink.Fail(halt)
			return
		}
		line := scanner.Text()
		if line == "" {
			dataLine = false
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		guard.Tick()
		if dataLine {
			s.reject("invalid multiline SSE record")
		}
		dataLine = true
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			s.complete(ctx)
			return
		}
		if !s.frame(data) {
			return
		}
	}
	if halt := provider.StreamHaltError(ctx, sctx); halt != nil {
		s.sink.Fail(halt)
		return
	}
	if _, err := s.batch(); err != nil {
		s.reject(err.Error())
	}
	s.sink.Fail(errors.Join(s.invalid, scanner.Err(), fmt.Errorf("SubQ stream ended before [DONE], usage unconfirmed. Check provider activity before retrying")))
}
