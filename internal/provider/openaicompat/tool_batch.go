package openaicompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/packetcode/packetcode/internal/provider"
)

// Buffer a whole batch before exposing any tool event. Native Savant
// additionally requires explicit indices and an exact offered function.
func newToolBatch(sink *provider.StreamSink, tools []provider.ToolDefinition, strict bool) toolBatch {
	b := toolBatch{sink: sink, strict: strict, offered: make(map[string]bool), calls: make(map[int]*streamCall)}
	for _, tool := range tools {
		b.offered[tool.Name] = true
	}
	return b
}

const maxToolBytes = 4 << 20

type streamCall struct {
	id         string
	name, args strings.Builder
}

type toolBatch struct {
	sink    *provider.StreamSink
	offered map[string]bool
	calls   map[int]*streamCall
	size    int
	strict  bool
}

func (s *toolBatch) append(raw json.RawMessage) bool {
	tc := uniqueObject(raw)
	// Some compatible single-call streams omit the redundant zero index.
	if !s.strict && tc != nil && tc["index"] == nil {
		tc["index"] = json.RawMessage("0")
	}
	var index *int
	if json.Unmarshal(tc["index"], &index) != nil || index == nil || *index < 0 || *index >= 1024 {
		return false
	}
	var fn map[string]json.RawMessage
	if function, ok := tc["function"]; ok {
		fn = uniqueObject(function)
		if fn == nil {
			return false
		}
	}
	var id, kind, name, args string
	decode := func(v json.RawMessage, dst *string) bool {
		return len(v) == 0 || string(v) != "null" && json.Unmarshal(v, dst) == nil
	}
	if !decode(tc["type"], &kind) || tc["type"] != nil && kind != "function" {
		return false
	}
	if !decode(tc["id"], &id) || tc["id"] != nil && strings.TrimSpace(id) == "" {
		return false
	}
	if !decode(fn["name"], &name) || !decode(fn["arguments"], &args) {
		return false
	}
	s.size += len(name) + len(args) + len(id)
	if s.size > maxToolBytes {
		return false
	}
	call := s.calls[*index]
	if call == nil {
		call = &streamCall{}
		s.calls[*index] = call
	}
	if id != "" {
		if call.id != "" && call.id != id {
			return false
		}
		call.id = id
	}
	call.name.WriteString(name)
	call.args.WriteString(args)
	return true
}

func (s *toolBatch) batch() ([]provider.ToolCall, error) {
	var calls []provider.ToolCall
	ids := make(map[string]bool)
	for i := 0; i < len(s.calls); i++ {
		c := s.calls[i]
		if c == nil || c.id == "" || ids[c.id] || (s.strict || len(s.offered) > 0) && !s.offered[c.name.String()] || strings.TrimSpace(c.name.String()) == "" {
			return nil, errors.New("invalid tool call identity, index or unavailable function")
		}
		ids[c.id] = true
		call := provider.ToolCall{ID: c.id, Name: c.name.String(), Arguments: c.args.String()}
		args := strings.TrimSpace(call.Arguments)
		if !strings.HasPrefix(args, "{") || !json.Valid([]byte(args)) || !s.sink.SafeToolCall(call) {
			return nil, errors.New("invalid tool arguments or unsafe tool call")
		}
		calls = append(calls, call)
	}
	return calls, nil
}

func (s *toolBatch) publish(calls []provider.ToolCall, receipt *provider.Usage) {
	for i, call := range calls {
		if !s.sink.Send(provider.StreamEvent{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: i, ID: call.ID, Name: call.Name}}) ||
			!s.sink.Send(provider.StreamEvent{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: i, ArgumentsDelta: call.Arguments}}) ||
			!s.sink.Send(provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: i}}) {
			return
		}
	}
	s.sink.Send(provider.StreamEvent{Type: provider.EventDone, Usage: receipt})
}

// Map decoding and struct decoding both silently accept duplicate fields.
// Refuse ambiguity where the result authorizes another POST or a charge.
func uniqueObject(data []byte) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		var raw json.RawMessage
		if err != nil || !ok || out[key] != nil || d.Decode(&raw) != nil {
			return nil
		}
		out[key] = raw
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return out
}
