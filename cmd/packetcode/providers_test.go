package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
)

func TestProviderFactoriesFromConfig_AddsCustomOpenAICompatibleProvider(t *testing.T) {
	keyless := false
	cfg := config.Default()
	cfg.Providers["localai"] = config.ProviderConfig{
		Type:           "openai_compatible",
		BaseURL:        "http://localhost:8080/v1",
		DisplayName:    "LocalAI",
		APIKeyRequired: &keyless,
		DefaultModel:   "local-model",
	}

	factories := providerFactoriesFromConfig(cfg)
	factory, ok := factories["localai"]
	require.True(t, ok)

	prov := factory("")
	assert.Equal(t, "localai", prov.Slug())
	assert.Equal(t, "LocalAI", prov.Name())
	assert.True(t, providerRequiresAPIKey(cfg, "openai"))
	assert.False(t, providerRequiresAPIKey(cfg, "localai"))
}

func TestProviderFactoriesFromConfig_SkipsNonCustomUnknownProvider(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["typo"] = config.ProviderConfig{DefaultModel: "m"}

	factories := providerFactoriesFromConfig(cfg)
	_, ok := factories["typo"]
	assert.False(t, ok)
}

func TestRebuiltSubQProviderUsesCurrentEffort(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["subq"] = config.ProviderConfig{ReasoningEffort: "low"}
	factory := providerFactoriesFromConfig(cfg)["subq"]
	cfg.Providers["subq"] = config.ProviderConfig{ReasoningEffort: "max"}
	replacement := factory("test-key").(provider.ReasoningEffortController)
	assert.Equal(t, "max", replacement.ReasoningEffort("subq-savant-1.4"))
}

func TestSubQSavantResumeAndDoctor(t *testing.T) {
	for _, id := range []string{"subq-savant-1.4", "subq-savant-1.5"} {
		t.Run(id, func(t *testing.T) {
			t.Setenv("PACKETCODE_SUBQ_API_KEY", "synthetic")
			cfg, opts := testRuntimeConfig(t)
			if id == subq.Savant15 {
				cfg.Providers[subq.Slug] = config.ProviderConfig{DefaultModel: subq.Savant14}
			}
			// A previous build may have saved this exact model before discovery.
			sm := session.NewManager(opts.SessionsDir)
			saved, err := sm.New(subq.Slug, id)
			require.NoError(t, err)
			require.NoError(t, sm.AddMessage(provider.Message{Role: provider.RoleUser, Content: "saved prompt"}))
			opts.ResumeID = saved.ID
			rt, err := buildPacketRuntime(t.Context(), opts)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, rt.Close()) })
			require.True(t, rt.Resumed)
			require.Equal(t, saved.ID, rt.SessionID)
			p, active := rt.Registry.Active()
			require.IsType(t, &subq.Provider{}, p)
			require.Equal(t, id, active)
			require.Equal(t, sm.Current().Messages, rt.CurrentSession().Messages)
			require.Equal(t, "ollama", cfg.Default.Provider)

			cfg.Providers[subq.Slug] = config.ProviderConfig{DefaultModel: id}
			for _, selection := range []string{"", id} {
				cfg.Default = config.DefaultConfig{Provider: subq.Slug, Model: selection}
				require.Empty(t, configProblems(cfg))
				report := doctorReport{}
				doctorBuilder().AddDefaultProviderChecks(&report, cfg)
				require.Len(t, report.Checks, 1)
				require.Equal(t, doctorOK, report.Checks[0].Status)
				require.Equal(t, "subq / "+id, report.Checks[0].Detail)
			}
		})
	}
}

func TestProviderFactoriesFromConfig_SugarFollowsTriStateActivation(t *testing.T) {
	t.Run("fresh install is inactive", func(t *testing.T) {
		_, ok := providerFactoriesFromConfig(config.Default())["sugar"]
		assert.False(t, ok)
	})
	t.Run("existing Sugar config remains active", func(t *testing.T) {
		cfg := config.Default()
		cfg.Providers["sugar"] = config.ProviderConfig{DefaultModel: "sugar/conduit"}
		_, ok := providerFactoriesFromConfig(cfg)["sugar"]
		assert.True(t, ok)
	})
	t.Run("explicit false wins over existing config", func(t *testing.T) {
		cfg := config.Default()
		cfg.Providers["sugar"] = config.ProviderConfig{DefaultModel: "sugar/conduit"}
		disabled := false
		cfg.Sugar.Enabled = &disabled
		_, ok := providerFactoriesFromConfig(cfg)["sugar"]
		assert.False(t, ok)
	})
	t.Run("explicitly disabled built-in permits a custom Sugar slug", func(t *testing.T) {
		cfg := config.Default()
		disabled := false
		keyless := false
		cfg.Sugar.Enabled = &disabled
		cfg.Providers["sugar"] = config.ProviderConfig{
			Type: "openai_compatible", BaseURL: "http://localhost:8080/v1",
			DefaultModel: "custom-model", APIKeyRequired: &keyless,
		}
		factory, ok := providerFactoriesFromConfig(cfg)["sugar"]
		require.True(t, ok)
		assert.False(t, providerRequiresAPIKey(cfg, "sugar"))
		assert.Equal(t, "sugar", factory("").Slug())
	})
}

