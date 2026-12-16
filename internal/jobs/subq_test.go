package jobs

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
)

func TestSubQJobUsesSavantInsteadOfUnrelatedActiveModel(t *testing.T) {
	mgr, _ := newTestManager(t, &scriptedProvider{})
	mgr.cfg.Registry.Register(subq.New(""))
	binding, problem := mgr.resolveProviderModel(SpawnRequest{Provider: "subq"})
	require.Nil(t, problem)
	assert.Equal(t, subq.DefaultModel, binding.model)
	_, problem = mgr.resolveProviderModel(SpawnRequest{Provider: "subq", Model: "subq-snap-1.3"})
	require.NotNil(t, problem)
	assert.Equal(t, "unknown_model", problem.Code)
}

func TestSubQJobBudgetAndReceipts(t *testing.T) {
	for _, mode := range []string{"unknown", "fallback", "malformed", "normal"} {
		t.Run(mode, func(t *testing.T) {
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
					return
				}
				n := posts.Add(1)
				if mode == "fallback" && n == 1 {
					w.WriteHeader(400)
					_, _ = io.WriteString(w, `{"error":{"code":"unsupported_parameter","param":"stream_options"}}`)
					return
				}
				if n > 1 && (n > 2 || mode != "fallback" || b["stream_options"] != nil) {
					t.Error("unexpected retry")
					w.WriteHeader(400)
					return
				}
				delta := `{"tool_calls":[{"index":0,"id":"id","function":{"name":"read_file","arguments":"{}"}}]}`
				finish := "tool_calls"
				if mode == "normal" {
					delta = `{"content":"answer"}`
					finish = "stop"
				}
				if mode == "malformed" {
					delta = `{"tool_calls":[{"index":0,"id":"id","function":{"name":"read_file","arguments":"{"}}]}`
				}
				_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s,\"finish_reason\":%q}]}\n\n", delta, finish)
				if mode == "normal" || mode == "malformed" {
					_, _ = io.WriteString(w, `data: {"usage":{"prompt_tokens":40,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10},"completion_tokens_details":{"reasoning_tokens":12}}}`+"\n\n")
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			p := subq.NewWithBaseURL(srv.URL, "synthetic")
			mgr, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) {
				c.Registry.Register(p)
				c.Registry.SetCachedModels(subq.Slug, []provider.Model{{ID: subq.DefaultModel}})
				c.TokenBudget = 1
				c.Tools = makeMainRegistry(t, c.Root)
				c.PricingFor = func(_, model string) (float64, float64) { return p.Pricing(model) }
				c.CacheRatesFor = func(_, model string) (float64, float64) { return p.CacheMultipliers(model) }
			})
			snap, problem := mgr.Spawn(SpawnRequest{Provider: subq.Slug, Model: subq.DefaultModel, Prompt: "read"})
			require.Nil(t, problem)
			want := StateFailed
			if mode == "normal" {
				want = StateCompleted
			}
			waitTerminal(t, mgr, snap.ID, want)
			result, ok := mgr.WaitForJobContext(t.Context(), snap.ID)
			require.True(t, ok)
			n := 1
			if mode == "fallback" {
				n = 2
			}
			require.EqualValues(t, n, posts.Load())
			cur, err := session.NewManager(mgr.cfg.SessionsDir).Load(result.SessionID)
			require.NoError(t, err)
			if mode == "normal" || mode == "malformed" {
				require.Equal(t, 40, result.InputTokens)
				require.Equal(t, 20, result.OutputTokens)
				require.Equal(t, 10, cur.TokenUsage.TotalCacheRead)
				require.InDelta(t, 0.00001310, result.CostUSD, 1e-12)
				require.InDelta(t, cur.Cost.TotalUSD, result.CostUSD, 1e-12)
			} else {
				require.Contains(t, result.Error, "usage unconfirmed")
				require.Equal(t, 1, cur.TokenUsage.UnconfirmedRequests)
				require.Zero(t, result.CostUSD)
				require.Zero(t, result.InputTokens)
			}
			if mode != "normal" {
				require.Len(t, cur.Messages, 1)
			}
		})
	}
}
