package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
)

// providerKeyStatus says whether a key is set and where it came from.
//
// "key present" alone was fine when config.toml and an environment variable
// were the only two places a key could live. With .env there are three, and
// the question a person has when the wrong key is in use is not whether one
// exists but which one won -- so the row answers that. Never the key itself:
// this is a list rendered on screen.
func providerKeyStatus(cfg *config.Config, slug, fallback string) string {
	key, origin := cfg.ProviderKeyWithOrigin(slug)
	if key == "" {
		return fallback
	}
	switch origin.Source {
	case config.KeySourceEnv:
		return "key from " + origin.Name
	case config.KeySourceDotEnv:
		return "key from .env"
	default:
		return "key present"
	}
}

// providerItems builds the rows displayed by the provider picker. Each
// row's ID is the provider slug so SelectMsg.Item.ID plugs straight
// into applyProviderSwitch. The active provider's marker is a filled
// bullet tinted in its brand color. Names, connection details, and setup
// status occupy separate parts of the row so long names stay readable.
func providerItems(regs []provider.Provider, cfg *config.Config, activeSlug string) []picker.Item {
	out := make([]picker.Item, 0, len(regs))
	for _, p := range regs {
		slug := p.Slug()
		defModel := ""
		keyStatus := "(no key)"
		switch slug {
		case "ollama":
			keyStatus = "local"
		case "codex":
			keyStatus = "ChatGPT login"
		}
		if cfg != nil {
			defModel = cfg.Providers[slug].DefaultModel
			if slug == "lmstudio" && cfg.DiscoversLMStudio() {
				keyStatus = "local · loaded models"
			}
			if !cfg.ProviderIsKeyless(slug) {
				if !cfg.ProviderRequiresAPIKey(slug) {
					keyStatus = "keyless"
				}
				keyStatus = providerKeyStatus(cfg, slug, keyStatus)
			}
		}
		details := []string{slug}
		status := ""
		if keyStatus == "(no key)" {
			status = "key needed"
			keyStatus = "Ctrl+A to set key"
		}
		details = append(details, keyStatus)
		if defModel != "" {
			details = append(details, defModel)
		}
		marker := ""
		if slug == activeSlug {
			marker = "●"
		}
		out = append(out, picker.Item{
			ID:     slug,
			Label:  p.Name(),
			Detail: strings.Join(details, " · "),
			Marker: marker,
			Color:  p.BrandColor(),
			Status: status,
			Extra:  p,
		})
	}
	return out
}

// modelItems builds the rows displayed by the model picker. The active
// model gets a bullet marker; everyone else gets empty. The ID gets its own
// line, with context, tool support, and pricing shown underneath.
func modelItems(ms []provider.Model, activeID string, prov provider.Provider) []picker.Item {
	ms = rankedModels(ms)
	out := make([]picker.Item, 0, len(ms))
	for _, m := range ms {
		if m.Catalog.Kind != "" {
			item := sugarModelItem(m)
			item.Color = prov.BrandColor()
			if m.ID == activeID {
				item.Marker = "●"
			}
			out = append(out, item)
			continue
		}
		tools := "no tools"
		if m.SupportsTools {
			tools = "tools"
		}
		if provider.SupportsVision(prov, m.ID) {
			tools += " · /image"
		}
		// A missing rate on a remote model is not a promise of free use.
		pricing := "price unknown"
		switch prov.Slug() {
		case "codex":
			pricing = "ChatGPT plan"
		case "ollama":
			pricing = "Ollama"
		case "lmstudio":
			if source, ok := prov.(interface{ PricingSource() string }); ok && source.PricingSource() == "local" {
				pricing = "local"
			}
		}
		if m.InputPer1M > 0 || m.OutputPer1M > 0 {
			pricing = fmt.Sprintf("$%g/$%g per 1M in/out", m.InputPer1M, m.OutputPer1M)
		}
		detail := fmt.Sprintf("%s context · %s · %s", fmtContext(m.ContextWindow), tools, pricing)
		compactStatus := ""
		if m.Catalog.Fallback {
			detail = "Fallback · catalog unavailable · " + detail
			compactStatus = "fallback"
		}
		if m.DisplayName != "" && m.DisplayName != m.ID {
			detail += " · " + m.DisplayName
		}

		marker := ""
		if m.ID == activeID {
			marker = "●"
		}
		color := prov.BrandColor()
		out = append(out, picker.Item{
			ID:            m.ID,
			Label:         m.ID,
			Detail:        detail,
			CompactStatus: compactStatus,
			Marker:        marker,
			Color:         color,
			Extra:         m,
		})
	}
	return out
}