func TestProviderFactoriesFromConfig_DoesNotOverrideBuiltInSlug(t *testing.T) {
	keyRequired := false
	cfg := config.Default()
	cfg.Providers["openai"] = config.ProviderConfig{
		Type:           "openai_compatible",
		BaseURL:        "http://localhost:8080/v1",
		APIKeyRequired: &keyRequired,
	}

	factories := providerFactoriesFromConfig(cfg)
	prov := factories["openai"]("sk-test")

	assert.Equal(t, "openai", prov.Slug())
	assert.Equal(t, "OpenAI", prov.Name())
	assert.True(t, providerRequiresAPIKey(cfg, "openai"))
}

func TestProviderFactoriesFromConfig_AppliesCodexReasoningEffort(t *testing.T) {
	// The codex provider loads its model catalog from models_cache.json next
	// to auth.json, which by default is the developer's real ~/.codex (or
	// $CODEX_HOME). The Codex CLI rewrites that file as OpenAI ships models,
	// and once it marked gpt-5.6-sol hidden, SetReasoningEffort rejected the
	// model as unknown and this test read the "medium" fallback instead of
	// the configured "high". Point CODEX_HOME at a fixture catalog whose
	// default for the model is "low", so "high" can only come from config.
	// The config is no longer checked against one guessed model, so it must
	// also reach a model the config does not name, hidden ones included.
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	require.NoError(t, os.WriteFile(filepath.Join(codexHome, "models_cache.json"), []byte(`{"models":[
		{"slug":"gpt-5.6-sol","visibility":"list","default_reasoning_level":"low",
		 "supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"}]},
		{"slug":"legacy-model","visibility":"hide","default_reasoning_level":"low",
		 "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}
	]}`), 0o600))

	cfg := config.Default()
	cfg.Providers["codex"] = config.ProviderConfig{
		DefaultModel:    "gpt-5.6-sol",
		ReasoningEffort: "high",
	}

	prov := providerFactoriesFromConfig(cfg)["codex"]("")
	controller, ok := prov.(provider.ReasoningEffortController)
	require.True(t, ok)
	assert.Equal(t, "high", controller.ReasoningEffort("gpt-5.6-sol"))
	assert.Equal(t, "high", controller.ReasoningEffort("legacy-model"))
}

// useCodexCatalog points CODEX_HOME at a temp dir holding catalog as
// models_cache.json, so the codex provider never reads the real ~/.codex.
func useCodexCatalog(t *testing.T, catalog string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	writeCodexCatalog(t, home, catalog)
	return home
}

func writeCodexCatalog(t *testing.T, home, catalog string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(catalog), 0o600))
}

// A configured effort used to be checked once, at construction, against the
// configured model. When the cache did not list that model yet, the effort
// was dropped and stayed dropped after the catalog refreshed.
func TestProviderFactoriesFromConfig_CodexEffortSurvivesCatalogRefresh(t *testing.T) {
	// At startup no catalogued model offers "high", so no check against the
	// startup catalog can accept it; it must still apply once the refreshed
	// catalog lists a model that does.
	home := useCodexCatalog(t, `{"models":[
		{"slug":"other","visibility":"list","default_reasoning_level":"low",
		 "supported_reasoning_levels":[{"effort":"low"}]}]}`)
	cfg := config.Default()
	cfg.Providers["codex"] = config.ProviderConfig{DefaultModel: "late-model", ReasoningEffort: "high"}

	prov := providerFactoriesFromConfig(cfg)["codex"]("")
	writeCodexCatalog(t, home, `{"models":[
		{"slug":"other","visibility":"list","default_reasoning_level":"low",
		 "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},
		{"slug":"late-model","visibility":"list","default_reasoning_level":"low",
		 "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}]}`)
	_, err := prov.ListModels(context.Background())
	require.NoError(t, err)

	controller, ok := prov.(provider.ReasoningEffortController)
	require.True(t, ok)
	assert.Equal(t, "high", controller.ReasoningEffort("late-model"))
}

func TestConfigProblems_FlagsCodexEffortNoModelOffers(t *testing.T) {
	useCodexCatalog(t, `{"models":[
		{"slug":"m","visibility":"list",
		 "supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}]}`)
	cfg := config.Default()

	cfg.Providers["codex"] = config.ProviderConfig{ReasoningEffort: "high"}
	assert.Empty(t, providerConfigProblems(cfg))

	cfg.Providers["codex"] = config.ProviderConfig{ReasoningEffort: "hgih"}
	problems := providerConfigProblems(cfg)
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], `reasoning_effort "hgih" is not offered by any Codex model`)
	assert.Contains(t, configProblems(cfg), problems[0])
}

func TestAnthropicOutputLimitConfig(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["anthropic"] = config.ProviderConfig{MaxTokens: -1}
	require.Contains(t, providerConfigProblems(cfg), "[providers.anthropic] max_tokens must be non-negative, using the model default")
	cfg.Providers["anthropic"] = config.ProviderConfig{MaxTokens: 32000}
	require.Empty(t, providerConfigProblems(cfg))
	require.Equal(t, "anthropic", providerFactoriesFromConfig(cfg)["anthropic"]("").Slug())
}

func TestMiniMaxEffortAppliesToCompatibleModels(t *testing.T) {
	cfg := config.Default()
	cfg.Providers["minimax"] = config.ProviderConfig{ReasoningEffort: "off"}
	p := providerFactoriesFromConfig(cfg)["minimax"]("fixture").(provider.ReasoningEffortController)
	require.Equal(t, "off", p.ReasoningEffort("MiniMax-M3"))
	require.Empty(t, p.ReasoningEffort("MiniMax-M2.7"))
}
