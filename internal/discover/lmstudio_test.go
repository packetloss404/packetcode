package discover

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

// Synthetic native v1 catalog. Deliberately give a loaded instance an alias
// and smaller window than its on-disk model.
const catalog = `{"models":[
	{"type":"embedding","key":"embed","loaded_instances":[{"id":"embed","config":{"context_length":512}}]},
	{"type":"decision","key":"judge","loaded_instances":[{"id":"judge","config":{"context_length":4096}}]},
	{"type":"llm","key":"unloaded","loaded_instances":[],"capabilities":{"trained_for_tool_use":true}},
	{"type":"llm","key":"vendor/model","capabilities":{"trained_for_tool_use":true},"max_context_length":262144,"loaded_instances":[
		{"id":"vendor/model:2","config":{"context_length":32768}},
		{"id":"coder","config":{"context_length":8192}}
	]},
	{"type":"llm","key":"qwen","loaded_instances":[{"id":"qwen","config":{"context_length":4096}}]},
	{"type":"llm","key":"text","capabilities":{"vision":true,"trained_for_tool_use":false},
		"loaded_instances":[{"id":"text","config":{"context_length":2048}}]}
]}`

func fixture(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.URL.RawQuery)
		if r.Method == http.MethodGet {
			assert.Equal(t, "/api/v1/models", r.URL.Path)
			assert.Zero(t, r.ContentLength)
		} else {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		}
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestLMStudioLoadedCatalog(t *testing.T) {
	var calls atomic.Int32
	t.Setenv("PACKETCODE_LMSTUDIO_API_KEY", "fixture-secret")
	s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		_, _ = io.WriteString(w, catalog)
	})
	p, err := LMStudioAt(t.Context(), s.URL)
	require.NoError(t, err)
	require.Equal(t, "LM Studio", p.Name())
	require.Equal(t, "lmstudio", p.Slug())
	require.NoError(t, p.ValidateKey(t.Context(), "ignored"))
	require.Nil(t, p.client.HTTPClient.Transport.(*http.Transport).Proxy)
	require.Equal(t, "coder", p.DefaultModelID())
	var ids []string
	for _, model := range p.Models() {
		ids = append(ids, model.ID)
		require.NoError(t, p.ValidateModel(model.ID))
		require.Equal(t, model.ContextWindow, p.ContextWindow(model.ID))
		require.Equal(t, model.SupportsTools, p.SupportsTools(model.ID))
	}
	require.Equal(t, []string{"coder", "qwen", "text", "vendor/model:2"}, ids)
	require.Equal(t, 8192, p.ContextWindow("coder"))
	require.Equal(t, 32768, p.ContextWindow("vendor/model:2"))
	require.True(t, p.SupportsTools("coder"))
	require.False(t, p.SupportsTools("qwen"))
	require.False(t, p.SupportsTools("text"))
	require.False(t, p.SupportsTools("vendor/model"))
	require.Zero(t, p.ContextWindow("unknown"))
	r := provider.NewRegistry()
	r.Register(p)
	require.NoError(t, r.SetActive(p.Slug(), "coder"))
	require.Error(t, r.SetActive(p.Slug(), "unloaded"))
	require.Error(t, r.SetActive(p.Slug(), "vendor/model"))
	q := provider.QuoteUsage(p, "coder", provider.Usage{InputTokens: 11})
	require.True(t, q.Known)
	require.Equal(t, "local", q.Source)
	require.Zero(t, q.USD)
	require.EqualValues(t, 1, calls.Load())
	p.Models()[0].ID = "overwritten"
	require.Equal(t, "coder", p.DefaultModelID())
}

func TestLMStudioMetadataValidation(t *testing.T) {
	for _, origin := range []string{
		"http://example.invalid:1234", "http://localhost:1234", "https://127.0.0.1:1234",
		"http://127.0.0.1:1234/api/v1", "http://127.0.0.1:1234@evil.invalid",
		"http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:1234?query",
	} {
		p, err := LMStudioAt(t.Context(), origin)
		require.ErrorContains(t, err, "numeric port")
		require.Nil(t, p)
	}
	for _, bad := range []string{
		`{"data":[{"id":"text"}]}`, `{"models":[]}`, catalog + "{}",
		strings.Replace(catalog, `"coder"`, `"qwen"`, 1),
		strings.Replace(catalog, `"trained_for_tool_use":true`, `"trained_for_tool_use":"true"`, 2),
	} {
		_, err := parseInstances([]byte(bad))
		require.Error(t, err)
	}
	for _, broken := range []string{
		`{"id":"missing-window"}`,
		`{"id":"bad-window","config":{"context_length":-1}}`,
		`{"id":"huge","config":{"context_length":100000001}}`,
		`{"id":"above-trained","config":{"context_length":262145}}`,
		`{"id":"some\tname","config":{"context_length":4096}}`,
		`{"id":"\u001b[2K","config":{"context_length":4096}}`,
		`{"id":"--flag","config":{"context_length":4096}}`,
	} {
		rows, err := parseInstances([]byte(strings.Replace(catalog, `{"id":"coder","config":{"context_length":8192}}`, broken, 1)))
		require.NoError(t, err)
		require.Len(t, rows, 3)
	}
}

