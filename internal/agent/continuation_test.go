package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/deepseek"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestGuardStalledFailedCycles(t *testing.T) {
	for _, period := range []int{25, 26, 78} {
		p := &repeatingProvider{toolName: "read_file", stopAfter: 78, argsFor: func(i int) string { return fmt.Sprintf(`{"page":%d}`, i%period) }}
		rt := &recordingTool{name: "read_file", result: tools.ToolResult{Content: "no such page", IsError: true}}
		a, _, _ := newAgentRig(t, p, rt)
		err := errorFrom(collect(a.Run(t.Context(), "read")))
		require.ErrorContains(t, err, "no progress")
		require.EqualValues(t, 25, rt.executed)
	}
}

func TestGuardCompatTerminal(t *testing.T) {
	for _, mode := range []string{"eof", "error", "usage", "duplicate", "unfinished", "missing-usage", "length"} {
		t.Run(mode, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if n.Add(1) > 1 {
					fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"final"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
					return
				}
				switch mode {
				case "eof":
					fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"half a reply"}}]}`+"\n\n")
				case "error":
					fmt.Fprint(w, `data: {"error":{"message":"synthetic failure"}}`+"\n\ndata: [DONE]\n\n")
				case "usage":
					fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"first"}}],"usage":{"prompt_tokens":10,"completion_tokens":1}}`+"\n\n"+`data: {"choices":[{"delta":{"content":" second"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
				case "unfinished":
					fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"record","arguments":"{}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`+"\n\n")
				case "duplicate":
					fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"record","arguments":"{}"}},{"index":1,"id":"a","function":{"name":"record","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
				case "missing-usage":
					fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"record","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
				case "length":
					fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"text only"},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`+"\n\ndata: [DONE]\n\n")
				}
			}))
			defer srv.Close()
			rt := &recordingTool{name: "record"}
			p := deepseek.NewWithBaseURL(srv.URL, "fake-qa")
			a, sm, _ := newAgentRig(t, p, rt)
			if mode == "missing-usage" {
				a.tokenBudget = 1
			}
			evs := collect(a.Run(t.Context(), "check"))
			cur := sm.Current()
			err := errorFrom(evs)
			require.EqualValues(t, 1, n.Load())
			require.Zero(t, rt.executed)
			for _, ev := range evs {
				require.NotEqual(t, EventToolCallProposed, ev.Type)
			}
			if mode == "usage" {
				require.NoError(t, err)
				require.Equal(t, "first second", cur.Messages[1].Content)
				require.Equal(t, 12, cur.TokenUsage.TotalInput+cur.TokenUsage.TotalOutput)
				return
			}
			require.Error(t, err)
			require.Len(t, cur.Messages, 1)
			if mode == "length" {
				require.ErrorContains(t, err, "length")
				require.NotContains(t, err.Error(), "tool call")
				require.Equal(t, 15, cur.TokenUsage.TotalInput+cur.TokenUsage.TotalOutput)
			}
		})
	}
}

func TestGuardAgentRejectsOpenOrDuplicateCalls(t *testing.T) {
	for _, complete := range []bool{false, true} {
		var batch []provider.StreamEvent
		for i := range 2 {
			batch = append(batch, provider.StreamEvent{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: i, ID: "same", Name: "test", ArgumentsDelta: "{}"}})
			if complete {
				batch = append(batch, provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: i}})
			} else {
				break
			}
		}
		batch = append(batch, provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 3, OutputTokens: 4}})
		rt := &recordingTool{name: "test"}
		a, sm, _ := newAgentRig(t, &scriptedProvider{turns: [][]provider.StreamEvent{batch}}, rt)
		events := collect(a.Run(t.Context(), "test"))
		require.Error(t, errorFrom(events))
		require.Zero(t, rt.executed)
		require.Len(t, sm.Current().Messages, 1)
		require.Equal(t, 7, sm.Current().TokenUsage.ContextTokens)
	}
}

func TestContinuationSummaryRespectsBudgetAndKeepsOriginalOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		usage   *provider.Usage
		wantErr string
	}{
		{"unconfirmed", nil, "unconfirmed"},
		{"exhausted", &provider.Usage{InputTokens: 10, OutputTokens: 3}, "budget exhausted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &scriptedProvider{turns: [][]provider.StreamEvent{{
				{Type: provider.EventTextDelta, TextDelta: "summary"},
				{Type: provider.EventDone, Usage: tc.usage},
			}}}
			a, sm, _ := newAgentRig(t, p)
			a.tokenBudget = 10
			for i := 0; i < DefaultCompactKeep+3; i++ {
				require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: "history"}))
			}
			require.NoError(t, sm.SetContextTokens(90000))
			before := sm.Current()
			err := a.prepareContinuation(t.Context(), make(chan AgentEvent, 4))
			require.ErrorContains(t, err, tc.wantErr)
			after := sm.Current()
			require.Equal(t, before.Messages, after.Messages)
			require.Equal(t, before.Cache, after.Cache)
			if tc.usage == nil {
				require.EqualValues(t, 1, after.TokenUsage.UnconfirmedRequests)
			} else {
				require.Equal(t, 13, after.TokenUsage.TotalInput+after.TokenUsage.TotalOutput)
			}
		})
	}
}
