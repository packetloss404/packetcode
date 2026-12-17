package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Only real native adapters opt in. A slug alone must not change a
// gateway's own rates or send it to a public refresh endpoint.
type catalogStub struct {
	fakeProvider
	CatalogMetadata
}

func (p *catalogStub) Pricing(id string) (float64, float64) {
	return p.CatalogPricing(p.slug, id, 0, 0)
}

func TestCatalogSnapshot(t *testing.T) {
	c, err := parseCatalog(embeddedCatalog)
	require.NoError(t, err)
	require.Greater(t, c.count, 100)
	require.Contains(t, CatalogStatus(), snapshotDate)
	require.Contains(t, CatalogStatus(), strconv.Itoa(c.count))
	for _, slug := range []string{"anthropic", "gemini", "grok", "openai", "mistral", "deepseek", "minimax"} {
		require.True(t, HasCatalogMetadata(slug))
		require.NotEmpty(t, c.models[slug])
	}
	for _, slug := range []string{"codex", "sugar", "ollama", "custom", "openrouter", "subq"} {
		require.False(t, HasCatalogMetadata(slug))
	}
	p := &catalogStub{fakeProvider: fakeProvider{slug: "openai"}}
	standard := QuoteUsage(p, "gpt-5.6-sol", Usage{InputTokens: 272000})
	long := QuoteUsage(p, "gpt-5.6-sol", Usage{InputTokens: 272001})
	require.Equal(t, 5.0, standard.InputPer1M)
	require.Equal(t, 10.0, long.InputPer1M)
	require.Equal(t, 45.0, long.OutputPer1M)
	require.Equal(t, 272000, long.AboveTokens)
	p.slug = "anthropic"
	q := QuoteUsage(p, "claude-opus-4-8", Usage{InputTokens: 1000, CacheCreationInputTokens: 150, CacheReadInputTokens: 600, OutputTokens: 12, ReasoningTokens: 8})
	require.Equal(t, 6.25, q.CacheWritePer1M)
	require.Equal(t, 0.5, q.CacheReadPer1M)
	require.InDelta(t, (250*5+150*6.25+600*0.5+12*25)/1e6, q.USD, 1e-12)
}

// Review the whole embedded projection offline, not only a few flagship
// models. A refresh must update the documented counts and tier fixtures.
func TestEmbeddedCatalogBoundaries(t *testing.T) {
	require.NotNil(t, snapshot)
	require.Equal(t, 116, snapshot.count)
	tiers := 0
	for slug, models := range snapshot.models {
		p := &catalogStub{fakeProvider: fakeProvider{slug: slug}}
		for id, row := range models {
			require.Equal(t, row.Limit.Context, p.CatalogWindow(slug, id, 0, 0))
			require.Equal(t, *row.ToolCall, p.CatalogTools(slug, id, true))
			require.False(t, p.CatalogTools(slug, id, false))
			check := func(tokens, above int, want rateSet) {
				t.Helper()
				q := QuoteUsage(p, id, Usage{InputTokens: tokens, OutputTokens: 1})
				require.True(t, q.Known, "%s/%s", slug, id)
				require.Equal(t, "models.dev/snapshot", q.Source)
				require.Equal(t, above, q.AboveTokens)
				require.Equal(t, want.Input, q.InputPer1M)
				require.Equal(t, want.Output, q.OutputPer1M)
				if want.Read != nil {
					require.Equal(t, *want.Read, q.CacheReadPer1M)
				}
				if want.Write != nil {
					require.Equal(t, *want.Write, q.CacheWritePer1M)
				}
			}
			above, rates := 0, row.Cost.rateSet
			check(1, above, rates)
			for _, tier := range row.Cost.Tiers {
				tiers++
				require.Less(t, tier.Tier.Size, row.Limit.Context)
				check(tier.Tier.Size, above, rates)
				above, rates = tier.Tier.Size, tier.rateSet
				check(above+1, above, rates)
			}
		}
	}
	require.Equal(t, 36, tiers)
}

