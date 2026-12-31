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
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestReasoningReplayAcrossProviderSwitch(t *testing.T) {
	// Inspect actual request bodies through a tool follow-up, a provider
	// switch and a fresh session load. All replies are synthetic.
	var step atomic.Int32
	requests := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		requests <- string(data)
		var delta string
		switch step.Add(1) {
		case 1:
			delta = `{"choices":[{"delta":{"content":"<think>tool-marker</think>","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
		case 2:
			delta = `{"choices":[{"delta":{"content":"<think>answer-marker</think>first answer"},"finish_reason":"stop"}]}`
		case 3:
			delta = `{"choices":[{"delta":{"reasoning":"savant-marker","content":"second answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":42,"completion_tokens":9}}`
		default:
			delta = `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", delta)
	}))
	defer srv.Close()

	dir := t.TempDir()
	sm := session.NewManager(dir)
	chat, err := sm.New("minimax", minimax.DefaultModel)
	require.NoError(t, err)
	require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: "old question"}))
	require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleAssistant, Reasoning: "legacy-marker", Content: "old answer"}))
	reg := provider.NewRegistry()
	tr := tools.NewRegistry()
	tr.Register(&recordingTool{name: "lookup"})
	run := func(p provider.Provider, model, prompt string) string {
		t.Helper()
		reg.Register(p)
		require.NoError(t, reg.SetActive(p.Slug(), model))
		require.NoError(t, sm.SetProviderModel(p.Slug(), model))
		a := New(Config{Registry: reg, Tools: tr, Session: sm})
		require.NoError(t, errorFrom(collect(a.Run(t.Context(), prompt))))
		require.NotEmpty(t, requests)
		return <-requests
	}

	first := run(minimax.NewWithBaseURL(srv.URL, "fixture"), minimax.DefaultModel, "use the tool")
	assert.NotContains(t, first, "legacy-marker")
	require.Len(t, requests, 1)
	followup := <-requests
	var body struct{ Messages []provider.Message }
	require.NoError(t, json.Unmarshal([]byte(followup), &body))
	require.Len(t, body.Messages, 5)
	require.Equal(t, "<think>tool-marker</think>", body.Messages[3].Content)
	require.Len(t, body.Messages[3].ToolCalls, 1)
	require.Equal(t, "call_a", body.Messages[3].ToolCalls[0].ID)
	require.Equal(t, "call_a", body.Messages[4].ToolCallID)
	require.NotContains(t, followup, "reasoning_origin")
	assert.NotContains(t, followup, "legacy-marker")

	other := run(subq.NewWithBaseURL(srv.URL, "fixture"), subq.DefaultModel, "switch")
	require.Contains(t, other, "first answer")
	require.NotContains(t, other, "-marker")

	sm = session.NewManager(dir)
	saved, err := sm.Load(chat.ID)
	require.NoError(t, err)
	require.Equal(t, "savant-marker", saved.Messages[len(saved.Messages)-1].Reasoning)
	require.Equal(t, "legacy-marker", saved.Messages[1].Reasoning)
	require.Empty(t, saved.Messages[1].ReasoningOrigin)
	require.NotEmpty(t, saved.Messages[3].ReasoningOrigin)
	require.NotContains(t, saved.Messages[3].ReasoningOrigin, srv.URL)
	require.NotContains(t, saved.Messages[3].ReasoningOrigin, "fixture")
	back := run(minimax.NewWithBaseURL(srv.URL, "rotated"), minimax.DefaultModel, "return")
	require.Contains(t, back, "old answer")
	require.Contains(t, back, "second answer")
	require.Contains(t, back, "tool-marker")
	require.Contains(t, back, "answer-marker")
	assert.NotContains(t, back, "savant-marker")
	assert.NotContains(t, back, "legacy-marker")

	switchedModel := run(minimax.NewWithBaseURL(srv.URL, "fixture"), "MiniMax-M2.5", "change model")
	assert.NotContains(t, switchedModel, "-marker")
	switchedEndpoint := run(minimax.NewWithBaseURL(srv.URL+"/other", "fixture"), minimax.DefaultModel, "change endpoint")
	assert.NotContains(t, switchedEndpoint, "-marker")
}

func TestReasoningReplayPreflightAndSummaries(t *testing.T) {
	p := replayProvider{&scriptedProvider{turns: [][]provider.StreamEvent{
		{{Type: provider.EventReasoningDelta, TextDelta: "own"}, {Type: provider.EventTextDelta, TextDelta: "first"}, {Type: provider.EventDone}},
		{{Type: provider.EventReasoningDelta, TextDelta: "summary", Summary: true}, {Type: provider.EventTextDelta, TextDelta: "second"}, {Type: provider.EventDone}},
	}}}
	a, sm, _ := newAgentRig(t, p)
	for _, prompt := range []string{"one", "two"} {
		require.NoError(t, errorFrom(collect(a.Run(t.Context(), prompt))))
	}
	saved := sm.Current()
	require.Equal(t, "summary", saved.Messages[3].Reasoning)
	require.Empty(t, saved.Messages[3].ReasoningOrigin)
	// The same provider slug and model name alone do not enable replay.
	for _, dest := range []provider.Provider{p.scriptedProvider, p} {
		req, ok := a.PreflightRequest(dest, "scripted-model", "next")
		require.True(t, ok)
		require.Len(t, req.Messages, 5)
		if dest == p {
			require.Equal(t, "own", req.Messages[1].Reasoning)
		} else {
			require.Empty(t, req.Messages[1].Reasoning)
			require.Empty(t, req.Messages[1].ReasoningOrigin)
		}
		require.Empty(t, req.Messages[3].Reasoning)
		require.Equal(t, "second", req.Messages[3].Content)
	}
	require.Equal(t, saved, sm.Current())
}

func TestReasoningReplayMissingCounts(t *testing.T) {
	p := minimax.New("fixture")
	const model = minimax.DefaultModel
	m := provider.Message{Role: provider.RoleAssistant, Content: "answer", Reasoning: "trace", ReasoningOrigin: p.ReasoningOrigin(model)}
	legacy := m
	legacy.ReasoningOrigin = ""
	req := provider.ChatRequest{Model: model, Messages: []provider.Message{legacy, m}}
	cm := NewContextManager(80)
	base := cm.EstimateTokens(req.Messages)
	added := estimateChars(len("<think>trace</think>"))
	counts := estimateMissingCounts(p, req, m, nil)
	require.Equal(t, base+added, counts.EstimatedInput)
	require.Equal(t, cm.EstimateTokens([]provider.Message{m})+added, counts.EstimatedOutput)
	req.Model = "MiniMax-Text-01"
	counts = estimateMissingCounts(p, req, legacy, nil)
	require.Equal(t, base, counts.EstimatedInput)
	require.Equal(t, cm.EstimateTokens([]provider.Message{legacy}), counts.EstimatedOutput)
}
