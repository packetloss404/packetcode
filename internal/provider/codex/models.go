package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/packetcode/packetcode/internal/provider"
)

// modelsCacheName is the file the Codex CLI maintains alongside auth.json
// listing the models the signed-in ChatGPT account may use. packetcode reads
// it so its model picker stays in sync with the CLI instead of hard-coding a
// catalog that goes stale as OpenAI ships new models.
const modelsCacheName = "models_cache.json"

// staticFallbackCatalog is used when models_cache.json is missing or
// unreadable. It reflects the ChatGPT-account Codex line-up known at build
// time (Codex CLI 0.177, December 2026); the live cache supersedes it whenever
// present. Hidden entries stay so a configured legacy model keeps its context
// window, effort levels and retirement notice.
var (
	effortLow        = provider.ReasoningEffort{ID: "low", Description: "Fast responses with lighter reasoning"}
	effortMedium     = provider.ReasoningEffort{ID: "medium", Description: "Balances speed and reasoning depth for everyday tasks"}
	effortHigh       = provider.ReasoningEffort{ID: "high", Description: "Greater reasoning depth for complex problems"}
	effortXHigh      = provider.ReasoningEffort{ID: "xhigh", Description: "Extra high reasoning depth for complex problems"}
	effortMax        = provider.ReasoningEffort{ID: "max", Description: "Maximum reasoning depth for the hardest problems"}
	effortUltra      = provider.ReasoningEffort{ID: "ultra", Description: "Maximum reasoning with automatic task delegation"}
	effortPersistent = provider.ReasoningEffort{ID: "persistent", Description: "Keep working on long-running tasks"}

	lunaReasoningEfforts  = []provider.ReasoningEffort{effortLow, effortMedium, effortHigh, effortXHigh, effortMax}
	solReasoningEfforts   = append(append([]provider.ReasoningEffort(nil), lunaReasoningEfforts...), effortUltra)
	astraReasoningEfforts = append(append([]provider.ReasoningEffort(nil), solReasoningEfforts...), effortPersistent)
)

// gpt56Retirement is when the GPT-5.6 Sol and Terra models leave Codex.
var gpt56Retirement = time.Date(2026, time.December, 23, 20, 0, 0, 0, time.UTC)

var staticFallbackCatalog = []cachedModel{
	{Slug: "gpt-6.3-astra", Display: "GPT-6.3-Astra", Context: 272_000, DefaultEffort: "medium", SupportedEfforts: astraReasoningEfforts, Priority: 1, SummarySupported: true},
	{Slug: "gpt-6.2-sol", Display: "GPT-6.2-Sol", Context: 500_000, DefaultEffort: "low", SupportedEfforts: solReasoningEfforts, Priority: 2, SummarySupported: true},
	{Slug: "gpt-6.2-astra", Display: "GPT-6.2-Astra", Context: 272_000, DefaultEffort: "low", SupportedEfforts: solReasoningEfforts, Priority: 3, SummarySupported: true},
	{Slug: "gpt-6.1-terra", Display: "GPT-6.1 Terra", Context: 500_000, DefaultEffort: "low", SupportedEfforts: solReasoningEfforts, Priority: 5, SummarySupported: true},
	{Slug: "gpt-6.1-sol", Display: "GPT-6.1-Sol", Context: 500_000, DefaultEffort: "low", SupportedEfforts: solReasoningEfforts, Priority: 6, SummarySupported: true},
	{Slug: "gpt-6-astra", Display: "GPT-6-Astra", Context: 272_000, DefaultEffort: "medium", SupportedEfforts: solReasoningEfforts, Priority: 7, SummarySupported: true},
	{Slug: "gpt-6-sol", Display: "GPT-6-Sol", Context: 272_000, DefaultEffort: "medium", SupportedEfforts: solReasoningEfforts, Priority: 8, SummarySupported: true},
	{Slug: "gpt-6-luna", Display: "GPT-6-Luna", Context: 272_000, DefaultEffort: "medium", SupportedEfforts: lunaReasoningEfforts, Priority: 9, SummarySupported: true},
	{Slug: "gpt-5.6-sol", Display: "GPT-5.6-Sol", Context: 272_000, DefaultEffort: "low", SupportedEfforts: solReasoningEfforts, Priority: 10, SummarySupported: true,
		Hidden: true, Upgrade: &modelUpgrade{Model: "gpt-6.2-sol", RetirementAt: gpt56Retirement}},
	{Slug: "gpt-5.6-terra", Display: "GPT-5.6-Terra", Context: 272_000, DefaultEffort: "medium", SupportedEfforts: solReasoningEfforts, Priority: 11, SummarySupported: true,
		Hidden: true, Upgrade: &modelUpgrade{Model: "gpt-6.1-terra", RetirementAt: gpt56Retirement}},
	{Slug: "gpt-5.6-luna", Display: "GPT-5.6-Luna", Context: 272_000, DefaultEffort: "medium", SupportedEfforts: lunaReasoningEfforts, Priority: 12, SummarySupported: true},
}

