package provider

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStreamMasksSplitKeysAndKeepsUsage(t *testing.T) {
	const key = "synthetic/sink+value"
	ch := make(chan StreamEvent, 128)
	sink := NewStreamSink(t.Context(), ch, key)
	encoded := base64.RawURLEncoding.EncodeToString([]byte(key))
	for _, b := range "answer synthetic%2fsink\\u002bvalue end" {
		require.True(t, sink.Text(string(b)))
	}
	require.True(t, sink.Reasoning("trace "+encoded[:9]))
	require.True(t, sink.Text(" synthetic"))
	require.True(t, sink.Reasoning(encoded[9:]))
	usage := &Usage{InputTokens: 12, OutputTokens: 6}
	require.True(t, sink.Send(StreamEvent{Type: EventDone, Usage: usage}))
	close(ch)
	var answer, reasoning strings.Builder
	var last StreamEvent
	for ev := range ch {
		last = ev
		switch ev.Type {
		case EventTextDelta:
			answer.WriteString(ev.TextDelta)
		case EventReasoningDelta:
			reasoning.WriteString(ev.TextDelta)
		}
	}
	require.Equal(t, "answer [REDACTED] end synthetic", answer.String())
	require.Equal(t, "trace [REDACTED]", reasoning.String())
	require.Equal(t, EventDone, last.Type)
	require.Same(t, usage, last.Usage)
}

func TestStreamRejectsCredentialToolArgumentsAndPreservesParallelCalls(t *testing.T) {
	const key = "fixture/tool-key"
	ch := make(chan StreamEvent, 10)
	sink := NewStreamSink(t.Context(), ch, key)
	a := &ToolCallDelta{Index: 0, ArgumentsDelta: "{\"arg\":\"fixture"}
	require.True(t, sink.Send(StreamEvent{Type: EventToolCallDelta, ToolCall: a}))
	require.Equal(t, "{\"arg\":\"fixture", a.ArgumentsDelta)
	require.True(t, sink.Send(StreamEvent{Type: EventToolCallDelta, ToolCall: &ToolCallDelta{Index: 1, ArgumentsDelta: "{\"arg\":\"safe\"}"}}))
	require.False(t, sink.Send(StreamEvent{Type: EventToolCallDelta, ToolCall: &ToolCallDelta{Index: 0, ArgumentsDelta: "%2ftool-key\"}"}}))
	close(ch)
	var got string
	var last StreamEvent
	for ev := range ch {
		last = ev
		if ev.ToolCall != nil {
			got += ev.ToolCall.ArgumentsDelta
		}
	}
	require.NotContains(t, got, "fixture")
	require.Contains(t, got, "safe")
	require.Equal(t, EventError, last.Type)
	require.ErrorContains(t, last.Error, "refused")
}

func TestStreamErrorMasksActiveRequestAndPreservesCause(t *testing.T) {
	const key = "fixture/stream+key"
	req := &http.Request{Header: http.Header{"Authorization": {"Bearer " + key}, "X-Custom-Token": {"private-header"}}}
	ch := make(chan StreamEvent, 4)
	sink := NewStreamSink(t.Context(), ch, RequestCredentials(req)...)
	require.True(t, sink.Text("fixture/stream"))
	cause := errors.New("limited")
	require.True(t, sink.Fail(fmt.Errorf("%w: %s private-header\x1b[2J", cause, base64.StdEncoding.EncodeToString([]byte(key)))))
	require.Len(t, ch, 1)
	err := (<-ch).Error
	require.ErrorIs(t, err, cause)
	require.EqualError(t, err, "limited: [redacted] [redacted]")
}