func rankedModels(ms []provider.Model) []provider.Model {
	if len(ms) == 0 || ms[0].Catalog.Kind == "" {
		return ms
	}
	// Rank is only for display. Never change defaults or the registry snapshot.
	out := append([]provider.Model(nil), ms...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Catalog.Rank < out[j].Catalog.Rank })
	return out
}

func sugarSections() []picker.Section {
	section := func(label string, matches func(provider.CatalogInfo) bool) picker.Section {
		return picker.Section{Label: label, Include: func(it picker.Item) bool {
			m, ok := it.Extra.(provider.Model)
			return ok && matches(m.Catalog)
		}}
	}
	return []picker.Section{
		{Label: "All models"},
		section("Featured", func(c provider.CatalogInfo) bool { return c.Featured && c.Kind != "conduit" }),
		section("Conduit Auto", func(c provider.CatalogInfo) bool { return c.Kind == "conduit" }),
		section("Preview", func(c provider.CatalogInfo) bool { return c.Preview && c.Kind != "conduit" }),
	}
}

func sugarModelItem(m provider.Model) picker.Item {
	c := m.Catalog
	item := picker.Item{ID: m.ID, Label: m.ID, Extra: m}
	if m.DisplayName != "" && m.DisplayName != m.ID {
		item.Label += " · " + m.DisplayName
	}
	switch {
	case c.Kind == "conduit":
		item.Status = "Conduit Auto"
	case c.Preview:
		item.Status = "Preview"
	case c.Featured:
		item.Status = "Featured"
	}
	// Sugar accounts for the request remotely. A zero local cost says
	// nothing about consumption of the member's plan or metered credits.
	billing := "Billed by Sugar"
	switch c.Billing {
	case "allowance":
		billing = "Plan allowance"
	case "allowance_first":
		billing = "Plan first, may meter"
	case "metered":
		billing = "Metered"
	case "local":
		billing = "Self-hosted"
	case "unpriced":
		billing = "Price unknown"
	case "varies":
		billing = "Cost varies"
	}
	item.CompactStatus = billing
	window := fmtContext(m.ContextWindow) + " context"
	if !c.ContextReported {
		window += " (estimate)"
	}
	parts := []string{billing, window}
	if c.ToolsReported {
		if m.SupportsTools {
			parts = append(parts, "tools")
		} else {
			parts = append(parts, "functions unavailable")
		}
	}
	if c.Reasoning {
		parts = append(parts, "reasoning")
	}
	if c.Vision {
		parts = append(parts, "vision")
	}
	if c.JSON {
		parts = append(parts, "JSON")
	}
	item.Detail = strings.Join(parts, " · ")
	var info []string
	if c.SupportsZDR {
		info = append(info, "ZDR available")
	}
	if c.MaxOutputTokens > 0 {
		info = append(info, fmt.Sprintf("Output cap %d", c.MaxOutputTokens))
	}
	if c.UseCase != "" {
		info = append(info, c.UseCase)
	}
	item.Summary = strings.Join(info, " · ")
	return item
}

// fmtContext renders a context-window size compactly: "128k", "1M", or
// the raw integer for small/unusual values. Zero means unknown — we
// emit "?" so the column stays occupied.
func fmtContext(n int) string {
	switch {
	case n <= 0:
		return "?"
	case n >= 1_000_000:
		if n%1_000_000 == 0 {
			return fmt.Sprintf("%dM", n/1_000_000)
		}
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		if n%1_000 == 0 {
			return fmt.Sprintf("%dk", n/1_000)
		}
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
