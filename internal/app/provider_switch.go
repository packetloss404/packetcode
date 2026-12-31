package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// Never wait for a remote catalog in the UI loop. Configured defaults,
// cached choices and models recognized locally can be selected immediately.
var errCatalogNeeded = errors.New("model catalog lookup required")

func (a *App) applyProviderSwitch(slug string) error {
	if a.streaming {
		return fmt.Errorf("turn already running; press Ctrl+C to cancel before switching providers")
	}
	prov, ok := a.deps.Registry.Get(slug)
	if !ok {
		return fmt.Errorf("unknown provider %q", slug)
	}
	id, fallback, err := a.providerSelection(prov)
	if err != nil {
		return err
	}
	if fallback {
		a.conversation.AppendSystem("The saved LM Studio instance is unavailable. Selecting the first loaded model. Use /model to change it.")
	}
	return a.activateSelection(prov, id, true, false)
}

// Resolve the local destination identically for preview and activation.
func (a *App) providerSelection(prov provider.Provider) (id string, fallback bool, err error) {
	slug := prov.Slug()

	if cfg := a.deps.Config; cfg != nil {
		if cfg.Default.Provider == slug {
			id = cfg.Default.Model
		}
		if id == "" {
			id = cfg.Providers[slug].DefaultModel
		}
	}
	if id == "" {
		cached, _ := a.deps.Registry.CachedModels(slug)
		if len(cached) == 0 {
			return "", false, errCatalogNeeded
		}
		id = cached[0].ID
	}
	// Only a direct interactive provider switch may replace a stale
	// preference. Explicit model IDs and resumed sessions remain strict.
	if slug == "lmstudio" && a.deps.Config.DiscoversLMStudio() {
		if local, ok := prov.(provider.LocalModelCatalog); ok && local.ValidateModel(id) != nil {
			id = local.DefaultModelID()
			return id, true, nil
		}
	}
	return id, false, nil
}

func (a *App) applyModelSwitch(modelID string) error {
	return a.switchModel(modelID, false)
}

func (a *App) switchModel(modelID string, sessionOnly bool) error {
	if a.streaming {
		return fmt.Errorf("turn already running; press Ctrl+C to cancel before switching models")
	}
	prov, _ := a.deps.Registry.Active()
	if prov == nil {
		return fmt.Errorf("no active provider")
	}
	// Closed catalogs enforce their own admission in Registry.SetActive.
	if _, local := prov.(provider.LocalModelCatalog); !local {
		models, _ := a.deps.Registry.CachedModels(prov.Slug())
		if !recognizedModel(prov, models, modelID) {
			return errCatalogNeeded
		}
	}
	return a.activateSelection(prov, modelID, false, sessionOnly)
}

func recognizedModel(prov provider.Provider, models []provider.Model, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	// E.g. a Codex model hidden from the picker ahead of retirement.
	r, ok := prov.(provider.ModelRecognizer)
	return ok && r.RecognizesModel(id)
}

func (a *App) activateSelection(prov provider.Provider, id string, changingProvider, sessionOnly bool) error {
	slug := prov.Slug()
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("empty model ID for %s", slug)
	}
	if err := a.deps.Registry.SetActive(slug, id); err != nil {
		return err
	}
	if staged := a.images.input; len(staged.Images) > 0 && (staged.Provider != prov || staged.Model != id) {
		a.images = imageDraft{}
		a.conversation.AppendSystem("Cleared staged images because the destination changed.")
	}
	if sm := a.deps.Sessions; sm != nil {
		if err := sm.SetProviderModel(slug, id); err != nil {
			a.conversation.AppendSystem("warning: could not save the session model: " + err.Error())
		}
	}
	if !sessionOnly {
		a.persistDefault(slug, id)
	}
	a.refreshTopBar()
	a.warmupOllama(id)
	if changingProvider {
		a.conversation.AppendSystem(fmt.Sprintf("switched provider: %s (%s)", slug, id))
	} else if sessionOnly {
		a.conversation.AppendSystem(fmt.Sprintf("switched model: %s/%s · this session only", slug, id))
	} else {
		a.conversation.AppendSystem(fmt.Sprintf("switched model: %s/%s", slug, id))
	}
	a.announceModelNotices()
	return nil
}

// A lookup owns the foreground until it completes or the user cancels.
// Prompts queued behind a switch must never silently run on the old model.
type catalogSwitch struct {
	sessionOnly bool
	prov        provider.Provider
	requested   string // empty when selecting the provider's first model
	cancel      context.CancelFunc
}

type catalogSwitchDone struct {
	pending *catalogSwitch
	models  []provider.Model
	err     error
}

