package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestFirstRequestModelPreparation(t *testing.T) {
	for _, mode := range []string{"limited", "unavailable", "missing", "with-tools"} {
		t.Run(mode, func(t *testing.T) {
			var gets, posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					gets.Add(1)
					assert.Empty(t, r.Header.Get("Authorization"))
					assert.Equal(t, "GET", r.Method)
					switch mode {
					case "unavailable":
						w.WriteHeader(503)
					case "missing":
						fmt.Fprint(w, `{"data":[]}`)
					case "limited":
						fmt.Fprint(w, `{"data":[{"id":"model","context_length":4096,"supported_parameters":["temperature"]}]}`)
					default:
						fmt.Fprint(w, `{"data":[{"id":"model","context_length":4096,"supported_parameters":["tools"]}]}`)
					}
					return
				}
				assert.Equal(t, int32(1), gets.Load())
				assert.Equal(t, "/chat/completions", r.URL.Path)
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				_, tools := body["tools"]
				assert.Equal(t, mode == "with-tools", tools)
				posts.Add(1)
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()
			p := NewWithBaseURL(srv.URL, "private")
			require.True(t, p.NeedsModelPreparation())
			req := provider.ChatRequest{Model: "model", Messages: []provider.Message{{Role: provider.RoleUser, Content: "prompt"}}, Tools: []provider.ToolDefinition{{Name: "lookup", Parameters: json.RawMessage(`{}`)}}}
			for range 2 {
				stream, err := p.ChatCompletion(t.Context(), req)
				require.NoError(t, err)
				for ev := range stream {
					require.NoError(t, ev.Error)
				}
			}
			require.Equal(t, int32(1), gets.Load())
			require.Equal(t, int32(2), posts.Load())
			require.False(t, p.NeedsModelPreparation())
			require.Equal(t, mode == "with-tools", p.SupportsTools("model"))
			if mode == "limited" || mode == "with-tools" {
				require.Equal(t, 4096, p.ContextWindow("model"))
			} else {
				require.False(t, p.CachedModel("model").Catalog.ContextReported)
			}
		})
	}
}

func TestConcurrentPreparationCoalescesAndRespectsCancellation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"data":[{"id":"model","context_length":4096}]}`)
	}))
	defer srv.Close()
	p := NewWithBaseURL(srv.URL, "fixture")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := p.ChatCompletion(ctx, provider.ChatRequest{Model: "model"})
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, calls.Load())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { p.PrepareModel(t.Context(), "model") })
	}
	wg.Wait()
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, 4096, p.ContextWindow("model"))
	require.True(t, p.CachedModel("model").Catalog.ContextReported)
	require.False(t, p.CachedModel("model").Catalog.ToolsReported)
	require.False(t, p.SupportsTools("model"))
}

func TestCancelledLookupCannotGrantToolsToOtherWaiters(t *testing.T) {
	entered := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer srv.Close()
	p := NewWithBaseURL(srv.URL, "fixture")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.PrepareModel(ctx, "model")
	}()
	<-entered
	cancel()
	<-done
	require.True(t, p.NeedsModelPreparation())
	require.False(t, p.SupportsTools("model"))
}
