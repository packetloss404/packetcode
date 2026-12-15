package agent

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/anthropic"
	"github.com/packetcode/packetcode/internal/provider/gemini"
	"github.com/packetcode/packetcode/internal/provider/ollama"
	"github.com/packetcode/packetcode/internal/provider/openai"
	"github.com/packetcode/packetcode/internal/session"
)

// Exercise each wire format through the real parser and agent. The deliberately
// short prompt makes an accidental switch to a local estimate easy to spot.
func TestContextUsageFromProviderStreams(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		provider    func(string) provider.Provider
		stream      string
		want        session.ContextSample
	}{
		{
			"messages", "claude-sonnet-4-5",
			func(base string) provider.Provider { return anthropic.NewWithBaseURL(base, "fixture") },
			`event: message_start
data: {"type":"message_start","message":{"usage":{"input_tokens":25,"cache_creation_input_tokens":100,"cache_read_input_tokens":900}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}

event: message_delta
data: {"type":"message_delta","usage":{"output_tokens":4}}

event: message_stop
data: {"type":"message_stop"}

`,
			session.ContextSample{InputTokens: 1025, OutputTokens: 4, CacheCreation: 100, CacheRead: 900},
		},
		{
			"generateContent", "gemini-2.5-pro",
			func(base string) provider.Provider { return gemini.NewWithBaseURL(base, "fixture") },
			`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1000,"candidatesTokenCount":20,"cachedContentTokenCount":800}}

`,
			session.ContextSample{InputTokens: 1000, OutputTokens: 20, CacheRead: 800},
		},
		{
			"responses", "gpt-5.6-sol",
			func(base string) provider.Provider { return openai.NewWithBaseURL(base, "fixture") },
			`data: {"type":"response.output_text.delta","delta":"ok"}

data: {"type":"response.completed","response":{"usage":{"input_tokens":512,"output_tokens":21,"input_tokens_details":{"cached_tokens":256}}}}

`,
			session.ContextSample{InputTokens: 512, OutputTokens: 21, CacheRead: 256},
		},
		{
			"chat-completions", "gpt-4.1",
			func(base string) provider.Provider { return openai.NewWithBaseURL(base, "fixture") },
			`data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":700,"completion_tokens":12,"prompt_tokens_details":{"cached_tokens":400}}}

data: [DONE]

`,
			session.ContextSample{InputTokens: 700, OutputTokens: 12, CacheRead: 400},
		},
		{
			"ollama", "local-fixture",
			func(base string) provider.Provider { return ollama.New(base) },
			`{"message":{"role":"assistant","content":"ok"},"done":true,"prompt_eval_count":320,"eval_count":15}
`,
			session.ContextSample{InputTokens: 320, OutputTokens: 15},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.name == "ollama" {
					w.Header().Set("Content-Type", "application/x-ndjson")
				} else {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				_, _ = io.WriteString(w, tc.stream)
			}))
			defer srv.Close()
			prov := tc.provider(srv.URL)
			a, sm, _ := newAgentRig(t, prov)
			require.NoError(t, a.registry.SetActive(prov.Slug(), tc.model))
			for _, ev := range collect(a.Run(t.Context(), "tiny")) {
				require.NoError(t, ev.Error)
			}
			require.EqualValues(t, 1, calls.Load(), "counting must not make a second request")
			cur := sm.Current()
			tc.want.Window = prov.ContextWindow(tc.model)
			require.Equal(t, []session.ContextSample{tc.want}, cur.ContextSamples)
			require.Equal(t, tc.want.InputTokens+tc.want.OutputTokens, cur.TokenUsage.ContextTokens)
			require.False(t, cur.TokenUsage.ContextEstimated)
			require.Equal(t, tc.want.InputTokens, cur.TokenUsage.TotalInput)
			require.Equal(t, tc.want.OutputTokens, cur.TokenUsage.TotalOutput)
		})
	}
}

