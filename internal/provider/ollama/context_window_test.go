package ollama

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestProvider_ContextWindowEffectiveLimit(t *testing.T) {
	const model = "qwen3-coder:30b"
	tests := []struct {
		name       string
		configured int
		modelMax   int
		want       int
	}{
		{"configured 64K on 256K model", 65536, 262144, 65536},
		{"configured window capped to model", 65536, 32768, 32768},
		{"explicit window above automatic ceiling", 262144, 524288, 262144},
		{"automatic ceiling on large model", 0, 262144, 131072},
		{"automatic window capped to model", 0, 32768, 32768},
		{"configured window before discovery", 65536, 0, 65536},
		{"automatic window before discovery", 0, 0, 0},
		{"negative configuration uses automatic ceiling", -1, 262144, 131072},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewWithOptions("", Options{NumCtx: tt.configured})
			if tt.modelMax > 0 {
				p.metaCache[model] = modelMeta{contextLength: tt.modelMax}
			}
			if got := p.ContextWindow(model); got != tt.want {
				t.Fatalf("ContextWindow = %d, want %d", got, tt.want)
			}
		})
	}
}

type contextWindowTransport func(*http.Request) (*http.Response, error)

func (f contextWindowTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestProvider_ContextWindowMatchesCatalogAndRequest(t *testing.T) {
	const model = "qwen3-coder:30b"
	tests := []struct {
		name       string
		configured int
		modelMax   int
		want       int
	}{
		{"configured 64K", 65536, 262144, 65536},
		{"smaller model", 65536, 32768, 32768},
		{"automatic ceiling", 0, 262144, 131072},
		{"explicit larger window", 262144, 524288, 262144},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewWithOptions("", Options{NumCtx: tt.configured})
			var sentContext int
			p.httpClient.Transport = contextWindowTransport(func(r *http.Request) (*http.Response, error) {
				var body string
				switch r.URL.Path {
				case "/api/tags":
					body = `{"models":[{"name":"qwen3-coder:30b"}]}`
				case "/api/show":
					body = fmt.Sprintf(`{"capabilities":["tools"],"model_info":{"qwen3.context_length":%d}}`, tt.modelMax)
				case "/api/chat":
					var request chatRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						return nil, err
					}
					if request.Options == nil {
						t.Fatal("chat request omitted context options")
					}
					sentContext = request.Options.NumCtx
					body = "{\"done\":true,\"done_reason\":\"stop\"}\n"
				default:
					return nil, fmt.Errorf("unexpected Ollama path %s", r.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			models, err := p.ListModels(context.Background())
			if err != nil || len(models) != 1 {
				t.Fatalf("ListModels = %+v, %v", models, err)
			}
			if got := models[0].ContextWindow; got != tt.want {
				t.Fatalf("catalog context = %d, want %d", got, tt.want)
			}
			if got := p.ContextWindow(model); got != tt.want {
				t.Fatalf("reported context = %d, want %d", got, tt.want)
			}
			if got := p.cachedContextLength(model); got != tt.modelMax {
				t.Fatalf("trained context metadata changed to %d, want %d", got, tt.modelMax)
			}

			// A large prompt exercises the final auto-sizing bucket. Fixed
			// configurations must retain their exact configured/model cap.
			stream, err := p.ChatCompletion(context.Background(), provider.ChatRequest{
				Model: model,
				Messages: []provider.Message{{Role: provider.RoleUser,
					Content: strings.Repeat("x", 4*150000)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			for event := range stream {
				if event.Type == provider.EventError {
					t.Fatal(event.Error)
				}
			}
			if sentContext != tt.want {
				t.Fatalf("wire num_ctx = %d, want catalog/reported limit %d", sentContext, tt.want)
			}
		})
	}
}
