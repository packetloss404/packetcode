package minimax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestProvider_Identity(t *testing.T) {
	p := New("k")
	assert.Equal(t, "minimax", p.Slug())
	assert.Equal(t, "MiniMax", p.Name())
}

func TestReasoningOriginRequiresSupportedModelAndEndpoint(t *testing.T) {
	p := New("fixture")
	require.NotEmpty(t, p.ReasoningOrigin(DefaultModel))
	require.NotEmpty(t, p.ReasoningOrigin("MiniMax-M2.7-highspeed"))
	require.NotEqual(t, p.ReasoningOrigin(DefaultModel), p.ReasoningOrigin("MiniMax-M2.7-highspeed"))
	for _, model := range []string{"", "MiniMax-Text-01", "MiniMax-M3-unknown", "abab6.5s-chat"} {
		require.Empty(t, p.ReasoningOrigin(model), model)
	}
	require.Empty(t, NewWithBaseURL("", "fixture").ReasoningOrigin(DefaultModel))
}

func TestMiniMaxTieredCacheReceipt(t *testing.T) {
	// Synthetic OpenAI-style frames following MiniMax's cache field guide.
	// https://platform.minimax.io/docs/api-reference/text-prompt-caching
	// https://platform.minimax.io/docs/pricing/overview
	body, err := os.ReadFile("testdata/usage.sse")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	p := NewWithBaseURL(srv.URL, "fixture")
	stream, err := p.ChatCompletion(t.Context(), provider.ChatRequest{Model: DefaultModel, Stream: true, Messages: []provider.Message{{Role: provider.RoleUser, Content: "test"}}})
	require.NoError(t, err)
	var receipts []provider.Usage
	for event := range stream {
		require.NoError(t, event.Error)
		if event.Usage != nil {
			receipts = append(receipts, *event.Usage)
		}
	}
	require.Equal(t, []provider.Usage{{InputTokens: 512001, OutputTokens: 1000, CacheReadInputTokens: 512000}}, receipts)
	usage := receipts[0]
	q := provider.QuoteUsage(p, DefaultModel, usage)
	require.Equal(t, 512000, q.AboveTokens)
	require.Equal(t, "long context", q.Tier)
	require.Equal(t, "models.dev/snapshot", q.Source)
	require.InDelta(t, (0.6+512000*0.12+1000*2.4)/1e6, q.USD, 1e-12)
	usage.InputTokens--
	q = provider.QuoteUsage(p, DefaultModel, usage)
	require.Equal(t, "standard", q.Tier)
	require.InDelta(t, (512000*0.06+1000*1.2)/1e6, q.USD, 1e-12)
	for _, n := range []int{200001, 300000, 511999} {
		q = provider.QuoteUsage(p, DefaultModel, provider.Usage{InputTokens: n, OutputTokens: 50000})
		require.Equal(t, "standard", q.Tier)
		require.Equal(t, 0.30, q.InputPer1M)
	}
	r, w := provider.CacheMultipliersFor(p, DefaultModel)
	require.InDelta(t, 0.2, r, 1e-12)
	require.Equal(t, 1.0, w)
}

func TestProvider_PricingFallback(t *testing.T) {
	p := New("")
	in, out := p.Pricing(DefaultModel)
	assert.Equal(t, 0.30, in)
	assert.Equal(t, 1.20, out)
	assert.Equal(t, 1_000_000, p.ContextWindow(DefaultModel))
	assert.True(t, p.SupportsTools(DefaultModel))

	in, out = p.Pricing("totally-unknown")
	assert.Zero(t, in)
	assert.Zero(t, out)
}

func TestProvider_ListModels_FallbackOnEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer server.Close()

	p := NewWithBaseURL(server.URL, "k")
	models, err := p.ListModels(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, models, "should fall back to curated list when upstream is empty")
	assert.Equal(t, DefaultModel, models[0].ID)
}

func TestProvider_ListModels_FallbackOnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	p := NewWithBaseURL(server.URL, "k")
	models, err := p.ListModels(context.Background())
	require.NoError(t, err, "fallback should suppress upstream errors")
	assert.NotEmpty(t, models)
}

func TestProvider_ListModels_PassesThroughUpstream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"MiniMax-M2.7"},{"id":"MiniMax-M3"},{"id":"abab6.5s-chat"}]}`))
	}))
	defer server.Close()

	p := NewWithBaseURL(server.URL, "k")
	models, err := p.ListModels(context.Background())
	require.NoError(t, err)
	require.Len(t, models, 3)
	assert.Equal(t, DefaultModel, models[0].ID)
	assert.Equal(t, 1_000_000, models[0].ContextWindow)
	assert.True(t, models[0].SupportsTools)
	assert.False(t, models[2].SupportsTools)
	for _, m := range models {
		in, out := p.Pricing(m.ID)
		assert.Equal(t, in, m.InputPer1M)
		assert.Equal(t, out, m.OutputPer1M)
		assert.Equal(t, p.ContextWindow(m.ID), m.ContextWindow)
		assert.Equal(t, p.SupportsTools(m.ID), m.SupportsTools)
	}
}