func TestContextFallbackUsesActualRequestWithoutBilling(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{{Type: provider.EventTextDelta, TextDelta: "reply"}, {Type: provider.EventDone}},
		{{Type: provider.EventTextDelta, TextDelta: "partial"}, {Type: provider.EventDone, Usage: &provider.Usage{OutputTokens: 7}}},
		{{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 45, OutputTokens: 6}}},
	}}
	a, sm, tracker := newAgentRig(t, prov, &recordingTool{name: "lookup"})
	a.systemPrompt = "private system instruction"
	require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "call", Name: "lookup", Arguments: "{}"}}}))
	require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleTool, ToolCallID: "call", Name: "lookup", Content: strings.Repeat("local", 5000), ModelContent: "short excerpt"}))
	events := collect(a.Run(t.Context(), "private user text"))
	for _, ev := range events {
		require.NoError(t, ev.Error)
		require.NotEqual(t, EventUsageUpdate, ev.Type)
	}
	cm := NewContextManager(80)
	req := prov.lastRequest
	require.NotEmpty(t, req.Tools)
	require.Equal(t, "short excerpt", req.Messages[2].Content)
	wantInput := cm.EstimateRequest("", req.Messages, req.Tools).Total
	wantOutput := cm.EstimateTokens([]provider.Message{{Role: provider.RoleAssistant, Content: "reply"}})
	cur := sm.Current()
	require.Equal(t, []session.ContextSample{{InputTokens: wantInput, OutputTokens: wantOutput, Window: 100000, InputEstimated: true, OutputEstimated: true}}, cur.ContextSamples)
	require.Equal(t, wantInput+wantOutput, cur.TokenUsage.ContextTokens)
	require.True(t, cur.TokenUsage.ContextEstimated)
	require.Zero(t, cur.TokenUsage.TotalInput)
	require.Zero(t, cur.TokenUsage.TotalOutput)
	require.Zero(t, cur.Cost.TotalUSD)
	require.Empty(t, tracker.Breakdown())

	for _, ev := range collect(a.Run(t.Context(), "again")) {
		require.NoError(t, ev.Error)
	}
	cur = sm.Current()
	require.True(t, cur.ContextSamples[1].InputEstimated)
	require.False(t, cur.ContextSamples[1].OutputEstimated)
	require.Equal(t, 7, cur.TokenUsage.TotalOutput)
	require.Zero(t, cur.TokenUsage.TotalInput)
	for _, ev := range collect(a.Run(t.Context(), "last")) {
		require.NoError(t, ev.Error)
	}
	cur = sm.Current()
	require.False(t, cur.TokenUsage.ContextEstimated)
	require.Equal(t, 51, cur.TokenUsage.ContextTokens)
	require.Equal(t, 45, cur.TokenUsage.TotalInput)
	require.Equal(t, 13, cur.TokenUsage.TotalOutput)
}

func TestContextDoesNotEstimateInterruptedStreams(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{{Type: provider.EventTextDelta, TextDelta: "partial"}, {Type: provider.EventError, Error: errors.New("interrupted")}},
		{{Type: provider.EventTextDelta, TextDelta: "missing terminator"}},
		{{Type: provider.EventError, Error: errors.New("billed error"), Usage: &provider.Usage{InputTokens: 50, OutputTokens: 11, ReasoningTokens: 7}}},
	}}
	a, sm, _ := newAgentRig(t, prov)
	collect(a.Run(t.Context(), "first"))
	collect(a.Run(t.Context(), "second"))
	require.Empty(t, sm.Current().ContextSamples)
	collect(a.Run(t.Context(), "third"))
	require.Equal(t, []session.ContextSample{{InputTokens: 50, OutputTokens: 11, Reasoning: 7, Window: 100000}}, sm.Current().ContextSamples)
	require.Equal(t, 61, sm.Current().TokenUsage.ContextTokens)
}

func TestContextFallbackForInputOnlyReport(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{{
		{Type: provider.EventTextDelta, TextDelta: "response"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 200, CacheReadInputTokens: 80}},
	}}}
	a, sm, _ := newAgentRig(t, prov)
	for _, ev := range collect(a.Run(t.Context(), "hello")) {
		require.NoError(t, ev.Error)
	}
	cur := sm.Current()
	require.Len(t, cur.ContextSamples, 1)
	got := cur.ContextSamples[0]
	require.False(t, got.InputEstimated)
	require.True(t, got.OutputEstimated)
	require.Equal(t, 200, got.InputTokens)
	require.Positive(t, got.OutputTokens)
	require.Equal(t, 200+got.OutputTokens, cur.TokenUsage.ContextTokens)
	require.Equal(t, 80, cur.TokenUsage.ContextCacheRead)
	require.Equal(t, 200, cur.TokenUsage.TotalInput)
	require.Zero(t, cur.TokenUsage.TotalOutput)
}
