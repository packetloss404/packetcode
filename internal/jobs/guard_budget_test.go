package jobs

import (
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

func TestGuardJobBudget(t *testing.T) {
	for _, kind := range []string{"deepseek", "subq"} {
		var posts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			if posts.Add(1) == 1 {
				_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"list_directory","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			} else {
				_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"completed"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}
		}))
		var p provider.Provider = deepseek.NewWithBaseURL(srv.URL, "fake-qa-key")
		model := deepseek.DefaultModel
		if kind == "subq" {
			p = subq.NewWithBaseURL(srv.URL, "fake-qa-key")
			model = subq.DefaultModel
		}
		mgr, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) {
			c.Registry.Register(p)
			c.Registry.SetCachedModels(kind, []provider.Model{{ID: model}})
			c.TokenBudget = 1
			c.Tools = makeMainRegistry(t, c.Root)
		})
		snap, problem := mgr.Spawn(SpawnRequest{Prompt: "list", Provider: kind, Model: model})
		require.Nil(t, problem)
		res, ok := mgr.WaitForJob(snap.ID, 5*time.Second)
		require.True(t, ok)
		srv.Close()
		require.EqualValues(t, 1, posts.Load())
		require.Equal(t, StateFailed, res.State)
		require.Contains(t, res.Error, "usage unconfirmed")
	}
}
