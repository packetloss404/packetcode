package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/ui/components/prompt"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// providerKeyPromptID routes prompt.SubmitMsg back into the provider-
// key flow. Any other prompt use case must pick a distinct id.
const providerKeyPromptID = "provider-key"

// Each submission belongs to a single revision of the masked field. A new
// prompt, an edit or a cancellation invalidates even an already buffered reply.
type keyValidation struct {
	revision uint64
	cancel   context.CancelFunc
}

type providerKeyValidatedMsg struct {
	pending   *keyValidation
	slug, key string
	validated provider.Provider
	err       error
}

func (a *App) cancelKeyValidation() {
	if a.keyValidation != nil {
		a.keyValidation.cancel()
		a.keyValidation = nil
	}
}

// An upstream service can include the submitted key in an error response.
func safeProviderError(err error, key string) string {
	return terminaltext.Clean(redact.New(key).Text(err.Error()))
}

func credentialOverride(cfg *config.Config, slug string) string {
	_, origin := cfg.ProviderKeyWithOrigin(slug)
	switch origin.Source {
	case config.KeySourceEnv:
		return origin.Name
	case config.KeySourceDotEnv:
		return origin.Name + " in .env"
	}
	return ""
}

// providerHasKey reports whether the named provider already has a
// usable key via env var or on-disk config. Ollama never needs one.
func (a *App) providerHasKey(slug string) bool {
	if !a.providerRequiresKey(slug) {
		return true
	}
	if a.deps.Config == nil {
		return false
	}
	return a.deps.Config.GetProviderKey(slug) != ""
}

// openProviderKeyPrompt hides the picker and shows the prompt modal
// asking the user to paste an API key for slug. Handles the Ollama
// short-circuit (keyless provider, message the user and re-open the
// picker) and the missing-factory case (cannot rebuild → cannot set
// a new key, so we explain instead of opening a dead-end prompt).
func (a *App) openProviderKeyPrompt(slug string) tea.Cmd {
	if a.streaming {
		a.conversation.AppendSystem("provider: wait for the active turn to finish before updating a key")
		return nil
	}
	a.picker.Hide()
	a.cancelKeyValidation()
	if a.deps.Config.ProviderIsKeyless(slug) {
		a.conversation.AppendSystem(fmt.Sprintf("provider: %s is keyless — no API key required", slug))
		return a.openProviderPicker()
	}
	if a.deps.Factories == nil {
		a.conversation.AppendSystem("provider: cannot set key — factories not wired")
		return nil
	}
	if a.deps.Factories[slug] == nil {
		a.conversation.AppendSystem(fmt.Sprintf("provider: unknown slug %q", slug))
		return nil
	}
	a.prompt = prompt.New(providerKeyPromptID)
	a.prompt.Resize(a.width, a.height)
	title := fmt.Sprintf("Set API key — %s", slug)
	desc := fmt.Sprintf("Paste your %s API key to validate and save in config.toml.", slug)
	if source := credentialOverride(a.deps.Config, slug); source != "" {
		desc = "Saving a fallback key. " + source + " still takes precedence."
	}
	a.prompt.Open(slug, title, desc, true)
	return nil
}

func (a *App) providerRequiresKey(slug string) bool {
	return a.deps.Config.ProviderRequiresAPIKey(slug)
}

// handlePromptSubmit dispatches prompt.SubmitMsg. Currently only the
// provider-key flow uses the prompt; other ids are ignored defensively.
func (a *App) handlePromptSubmit(msg prompt.SubmitMsg) (tea.Model, tea.Cmd) {
	if msg.PromptID != providerKeyPromptID || !a.prompt.Visible() || msg.Context != a.prompt.Context() || msg.Revision != a.prompt.Revision() {
		return a, nil
	}
	if a.keyValidation != nil && a.keyValidation.revision == msg.Revision {
		return a, nil
	}
	a.cancelKeyValidation()
	key := strings.TrimSpace(msg.Value)
	if key == "" {
		a.prompt.SetError("API key cannot be empty")
		return a, nil
	}
	slug := msg.Context
	factory := a.deps.Factories[slug]
	if factory == nil {
		a.prompt.SetError(fmt.Sprintf("unknown provider %q", slug))
		return a, nil
	}
	if a.streaming {
		a.prompt.SetError("Wait for the active turn to finish before changing credentials.")
		return a, nil
	}
	// Factories can consult the current configuration. Build on the UI
	// thread and let the command do only the provider I/O.
	prov := factory(key)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	pending := &keyValidation{revision: msg.Revision, cancel: cancel}
	a.keyValidation = pending
	a.prompt.SetError("validating…")
	return a, func() tea.Msg {
		defer cancel()
		err := prov.ValidateKey(ctx, key)
		if err == nil {
			err = ctx.Err()
		}
		return providerKeyValidatedMsg{pending: pending, slug: slug, key: key, validated: prov, err: err}
	}
}

func (a *App) handleProviderKeyValidated(msg providerKeyValidatedMsg) (tea.Model, tea.Cmd) {
	if msg.pending == nil || msg.pending != a.keyValidation {
		return a, nil
	}
	a.cancelKeyValidation()
	if !a.prompt.Visible() || a.prompt.Revision() != msg.pending.revision || a.prompt.Context() != msg.slug {
		return a, nil
	}
	if msg.err != nil {
		a.prompt.SetError("validation failed: " + safeProviderError(msg.err, msg.key))
		return a, nil
	}
	if a.streaming {
		a.prompt.SetError("Wait for the active turn to finish before changing credentials.")
		return a, nil
	}
	cfg := a.deps.Config
	if cfg == nil {
		a.prompt.SetError("no config loaded — cannot save key")
		return a, nil
	}
	if err := cfg.SetProviderKey(msg.slug, msg.key); err != nil {
		a.prompt.SetError("save failed: " + safeProviderError(err, msg.key))
		return a, nil
	}
	if source := credentialOverride(cfg, msg.slug); source != "" {
		// The same precedence must apply here, in the picker and on restart.
		if _, ok := a.deps.Registry.Get(msg.slug); !ok {
			a.deps.Registry.Register(a.deps.Factories[msg.slug](cfg.GetProviderKey(msg.slug)))
		}
		a.conversation.AppendSystem(fmt.Sprintf("provider: %s fallback key saved. Still using %s.", msg.slug, source))
	} else {
		a.deps.Registry.Register(msg.validated)
		for key := range a.latestLimits {
			if key[0] == msg.slug {
				delete(a.latestLimits, key)
			}
		}
		a.conversation.AppendSystem(fmt.Sprintf("provider: %s key saved ✓", msg.slug))
	}
	a.prompt.Hide()
	cmd := a.openProviderPicker()
	// Keep the updated row focused, leaving the active marker unchanged.
	a.picker.SetActive(msg.slug)
	return a, cmd
}
