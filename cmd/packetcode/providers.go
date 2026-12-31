package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/anthropic"
	"github.com/packetcode/packetcode/internal/provider/codex"
	"github.com/packetcode/packetcode/internal/provider/custom"
	"github.com/packetcode/packetcode/internal/provider/deepseek"
	"github.com/packetcode/packetcode/internal/provider/gemini"
	"github.com/packetcode/packetcode/internal/provider/grok"
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/provider/mistral"
	"github.com/packetcode/packetcode/internal/provider/ollama"
	"github.com/packetcode/packetcode/internal/provider/openai"
	"github.com/packetcode/packetcode/internal/provider/openrouter"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/provider/sugar"
)

func packetcodeSugarCacheConfig(cfg *config.Config) agent.SugarCacheConfig {
	if cfg == nil || !cfg.SugarIsEnabled() {
		return agent.SugarCacheConfig{}
	}
	return agent.SugarCacheConfig{
		Enabled:   cfg.Sugar.EffectiveCacheMode() != "off",
		Mode:      provider.SugarCacheMode(cfg.Sugar.EffectiveCacheMode()),
		Retention: provider.SugarCacheRetention(cfg.Sugar.EffectiveCacheRetention()),
		Privacy:   provider.SugarPrivacyMode(cfg.Sugar.EffectivePrivacy()),
	}
}

func packetcodeConduitShadowConfig(cfg *config.Config) agent.ConduitShadowConfig {
	if cfg == nil || !cfg.SugarIsEnabled() {
		return agent.ConduitShadowConfig{}
	}
	return agent.ConduitShadowConfig{
		Enabled:         cfg.ConduitIsEnabled(),
		Timeout:         time.Duration(cfg.Conduit.TimeoutMS) * time.Millisecond,
		CapsuleMaxBytes: cfg.Conduit.CapsuleMaxBytes,
	}
}

func providerFactoriesFromConfig(cfg *config.Config) app.FactoryMap {
	factories := app.FactoryMap{
		"openai": func(key string) provider.Provider { return openai.New(key) },
		"anthropic": func(key string) provider.Provider {
			if cfg != nil {
				return anthropic.NewWithMaxTokens(key, cfg.Providers["anthropic"].MaxTokens)
			}
			return anthropic.New(key)
		},
		"gemini": func(key string) provider.Provider { return gemini.New(key) },
		"minimax": func(key string) provider.Provider {
			p := minimax.New(key)
			if cfg != nil {
				p.SetConfiguredReasoningEffort(cfg.Providers["minimax"].ReasoningEffort)
			}
			return p
		},
		"deepseek":   func(key string) provider.Provider { return deepseek.New(key) },
		"grok":       func(key string) provider.Provider { return grok.New(key) },
		"mistral":    func(key string) provider.Provider { return mistral.New(key) },
		"openrouter": func(key string) provider.Provider { return openrouter.New(key) },
		"ollama":     func(_ string) provider.Provider { return ollama.NewWithOptions(ollamaHost(cfg), ollamaOptions(cfg)) },
		"codex": func(_ string) provider.Provider {
			p := codex.New(codexAuthPath(cfg))
			if cfg != nil {
				// Not validated against a model here: the active model is
				// settled later (--model, a resumed session, default.model),
				// and the catalog may not list it. The provider applies the
				// level per model and reports a mismatch via ModelNotices.
				p.SetConfiguredReasoningEffort(cfg.Providers["codex"].ReasoningEffort)
			}
			return p
		},
	}
	if cfg == nil || !cfg.Providers[subq.Slug].IsOpenAICompatible() {
		var pc config.ProviderConfig
		if cfg != nil {
			pc = cfg.Providers[subq.Slug]
		}
		// Never send a custom endpoint's key to the hosted service when its
		// type is missing or misspelled.
		if strings.TrimSpace(pc.Type) == "" && strings.TrimSpace(pc.BaseURL) == "" {
			factories[subq.Slug] = func(key string) provider.Provider {
				p := subq.New(key)
				// providerConfigProblems reports invalid values. Keep the
				// vendor default until a valid effort is selected.
				if cfg != nil {
					_ = p.SetReasoningEffort(subq.DefaultModel, cfg.Providers[subq.Slug].ReasoningEffort)
				}
				return p
			}
		}
	}
	if cfg != nil && cfg.SugarIsEnabled() {
		factories["sugar"] = func(key string) provider.Provider {
			p := sugar.NewWithBaseURL(sugarBaseURL(cfg), key)
			if cfg.ConduitIsEnabled() {
				p.SetRuntimeHooks(sugar.NewRuntimeClient(sugarBaseURL(cfg), key, nil, true))
			}
			return p
		}
	}
	if cfg == nil {
		return factories
	}
	for slug, pc := range cfg.Providers {
		if !pc.IsOpenAICompatible() {
			if factory := factories[slug]; factory != nil && provider.HasCatalogMetadata(slug) && len(pc.Models) != 0 {
				overrides, _ := modelOverrides(slug, pc.Models)
				factories[slug] = func(key string) provider.Provider {
					p := factory(key)
					provider.SetModelOverrides(p, overrides)
					return p
				}
			}
			continue
		}
		slug := strings.TrimSpace(slug)
		pc := pc
		if slug == subq.Slug && config.ValidateProviderBaseURL(pc.BaseURL) != nil {
			// A broken gateway must never fall back to the hosted endpoint.
			delete(factories, slug)
			continue
		}
		if slug == "" || (isBuiltInProvider(slug) && !usesCustomProvider(cfg, slug)) {
			continue
		}
		factories[slug] = func(key string) provider.Provider {
			return custom.NewOpenAICompatible(custom.Config{
				Slug:           slug,
				DisplayName:    pc.DisplayName,
				BaseURL:        pc.BaseURL,
				APIKey:         key,
				APIKeyRequired: cfg.ProviderRequiresAPIKey(slug),
				BrandColor:     pc.BrandColor,
				Headers:        pc.Headers,
				DefaultModel:   pc.DefaultModel,
				Models:         customModelConfigs(pc.Models),
			})
		}
	}
	return factories
}

