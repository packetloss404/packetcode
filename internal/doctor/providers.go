package doctor

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/codexauth"
	"github.com/packetcode/packetcode/internal/provider/subq"
)

func (b Builder) AddProviderChecks(r *Report, cfg *config.Config) {
	if cfg == nil {
		r.add("providers.config", "providers", Fail, "provider config unavailable", "", "", "docs/providers.md")
		return
	}
	b.AddDefaultProviderChecks(r, cfg)
	r.add("providers.catalog.metadata", "providers", OK, "local model metadata", provider.CatalogStatus(), "", "docs/providers.md")

	reported := map[string]bool{}
	if cfg.DiscoversLMStudio() {
		reported["lmstudio"] = true
		r.add("providers.lmstudio", "providers", OK, "LM Studio discovery enabled",
			"keyless on 127.0.0.1:1234, loaded models only, availability unchecked", "", "docs/providers.md#lm-studio")
	} else if cfg.Discovery.LMStudio {
		r.add("providers.lmstudio.discovery", "providers", Skip, "LM Studio discovery skipped",
			"the explicit provider configuration takes precedence", "", "docs/providers.md#lm-studio")
	}
	for _, slug := range provider.DisplayOrder() {
		if b.UsesCustomProvider(cfg, slug) {
			continue
		}
		if slug == "codex" && b.configOnly {
			// The CLI checks the subscription login on disk. A tool
			// snapshot must never open an auth file.
			continue
		}
		if slug == "sugar" && !cfg.SugarIsEnabled() {
			continue
		}
		source, ok := b.ProviderCredentialSource(cfg, slug)
		if !ok && slug != cfg.Default.Provider {
			continue
		}
		reported[slug] = true
		status := OK
		message := slug + " credential configured"
		if slug == subq.Slug {
			message = "SubQ credential configured locally, access unverified"
		}
		fix := ""
		if source == "missing" {
			status = Warn
			message = slug + " credential missing"
			fix = "Open /provider add " + slug + " or set " + cfg.ProviderAPIKeyEnvName(slug)
		}
		r.add("providers."+slug, "providers", status, message, source, fix, "docs/providers.md")
	}
	for slug, pc := range cfg.Providers {
		if slug == "lmstudio" && !cfg.Discovery.LMStudio && pc.OnlyModelPreference() {
			r.add("providers.lmstudio.discovery", "providers", Skip, "LM Studio discovery disabled",
				"saved model preference is inactive", "", "docs/providers.md#lm-studio")
			continue
		}
		customSugar := slug == "sugar" && cfg.SugarUsesCustomProvider()
		if slug == "sugar" && !cfg.SugarIsEnabled() && !customSugar {
			// Preserve a disabled built-in record without presenting it as an
			// active or malformed provider. Re-enabling restores it.
			continue
		}
		if slices.Contains(provider.DisplayOrder(), slug) && !b.UsesCustomProvider(cfg, slug) {
			if provider.HasCatalogMetadata(slug) {
				if _, issues := b.ModelOverrides(slug, pc.Models); len(issues) > 0 {
					r.add("providers."+slug+".models", "providers", Warn, "invalid model metadata overrides", strings.Join(issues, ", "), "Check the native model overrides for "+slug, "docs/configuration.md#native-model-overrides")
				}
			}
			if invalid := builtInProviderCustomFields(slug, pc); len(invalid) > 0 {
				r.add("providers."+slug+".custom_fields", "providers", Fail, "built-in provider has custom-provider fields", strings.Join(invalid, ", "), "Remove custom-provider fields from [providers."+slug+"] or choose a new custom slug", "docs/providers.md")
			}
			continue
		}
		if reported[slug] {
			continue
		}
		if !pc.IsOpenAICompatible() {
			r.add("providers."+slug, "providers", Warn, "unknown provider in config", slug, "Set type = \"openai_compatible\" or remove [providers."+slug+"]", "docs/providers.md")
			continue
		}
		reported[slug] = true
		if err := config.ValidateProviderBaseURL(pc.BaseURL); err != nil {
			r.add("providers."+slug, "providers", Fail, "custom provider base_url invalid", err.Error(), "Set [providers."+slug+"].base_url to an http(s) OpenAI-compatible /v1 endpoint", "docs/providers.md")
			continue
		}
		if warning := customProviderTransportWarning(pc.BaseURL); warning != "" {
			r.add("providers."+slug+".transport", "providers", Warn, "custom provider uses insecure transport", warning, "Use https for hosted gateways; keep http endpoints local/private", "docs/security.md")
		}
		source, _ := b.ProviderCredentialSource(cfg, slug)
		status := OK
		message := slug + " custom provider configured"
		fix := ""
		if source == "missing" {
			status = Warn
			message = slug + " credential missing"
			fix = "Open /provider add " + slug + " or set " + cfg.ProviderAPIKeyEnvName(slug)
		}
		r.add("providers."+slug, "providers", status, message, source+"; base "+redactURLUserInfo(pc.BaseURL), fix, "docs/providers.md")
	}
	if len(reported) == 0 && strings.TrimSpace(cfg.Default.Provider) == "" {
		r.add("providers.none", "providers", Warn, "no providers configured", "first-run setup will prompt for one", "Run packetcode to start setup", "docs/getting-started.md")
	}
}

