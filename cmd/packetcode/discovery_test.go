package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/acp"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/discover"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/custom"
)

const loadedLLMs = `{"models":[
 {"type":"llm","key":"example/chat","loaded_instances":[{"id":"text","config":{"context_length":8192}}]},
 {"type":"llm","key":"example/coder","capabilities":{"trained_for_tool_use":true},"loaded_instances":[{"id":"coder","config":{"context_length":16384}}]}
]}`

func localProbe(url string) lmStudioProbe {
	return func(ctx context.Context) (*discover.LMStudioProvider, error) {
		return discover.LMStudioAt(ctx, url)
	}
}

func TestLMStudioRuntimeOnlyProbesWhenEnabledAndRelevant(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg, opts := testRuntimeConfig(t)
	var calls atomic.Int32
	var diagnostics bytes.Buffer
	opts.Diagnostics = &diagnostics
	opts.LMStudioProbe = func(context.Context) (*discover.LMStudioProvider, error) {
		calls.Add(1)
		return nil, errors.New("fixture unavailable")
	}
	start := func() {
		t.Helper()
		rt, err := buildPacketRuntime(t.Context(), opts)
		require.NoError(t, err)
		require.Equal(t, "ollama", rt.Provider)
		require.NotContains(t, rt.Registry.Slugs(), "lmstudio")
		require.NotContains(t, rt.Factories, "lmstudio")
		require.NoError(t, rt.Close())
	}
	opts.RegisterAllProviders = true
	start()
	opts.ProviderOverride = "lmstudio"
	_, err := buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "[discovery]")
	cfg.Discovery.LMStudio = true
	opts.ProviderOverride = ""
	opts.RegisterAllProviders = false
	start()
	require.Zero(t, calls.Load())
	opts.RegisterAllProviders = true
	start()
	require.EqualValues(t, 1, calls.Load())
	require.Contains(t, diagnostics.String(), "fixture unavailable")
	opts.ProviderOverride = "lmstudio"
	_, err = buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "fixture unavailable")
	require.EqualValues(t, 2, calls.Load())
}

func TestLMStudioRuntimeCacheAndACPCatalog(t *testing.T) {
	defer isolateDoctorEnv(t)()
	t.Setenv("PACKETCODE_LMSTUDIO_API_KEY", "ignored-fixture")
	cfg, opts := testRuntimeConfig(t)
	cfg.Discovery.LMStudio = true
	cfg.Providers = map[string]config.ProviderConfig{"ollama": {DefaultModel: "llama-test"}}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/models" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected discovery request")
		}
		fmt.Fprint(w, loadedLLMs)
	}))
	defer srv.Close()
	opts.LMStudioProbe = localProbe(srv.URL)
	opts.RegisterAllProviders = true
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	require.Equal(t, "ollama", rt.Provider)
	require.Equal(t, "llama-test", rt.Model)
	require.Equal(t, "ollama", cfg.Default.Provider)
	require.Empty(t, cfg.GetProviderKey("lmstudio"))
	require.False(t, cfg.ProviderRequiresAPIKey("lmstudio"))
	models, cached := rt.Registry.CachedModels("lmstudio")
	require.True(t, cached)
	require.Len(t, models, 2)
	require.Equal(t, "coder", models[0].ID)
	require.True(t, models[0].SupportsTools)
	require.False(t, models[1].SupportsTools)
	require.NoError(t, rt.Registry.SetActive("lmstudio", "coder"))
	p, _ := rt.Registry.Active()
	require.Equal(t, 16384, p.ContextWindow("coder"))
	require.Equal(t, provider.Quote{Source: "local", Known: true}, provider.QuoteUsage(p, "coder", provider.Usage{InputTokens: 12}))
	require.Error(t, rt.Registry.SetActive("lmstudio", "unloaded"))
	require.EqualValues(t, 1, calls.Load())
	require.NoError(t, rt.Close())

	cat := packetModelCatalog{cfg: cfg, activeProvider: "lmstudio", probe: opts.LMStudioProbe}
	options, err := cat.ListModels()
	require.NoError(t, err)
	require.Equal(t, []acp.ModelOption{
		{Provider: "lmstudio", Model: "coder", Default: true},
		{Provider: "lmstudio", Model: "text"},
		{Provider: "ollama", Model: "llama-test"},
	}, options)
	cfg.Providers["lmstudio"] = config.ProviderConfig{DefaultModel: "unloaded"}
	cat.activeModel = "unloaded"
	options, err = cat.ListModels()
	require.NoError(t, err)
	for _, option := range options {
		require.NotEqual(t, "unloaded", option.Model)
	}
	opts.RegisterAllProviders = false
	opts.ProviderOverride = "lmstudio"
	_, err = buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "instance")
	opts.ModelOverride = "text"
	rt, err = buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	require.Equal(t, "text", rt.Model)
	require.NoError(t, rt.Close())
}

func TestLMStudioDoctorAndCustomProviderIsolation(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg, opts := testRuntimeConfig(t)
	cfg.Default = config.DefaultConfig{Provider: "lmstudio"}
	require.False(t, shouldRunSetup(cfg, "", ""))
	cfg.Discovery.LMStudio = true
	cfg.Providers = map[string]config.ProviderConfig{}
	var report doctorReport
	doctorBuilder().AddProviderChecks(&report, cfg)
	assertDoctorCheck(t, report, "providers.lmstudio", doctorOK)
	assertDoctorCheck(t, report, "config.default_provider", doctorOK)
	require.Empty(t, configProblems(cfg))
	opts.LMStudioProbe = func(context.Context) (*discover.LMStudioProvider, error) {
		t.Fatal("must not probe over a configured provider")
		return nil, nil
	}
	pc := config.ProviderConfig{BaseURL: "https://example.invalid/v1", DefaultModel: "existing", APIKey: "fixture"}
	cfg.Providers["lmstudio"] = pc
	_, err := buildPacketRuntime(t.Context(), opts)
	require.Error(t, err)
	pc.Type = "openai_compatible"
	cfg.Providers["lmstudio"] = pc
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	defer rt.Close()
	p, id := rt.Registry.Active()
	require.IsType(t, &custom.Provider{}, p)
	require.Equal(t, "existing", id)
	require.Equal(t, "fixture", cfg.GetProviderKey("lmstudio"))
	require.True(t, cfg.ProviderRequiresAPIKey("lmstudio"))
	report = doctorReport{}
	doctorBuilder().AddProviderChecks(&report, cfg)
	assertDoctorCheck(t, report, "providers.lmstudio.discovery", doctorSkip)
	assertDoctorCheck(t, report, "providers.lmstudio", doctorOK)
}