// cachedModel is the distilled view of one models_cache.json entry.
type cachedModel struct {
	Slug             string
	Display          string
	Vision           bool
	Context          int
	DefaultEffort    string
	SupportedEfforts []provider.ReasoningEffort
	Priority         int
	// SummarySupported is whether the model accepts reasoning.summary. When
	// false (only gpt-5.3-codex-spark today) sending it 400s, so we omit it.
	// The gpt-5.6 family accepts it but ignores it (encrypted-only reasoning);
	// gpt-5.4/5.5 actually stream summaries when asked.
	SummarySupported bool
	// Hidden is set for models the backend lists with visibility other than
	// "list". They stay in the catalog, so a model the user already has
	// configured keeps its metadata, but are left out of the picker. This
	// matches the Codex CLI, which only filters hidden models from its picker.
	Hidden bool
	// Upgrade is the backend's migration target for a model being retired,
	// or nil.
	Upgrade *modelUpgrade
}

// modelUpgrade is the distilled view of a models_cache.json "upgrade" entry.
type modelUpgrade struct {
	Model        string
	RetirementAt time.Time // zero when the cache gives no date
}

// rawModelsCache mirrors the on-disk models_cache.json shape (only the fields
// packetcode needs).
type rawModelsCache struct {
	Models []struct {
		Slug                     string   `json:"slug"`
		InputModalities          []string `json:"input_modalities"`
		DisplayName              string   `json:"display_name"`
		ContextWindow            int      `json:"context_window"`
		Visibility               string   `json:"visibility"`
		Priority                 int      `json:"priority"`
		DefaultEffort            string   `json:"default_reasoning_level"`
		SupportedReasoningLevels []struct {
			Effort      string `json:"effort"`
			Description string `json:"description"`
		} `json:"supported_reasoning_levels"`
		// SupportsReasoningSummaryParameter is a pointer so we can tell an
		// absent field (which means "supported" — the Codex CLI default) from
		// an explicit false (unsupported, e.g. gpt-5.3-codex-spark).
		SupportsReasoningSummaryParameter *bool `json:"supports_reasoning_summary_parameter"`
		Upgrade                           *struct {
			Model        string `json:"model"`
			RetirementAt string `json:"retirement_at"`
		} `json:"upgrade"`
	} `json:"models"`
}

// loadCatalog returns the selectable models for the account. It prefers the
// live models_cache.json next to auth.json and falls back to the static list.
// Entries are ordered by the cache's priority so the flagship model sorts
// first. Models hidden by the backend (visibility != "list") are kept but
// marked Hidden; toProviderModels leaves them out of the picker.
func loadCatalog(authPath string) []cachedModel {
	models := readModelsCache(authPath)
	if len(models) == 0 {
		models = append([]cachedModel(nil), staticFallbackCatalog...)
	}
	sort.SliceStable(models, func(i, j int) bool {
		return models[i].Priority < models[j].Priority
	})
	return models
}

func readModelsCache(authPath string) []cachedModel {
	if authPath == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(authPath), modelsCacheName))
	if err != nil {
		return nil
	}
	var parsed rawModelsCache
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	out := make([]cachedModel, 0, len(parsed.Models))
	for _, m := range parsed.Models {
		if m.Slug == "" {
			continue
		}
		out = append(out, cachedModel{
			Slug:             m.Slug,
			Display:          firstNonEmpty(m.DisplayName, m.Slug),
			Vision:           slices.Contains(m.InputModalities, "image"),
			Context:          m.ContextWindow,
			DefaultEffort:    m.DefaultEffort,
			SupportedEfforts: reasoningEffortsFromCache(m.SupportedReasoningLevels),
			Priority:         m.Priority,
			SummarySupported: m.SupportsReasoningSummaryParameter == nil || *m.SupportsReasoningSummaryParameter,
			Hidden:           m.Visibility != "" && m.Visibility != "list",
			Upgrade:          upgradeFromCache(m.Upgrade),
		})
	}
	return out
}

func upgradeFromCache(raw *struct {
	Model        string `json:"model"`
	RetirementAt string `json:"retirement_at"`
}) *modelUpgrade {
	if raw == nil || raw.Model == "" {
		return nil
	}
	up := &modelUpgrade{Model: raw.Model}
	if at, err := time.Parse(time.RFC3339, raw.RetirementAt); err == nil {
		up.RetirementAt = at
	}
	return up
}

func reasoningEffortsFromCache(levels []struct {
	Effort      string `json:"effort"`
	Description string `json:"description"`
}) []provider.ReasoningEffort {
	out := make([]provider.ReasoningEffort, 0, len(levels))
	for _, level := range levels {
		if level.Effort == "" {
			continue
		}
		out = append(out, provider.ReasoningEffort{ID: level.Effort, Description: level.Description})
	}
	return out
}

// toProviderModels converts the catalog into provider.Model values for the
// UI, leaving out hidden models.
func toProviderModels(cat []cachedModel) []provider.Model {
	out := make([]provider.Model, 0, len(cat))
	for _, m := range cat {
		if m.Hidden {
			continue
		}
		cw := m.Context
		if cw == 0 {
			cw = defaultContextWindow
		}
		out = append(out, provider.Model{
			ID:            m.Slug,
			DisplayName:   m.Display,
			ContextWindow: cw,
			SupportsTools: true,
			Catalog:       provider.CatalogInfo{Vision: m.Vision},
		})
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
