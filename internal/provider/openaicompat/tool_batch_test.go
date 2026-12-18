package openaicompat

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

// Each frame contains the raw entries of one delta.tool_calls array.
func toolStream(t *testing.T, strict bool, tools []provider.ToolDefinition, frames ...string) []provider.StreamEvent {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, calls := range frames {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[%s]}}]}\n\n", calls)
		}
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":31,"completion_tokens":7}}

data: [DONE]

`)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "")
	c.StrictStream = strict
	stream, err := c.ChatCompletion(t.Context(), provider.ChatRequest{Model: "local", Tools: tools})
	require.NoError(t, err)
	var events []provider.StreamEvent
	for e := range stream {
		events = append(events, e)
	}
	return events
}

func TestToolBatchRepeatedNameOnArgumentChunks(t *testing.T) {
	for _, strict := range []bool{true, false} {
		t.Run(fmt.Sprintf("strict=%t", strict), func(t *testing.T) {
			events := toolStream(t, strict, []provider.ToolDefinition{{Name: "read_file"}, {Name: "lookup"}},
				`{"index":1,"function":{"name":"look","arguments":"{"}},{"index":0,"id":"a","function":{"name":"read_file","arguments":"{"}}`,
				`{"index":0,"id":"a","function":{"name":"read_file","arguments":"\"path\":"}},{"index":1,"id":"b","function":{"name":"up","arguments":"}"}}`,
				`{"index":0,"function":{"name":"read_file","arguments":"\"notes.txt\"}"}}`)
			require.Len(t, events, 7)
			require.Equal(t, &provider.ToolCallDelta{Index: 0, ID: "a", Name: "read_file"}, events[0].ToolCall)
			require.Equal(t, `{"path":"notes.txt"}`, events[1].ToolCall.ArgumentsDelta)
			require.Equal(t, &provider.ToolCallDelta{Index: 1, ID: "b", Name: "lookup"}, events[3].ToolCall)
			require.Equal(t, `{}`, events[4].ToolCall.ArgumentsDelta)
			require.Equal(t, provider.EventDone, events[6].Type)
		})
	}
}

func TestToolBatchRequiresUnambiguousOfferedName(t *testing.T) {
	const start = `{"index":0,"id":"a","function":{"name":"go","arguments":"{"}}`
	const end = `{"index":0,"function":{"name":"go","arguments":"}"}}`
	// Equal fragments can also spell a longer tool name.
	events := toolStream(t, true, []provider.ToolDefinition{{Name: "gogo"}}, start, end)
	require.Len(t, events, 4)
	require.Equal(t, "gogo", events[0].ToolCall.Name)
	require.Equal(t, provider.EventDone, events[3].Type)

	events = toolStream(t, true, []provider.ToolDefinition{{Name: "go"}, {Name: "gogo"}}, start, end)
	require.Len(t, events, 1)
	require.ErrorContains(t, events[0].Error, "two offered functions")

	events = toolStream(t, true, nil, start, end)
	require.Len(t, events, 1)
	require.ErrorContains(t, events[0].Error, "no functions were offered")
}

func TestToolBatchRejectsWithoutExposingCallData(t *testing.T) {
	const first = `{"index":0,"id":"private-id","function":{"name":"lookup","arguments":"{}"}}`
	tools := []provider.ToolDefinition{{Name: "lookup"}}
	for _, tc := range []struct {
		name, next, reason string
	}{
		{"gap", `{"index":2,"id":"b","function":{"name":"lookup","arguments":"{}"}}`, "missing index 1"},
		{"missing ID", `{"index":1,"function":{"name":"lookup","arguments":"{}"}}`, "missing call ID"},
		{"duplicate ID", `{"index":1,"id":"private-id","function":{"name":"lookup","arguments":"{}"}}`, "duplicate call ID"},
		{"missing name", `{"index":1,"id":"b","function":{"arguments":"{}"}}`, "missing function name"},
		{"unknown", `{"index":1,"id":"b","function":{"name":"private-function","arguments":"{\"private-key\":1}"}}`, "not offered"},
		{"single doubled name", `{"index":1,"id":"b","function":{"name":"lookuplookup","arguments":"{}"}}`, "not offered"},
		{"repeated metadata only", `{"index":1,"id":"b","function":{"name":"lookup","arguments":"{}"}},{"index":1,"function":{"name":"lookup"}}`, "not offered"},
		{"mixed", `{"index":1,"id":"b","function":{"name":"lookup","arguments":"{"}},{"index":1,"function":{"name":"private-suffix","arguments":"}"}}`, "not offered"},
		{"duplicate complete calls", `{"index":1,"id":"b","function":{"name":"lookup","arguments":"{}"}},{"index":1,"id":"b","function":{"name":"lookup","arguments":"{}"}}`, "JSON object"},
		{"bad arguments", `{"index":1,"id":"b","function":{"name":"lookup","arguments":"private-value"}}`, "JSON object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := toolStream(t, true, tools, first, tc.next)
			require.Len(t, events, 1)
			require.Equal(t, provider.EventError, events[0].Type)
			require.ErrorContains(t, events[0].Error, tc.reason)
			require.ErrorContains(t, events[0].Error, "index 1")
			require.NotContains(t, events[0].Error.Error(), "private-")
			require.Equal(t, &provider.Usage{InputTokens: 31, OutputTokens: 7}, events[0].Usage)
		})
	}
}
