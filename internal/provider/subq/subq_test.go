package subq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

const testKey = "synthetic-key-for-local-tests"

func mock(t *testing.T, h http.HandlerFunc) *Provider {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewWithBaseURL(srv.URL+"/v1/", testKey)
}

func request() provider.ChatRequest {
	return provider.ChatRequest{Model: DefaultModel, Stream: true, SessionID: "local-session", Messages: []provider.Message{{Role: provider.RoleUser, Content: "hello"}}}
}

func collect(t *testing.T, p *Provider, req provider.ChatRequest) []provider.StreamEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ch, err := p.ChatCompletion(ctx, req)
	require.NoError(t, err)
	var events []provider.StreamEvent
	for e := range ch {
		events = append(events, e)
	}
	require.NotEmpty(t, events)
	return events
}

func TestIdentityAndOfflineCatalog(t *testing.T) {
	p := New("")
	assert.Equal(t, "SubQ", p.Name())
	assert.Equal(t, "subq", p.Slug())
	assert.Equal(t, "https://api.subq.ai/v1", p.client.BaseURL)
	ms, err := p.ListModels(t.Context())
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, "subq-savant-1.5", p.DefaultModelID())
	assert.Equal(t, "subq-savant-1.5", ms[0].ID)
	assert.True(t, ms[0].Catalog.Fallback)
	assert.Equal(t, 4_000_000, ms[0].ContextWindow)
	assert.True(t, ms[0].SupportsTools)
	assert.Error(t, p.ValidateKey(t.Context(), "  "))
	_, err = p.ChatCompletion(t.Context(), request())
	assert.ErrorContains(t, err, "PACKETCODE_SUBQ_API_KEY")
	for _, id := range []string{"subq-savant-1.4", "subq-savant-1.5", LatestModel} {
		require.NoError(t, p.ValidateModel(id))
		assert.True(t, p.RecognizesModel(id))
		assert.True(t, p.SupportsTools(id))
		assert.Equal(t, 4_000_000, p.ContextWindow(id))
		assert.Equal(t, 4_000_000, p.OutputTokenLimit(id))
		in, out := p.Pricing(id)
		read, write := provider.CacheMultipliersFor(p, id)
		assert.InDelta(t, 0.61, provider.EstimateCost(2_000_000, 1_000_000, 1_000_000, 0, in, out, read, write), 1e-12)
	}
	local := mock(t, func(http.ResponseWriter, *http.Request) {
		t.Error("invalid model reached the transport")
	})
	for _, id := range []string{"subq-snap-1.3", "subq-snap-latest", "subq-preview", "subq-savant-experimental", "", "SUBQ-SAVANT-1.4"} {
		assert.False(t, p.SupportsTools(id))
		assert.Zero(t, p.ContextWindow(id))
		assert.Empty(t, p.ReasoningEfforts(id))
		assert.Error(t, p.SetReasoningEffort(id, "max"))
		req := request()
		req.Model = id
		_, err = local.ChatCompletion(t.Context(), req)
		assert.ErrorContains(t, err, "unsupported SubQ")
	}
}

// TestLiveSubQCatalog is deliberately limited to model discovery. Bypass
// offline fallback so a service outage cannot be mistaken for a passing probe.
func TestLiveSubQCatalog(t *testing.T) {
	if os.Getenv("SUBQ_LIVE") != "1" {
		t.Skip("set SUBQ_LIVE=1 to opt into authenticated SubQ discovery")
	}
	key := os.Getenv("PACKETCODE_SUBQ_API_KEY")
	if key == "" {
		t.Fatal("PACKETCODE_SUBQ_API_KEY is required for live discovery")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	models, err := New(key).client.ListModels(ctx)
	require.NoError(t, err)
	for _, m := range models {
		if IsChatModel(m.ID) {
			return
		}
	}
	t.Fatal("authenticated catalog contains no supported Savant model")
}

func TestDiscoveryAndValidation(t *testing.T) {
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Empty(t, r.URL.RawQuery)
		switch r.Header.Get("Authorization") {
		case "Bearer " + testKey:
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"subq-snap-1.3"},{"id":"subq-savant-latest"},{"id":"subq-savant-1.5","name":"untrusted"},{"id":"subq-savant-1.4"},{"id":"subq-savant-1.5"},{"id":"subq-preview"},{"id":"other"}]}`)
		case "Bearer candidate":
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			http.Error(w, `{"error":{"message":"rejected invalid-candidate\u001b[2J"}}`, http.StatusUnauthorized)
		}
	})
	require.NoError(t, p.ValidateKey(t.Context(), "candidate"))
	err := p.ValidateKey(t.Context(), "invalid-candidate")
	require.ErrorContains(t, err, "401")
	assert.NotContains(t, err.Error(), "invalid-candidate")
	assert.NotContains(t, err.Error(), "\x1b")
	ms, err := p.ListModels(t.Context())
	require.NoError(t, err)
	require.Equal(t, []provider.Model{model("subq-savant-1.5"), model("subq-savant-1.4"), model(LatestModel)}, ms)
	assert.Equal(t, "SubQ Savant 1.5", ms[0].DisplayName)
	assert.Equal(t, "SubQ Savant 1.4", ms[1].DisplayName)
	assert.False(t, ms[0].Catalog.Fallback)
	assert.Equal(t, 0.10, ms[0].InputPer1M)
	assert.Equal(t, 0.50, ms[0].OutputPer1M)
}

func TestCatalogWithOnlySavant14(t *testing.T) {
	p := mock(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"subq-savant-1.4"}]}`)
	})
	ms, err := p.ListModels(t.Context())
	require.NoError(t, err)
	require.Equal(t, []provider.Model{model("subq-savant-1.4")}, ms)
	require.Empty(t, p.ModelNotices(DefaultModel))
}