func customProviderTransportWarning(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return ""
	}
	return redactURLUserInfo(raw)
}

func builtInProviderCustomFields(slug string, pc config.ProviderConfig) []string {
	var fields []string
	if strings.TrimSpace(pc.Type) != "" {
		fields = append(fields, "type")
	}
	// Built-in Sugar persists its selected service URL during `sugar login`.
	if slug != "sugar" && strings.TrimSpace(pc.BaseURL) != "" {
		fields = append(fields, "base_url")
	}
	if strings.TrimSpace(pc.DisplayName) != "" {
		fields = append(fields, "display_name")
	}
	if strings.TrimSpace(pc.BrandColor) != "" {
		fields = append(fields, "brand_color")
	}
	if len(pc.Headers) > 0 {
		fields = append(fields, "headers")
	}
	if len(pc.Models) > 0 && !provider.HasCatalogMetadata(slug) {
		fields = append(fields, "models")
	}
	if pc.APIKeyRequired != nil {
		fields = append(fields, "api_key_required")
	}
	sort.Strings(fields)
	return fields
}

func (b Builder) AddDefaultProviderChecks(r *Report, cfg *config.Config) {
	active := strings.TrimSpace(cfg.Default.Provider)
	if active == "" {
		r.add("config.default_provider", "config", Warn, "default provider missing", "first-run setup will prompt for one", "Run packetcode to start setup", "docs/configuration.md")
		return
	}
	pc, configured := cfg.Providers[active]
	if active == "lmstudio" && !pc.IsOpenAICompatible() {
		if !cfg.DiscoversLMStudio() {
			r.add("config.default_provider", "config", Fail, "LM Studio discovery is unavailable", "no local probe will run", "Check [discovery] lmstudio = true and remove conflicting gateway settings or choose another provider", "docs/providers.md#lm-studio")
			return
		}
		model := strings.TrimSpace(cfg.Default.Model)
		if model == "" {
			model = b.DefaultModel(cfg, active)
		}
		if model == "" {
			model = "first loaded LLM by instance ID"
		}
		r.add("config.default_provider", "config", OK, "local discovery configured", "lmstudio / "+model+" (unverified)", "", "docs/providers.md#lm-studio")
		return
	}
	customSugar := active == "sugar" && cfg.SugarUsesCustomProvider()
	if active == "sugar" && !cfg.SugarIsEnabled() && !customSugar {
		r.add("config.default_provider", "config", Fail, "built-in Sugar default is disabled", active, "Enable [sugar].enabled or choose another default provider", "docs/sugar-provider.md")
		return
	}
	if (!slices.Contains(provider.DisplayOrder(), active) || customSugar) && (!configured || !pc.IsOpenAICompatible()) {
		r.add("config.default_provider", "config", Fail, "default provider is unknown", active, "Set [default].provider to a configured provider slug", "docs/configuration.md")
		return
	}
	if configured && pc.IsOpenAICompatible() {
		if err := config.ValidateProviderBaseURL(pc.BaseURL); err != nil {
			r.add("config.default_provider", "config", Fail, "default provider base_url invalid", err.Error(), "Set [providers."+active+"].base_url to an http(s) OpenAI-compatible /v1 endpoint", "docs/providers.md")
			return
		}
	}
	if cfg.ProviderRequiresAPIKey(active) && cfg.GetProviderKey(active) == "" {
		r.add("config.default_provider", "config", Fail, "default provider has no API key", active, "Open /provider add "+active+" or set "+cfg.ProviderAPIKeyEnvName(active), "docs/providers.md")
		return
	}
	model := strings.TrimSpace(cfg.Default.Model)
	if active == "codex" && b.configOnly && model == "" && strings.TrimSpace(pc.DefaultModel) == "" {
		r.add("config.default_model", "config", Skip, "account catalog unchecked", "", "", "")
		return
	}
	if model == "" {
		model = b.DefaultModel(cfg, active)
	}
	if model == "" && active == "ollama" {
		r.add("config.default_model", "config", Warn, "no saved Ollama model", "the terminal tries the first installed model", "Pass --model or set [providers.ollama].default_model for headless use", "docs/configuration.md")
		return
	}
	if model == "" {
		r.add("config.default_model", "config", Fail, "default model missing", active, "Run /model or set [default].model in "+doctorConfigPath(), "docs/configuration.md")
		return
	}
	if active == subq.Slug && !pc.IsOpenAICompatible() && !subq.IsChatModel(model) {
		r.add("config.default_model", "config", Fail, "unsupported SubQ chat model", active, "Choose "+subq.DefaultModel+" or "+subq.LatestModel, "docs/providers.md#subq-savant")
		return
	}
	r.add("config.default_provider", "config", OK, "default provider/model configured", active+" / "+model, "", "docs/configuration.md")
}

