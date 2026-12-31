package app

import (
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// handleProviderCommand opens the provider picker modal (0 args) or
// switches to a specific provider (1 arg). Bare /provider shares the
// openProviderPicker flow with Ctrl+P so users get a searchable modal
// including per-row API-key setup via ctrl+a.
func (a *App) handleProviderCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		return a, a.openProviderPicker()
	}
	if args[0] == "preview" && len(args) > 1 {
		a.conversation.AppendSystem(a.providerPreview(args[1:]))
		return a, nil
	}
	if args[0] == "add" {
		switch len(args) {
		case 1:
			a.conversation.AppendSystem("provider add: choose a provider, then press Ctrl+A to set or update its key")
			return a, a.openProviderPicker()
		case 2:
			return a, a.openProviderKeyPrompt(args[1])
		default:
			a.conversation.AppendSystem("provider add: usage: /provider add [slug]")
			return a, nil
		}
	}
	if len(args) != 1 {
		a.conversation.AppendSystem("provider: usage: /provider [add [slug]|slug]")
		return a, nil
	}
	return a.chooseProvider(args[0])
}

func (a *App) chooseProvider(slug string) (tea.Model, tea.Cmd) {
	if _, ok := a.deps.Registry.Get(slug); !ok && a.deps.Factories[slug] != nil && !a.streaming {
		if !a.providerHasKey(slug) {
			return a, a.openProviderKeyPrompt(slug)
		}
		a.deps.Registry.Register(a.deps.Factories[slug](a.deps.Config.GetProviderKey(slug)))
	}
	err := a.applyProviderSwitch(slug)
	if errors.Is(err, errCatalogNeeded) {
		prov, _ := a.deps.Registry.Get(slug)
		return a, a.beginCatalogSwitch(prov, "", false)
	}
	if err != nil {
		a.conversation.AppendSystem("provider: " + err.Error())
	}
	return a, nil
}

// handleModelCommand opens the model picker modal (0 args) or switches
// to a specific model (1 arg). The picker open path is shared with the
// Alt+M keybind via openModelPicker — same async loader, cache reuse,
// and error surface.
func (a *App) handleModelCommand(args []string) (tea.Model, tea.Cmd) {
	sessionOnly := len(args) > 0 && args[0] == "--session"
	if sessionOnly {
		args = args[1:]
	}
	if len(args) == 0 {
		return a, a.openScopedModelPicker(sessionOnly)
	}
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" || strings.HasPrefix(args[0], "--") {
		a.conversation.AppendSystem("model: usage: /model [--session] [id]")
		return a, nil
	}
	return a.selectModel(args[0], sessionOnly)
}

func (a *App) selectModel(id string, sessionOnly bool) (tea.Model, tea.Cmd) {
	err := a.switchModel(id, sessionOnly)
	if errors.Is(err, errCatalogNeeded) {
		prov, _ := a.deps.Registry.Active()
		return a, a.beginCatalogSwitch(prov, id, sessionOnly)
	}
	if err != nil {
		a.conversation.AppendSystem("model: " + err.Error())
	}
	return a, nil
}
