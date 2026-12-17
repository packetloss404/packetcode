package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/custom"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestSubQFactoryAndRuntime(t *testing.T) {
	t.Setenv("PACKETCODE_SUBQ_API_KEY", "synthetic-subq")
	cfg, opts := testRuntimeConfig(t)
	cfg.Providers["subq"] = config.ProviderConfig{ReasoningEffort: "max"}
	opts.ProviderOverride = "subq"
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, rt.Close()) })
	p, id := rt.Registry.Active()
	require.IsType(t, &subq.Provider{}, p)
	assert.Equal(t, "subq-savant-1.4", id)
	assert.Equal(t, "max", p.(*subq.Provider).ReasoningEffort(id))
	assert.Equal(t, "ollama", cfg.Default.Provider)
	assert.Equal(t, "llama-test", cfg.Default.Model)
	require.Error(t, rt.Registry.SetActive("subq", "subq-snap-1.3"))
	_, unchanged := rt.Registry.Active()
	assert.Equal(t, id, unchanged)
	opts.ModelOverride = "subq-snap-latest"
	_, err = buildPacketRuntime(t.Context(), opts)
	require.ErrorContains(t, err, "unsupported SubQ")
}

func TestSubQConfigurationAndDoctor(t *testing.T) {
	t.Setenv("PACKETCODE_SUBQ_API_KEY", "")
	cfg := config.Default()
	assert.Empty(t, cfg.Default.Provider)
	assert.Contains(t, builtInProviderSlugs(), "subq")
	assert.Contains(t, providerFactoriesFromConfig(nil), "subq")
	assert.True(t, cfg.ProviderRequiresAPIKey("subq"))
	assert.Equal(t, "PACKETCODE_SUBQ_API_KEY", cfg.ProviderAPIKeyEnvName("subq"))
	assert.Empty(t, configProblems(cfg))
	cfg.Default.Provider = "subq"
	assert.Contains(t, strings.Join(configProblems(cfg), " "), "PACKETCODE_SUBQ_API_KEY")
	t.Setenv("PACKETCODE_SUBQ_API_KEY", "fake-env-key")
	assert.Empty(t, configProblems(cfg))
	report := doctorReport{}
	doctorBuilder().AddProviderChecks(&report, cfg)
	var seenKey, seenModel bool
	for _, c := range report.Checks {
		if c.ID == "providers.subq" {
			seenKey = true
			assert.Equal(t, doctorOK, c.Status)
			assert.Equal(t, "env:PACKETCODE_SUBQ_API_KEY", c.Detail)
			assert.Contains(t, c.Message, "access unverified")
		}
		if c.ID == "config.default_provider" {
			seenModel = true
			assert.Equal(t, doctorOK, c.Status)
			assert.Contains(t, c.Detail, subq.DefaultModel)
		}
	}
	assert.True(t, seenKey && seenModel)
	assert.NotContains(t, fmt.Sprint(report), "fake-env-key")
	no := false
	cfg.Providers["subq"] = config.ProviderConfig{ReasoningEffort: "none", DefaultModel: "subq-snap-1.3", APIKeyRequired: &no}
	assert.True(t, cfg.ProviderRequiresAPIKey("subq"))
	warnings := strings.Join(configProblems(cfg), " ")
	assert.Contains(t, warnings, "reasoning_effort")
	assert.Contains(t, warnings, "default_model")
	report = doctorReport{}
	doctorBuilder().AddProviderChecks(&report, cfg)
	require.NotEmpty(t, report.Checks)
	assert.Equal(t, "config.default_model", report.Checks[0].ID)
	assert.Equal(t, doctorFail, report.Checks[0].Status)
	assert.Equal(t, "high", providerFactoriesFromConfig(cfg)["subq"]("fake").(*subq.Provider).ReasoningEffort(subq.DefaultModel))
	cfg.Providers["subq"] = config.ProviderConfig{BaseURL: "https://example.invalid/v1"}
	assert.NotContains(t, providerFactoriesFromConfig(cfg), "subq")
	assert.Contains(t, strings.Join(configProblems(cfg), " "), "openai_compatible")
}