func (b Builder) ProviderCredentialSource(cfg *config.Config, slug string) (string, bool) {
	if slug == "ollama" {
		host := b.OllamaHost(cfg)
		if host == "" {
			host = "http://localhost:11434"
		}
		if _, ok := cfg.Providers[slug]; ok || os.Getenv("PACKETCODE_OLLAMA_HOST") != "" || cfg.Default.Provider == slug {
			return "keyless, host " + redactURLUserInfo(host), true
		}
		return "", false
	}
	if slug == "codex" {
		path := b.CodexAuthPath(cfg)
		if path == "" {
			path, _ = codexauth.DefaultPath()
		}
		if err := codexauth.New(path).Available(); err != nil {
			return "", false
		}
		return "ChatGPT subscription login (" + path + ")", true
	}
	// Asked of the config rather than re-derived, so doctor cannot disagree
	// with the key the provider will actually use -- reporting a source that
	// is not the one in force is worse than reporting nothing.
	if key, origin := cfg.ProviderKeyWithOrigin(slug); key != "" {
		switch origin.Source {
		case config.KeySourceEnv:
			return "env:" + origin.Name, true
		case config.KeySourceDotEnv:
			return "dotenv:" + origin.Path, true
		default:
			return "config:" + doctorConfigPath(), true
		}
	}
	// api_key_required=false allows an absent key. If one resolves, the
	// custom client still sends it, so show its source above.
	_, configured := cfg.Providers[slug]
	if configured && !cfg.ProviderRequiresAPIKey(slug) {
		return "keyless", true
	}
	if configured || cfg.Default.Provider == slug {
		return "missing", true
	}
	return "", false
}

func doctorConfigPath() string {
	home, err := config.ResolveHomeDir()
	if err != nil {
		return "config.toml"
	}
	return filepath.Join(home, "config.toml")
}

func summarizeProviders(checks []Check) ProviderSummary {
	var summary ProviderSummary
	for _, check := range checks {
		parts := strings.Split(check.ID, ".")
		if check.Section != "providers" || len(parts) != 2 || parts[0] != "providers" {
			continue
		}
		if parts[1] == "none" || parts[1] == "config" {
			continue
		}
		summary.Configured++
		switch check.Status {
		case OK:
			summary.Ready++
		case Warn:
			summary.Warning++
		case Fail:
			summary.Failed++
		}
	}
	return summary
}