// Model overrides only supply metadata for exact IDs already supported
// by the native adapter. Bad fields must not redirect or add models.
func modelOverrides(slug string, models []config.ProviderModelConfig) ([]provider.ModelOverride, []string) {
	var entries []provider.ModelOverride
	var problems []string
	seen := make(map[string]bool)
	validRate := func(n float64) bool { return !math.IsNaN(n) && n > 0 && n <= 100_000 }
	for i, m := range models {
		name := fmt.Sprintf("[providers.%s.models] entry %d", slug, i+1)
		if m.ID == "" || strings.TrimSpace(m.ID) != m.ID || seen[m.ID] {
			problems = append(problems, name+" needs a unique exact model ID")
			continue
		}
		seen[m.ID] = true
		o := provider.ModelOverride{ID: m.ID, SupportsTools: m.SupportsTools}
		if m.ContextWindow < 0 || m.ContextWindow > 100_000_000 {
			problems = append(problems, name+" context_window must be between 0 and 100000000")
		} else {
			o.ContextWindow = m.ContextWindow
		}
		if m.InputPer1M != 0 || m.OutputPer1M != 0 {
			if validRate(m.InputPer1M) && validRate(m.OutputPer1M) {
				o.InputPer1M, o.OutputPer1M = m.InputPer1M, m.OutputPer1M
			} else {
				problems = append(problems, name+" needs both input_per_1m and output_per_1m above zero and at most 100000, using default rates")
			}
		}
		if m.DisplayName != "" {
			problems = append(problems, name+" display_name applies only to custom providers")
		}
		entries = append(entries, o)
	}
	return entries, problems
}

// ollamaOptions maps the [providers.ollama] tuning knobs into the provider's
// Options. All are optional — an absent block yields the zero value, i.e.
// packetcode's smart defaults.
func ollamaOptions(cfg *config.Config) ollama.Options {
	if cfg == nil {
		return ollama.Options{}
	}
	pc, ok := cfg.Providers["ollama"]
	if !ok {
		return ollama.Options{}
	}
	return ollama.Options{
		NumCtx:      pc.NumCtx,
		KeepAlive:   pc.KeepAlive,
		Temperature: pc.Temperature,
	}
}

func customModelConfigs(in []config.ProviderModelConfig) []custom.ModelConfig {
	if len(in) == 0 {
		return nil
	}
	out := make([]custom.ModelConfig, 0, len(in))
	for _, m := range in {
		out = append(out, custom.ModelConfig{
			ID:            m.ID,
			DisplayName:   m.DisplayName,
			ContextWindow: m.ContextWindow,
			SupportsTools: m.SupportsTools,
			InputPer1M:    m.InputPer1M,
			OutputPer1M:   m.OutputPer1M,
		})
	}
	return out
}

func providerRequiresAPIKey(cfg *config.Config, slug string) bool {
	return cfg.ProviderRequiresAPIKey(slug)
}

func builtInProviderSlugs() []string {
	return provider.DisplayOrder()
}

func usesCustomProvider(cfg *config.Config, slug string) bool {
	return (slug == "sugar" && cfg.SugarUsesCustomProvider()) ||
		(slug == subq.Slug && cfg.Providers[slug].IsOpenAICompatible())
}

