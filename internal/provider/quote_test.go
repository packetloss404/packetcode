package provider_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/codex"
	"github.com/packetcode/packetcode/internal/provider/custom"
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/provider/ollama"
	"github.com/packetcode/packetcode/internal/provider/sugar"
)

func TestQuoteSourceIsAdapterSpecific(t *testing.T) {
	u := provider.Usage{InputTokens: 600000, OutputTokens: 100}
	id := minimax.DefaultModel
	for _, tc := range []struct {
		p      provider.Provider
		source string
		known  bool
	}{
		{&codex.Provider{}, "subscription", false},
		{&sugar.Provider{}, "service", false},
		{&ollama.Provider{}, "local", true},
		{minimax.New(""), "models.dev/snapshot", true},
	} {
		q := provider.QuoteUsage(tc.p, id, u)
		require.Equal(t, tc.source, q.Source)
		require.Equal(t, tc.known, q.Known)

		cfg := custom.Config{Slug: tc.p.Slug(), BaseURL: "https://gateway.invalid", DefaultModel: id}
		unpriced := provider.QuoteUsage(custom.NewOpenAICompatible(cfg), id, u)
		require.Equal(t, provider.Quote{Source: "unknown"}, unpriced, cfg.Slug)

		cfg.Models = []custom.ModelConfig{{ID: id, InputPer1M: 1, OutputPer1M: 2}}
		priced := provider.QuoteUsage(custom.NewOpenAICompatible(cfg), id, u)
		require.True(t, priced.Known)
		require.Equal(t, "config", priced.Source)
		require.Equal(t, "standard", priced.Tier)
		require.InDelta(t, 0.6002, priced.USD, 1e-12)
	}
}

func TestQuotePartialConfiguredRates(t *testing.T) {
	p := custom.NewOpenAICompatible(custom.Config{
		Slug: "gateway", BaseURL: "https://gateway.invalid",
		Models: []custom.ModelConfig{
			{ID: "input", InputPer1M: 3},
			{ID: "output", OutputPer1M: 7},
			{ID: "invalid", InputPer1M: math.NaN(), OutputPer1M: 7},
			{ID: "infinite", InputPer1M: 1, OutputPer1M: math.Inf(1)},
		},
	})
	for _, tc := range []struct {
		id            string
		input, output int
		known         bool
		usd           float64
	}{
		{"input", 1000, 2000, false, .003},
		{"input", 1000, 0, true, .003},
		{"output", 1000, 2000, false, .014},
		{"output", 0, 2000, true, .014},
		{"invalid", 1000, 100, false, 0},
		{"infinite", 1000, 0, false, 0},
	} {
		q := provider.QuoteUsage(p, tc.id, provider.Usage{InputTokens: tc.input, OutputTokens: tc.output})
		require.Equal(t, tc.known, q.Known, tc.id)
		require.InDelta(t, tc.usd, q.USD, 1e-12)
	}
}

func TestQuoteRejectsMalformedReceipts(t *testing.T) {
	p := minimax.New("")
	for _, u := range []provider.Usage{
		{InputTokens: -1},
		{OutputTokens: -1},
		{ReasoningTokens: -1},
		{CacheReadInputTokens: -1},
		{CacheCreationInputTokens: -1},
		{OutputTokens: 1, ReasoningTokens: 2},
		{InputTokens: 100, CacheReadInputTokens: 101},
		{InputTokens: 100, CacheReadInputTokens: 80, CacheCreationInputTokens: 21},
		{InputTokens: math.MaxInt, CacheReadInputTokens: math.MaxInt, CacheCreationInputTokens: 1},
	} {
		require.False(t, u.Valid())
		require.Equal(t, provider.Quote{Source: "unknown"}, provider.QuoteUsage(p, minimax.DefaultModel, u))
	}
	require.True(t, provider.Usage{InputTokens: 100, CacheReadInputTokens: 80, CacheCreationInputTokens: 20, OutputTokens: 42, ReasoningTokens: 42}.Valid())
}
