package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
)

// applyProviderSwitch mirrors the side-effect chain of `/provider <slug>`:
// resolve a model (config default → cached ListModels → fresh ListModels[0]
// → error), call Registry.SetActive, refresh the top bar, and append a
// "switched provider" system message. The returned error carries no
// prefix — callers (slash handler, picker) decide whether to annotate
// with "provider: " before surfacing to the user.
func (a *App) applyProviderSwitch(slug string) error {
	if a.streaming {
		return fmt.Errorf("turn already running; press Ctrl+C to cancel before switching providers")
	}
	prov, ok := a.deps.Registry.Get(slug)
	if !ok {
		return fmt.Errorf("unknown provider %q", slug)
	}
	modelID := ""
	if a.deps.Config != nil {
		if pc, ok := a.deps.Config.Providers[slug]; ok {
			modelID = pc.DefaultModel
		}
	}
	if modelID == "" {
		if cached, ok := a.deps.Registry.CachedModels(slug); ok && len(cached) > 0 {
			modelID = cached[0].ID
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			models, err := prov.ListModels(ctx)
			cancel()
			if err == nil && len(models) > 0 {
				a.deps.Registry.SetCachedModels(slug, models)
				modelID = models[0].ID
			}
		}
	}
	if modelID == "" {
		return fmt.Errorf("%s has no default model; run /model <id> after switching", slug)
	}
	if err := a.deps.Registry.SetActive(slug, modelID); err != nil {
		return err
	}
	a.persistDefault(slug, modelID)
	a.refreshTopBar()
	a.warmupOllama(modelID)
	a.conversation.AppendSystem(fmt.Sprintf("switched provider: %s (%s)", slug, modelID))
	a.announceModelNotices()
	return nil
}

// applyModelSwitch validates modelID against the provider's catalog
// (so the user can't set a phantom ID that silently fails every turn)
// and, if valid, sets it active. Validation is skipped only when the
// catalog can't be fetched — we don't want a transient network blip
// to prevent the user from changing models.
func (a *App) applyModelSwitch(modelID string) error {
	if a.streaming {
		return fmt.Errorf("turn already running; press Ctrl+C to cancel before switching models")
	}
	prov, _ := a.deps.Registry.Active()
	if prov == nil {
		return fmt.Errorf("no active provider")
	}
	if err := a.validateModelID(prov, modelID); err != nil {
		return err
	}
	if err := a.deps.Registry.SetActive(prov.Slug(), modelID); err != nil {
		return err
	}
	a.persistDefault(prov.Slug(), modelID)
	a.refreshTopBar()
	a.warmupOllama(modelID)
	a.conversation.AppendSystem(fmt.Sprintf("switched model: %s/%s", prov.Slug(), modelID))
	a.announceModelNotices()
	return nil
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
	if a.deps.Config == nil {
		return
	}
	cfg := a.deps.Config
	if cfg.Providers == nil {
		cfg.Providers = map[string]config.ProviderConfig{}
	}
	pc := cfg.Providers[slug]
	pc.DefaultModel = modelID
	cfg.Providers[slug] = pc
	cfg.Default.Provider = slug
	cfg.Default.Model = modelID
	if err := cfg.Save(); err != nil {
		a.conversation.AppendSystem("warning: could not persist default: " + err.Error())
	}
}

// validateModelID returns nil if modelID appears in the provider's
// model catalog, a descriptive error with near-match suggestions if
// not. If the catalog can't be reached (offline, rate-limited, etc.)
// we return nil so the user isn't stuck behind a transient failure —
// the runtime chat completion will surface a real API error then.
func (a *App) validateModelID(prov provider.Provider, modelID string) error {
	var models []provider.Model
	if cached, ok := a.deps.Registry.CachedModels(prov.Slug()); ok && len(cached) > 0 {
		models = cached
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		fetched, err := prov.ListModels(ctx)
		cancel()
		if err != nil {
			return nil // trust the user; runtime will surface API errors
		}
		a.deps.Registry.SetCachedModels(prov.Slug(), fetched)
		models = fetched
	}
	for _, m := range models {
		if m.ID == modelID {
			return nil
		}
	}
	// A model the picker leaves out but the backend still serves, such as
	// a Codex model hidden ahead of retirement.
	if r, ok := prov.(provider.ModelRecognizer); ok && r.RecognizesModel(modelID) {
		return nil
	}
	suggestions := findNearMatches(modelID, models, 3)
	if len(suggestions) > 0 {
		return fmt.Errorf("unknown model %q for %s; did you mean: %s?",
			modelID, prov.Slug(), strings.Join(suggestions, ", "))
	}
	return fmt.Errorf("unknown model %q for %s; run /model to list available",
		modelID, prov.Slug())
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