func (a *App) beginCatalogSwitch(prov provider.Provider, requested string, sessionOnly bool) tea.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	pending := &catalogSwitch{sessionOnly: sessionOnly, prov: prov, requested: requested, cancel: cancel}
	a.catalogSwitch = pending
	a.streaming = true
	a.cancelTurn = cancel
	a.setOperation("loading models")
	registry := a.deps.Registry
	return tea.Batch(a.spinner.Start("Loading "+terminaltext.Clean(prov.Name())+" models… Esc to cancel"), func() tea.Msg {
		defer cancel()
		models, err := registry.RefreshModels(ctx, prov.Slug())
		return catalogSwitchDone{pending: pending, models: models, err: err}
	})
}

func (a *App) finishCatalogSwitch() {
	a.catalogSwitch.cancel()
	a.catalogSwitch = nil
	a.cancelTurn = nil
	a.streaming = false
	a.spinner.Stop()
	a.clearOperation()
}

func (a *App) handleCatalogSwitchDone(msg catalogSwitchDone) (tea.Model, tea.Cmd) {
	pending := a.catalogSwitch
	if pending == nil || msg.pending != pending {
		return a, nil
	}
	a.finishCatalogSwitch()
	prov, id := pending.prov, pending.requested
	slug := prov.Slug()
	changingProvider := id == ""
	var err error
	if changingProvider {
		switch {
		case msg.err != nil:
			err = fmt.Errorf("could not load %s models: %s", slug, safeProviderError(msg.err, a.deps.Config.GetProviderKey(slug)))
		case len(msg.models) == 0:
			err = fmt.Errorf("%s has no default model and returned no models", slug)
		default:
			id = msg.models[0].ID
		}
	} else {
		models := msg.models
		if msg.err != nil {
			models, _ = a.deps.Registry.CachedModels(slug)
		}
		if msg.err != nil && len(models) == 0 {
			// Keep the documented offline escape hatch for a typed ID.
			a.conversation.AppendSystem("model: catalog unavailable, using the requested ID without verification")
		} else if !recognizedModel(prov, models, id) {
			err = unknownModelError(slug, id, models)
		}
	}
	if err == nil {
		err = a.activateSelection(prov, id, changingProvider, pending.sessionOnly)
	}
	if err != nil {
		prefix := "model: "
		if changingProvider {
			prefix = "provider: "
		}
		a.conversation.AppendSystem(prefix + err.Error())
		a.pauseQueuedInputs()
		return a, nil
	}
	return a.startNextQueuedInput()
}

// announceModelNotices shows the active provider's warnings for the active
// model, such as a scheduled retirement.
func (a *App) announceModelNotices() {
	if a.deps.Registry == nil {
		return
	}
	for _, notice := range a.deps.Registry.ActiveModelNotices() {
		a.conversation.AppendSystem("model: " + notice)
	}
}

// persistDefault writes the current (provider, model) selection to
// ~/.packetcode/config.toml so the next launch opens on the same pair
// instead of falling back to whatever the setup flow originally wrote.
// Also updates the per-provider default model so /provider <slug>
// lands on this model when the user switches back later. Save errors
// are surfaced to the conversation but do not undo the in-memory
// switch — the worst case is that the preference is lost on restart.
func (a *App) persistDefault(slug, modelID string) {
	if a.jobs != nil {
		a.jobs.SetProviderDefaultModel(slug, modelID)
	}
	if a.deps.Config == nil {
		return
	}
	cfg := a.deps.Config
	if err := cfg.SetActiveModel(slug, modelID); err != nil {
		// A failed write must not undo the current in-memory preference.
		if cfg.Providers == nil {
			cfg.Providers = map[string]config.ProviderConfig{}
		}
		pc := cfg.Providers[slug]
		pc.DefaultModel = modelID
		cfg.Providers[slug] = pc
		cfg.Default.Provider = slug
		cfg.Default.Model = modelID
		a.conversation.AppendSystem("warning: could not persist default: " + err.Error())
	}
}

func unknownModelError(slug, id string, models []provider.Model) error {
	suggestions := findNearMatches(id, models, 3)
	if len(suggestions) > 0 {
		return fmt.Errorf("unknown model %q for %s; did you mean: %s?", id, slug, strings.Join(suggestions, ", "))
	}
	return fmt.Errorf("unknown model %q for %s; run /model to list available", id, slug)
}

// findNearMatches returns up to n catalog IDs whose string contains the
// query (or vice versa) — cheap typo hints for validateModelID.
func findNearMatches(query string, models []provider.Model, n int) []string {
	q := strings.ToLower(query)
	out := make([]string, 0, n)
	for _, m := range models {
		lower := strings.ToLower(m.ID)
		if strings.Contains(lower, q) || (len(q) > 4 && strings.Contains(q, lower)) {
			out = append(out, m.ID)
			if len(out) >= n {
				break
			}
		}
	}
	return out
}