func TestCatalogOverridesAndIsolation(t *testing.T) {
	const model = "MiniMax-M3"
	p := &catalogStub{fakeProvider: fakeProvider{slug: "minimax"}}
	disable := false
	SetModelOverrides(p, []ModelOverride{{ID: model, InputPer1M: 3, OutputPer1M: 4, ContextWindow: 32768, SupportsTools: &disable}})
	disable = true
	require.False(t, p.CatalogTools("minimax", model, true))
	require.False(t, p.CatalogTools("minimax", model, false))
	require.Equal(t, 32768, p.CatalogWindow("minimax", model, 4096, 0))
	require.Equal(t, 2048, p.CatalogWindow("minimax", model, 4096, 2048))
	q := QuoteUsage(p, model, Usage{InputTokens: 600000, OutputTokens: 100})
	require.Equal(t, "config", q.Source)
	require.Equal(t, "standard", q.Tier)
	require.InDelta(t, 1.8004, q.USD, 1e-12)
	require.False(t, QuoteUsage(p, model+"-unknown", Usage{InputTokens: 3}).Known)
	other := &catalogStub{fakeProvider: fakeProvider{slug: "minimax"}}
	require.Equal(t, "models.dev/snapshot", QuoteUsage(other, model, Usage{}).Source)
	gateway := &fakeProvider{slug: "minimax"}
	SetModelOverrides(gateway, []ModelOverride{{ID: model, InputPer1M: 3, OutputPer1M: 4}})
	require.False(t, QuoteUsage(gateway, model, Usage{}).Known)
	r := NewRegistry()
	r.Register(p)
	r.Register(&fakeProvider{slug: "codex"})
	r.SetCachedModels("minimax", []Model{{ID: model}})
	r.SetCachedModels("codex", []Model{{ID: "example"}})
	r.InvalidateCatalogModels()
	_, ok := r.CachedModels("minimax")
	require.False(t, ok)
	_, ok = r.CachedModels("codex")
	require.True(t, ok)
}

func TestCatalogRefreshAndFailureRetention(t *testing.T) {
	previous := liveCatalog.Swap(nil)
	t.Cleanup(func() { liveCatalog.Store(previous) })
	p := &catalogStub{fakeProvider: fakeProvider{slug: "minimax"}}
	var root map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(embeddedCatalog, &root))
	// The context_over_200k alias alone is ambiguous. An explicit 512k
	// threshold wins, including at 200001. Do not inherit speculative IDs.
	root["minimax"] = json.RawMessage(`{"id":"minimax","models":{"MiniMax-M3":{"id":"MiniMax-M3","tool_call":false,"limit":{"context":700000},"modalities":{"input":["text"],"output":["text"]},"cost":{"input":4,"output":10,"cache_read":0.5,"context_over_200k":{"input":8,"output":20},"tiers":[{"input":8,"output":20,"cache_read":1,"tier":{"type":"context","size":512000}}]}}}}`)
	body, err := json.Marshal(root)
	require.NoError(t, err)
	var redirected atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Empty(t, r.URL.RawQuery)
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write(body)
		case "/bad":
			_, _ = w.Write(bytes.Replace(body, []byte(`"size":512000`), []byte(`"size":0`), 1))
		case "/secret":
			http.Error(w, "sensitive-body", http.StatusUnauthorized)
		case "/large":
			w.Header().Set("Content-Length", strconv.Itoa(maxCatalogBytes+10))
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		case "/other":
			redirected.Store(true)
		default:
			_, _ = w.Write([]byte(`{"minimax":{}}`))
		}
	}))
	defer server.Close()
	n, err := refreshCatalog(t.Context(), server.URL+"/ok")
	require.NoError(t, err)
	require.Positive(t, n)
	require.Contains(t, CatalogStatus(), "refreshed")
	require.Equal(t, 700000, p.CatalogWindow("minimax", "MiniMax-M3", 123, 0))
	require.False(t, p.CatalogTools("minimax", "MiniMax-M3", true))
	require.Equal(t, 4.0, QuoteUsage(p, "MiniMax-M3", Usage{InputTokens: 200001}).InputPer1M)
	require.Equal(t, 8.0, QuoteUsage(p, "MiniMax-M3", Usage{InputTokens: 512001}).InputPer1M)
	require.Equal(t, "models.dev/snapshot", QuoteUsage(p, "MiniMax-M2.5", Usage{}).Source)
	current := liveCatalog.Load()
	for _, path := range []string{"bad", "secret", "large", "redirect", "missing"} {
		_, err := refreshCatalog(t.Context(), server.URL+"/"+path)
		require.Error(t, err, path)
		require.NotContains(t, err.Error(), "sensitive-body")
		require.Same(t, current, liveCatalog.Load())
	}
	require.False(t, redirected.Load())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = refreshCatalog(ctx, server.URL+"/ok")
	require.ErrorIs(t, err, context.Canceled)
	require.Same(t, current, liveCatalog.Load())
	// Readers see one consistent set of rates as refresh publishes.
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 1000 {
			liveCatalog.Store(nil)
			liveCatalog.Store(current)
		}
	})
	for range 1000 {
		q := QuoteUsage(p, "MiniMax-M3", Usage{InputTokens: 512001})
		if q.Source == "models.dev/live" {
			assert.Equal(t, 8.0, q.InputPer1M)
			assert.Equal(t, 1.0, q.CacheReadPer1M)
		} else {
			assert.Equal(t, 0.6, q.InputPer1M)
			assert.Equal(t, 0.12, q.CacheReadPer1M)
		}
	}
	wg.Wait()
}
