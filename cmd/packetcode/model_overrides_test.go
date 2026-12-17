package main

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/minimax"
)

func TestCatalogOverrideIsScopedToNativeProvider(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg := config.Default()
	no := false
	override := config.ProviderModelConfig{ID: minimax.DefaultModel, ContextWindow: 900000, SupportsTools: &no, InputPer1M: 2, OutputPer1M: 4}
	pc := config.ProviderConfig{Models: []config.ProviderModelConfig{override}}
	cfg.Providers["minimax"] = pc
	p := providerFactoriesFromConfig(cfg)["minimax"]("test")
	require.Equal(t, 900000, p.ContextWindow(override.ID))
	require.False(t, p.SupportsTools(override.ID))
	q := provider.QuoteUsage(p, override.ID, provider.Usage{InputTokens: 600_000, OutputTokens: 1_000})
	require.Equal(t, "config", q.Source)
	require.Equal(t, 1.204, q.USD)
	require.True(t, minimax.New("test").SupportsTools(override.ID))
	require.Empty(t, providerConfigProblems(cfg))
	var report doctorReport
	doctorBuilder().AddProviderChecks(&report, cfg)
	assertDoctorCheck(t, report, "providers.catalog.metadata", doctorOK)
	for _, check := range report.Checks {
		require.NotEqual(t, "providers.minimax.custom_fields", check.ID)
	}
	cfg.Providers["codex"] = pc
	report = doctorReport{}
	doctorBuilder().AddProviderChecks(&report, cfg)
	require.Contains(t, assertDoctorCheck(t, report, "providers.codex.custom_fields", doctorFail).Detail, "models")
	delete(cfg.Providers, "codex")
	for _, bad := range []float64{0, -1, math.Inf(1), math.NaN()} {
		pc.Models[0].InputPer1M = bad
		require.NotEmpty(t, providerConfigProblems(cfg))
		report = doctorReport{}
		doctorBuilder().AddProviderChecks(&report, cfg)
		assertDoctorCheck(t, report, "providers.minimax.models", doctorWarn)
		p = providerFactoriesFromConfig(cfg)["minimax"]("test")
		in, _ := p.Pricing(override.ID)
		require.Equal(t, .30, in)
	}
}
