package openaicompat

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	echoName   string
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
	// Keep the literal fragments. A stream may also repeat the complete
	// offered name on each argument chunk. Only consider that interpretation
	// if every subsequent nonempty name is an exact echo with more arguments.
	if name != "" {
		switch {
		case call.name.Len() == 0 && s.offered[name]:
			call.echoName = name
		case name != call.echoName || args == "":
			call.echoName = ""
		}
		call.name.WriteString(name)
	}
	call.args.WriteString(args)
	return true
}

// Never include provider-supplied IDs, function names or arguments in errors.
func invalidCall(index int, reason string) error {
	return fmt.Errorf("invalid tool call at index %d: %s. No tools from this batch ran", index, reason)
}

func (s *toolBatch) batch() ([]provider.ToolCall, error) {
	var calls []provider.ToolCall
	ids := make(map[string]bool)
	for i := 0; i < len(s.calls); i++ {
		c := s.calls[i]
		switch {
		case c == nil:
			return nil, fmt.Errorf("invalid tool call batch: missing index %d. No tools from this batch ran", i)
		case c.id == "":
			return nil, invalidCall(i, "missing call ID")
		case ids[c.id]:
			return nil, invalidCall(i, "duplicate call ID")
		}
		ids[c.id] = true
		name := c.name.String()
		if c.echoName != "" && len(name) > len(c.echoName) {
			if s.offered[name] {
				return nil, invalidCall(i, "repeated name matches two offered functions")
			}
			name = c.echoName
		}
		switch {
		case strings.TrimSpace(name) == "":
			return nil, invalidCall(i, "missing function name")
		case s.strict && len(s.offered) == 0:
			return nil, invalidCall(i, "no functions were offered for this turn")
		case len(s.offered) > 0 && !s.offered[name]:
			return nil, invalidCall(i, "function was not offered for this turn")
		}
		call := provider.ToolCall{ID: c.id, Name: name, Arguments: c.args.String()}
		args := strings.TrimSpace(call.Arguments)
		if !strings.HasPrefix(args, "{") || !json.Valid([]byte(args)) {
			return nil, invalidCall(i, "arguments must be a JSON object")
		}
		if !s.sink.SafeToolCall(call) {
			return nil, invalidCall(i, "unsafe tool call")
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