func providerDefaultModel(cfg *config.Config, slug string) string {
	pc := cfg.Providers[slug]
	if model := strings.TrimSpace(pc.DefaultModel); model != "" {
		return model
	}
	if slug == subq.Slug && !pc.IsOpenAICompatible() {
		return subq.DefaultModel
	}
	if slug == "codex" {
		// Codex discovery is local (account catalog, then the bundled list).
		// Match the picker instead of forcing a legacy or hidden model.
		models, err := codex.New(codexAuthPath(cfg)).ListModels(context.Background())
		if err == nil && len(models) > 0 {
			return models[0].ID
		}
	}
	return ""
}

func sugarBaseURL(cfg *config.Config) string {
	if base := configuredSugarBaseURL(cfg); base != "" {
		return base
	}
	return sugar.DefaultBaseURL
}

// configuredSugarBaseURL returns the Sugar service this machine has been told
// to use — environment override first, then saved config — or "" when it has
// never been told. Sign-in needs that distinction: sugarBaseURL's local
// fallback is a sensible runtime default but a poor first-login guess.
func configuredSugarBaseURL(cfg *config.Config) string {
	if base := strings.TrimSpace(os.Getenv("PACKETCODE_SUGAR_BASE_URL")); base != "" {
		return sugar.NormalizeBaseURL(base)
	}
	if cfg != nil {
		if pc, ok := cfg.Providers["sugar"]; ok && strings.TrimSpace(pc.BaseURL) != "" {
			return sugar.NormalizeBaseURL(pc.BaseURL)
		}
	}
	return ""
}

// providerConfigProblems lists provider settings only the provider can judge,
// such as a reasoning effort no model in its catalog offers.
// config.ValidationProblems cannot check these without importing providers.
func providerConfigProblems(cfg *config.Config) []string {
	problems := offlineProviderProblems(cfg)
	if cfg != nil {
		effort := strings.TrimSpace(cfg.Providers["codex"].ReasoningEffort)
		if effort != "" && !codex.New(codexAuthPath(cfg)).OffersReasoningEffort(effort) {
			problems = append(problems, fmt.Sprintf("[providers.codex] reasoning_effort %q is not offered by any Codex model; each model uses its own default", effort))
		}
	}
	return problems
}

// offlineProviderProblems checks only the loaded settings and embedded
// metadata. The Codex account catalog belongs to the CLI check above.
func offlineProviderProblems(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	var problems []string
	for _, slug := range builtInProviderSlugs() {
		if pc := cfg.Providers[slug]; provider.HasCatalogMetadata(slug) && !pc.IsOpenAICompatible() {
			_, issues := modelOverrides(slug, pc.Models)
			problems = append(problems, issues...)
		}
	}
	if pc := cfg.Providers["anthropic"]; !pc.IsOpenAICompatible() && pc.MaxTokens < 0 {
		problems = append(problems, "[providers.anthropic] max_tokens must be non-negative, using the model default")
	}
	if pc := cfg.Providers[subq.Slug]; !pc.IsOpenAICompatible() {
		if pc.Type != "" || pc.BaseURL != "" {
			problems = append(problems, "[providers.subq] set type = \"openai_compatible\" for a custom endpoint or remove type and base_url for hosted SubQ")
		}
		if err := subq.New("").SetReasoningEffort(subq.DefaultModel, pc.ReasoningEffort); err != nil {
			problems = append(problems, "[providers.subq] reasoning_effort must be low, high or max; using high")
		}
		if pc.DefaultModel != "" && !subq.IsChatModel(pc.DefaultModel) {
			problems = append(problems, "[providers.subq] default_model must be "+subq.DefaultModel+" or "+subq.LatestModel)
		}
		if cfg.Default.Provider == subq.Slug && cfg.Default.Model != "" && !subq.IsChatModel(cfg.Default.Model) {
			problems = append(problems, "[default] SubQ model must be "+subq.DefaultModel+" or "+subq.LatestModel)
		}
	}
	return problems
}

// configProblems is every config warning printed at startup by the TUI, run
// and acp, and reported by doctor, so they cannot disagree.
func configProblems(cfg *config.Config) []string {
	return append(cfg.ValidationProblems(), providerConfigProblems(cfg)...)
}

// codexAuthPath resolves the Codex auth.json location. An explicit
// [providers.codex] host override wins (useful for tests and non-standard
// CODEX_HOME layouts); otherwise the codex provider falls back to the
// conventional path.
func codexAuthPath(cfg *config.Config) string {
	if cfg != nil {
		if pc, ok := cfg.Providers["codex"]; ok && strings.TrimSpace(pc.Host) != "" {
			return strings.TrimSpace(pc.Host)
		}
	}
	return ""
}

func isBuiltInProvider(slug string) bool {
	for _, known := range builtInProviderSlugs() {
		if slug == known {
			return true
		}
	}
	return false
}
