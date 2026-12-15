package provider_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/anthropic"
	"github.com/packetcode/packetcode/internal/provider/gemini"
	"github.com/packetcode/packetcode/internal/provider/openai"
	"github.com/packetcode/packetcode/internal/provider/responses"
	"github.com/packetcode/packetcode/internal/testwait"
)

func TestNativeCountMatchesGeneration(t *testing.T) {
	for _, tc := range []struct {
		model, countPath, chatPath, keyHeader, keyValue, reply, completion string
		build                                                              func(string) provider.Provider
	}{
		{"claude-sonnet-4-5", "/messages/count_tokens", "/messages", "x-api-key", "fake", `{"input_tokens":1234}`, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", func(base string) provider.Provider { return anthropic.NewWithBaseURL(base, "fake") }},
		{"gemini-2.5-pro", "/models/gemini-2.5-pro:countTokens", "/models/gemini-2.5-pro:streamGenerateContent", "x-goog-api-key", "fake", `{"totalTokens":1234}`, "data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n", func(base string) provider.Provider { return gemini.NewWithBaseURL(base, "fake") }},
		{"gpt-5.6-sol", "/responses/input_tokens", "/responses", "Authorization", "Bearer fake", `{"object":"response.input_tokens","input_tokens":1234}`, "data: {\"type\":\"response.completed\",\"response\":{}}\n\n", func(base string) provider.Provider { return openai.NewWithBaseURL(base, "fake") }},
	} {
		t.Run(tc.model, func(t *testing.T) {
			bodies := make(chan map[string]any, 2)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, tc.keyValue, r.Header.Get(tc.keyHeader))
				assert.NotContains(t, r.URL.RawQuery, "fake")
				if tc.keyHeader == "x-api-key" {
					assert.NotEmpty(t, r.Header.Get("anthropic-version"))
				}
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				select {
				case bodies <- body:
				default:
					t.Error("unexpected request")
				}
				switch r.URL.Path {
				case tc.countPath:
					assert.Equal(t, "application/json", r.Header.Get("Accept"))
					assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
					_, _ = io.WriteString(w, tc.reply)
				case tc.chatPath:
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, tc.completion)
				default:
					t.Errorf("unexpected request to %s", r.URL.Path)
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			p := tc.build(srv.URL)
			counter := p.(provider.InputTokenCounter)
			require.True(t, counter.SupportsInputTokenCount(tc.model))
			req := provider.ChatRequest{
				Model: tc.model, Stream: true, SessionID: "private-session",
				Messages: []provider.Message{
					{Role: provider.RoleSystem, Content: "stable instructions"},
					{Role: provider.RoleUser, Content: "first"},
					{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{Name: "find", ID: "call1", Arguments: `{"q":"needle"}`}}},
					{Role: provider.RoleTool, Name: "find", ToolCallID: "call1", Content: "excerpt"},
					{Role: provider.RoleUser, Content: "continue"},
				},
				Tools: []provider.ToolDefinition{{Name: "find", Description: "locate text", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}},
			}
			n, err := counter.CountInputTokens(t.Context(), req)
			require.NoError(t, err)
			require.Equal(t, 1234, n)
			stream, err := p.ChatCompletion(t.Context(), req)
			require.NoError(t, err)
			for ev := range stream {
				require.NoError(t, ev.Error)
			}
			require.Len(t, bodies, 2)
			count, chat := <-bodies, <-bodies
			for _, key := range []string{"max_tokens", "stream", "store", "cache_control"} {
				delete(chat, key)
			}
			if tc.keyHeader == "x-goog-api-key" {
				require.Len(t, count, 1)
				count = count["generateContentRequest"].(map[string]any)
				require.Equal(t, "models/"+tc.model, count["model"])
				delete(count, "model")
			}
			require.Equal(t, chat, count)
			raw, err := json.Marshal(count)
			require.NoError(t, err)
			for _, s := range []string{"stable instructions", "needle", "excerpt", "continue", "locate text"} {
				require.Contains(t, string(raw), s)
			}
			require.NotContains(t, string(raw), "private-session")
		})
	}
}

func TestNativeCountNoCrossProtocolRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected count request") }))
	defer srv.Close()
	p := openai.NewWithBaseURL(srv.URL, "fixture")
	require.False(t, p.SupportsInputTokenCount("gpt-4.1"))
	_, err := p.CountInputTokens(t.Context(), provider.ChatRequest{Model: "gpt-4.1"})
	require.ErrorIs(t, err, provider.ErrTokenCountUnavailable)
	c := responses.NewClient(srv.URL, nil)
	_, err = c.CountInputTokens(t.Context(), provider.ChatRequest{Model: "gpt-5.6-sol"})
	require.ErrorIs(t, err, provider.ErrTokenCountUnavailable)
}

func TestNativeCountFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"auth", 401, "private-error"}, {"rate", 429, "private-error"}, {"server", 503, "private-error"},
		{"redirect", 307, ""}, {"missing", 200, "{}"}, {"negative", 200, `{"input_tokens":-9}`},
		{"zero", 200, `{"input_tokens":0}`}, {"overflow", 200, `{"input_tokens":9223372036854775807}`},
		{"invalid", 200, `{"input_tokens":"10"}`}, {"trailing", 200, `{"input_tokens":10} {}`},
		{"large", 200, `{"input_tokens":10}` + strings.Repeat(" ", 65536)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.status == 307 {
					w.Header().Set("Location", "/unexpected")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			p := anthropic.NewWithBaseURL(srv.URL, "private-key")
			n, err := p.CountInputTokens(t.Context(), provider.ChatRequest{Model: "model", Messages: []provider.Message{{Role: provider.RoleUser, Content: "private-prompt"}}})
			require.ErrorIs(t, err, provider.ErrTokenCountUnavailable)
			require.NotContains(t, err.Error(), "private")
			require.Zero(t, n)
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestNativeCountCancelsStalledBody(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	p := gemini.NewWithBaseURL(srv.URL, "fixture")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := p.CountInputTokens(ctx, provider.ChatRequest{Model: "gemini-2.5-pro", Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}}})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("server did not receive count")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(testwait.Timeout(time.Second)):
		t.Fatal("provider did not cancel the stalled count")
	}
}
