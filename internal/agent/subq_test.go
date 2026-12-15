package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

func subQAgent(t *testing.T, h http.HandlerFunc, tool *recordingTool) (*Agent, *session.Manager) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	reg := provider.NewRegistry()
	p := subq.NewWithBaseURL(srv.URL+"/v1", "fake-local-key")
	reg.Register(p)
	require.NoError(t, reg.SetActive(subq.Slug, subq.DefaultModel))
	tr := tools.NewRegistry()
	tr.Register(tool)
	sm := session.NewManager(t.TempDir())
	_, err := sm.New(subq.Slug, subq.DefaultModel)
	require.NoError(t, err)
	return New(Config{Registry: reg, Tools: tr, Session: sm, Approver: AutoApprove()}), sm
}

func TestSubQToolRoundTrip(t *testing.T) {
	tool := &recordingTool{name: "lookup"}
	var turns atomic.Int32
	requests := make(chan map[string]any, 3)
	a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		var req map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		w.Header().Set("Content-Type", "text/event-stream")
		switch turns.Add(1) {
		case 1:
			requests <- req
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"reasoning":"synthetic internal text"}}]}

data: {"choices":[{"delta":{"content":"Checking","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{\"x\":"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":40,"completion_tokens":20,"completion_tokens_details":{"reasoning_tokens":12}}}

data: [DONE]

`)
		case 2:
			requests <- req
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"Finished"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3999990,"prompt_tokens_details":{"cached_tokens":3000000},"completion_tokens":10}}

data: [DONE]

`)
		default:
			t.Error("unexpected extra request")
			w.WriteHeader(400)
		}
	}, tool)
	events := collect(a.Run(t.Context(), "try the lookup"))
	for _, ev := range events {
		require.NotEqual(t, EventError, ev.Type, "%v", ev.Error)
	}
	require.Equal(t, int32(2), turns.Load())
	require.Equal(t, int32(1), tool.executed)
	assert.JSONEq(t, `{"x":1}`, tool.lastInput)
	first, second := <-requests, <-requests
	assert.Equal(t, first["tools"], second["tools"])
	assert.NotEmpty(t, first["tools"])
	assert.NotEmpty(t, first["prompt_cache_key"])
	assert.Equal(t, first["prompt_cache_key"], second["prompt_cache_key"])
	assert.NotEqual(t, sm.Current().ID, first["prompt_cache_key"])
	assert.NotContains(t, fmt.Sprint(second), "synthetic internal text")
	messages := second["messages"].([]any)
	require.Len(t, messages, 3)
	assistant := messages[1].(map[string]any)
	assert.Equal(t, "assistant", assistant["role"])
	assert.Equal(t, "Checking", assistant["content"])
	tc := assistant["tool_calls"].([]any)[0].(map[string]any)
	assert.Equal(t, "call_a", tc["id"])
	assert.Equal(t, "lookup", tc["function"].(map[string]any)["name"])
	assert.JSONEq(t, `{"x":1}`, tc["function"].(map[string]any)["arguments"].(string))
	result := messages[2].(map[string]any)
	assert.Equal(t, "tool", result["role"])
	assert.Equal(t, "call_a", result["tool_call_id"])
	assert.Contains(t, result["content"], "ok")
	cur := sm.Current()
	assert.Equal(t, "Finished", cur.Messages[len(cur.Messages)-1].Content)
	assert.Equal(t, 4_000_000, cur.TokenUsage.ContextTokens)
	require.Equal(t, []session.ContextSample{
		{InputTokens: 40, OutputTokens: 20, Reasoning: 12, Window: 4_000_000},
		{InputTokens: 3_999_990, OutputTokens: 10, CacheRead: 3_000_000, Window: 4_000_000},
	}, cur.ContextSamples)
	assert.Equal(t, 4_000_030, cur.TokenUsage.TotalInput)
	assert.Equal(t, 30, cur.TokenUsage.TotalOutput)
	assert.Equal(t, 3_000_000, cur.TokenUsage.TotalCacheRead)
	assert.InDelta(t, 0.130018, cur.Cost.TotalUSD, 1e-9)
}

func TestSubQIncompleteTurnNeverExecutesTools(t *testing.T) {
	for _, tt := range []struct {
		name, arguments, ending string
		billed                  bool
	}{
		{"lost terminator", "{}", "", false},
		{"invalid arguments", "{", "data: [DONE]\n\n", false},
		{"reasoning exhausted budget", "{}", "data: [DONE]\n\n", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tool := &recordingTool{name: "lookup"}
			a, sm := subQAgent(t, func(w http.ResponseWriter, r *http.Request) {
				reason := "tool_calls"
				if tt.billed {
					reason = "length"
				}
				_, _ = fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"id","function":{"name":"lookup","arguments":%q}}]},"finish_reason":%q}]}

data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":12}}

%s`, tt.arguments, reason, tt.ending)
			}, tool)
			events := collect(a.Run(t.Context(), "test"))
			require.NotEmpty(t, events)
			assert.Equal(t, EventError, events[len(events)-1].Type)
			assert.Zero(t, tool.executed)
			assert.Len(t, sm.Current().Messages, 1)
			if tt.billed {
				assert.Equal(t, 12, sm.Current().TokenUsage.TotalOutput)
			}
		})
	}
}
