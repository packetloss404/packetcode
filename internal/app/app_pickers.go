package app

import (
	"context"
	"errors"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/sugar"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
)

// openProviderPicker constructs the provider picker synchronously
// (Registry.List is in-memory) and returns the tea.Cmd produced by
// Open. Appends a system message and returns nil if no providers are
// registered — we never want to show an empty modal.
func (a *App) openProviderPicker() tea.Cmd {
	a.autocomplete.Close()
	if a.catalogSwitch != nil {
		a.conversation.AppendSystem("Waiting for model discovery. Press Esc to cancel it.")
		return nil
	}
	a.picker.Hide()
	provs := a.pickerProviders()
	if len(provs) == 0 {
		a.conversation.AppendSystem("provider picker: no providers configured")
		return nil
	}
	activeSlug := ""
	if p, _ := a.deps.Registry.Active(); p != nil {
		activeSlug = p.Slug()
	}
	a.picker = picker.New("provider", "Select provider")
	a.picker.SetSubtitle("Choose a provider or connect an API key.")
	a.picker.SetHelp("Ctrl+A API key")
	a.picker.Resize(a.width, a.height)
	a.picker.SetItems(providerItems(provs, a.deps.Config, activeSlug))
	a.picker.SetActive(activeSlug)
	return a.picker.Open(nil)
}

// pickerProviders returns every provider the picker should show:
// registered ones first, then any factory-known provider the user
// hasn't configured yet (as a placeholder constructed with an empty
// key) so the ctrl+a setup flow can still target it.
func (a *App) pickerProviders() []provider.Provider {
	registered := a.deps.Registry.List()
	seen := make(map[string]struct{}, len(registered))
	for _, p := range registered {
		seen[p.Slug()] = struct{}{}
	}
	out := append([]provider.Provider{}, registered...)
	if a.deps.Factories == nil {
		return out
	}
	for _, slug := range a.factoryDisplaySlugs(seen) {
		if _, ok := seen[slug]; ok {
			continue
		}
		if factory := a.deps.Factories[slug]; factory != nil {
			out = append(out, factory(""))
		}
	}
	return out
}

// knownProviderDisplayOrder is the fixed presentation order for the providers
// packetcode ships with. It is the single source of truth for "is this slug a
// built-in?": listing a slug here but omitting it from the membership test
// would show that provider twice in the picker.
var knownProviderDisplayOrder = provider.DisplayOrder()

func isKnownProviderSlug(slug string) bool {
	for _, known := range knownProviderDisplayOrder {
		if known == slug {
			return true
		}
	}
	return false
}

func (a *App) factoryDisplaySlugs(seen map[string]struct{}) []string {
	if a.deps.Factories == nil {
		return nil
	}
	var out []string
	for _, slug := range knownProviderDisplayOrder {
		if _, exists := a.deps.Factories[slug]; exists {
			out = append(out, slug)
		}
	}
	var customSlugs []string
	for slug := range a.deps.Factories {
		if _, alreadyListed := seen[slug]; alreadyListed {
			continue
		}
		if isKnownProviderSlug(slug) {
			continue
		}
		customSlugs = append(customSlugs, slug)
	}
	sort.Strings(customSlugs)
	return append(out, customSlugs...)
}

// openModelPicker shows cached choices immediately and refreshes the catalog
// on every open, then once a minute while visible. Discovery never blocks input.
func (a *App) openModelPicker() tea.Cmd {
	return a.openScopedModelPicker(false)
}

func (a *App) setModelPickerScope(sessionOnly bool) {
	a.modelPickerSession = sessionOnly
	title := "Select model"
	if sessionOnly {
		title = "This session only"
	}
	a.picker.SetTitle(title)
	help := "Ctrl+T scope · Ctrl+R refresh"
	prov, _ := a.deps.Registry.Active()
	_, output := prov.(provider.OutputLimiter)
	_, effort := prov.(provider.ReasoningEffortController)
	if output || effort {
		help = "Ctrl+O options · " + help
	}
	a.picker.SetHelp(help)
}

func (a *App) openScopedModelPicker(sessionOnly bool) tea.Cmd {
	a.autocomplete.Close()
	if a.catalogSwitch != nil {
		a.conversation.AppendSystem("Waiting for model discovery. Press Esc to cancel it.")
		return nil
	}
	a.picker.Hide()
	prov, active := a.deps.Registry.Active()
	if prov == nil {
		a.conversation.AppendSystem("model picker: no active provider")
		return nil
	}
	a.modelPickerProvider = prov.Slug()
	a.picker = picker.New("model", "Select model")
	a.picker.SetSubtitle(prov.Name() + " · Choose a model for this provider.")
	a.setModelPickerScope(sessionOnly)
	// A user-defined OpenAI-compatible provider may also use the slug "sugar".
	if _, builtIn := prov.(*sugar.Provider); builtIn {
		a.picker.SetSubtitle("Sugar · Tab to change section")
		a.picker.SetSections(sugarSections()...)
	}
	a.picker.SetRefreshInterval(time.Minute)
	a.picker.SetActive(active)
	a.picker.Resize(a.width, a.height)
	if cached, ok := a.deps.Registry.CachedModels(prov.Slug()); ok {
		a.picker.SetItems(modelItems(cached, active, prov))
		a.picker.SetActive(active)
	}
	slug := prov.Slug()
	registry := a.deps.Registry
	key := a.deps.Config.GetProviderKey(slug)
	loader := func(ctx context.Context) ([]picker.Item, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		models, err := registry.RefreshModels(ctx, slug)
		if err != nil {
			return nil, errors.New(safeProviderError(err, key))
		}
		return modelItems(models, active, prov), nil
	}
	return a.picker.Open(loader)
}
