package responses

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/deepseek"
	"github.com/packetcode/packetcode/internal/provider/subq"
)

func TestGuardIncomplete(t *testing.T) {
	for _, label := range []string{"response.incomplete", "response.completed"} {
		t.Run(label, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `data: {"type":%q,"response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":80,"output_tokens":20}}}`+"\n\n", label)
			}))
			defer srv.Close()
			c := NewClient(srv.URL, &fakeAuth{access: "fake-reviews"})
			events, err := c.ChatCompletion(t.Context(), provider.ChatRequest{Model: "fake"})
			require.NoError(t, err)
			ev, ok := <-events
			require.True(t, ok)
			require.Equal(t, provider.EventError, ev.Type)
			require.ErrorContains(t, ev.Error, "max_output_tokens")
			require.Equal(t, &provider.Usage{InputTokens: 80, OutputTokens: 20}, ev.Usage)
			_, ok = <-events
			require.False(t, ok)
		})
	}
}

func TestGuardRequestReplay(t *testing.T) {
	old := provider.ConfiguredRetry()
	defer provider.SetConfiguredRetry(old)
	provider.SetConfiguredRetry(provider.RetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond})
	for _, kind := range []string{"codex-transport", "openai-responses", "deepseek", "subq"} {
		t.Run(kind, func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				length, err := io.Copy(io.Discard, r.Body)
				if err != nil || length == 0 || length != r.ContentLength || r.Method != "POST" {
					t.Errorf("unexpected request length")
					return
				}
				posts.Add(1)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
			}))
			var client interface {
				ChatCompletion(context.Context, provider.ChatRequest) (<-chan provider.StreamEvent, error)
			}
			model := "fixture"
			switch kind {
			case "codex-transport":
				client = NewClient(srv.URL, &fakeAuth{access: "synthetic-key"})
			case "openai-responses":
				client = NewAPIKeyClient(srv.URL, "synthetic-key")
			case "deepseek":
				client = deepseek.NewWithBaseURL(srv.URL, "synthetic-key")
			case "subq":
				client = subq.NewWithBaseURL(srv.URL, "synthetic-key")
				model = subq.DefaultModel
			}
			_, err := client.ChatCompletion(t.Context(), provider.ChatRequest{Model: model, Messages: []provider.Message{{Role: provider.RoleUser, Content: "check"}}})
			srv.Close()
			require.Error(t, err)
			require.EqualValues(t, 1, posts.Load(), kind)
		})
	}
}
