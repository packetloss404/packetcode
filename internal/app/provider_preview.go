package app

import (
	"fmt"
	"strings"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// Local preview never registers a provider, refreshes a catalog or changes
// the active model. A concrete model can be supplied for a cold catalog.
func (a *App) providerPreview(args []string) string {
	if len(args) < 1 || len(args) > 2 {
		return "usage: /provider preview <slug> [model]"
	}
	if a.streaming {
		return "provider preview: wait for the active turn to finish"
	}
	p, ok := a.deps.Registry.Get(args[0])
	if !ok {
		return "provider preview: configure that provider first"
	}
	id, fallback, err := a.providerSelection(p)
	if len(args) == 2 {
		id, fallback, err = args[1], false, nil
	}
	if err != nil || strings.TrimSpace(id) == "" {
		return "provider preview: no local default. Specify a model ID after the provider."
	}
	if local, ok := p.(provider.LocalModelCatalog); ok && local.ValidateModel(id) != nil {
		return "provider preview: unsupported model for this provider"
	}
	v, ok := a.agent.PreviewHistory(p, id)
	if !ok {
		return "provider preview: no active chat"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Preview · %s/%s · local estimate %d tokens", terminaltext.Clean(p.Slug()), terminaltext.Clean(id), v.InputTokens)
	var window int
	var tools, toolsKnown bool
	if prep, ok := p.(provider.ModelMetadataReporter); ok {
		model := prep.CachedModel(id)
		tools, toolsKnown = model.SupportsTools, model.Catalog.ToolsReported
		if model.Catalog.ContextReported {
			window = model.ContextWindow
		}
	} else {
		window, tools, toolsKnown = p.ContextWindow(id), p.SupportsTools(id), true
	}
	if window > 0 {
		fmt.Fprintf(&out, " / %d", window)
	} else {
		out.WriteString(" · window unconfirmed")
	}
	fmt.Fprintf(&out, "\nEligible history · %d messages including %d tool results · reasoning blocks %d eligible, %d omitted", v.Messages, v.ToolResults, v.ReasoningKept, v.ReasoningOmitted)
	if !toolsKnown {
		out.WriteString("\nTool support unconfirmed. The estimate uses local defaults.")
	} else if tools {
		fmt.Fprintf(&out, "\nTools · %d available under current policy", v.Tools)
	} else {
		out.WriteString("\nTools · unavailable on this model")
	}
	if cfg := a.deps.Config; cfg != nil {
		var fields []string
		if cfg.Default.Provider != p.Slug() {
			fields = append(fields, "default.provider")
		}
		if cfg.Default.Model != id {
			fields = append(fields, "default.model")
		}
		if cfg.Providers[p.Slug()].DefaultModel != id {
			fields = append(fields, "provider default_model")
		}
		if len(fields) > 0 {
			fmt.Fprintf(&out, "\nDefaults that differ · %s", strings.Join(fields, ", "))
		}
	}
	if fallback {
		out.WriteString("\nSaved LM Studio instance unavailable. Showing the first loaded model.")
	}
	if len(a.images.input.Images) > 0 && (a.images.input.Provider != p || a.images.input.Model != id) {
		out.WriteString("\nSwitching would clear staged images.")
	}
	out.WriteString("\nBased on local metadata before the next prompt. No data sent or settings changed.")
	return out.String()
}