func TestLMStudioBoundedKeylessProbe(t *testing.T) {
	for _, failure := range []string{"auth", "oversize", "chunked", "headers", "redirect", "stalled"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch failure {
				case "auth":
					http.Error(w, "private-body", http.StatusUnauthorized)
				case "oversize":
					w.Header().Set("Content-Length", strconv.Itoa(maxBody+1))
					w.WriteHeader(http.StatusOK)
				case "chunked":
					w.(http.Flusher).Flush()
					_, _ = io.WriteString(w, catalog+strings.Repeat(" ", maxBody))
				case "headers":
					w.Header().Set("Example", strings.Repeat("X", 64<<10))
					_, _ = io.WriteString(w, catalog)
				case "redirect":
					http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
				case "stalled":
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			p, err := LMStudioAt(ctx, s.URL)
			require.Error(t, err)
			require.Nil(t, p)
			require.NoError(t, ctx.Err())
			require.NotContains(t, err.Error(), "private-body")
			require.EqualValues(t, 1, calls.Load())
			if failure == "stalled" {
				require.ErrorIs(t, err, context.DeadlineExceeded)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected probe") })
	_, err := LMStudioAt(ctx, s.URL)
	require.ErrorIs(t, err, context.Canceled)
}

var lookupTool = provider.ToolDefinition{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}

func TestLMStudioRechecksLoadedInstanceBeforeSendingChat(t *testing.T) {
	var metadata atomic.Value
	metadata.Store(catalog)
	s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method, "no prompt or tool definitions may be sent")
		_, _ = io.WriteString(w, metadata.Load().(string))
	})
	p, err := LMStudioAt(t.Context(), s.URL)
	require.NoError(t, err)
	req := provider.ChatRequest{Tools: []provider.ToolDefinition{lookupTool}}
	for _, id := range []string{"vendor/model", "unloaded", "qwen", "text", "unknown"} {
		req.Model = id
		_, err := p.ChatCompletion(t.Context(), req)
		require.Error(t, err)
	}
	req.Model = "coder"
	for _, changed := range []string{
		`{"models":[]}`, "invalid",
		strings.ReplaceAll(catalog, "true", "false"),
		strings.ReplaceAll(catalog, "8192", "4096"),
		strings.ReplaceAll(catalog, "vendor/model", "other/model"),
		strings.ReplaceAll(catalog, "coder", "different-id"),
	} {
		metadata.Store(changed)
		_, err := p.ChatCompletion(t.Context(), req)
		require.Error(t, err)
	}
	rows, err := p.ListModels(t.Context())
	require.NoError(t, err)
	require.Equal(t, "different-id", rows[0].ID)
	rows[0].ID = "bad"
	metadata.Store("unavailable")
	_, err = p.ListModels(t.Context())
	require.Error(t, err)
	require.Equal(t, "different-id", p.DefaultModelID())
	require.Error(t, p.ValidateModel("coder"))
}

func TestLMStudioLateRefreshCannotUndoNewerCapabilities(t *testing.T) {
	var gets atomic.Int32
	pending, release := make(chan struct{}), make(chan struct{})
	s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch gets.Add(1) {
		case 2:
			close(pending)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case 3:
			_, _ = io.WriteString(w, strings.ReplaceAll(catalog, "true", "false"))
			return
		}
		_, _ = io.WriteString(w, catalog)
	})
	p, err := LMStudioAt(t.Context(), s.URL)
	require.NoError(t, err)
	require.True(t, p.SupportsTools("coder"))
	first := make(chan error, 1)
	go func() {
		_, err := p.ListModels(t.Context())
		first <- err
	}()
	select {
	case <-pending:
	case err := <-first:
		t.Fatalf("refresh did not reach server: %v", err)
	}
	_, err = p.ListModels(t.Context())
	close(release)
	require.NoError(t, err)
	require.NoError(t, <-first)
	require.False(t, p.SupportsTools("coder"))
}

const toolStream = `data: {"choices":[{"delta":{"tool_calls":[{"id":"first","index":0,"type":"function","function":{"name":"lookup","arguments":"{"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":32,"completion_tokens":7}}

data: [DONE]

`