func TestCatalogFailures(t *testing.T) {
	for _, tt := range []struct {
		status        int
		body, wantErr string
	}{
		{401, "unauthorized", "401"}, {403, "forbidden", "403"}, {502, "gateway", ""}, {429, "busy", ""}, {200, "{", ""},
		{200, `{"data":[]}`, ""}, {200, `{}`, ""}, {200, `{"data":[{"id":"subq-snap-latest"}]}`, "no supported"},
	} {
		t.Run(fmt.Sprint(tt.status, tt.wantErr), func(t *testing.T) {
			p := mock(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			ms, err := p.ListModels(t.Context())
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Empty(t, ms)
				assert.Empty(t, p.ModelNotices(DefaultModel))
			} else {
				require.NoError(t, err)
				require.Len(t, ms, 1)
				assert.Equal(t, DefaultModel, ms[0].ID)
				assert.True(t, ms[0].Catalog.Fallback)
				require.Len(t, p.ModelNotices(DefaultModel), 1)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = p.ListModels(ctx)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// A failed catalog request falls back to the pinned model, but the reason is
// kept as a notice instead of looking like a one-model catalog.
func TestCatalogFailureNotice(t *testing.T) {
	var count atomic.Int32
	p := mock(t, func(w http.ResponseWriter, _ *http.Request) {
		switch count.Add(1) {
		case 1:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"message":"catalog down `+testKey+`"}}`)
		case 2:
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			_, _ = io.WriteString(w, `{"data":[{"id":"subq-savant-1.5"}]}`)
		}
	})
	require.Empty(t, p.ModelNotices(DefaultModel))
	ms, err := p.ListModels(t.Context())
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, DefaultModel, ms[0].ID)
	notices := p.ModelNotices(DefaultModel)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "502")
	assert.Contains(t, notices[0], DefaultModel)
	assert.NotContains(t, notices[0], testKey)
	assert.Empty(t, p.ModelNotices("subq-snap-1.3"))

	ms, err = p.ListModels(t.Context())
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, DefaultModel, ms[0].ID)
	notices = p.ModelNotices("subq-savant-1.4")
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "empty")
	assert.NotContains(t, notices[0], "502")
	assert.NotContains(t, notices[0], "using "+DefaultModel)

	ms, err = p.ListModels(t.Context())
	require.NoError(t, err)
	require.Equal(t, []provider.Model{model(Savant15)}, ms)
	assert.Empty(t, p.ModelNotices(DefaultModel))
	assert.Empty(t, p.ModelNotices("subq-savant-1.4"))
}

func TestLateEmptyCatalogCannotUndoRefresh(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `{"data":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"subq-savant-1.5"}]}`)
	})
	reg := provider.NewRegistry()
	reg.Register(p)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := reg.RefreshModels(ctx, Slug)
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := reg.RefreshModels(ctx, Slug)
	close(release)
	require.NoError(t, err)
	require.NoError(t, <-done)
	ms, ok := reg.CachedModels(Slug)
	require.True(t, ok)
	require.Equal(t, []provider.Model{model(Savant15)}, ms)
	require.Empty(t, p.ModelNotices(Savant15))
}

func TestSavant15StreamAndReceipt(t *testing.T) {
	fixture, err := os.ReadFile("testdata/savant.sse")
	require.NoError(t, err)
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		var body map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "subq-savant-1.5", body["model"])
		assert.Equal(t, "max", body["reasoning_effort"])
		assert.Equal(t, true, body["stream"])
		assert.NotEmpty(t, body["tools"])
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(fixture)
	})
	req := request()
	req.Model = Savant15
	req.Tools = []provider.ToolDefinition{{Name: "read_file"}}
	require.NoError(t, p.SetReasoningEffort(req.Model, "max"))
	events := collect(t, p, req)
	last := events[len(events)-1]
	require.Equal(t, provider.EventDone, last.Type)
	require.NotNil(t, last.Usage)
	q := provider.QuoteUsage(p, req.Model, *last.Usage)
	require.True(t, q.Known)
	require.InDelta(t, 0.130008, q.USD, 1e-12)
}

func TestGenerationOptionsReplay(t *testing.T) {
	fixture, err := os.ReadFile("testdata/savant.sse")
	require.NoError(t, err)
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "max", body["reasoning_effort"])
		assert.Equal(t, float64(32768), body["max_tokens"])
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(fixture)
	})
	req := request()
	req.MaxTokens, req.ReasoningEffort = 32768, "max"
	require.NotEmpty(t, collect(t, p, req))
	require.Equal(t, "high", p.ReasoningEffort(req.Model))
	req.ReasoningEffort = "unsupported"
	_, err = p.ChatCompletion(t.Context(), req)
	require.ErrorContains(t, err, "unsupported")
}

func TestStreamingEffortCacheAndAccounting(t *testing.T) {
	fixture, err := os.ReadFile("testdata/savant.sse")
	require.NoError(t, err)
	bodies := make(chan map[string]any, 5)
	p := mock(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer "+testKey, r.Header.Get("Authorization"))
		assert.Equal(t, "text/event-stream", r.Header.Get("Accept"))
		var body map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		bodies <- body
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(fixture)
	})
	req := request()
	req.SugarCache = &provider.SugarCacheMetadata{ConversationID: "other-private-session"}
	var key string
	for i, effort := range []string{"high", "low", "max", "default", "auto"} {
		if i != 0 {
			require.NoError(t, p.SetReasoningEffort(req.Model, effort))
		}
		if i == 3 {
			req.SessionID = "different"
		}
		if i == 4 {
			req.SessionID = ""
		}
		events := collect(t, p, req)
		body := <-bodies
		assert.Equal(t, req.Model, body["model"])
		assert.Equal(t, true, body["stream"])
		assert.Equal(t, map[string]any{"include_usage": true}, body["stream_options"])
		for _, field := range []string{"temperature", "reasoning", "max_completion_tokens", "max_tokens", "sugar_cache", "metadata", "SessionID"} {
			assert.NotContains(t, body, field)
		}
		if i >= 3 {
			effort = "high"
		}
		assert.Equal(t, effort, body["reasoning_effort"])
		switch i {
		case 0:
			key = body["prompt_cache_key"].(string)
			assert.Len(t, key, 64)
			assert.NotContains(t, key, req.SessionID)
		case 3:
			assert.NotEqual(t, key, body["prompt_cache_key"])
		case 4:
			assert.NotContains(t, body, "prompt_cache_key")
		default:
			assert.Equal(t, key, body["prompt_cache_key"])
		}
		require.Len(t, events, 4)
		assert.Equal(t, provider.EventReasoningDelta, events[0].Type)
		assert.Equal(t, provider.EventTextDelta, events[1].Type)
		assert.Equal(t, "hello", events[1].TextDelta+events[2].TextDelta)
		assert.Equal(t, provider.EventDone, events[3].Type)
		assert.Equal(t, &provider.Usage{InputTokens: 3_999_980, CacheReadInputTokens: 3_000_000, OutputTokens: 20, ReasoningTokens: 15}, events[3].Usage)
	}
	for _, invalid := range []string{"none", "medium", "ultra", "xhigh"} {
		require.Error(t, p.SetReasoningEffort(DefaultModel, invalid))
		assert.Equal(t, "high", p.ReasoningEffort(DefaultModel))
	}
}

func TestInterleavedParallelToolCalls(t *testing.T) {
	p := mock(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"Checking both","tool_calls":[{"index":1,"id":"b","function":{"name":"second","arguments":"{"}},{"index":0,"id":"a","function":{"name":"first","arguments":"{"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\":1}"}},{"index":1,"function":{"arguments":"\"x\":2}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
	})
	req := request()
	req.Tools = []provider.ToolDefinition{{Name: "first"}, {Name: "second"}}
	events := collect(t, p, req)
	ids, args := map[int]string{}, map[int]string{}
	ends := 0
	for _, e := range events {
		switch e.Type {
		case provider.EventToolCallStart:
			ids[e.ToolCall.Index] = e.ToolCall.ID
		case provider.EventToolCallDelta:
			args[e.ToolCall.Index] += e.ToolCall.ArgumentsDelta
		case provider.EventToolCallEnd:
			ends++
		}
	}
	assert.Equal(t, "Checking both", events[0].TextDelta)
	assert.Equal(t, map[int]string{0: "a", 1: "b"}, ids)
	assert.Equal(t, map[int]string{0: `{"x":1}`, 1: `{"x":2}`}, args)
	assert.Equal(t, 2, ends)
	assert.Equal(t, provider.EventDone, events[len(events)-1].Type)
	assert.Nil(t, events[len(events)-1].Usage)
}

func TestBrokenStreams(t *testing.T) {
	for _, tt := range []struct{ name, frames, want string }{
		{"eof", "", "[DONE]"},
		{"usage without done", `{"choices":[{"delta":{"content":"a"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4}}`, "[DONE]"},
		{"malformed", `{not json`, "parse SSE"},
		{"missing tool id", `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{}"}}]}}]}`, "invalid tool"},
		{"wrong choice", `{"choices":[{"index":1,"delta":{"content":"wrong"}}]}`, "invalid"},
		{"missing tool finish", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{}"}}]}}]}` + "\n\ndata: [DONE]", "incomplete tool"},
		{"unexpected", `{"unrelated":true}`, "invalid"},
		{"error", `{"error":{"message":"` + testKey + `"}}`, "failed"},
		{"bad usage", `{"choices":[],"usage":{"prompt_tokens":1,"prompt_tokens_details":{"cached_tokens":2}}}`, "invalid token"},
		{"empty", "[DONE]", "without an answer"},
		{"length", `{"choices":[{"delta":{"content":null},"finish_reason":"length"}],"usage":{"prompt_tokens":40,"completion_tokens":12}}` + "\n\ndata: [DONE]", "length"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := mock(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.frames != "" {
					_, _ = fmt.Fprint(w, "data: "+tt.frames+"\n\n")
				}
			})
			evs := collect(t, p, request())
			for _, e := range evs {
				require.NotEqual(t, provider.EventDone, e.Type)
			}
			e := evs[len(evs)-1]
			require.Equal(t, provider.EventError, e.Type)
			require.ErrorContains(t, e.Error, tt.want)
			assert.NotContains(t, e.Error.Error(), testKey)
			if tt.name == "length" {
				require.NotNil(t, e.Usage)
				assert.Equal(t, 12, e.Usage.OutputTokens)
			}
		})
	}
}

func TestHTTPFailuresAndRetries(t *testing.T) {
	prev := provider.ConfiguredRetry()
	defer provider.SetConfiguredRetry(prev)
	provider.SetConfiguredRetry(provider.RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
	for _, code := range []int{400, 401, 403, 429, 504} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var calls atomic.Int32
			p := mock(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(code)
				_, _ = fmt.Fprintf(w, `{"error":{"message":"context_length_exceeded %s"}}`, r.Header.Get("Authorization"))
			})
			_, err := p.ChatCompletion(t.Context(), request())
			require.ErrorContains(t, err, fmt.Sprint(code))
			assert.NotContains(t, err.Error(), testKey)
			want := int32(1)
			if code == 429 {
				want = 2
			}
			assert.Equal(t, want, calls.Load())
		})
	}
}

func TestCancellationAndStalls(t *testing.T) {
	prev := provider.ConfiguredStallTimeout()
	defer provider.SetConfiguredStallTimeout(prev)
	for _, tt := range []struct {
		name            string
		headers, cancel bool
	}{
		{"midstream cancel", true, true}, {"midstream stall", true, false}, {"before headers", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			provider.SetConfiguredStallTimeout(400 * time.Millisecond)
			if tt.cancel {
				provider.SetConfiguredStallTimeout(8 * time.Second)
			}
			closed := make(chan struct{})
			p := mock(t, func(w http.ResponseWriter, r *http.Request) {
				defer close(closed)
				_, _ = io.Copy(io.Discard, r.Body)
				if tt.headers {
					_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
				case <-time.After(6 * time.Second):
					t.Error("connection left open")
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ch, err := p.ChatCompletion(ctx, request())
			if tt.headers {
				require.NoError(t, err)
				require.Equal(t, provider.EventTextDelta, (<-ch).Type)
				if tt.cancel {
					cancel()
				}
				event := <-ch
				require.Equal(t, provider.EventError, event.Type)
				err = event.Error
				_, open := <-ch
				assert.False(t, open)
			}
			if tt.cancel {
				assert.ErrorIs(t, err, context.Canceled)
			} else {
				assert.ErrorContains(t, err, "stalled")
			}
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("server did not see cancellation")
			}
		})
	}
}