func TestSubQCustomProviderPrecedence(t *testing.T) {
	t.Setenv("PACKETCODE_SUBQ_API_KEY", "must-not-leak")
	t.Setenv("PACKETCODE_PRIVATE_TEST_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Equal(t, "present", r.Header.Get("X-Example"))
		assert.Equal(t, "/v1/models", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	cfg := config.Default()
	no := false
	cfg.Default = config.DefaultConfig{Provider: "subq", Model: "custom-coder"}
	cfg.Providers["subq"] = config.ProviderConfig{Type: "openai_compatible", APIKeyRequired: &no, APIKeyEnv: "PACKETCODE_PRIVATE_TEST_API_KEY", BaseURL: server.URL + "/v1", DisplayName: "Existing gateway", DefaultModel: "custom-coder", Headers: map[string]string{"X-Example": "present"}, Models: []config.ProviderModelConfig{{ID: "custom-coder", ContextWindow: 65000}}}
	assert.Empty(t, configProblems(cfg))
	assert.False(t, cfg.ProviderRequiresAPIKey("subq"))
	p := providerFactoriesFromConfig(cfg)["subq"](cfg.GetProviderKey("subq"))
	require.IsType(t, &custom.Provider{}, p)
	assert.Equal(t, "Existing gateway", p.Name())
	assert.Equal(t, "custom-coder", providerDefaultModel(cfg, "subq"))
	ms, err := p.ListModels(t.Context())
	require.NoError(t, err)
	require.Len(t, ms, 1)
	assert.Equal(t, "custom-coder", ms[0].ID)
	assert.Equal(t, 65000, ms[0].ContextWindow)
	report := doctorReport{}
	doctorBuilder().AddProviderChecks(&report, cfg)
	seen := 0
	for _, c := range report.Checks {
		if c.ID == "providers.subq" {
			seen++
			assert.Contains(t, c.Message, "custom provider")
			assert.Equal(t, doctorOK, c.Status)
		}
		assert.NotEqual(t, "providers.subq.custom_fields", c.ID)
	}
	assert.Equal(t, 1, seen)
}

func TestSubQLegacyEndpointIsolation(t *testing.T) {
	for _, kind := range []string{"openai_compatible", "openai-compatible"} {
		cfg, _ := testRuntimeConfig(t)
		for _, url := range []string{"", "::", "ftp://invalid", "http://"} {
			cfg.Providers[subq.Slug] = config.ProviderConfig{Type: kind, BaseURL: url, APIKey: "fake-custom-key"}
			require.NotContains(t, providerFactoriesFromConfig(cfg), subq.Slug)
			report := doctorReport{}
			doctorBuilder().AddProviderChecks(&report, cfg)
			require.Contains(t, fmt.Sprint(report), "base_url invalid")
			require.NotContains(t, fmt.Sprint(report), "fake-custom-key")
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"data":[{"id":"local"}]}`) }))
		defer srv.Close()
		cfg.Providers[subq.Slug] = config.ProviderConfig{Type: kind, BaseURL: srv.URL}
		p := providerFactoriesFromConfig(cfg)[subq.Slug]("fake-custom-key")
		_, native := p.(*subq.Provider)
		require.False(t, native)
		_, err := p.ListModels(t.Context())
		require.NoError(t, err)
	}
}

func TestSubQCLIUsage(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"reasoning":"private","content":"Checking","tool_calls":[{"index":0,"id":"d","function":{"name":"list_directory","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":40,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10},"completion_tokens_details":{"reasoning_tokens":12}}}`)
		case 2:
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"Final"},"finish_reason":"stop"}]}`)
		default:
			t.Error("unexpected extra request")
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, "\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	reg := provider.NewRegistry()
	reg.Register(subq.NewWithBaseURL(srv.URL, "fake-cli-key"))
	require.NoError(t, reg.SetActive(subq.Slug, subq.DefaultModel))
	sm := session.NewManager(t.TempDir())
	_, err := sm.New(subq.Slug, subq.DefaultModel)
	require.NoError(t, err)
	tr := tools.NewRegistry()
	tr.Register(tools.NewListDirectoryTool(t.TempDir()))
	a := agent.New(agent.Config{Registry: reg, Tools: tr, Session: sm, Approver: agent.AutoApprove()})
	answer, u, err := collectRunEvents(t.Context(), a.Run(t.Context(), "inspect"))
	require.NoError(t, err)
	require.Equal(t, "Final", answer)
	require.Equal(t, runUsage{InputTokens: 40, OutputTokens: 20, CacheReadInputTokens: 10, UnconfirmedRequests: 1}, u)
	require.InDelta(t, 0.00001310, sm.Current().Cost.TotalUSD, 1e-12)
}