func TestLMStudioInterleavedCallsAreValidatedAsOneBatch(t *testing.T) {
	// Arguments finish in reverse order. Duplicate IDs would make it
	// impossible to match the replies, so neither call should be released.
	const frames = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"lookup","arguments":"{"}},{"index":1,"id":"b","function":{"name":"lookup","arguments":"{"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"n\":2}"}},{"index":0,"function":{"arguments":"\"n\":1}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":17}}

data: [DONE]

`
	var posts atomic.Int32
	s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, catalog)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		body := frames
		if posts.Add(1) == 2 {
			body = strings.Replace(body, `"id":"b"`, `"id":"a"`, 1)
		}
		_, _ = io.WriteString(w, body)
	})
	p, err := LMStudioAt(t.Context(), s.URL)
	require.NoError(t, err)
	req := provider.ChatRequest{Model: "coder", Tools: []provider.ToolDefinition{lookupTool}}
	events := collect(t, p, req)
	require.Len(t, events, 7)
	checkLookupPair(t, events)
	require.Equal(t, "a", events[0].ToolCall.ID)
	require.Equal(t, `{"n":1}`, events[1].ToolCall.ArgumentsDelta)
	require.Equal(t, "b", events[3].ToolCall.ID)
	require.Equal(t, `{"n":2}`, events[4].ToolCall.ArgumentsDelta)
	require.Equal(t, provider.EventDone, events[6].Type)
	events = collect(t, p, req)
	require.Len(t, events, 1)
	require.Equal(t, provider.EventError, events[0].Type)
	require.Equal(t, 50, events[0].Usage.InputTokens)
}

func TestLMStudioChatAndToolFollowup(t *testing.T) {
	var posts atomic.Int32
	s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, catalog)
			return
		}
		var body struct {
			Model    string
			Stream   bool
			Tools    []json.RawMessage
			Messages []provider.Message
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "coder", body.Model)
		assert.True(t, body.Stream)
		assert.Len(t, body.Tools, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch posts.Add(1) {
		case 1:
			_, _ = io.WriteString(w, toolStream)
		case 2:
			if assert.Len(t, body.Messages, 3) {
				assert.Equal(t, "first", body.Messages[2].ToolCallID)
			}
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}

data: [DONE]

`)
		default:
			t.Error("unexpected retry")
		}
	})
	p, err := LMStudioAt(t.Context(), s.URL)
	require.NoError(t, err)
	req := provider.ChatRequest{Model: "coder", Messages: []provider.Message{{Role: provider.RoleUser, Content: "test"}}, Tools: []provider.ToolDefinition{lookupTool}}
	events := collect(t, p, req)
	require.Len(t, events, 4)
	require.Equal(t, provider.EventToolCallStart, events[0].Type)
	require.Equal(t, "lookup", events[0].ToolCall.Name)
	require.Equal(t, "{}", events[1].ToolCall.ArgumentsDelta)
	require.Equal(t, provider.EventToolCallEnd, events[2].Type)
	require.Equal(t, provider.EventDone, events[3].Type)
	require.Equal(t, 32, events[3].Usage.InputTokens)
	req.Messages = append(req.Messages, provider.Message{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{
		{ID: "first", Name: "lookup", Arguments: "{}"},
	}}, provider.Message{Role: provider.RoleTool, ToolCallID: "first", Content: "ok"})
	events = collect(t, p, req)
	require.Len(t, events, 2)
	require.Equal(t, "done", events[0].TextDelta)
	require.Equal(t, provider.EventDone, events[1].Type)
	require.EqualValues(t, 2, posts.Load())
}

func collect(t *testing.T, p *LMStudioProvider, req provider.ChatRequest) []provider.StreamEvent {
	t.Helper()
	stream, err := p.ChatCompletion(t.Context(), req)
	require.NoError(t, err)
	var events []provider.StreamEvent
	for ev := range stream {
		events = append(events, ev)
	}
	return events
}

func TestLMStudioRejectsUnsolicitedCallsAndRedirects(t *testing.T) {
	var posts atomic.Int32
	s := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, catalog)
			return
		}
		if posts.Add(1) == 4 {
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, toolStream)
	})
	p, err := LMStudioAt(t.Context(), s.URL)
	require.NoError(t, err)
	for _, req := range []provider.ChatRequest{
		{Model: "text"}, {Model: "coder"},
		{Model: "coder", Tools: []provider.ToolDefinition{{Name: "other"}}},
	} {
		events := collect(t, p, req)
		require.Len(t, events, 1)
		require.Equal(t, provider.EventError, events[0].Type)
		require.Equal(t, 32, events[0].Usage.InputTokens)
	}
	_, err = p.ChatCompletion(t.Context(), provider.ChatRequest{Model: "coder"})
	require.Error(t, err)
	require.EqualValues(t, 4, posts.Load())
}
