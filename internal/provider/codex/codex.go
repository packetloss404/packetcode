// Package codex implements the provider.Provider interface for OpenAI Codex
// accessed through a ChatGPT subscription ("Sign in with ChatGPT").
//
// Unlike the openai provider, codex does not use an API key. It reuses the
// OAuth credentials the official Codex CLI writes to ~/.codex/auth.json
// (see internal/provider/codexauth) and talks to the ChatGPT backend's
// Responses API (see internal/provider/responses). Because the subscription
// bills a flat rate rather than per token, pricing is reported as $0.
package codex

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/codexauth"
	"github.com/packetcode/packetcode/internal/provider/responses"
)

const (
	// defaultBaseURL is the ChatGPT backend's Codex Responses endpoint host.
	// The responses client appends "/responses".
	defaultBaseURL = "https://chatgpt.com/backend-api/codex"

	// DefaultModel is the Codex CLI's flagship model, the first entry of the
	// static fallback catalog. Setup and /provider pick the first listed
	// model, so with a live cache the cache's own flagship wins.
	DefaultModel = "gpt-6.3-astra"

	// defaultContextWindow is the fallback gauge size for a model with no
	// cached context window.
	defaultContextWindow = 272_000

	// defaultEffort is the reasoning effort used when a model's default is
	// unknown. Every Codex model supports "medium".
	defaultEffort = "medium"

	slug        = "codex"
	displayName = "Codex (ChatGPT)"
)

// brandColor is the ChatGPT green, distinct enough from the openai provider
// dot to be recognizable in the selector.
var brandColor = lipgloss.Color("#19C37D")

// Provider implements provider.Provider for Codex subscription auth.
type Provider struct {
	store          *codexauth.Store
	client         *responses.Client
	authPath       string
	mu             sync.RWMutex
	catalog        []cachedModel
	effortOverride string
	now            func() time.Time
}

// New constructs a Codex provider. authPath is the path to the Codex auth.json
// file; when empty, the conventional location ($CODEX_HOME/auth.json or
// ~/.codex/auth.json) is used. A resolution error is deferred to ValidateKey so
// construction never fails and the provider can still register.
func New(authPath string) *Provider {
	if authPath == "" {
		if p, err := codexauth.DefaultPath(); err == nil {
			authPath = p
		}
	}
	store := codexauth.New(authPath)
	p := &Provider{
		store:    store,
		client:   responses.NewClient(defaultBaseURL, authAdapter{store: store}),
		authPath: authPath,
		catalog:  loadCatalog(authPath),
		now:      time.Now,
	}
	p.client.EffortFor = p.effortFor
	p.client.SummaryFor = p.summaryFor
	p.client.VisionFor = p.SupportsVision
	return p
}

// NewWithBaseURL is exposed for testing against an httptest server.
func NewWithBaseURL(authPath, baseURL string) *Provider {
	p := New(authPath)
	p.client = responses.NewClient(baseURL, authAdapter{store: p.store})
	p.client.EffortFor = p.effortFor
	p.client.SummaryFor = p.summaryFor
	p.client.VisionFor = p.SupportsVision
	return p
}

// effortFor returns the reasoning effort to send for a model, using the Codex
// CLI's per-model default from the cache when known.
func (p *Provider) effortFor(model string) string {
	return p.ReasoningEffort(model)
}

// ReasoningEffort returns the effective level for model: a supported user
// override when set, otherwise the model's cache-advertised default. For a
// model missing from the catalog (a stale cache, say) the override is still
// sent when some catalogued model supports it, since the backend is the
// better judge than an out-of-date list.
func (p *Provider) ReasoningEffort(model string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if m, ok := p.lookup(model); ok {
		if p.effortOverride != "" && supportsReasoningEffort(m, p.effortOverride) {
			return p.effortOverride
		}
		if m.DefaultEffort != "" {
			return m.DefaultEffort
		}
		return defaultEffort
	}
	if p.effortOverride != "" && p.anyModelSupports(p.effortOverride) {
		return p.effortOverride
	}
	return defaultEffort
}

// lookup returns the catalog entry for model, hidden entries included.
// Callers hold p.mu.
func (p *Provider) lookup(model string) (cachedModel, bool) {
	for _, m := range p.catalog {
		if m.Slug == model {
			return m, true
		}
	}
	return cachedModel{}, false
}

// anyModelSupports reports whether some catalogued model offers effort.
// Callers hold p.mu.
func (p *Provider) anyModelSupports(effort string) bool {
	for _, m := range p.catalog {
		if supportsReasoningEffort(m, effort) {
			return true
		}
	}
	return false
}

// RecognizesModel reports whether model is in the account's catalog,
// including models the backend hides from the picker. /model uses it so a
// user can return to a legacy model they still have configured.
func (p *Provider) RecognizesModel(model string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.lookup(model)
	return ok
}

func (p *Provider) ReasoningEfforts(model string) []provider.ReasoningEffort {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if m, ok := p.lookup(model); ok {
		return append([]provider.ReasoningEffort(nil), m.SupportedEfforts...)
	}
	return nil
}

// SetReasoningEffort sets the provider-wide override used for the active
// model. "default", "auto", or an empty value clears it. A model missing from
// the catalog accepts any level some catalogued model offers.
func (p *Provider) SetReasoningEffort(model, effort string) error {
	effort = normalizeEffort(effort)
	p.mu.Lock()
	defer p.mu.Unlock()
	if effort == "" {
		p.effortOverride = ""
		return nil
	}
	if m, ok := p.lookup(model); ok {
		if !supportsReasoningEffort(m, effort) {
			return fmt.Errorf("reasoning effort %q is not supported by %s", effort, model)
		}
	} else if !p.anyModelSupports(effort) {
		return fmt.Errorf("reasoning effort %q is not offered by any Codex model", effort)
	}
	p.effortOverride = effort
	return nil
}

// SetConfiguredReasoningEffort applies [providers.codex] reasoning_effort.
// Unlike SetReasoningEffort it is not checked against a model: the factory
// runs before the active model is settled, and the value has to survive a
// switch to a model that supports it. ReasoningEffort applies it per model,
// and ModelNotices reports when the active model cannot use it.
func (p *Provider) SetConfiguredReasoningEffort(effort string) {
	p.mu.Lock()
	p.effortOverride = normalizeEffort(effort)
	p.mu.Unlock()
}

// OffersReasoningEffort reports whether some catalogued model offers effort.
// An empty, "default" or "auto" value always passes. Startup and doctor use
// it to flag a [providers.codex] reasoning_effort that no model can use.
func (p *Provider) OffersReasoningEffort(effort string) bool {
	effort = normalizeEffort(effort)
	if effort == "" {
		return true
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.anyModelSupports(effort)
}

func normalizeEffort(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "default" || effort == "auto" {
		return ""
	}
	return effort
}

// ModelNotices returns warnings to show when model becomes active: a
// scheduled or past retirement from the cache's upgrade metadata, and a
// reasoning-effort override the model cannot use.
func (p *Provider) ModelNotices(model string) []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var notices []string
	m, known := p.lookup(model)
	if known && m.Upgrade != nil {
		name := firstNonEmpty(m.Display, m.Slug)
		target := m.Upgrade.Model
		switch {
		case m.Upgrade.RetirementAt.IsZero():
			notices = append(notices, fmt.Sprintf("%s is being retired; switch with /model %s", name, target))
		case p.now().Before(m.Upgrade.RetirementAt):
			notices = append(notices, fmt.Sprintf("%s retires on %s; switch with /model %s",
				name, m.Upgrade.RetirementAt.UTC().Format("2006-01-02"), target))
		default:
			notices = append(notices, fmt.Sprintf("%s was retired on %s; switch with /model %s",
				name, m.Upgrade.RetirementAt.UTC().Format("2006-01-02"), target))
		}
	}
	if p.effortOverride != "" {
		supported := p.anyModelSupports(p.effortOverride)
		if known {
			supported = supportsReasoningEffort(m, p.effortOverride)
		}
		if !supported {
			effective := defaultEffort
			if known && m.DefaultEffort != "" {
				effective = m.DefaultEffort
			}
			notices = append(notices, fmt.Sprintf("reasoning effort %q is not supported by %s; using %q",
				p.effortOverride, model, effective))
		}
	}
	return notices
}

func supportsReasoningEffort(model cachedModel, effort string) bool {
	for _, option := range model.SupportedEfforts {
		if option.ID == effort {
			return true
		}
	}
	return false
}

// summaryFor returns the reasoning.summary value to request for a model:
// "auto" when the model accepts the parameter, "" to omit it when it doesn't
// (gpt-5.3-codex-spark rejects it with a 400). Requesting "auto" makes live
// "thinking" appear on models that stream summaries (gpt-5.4/5.5) and is
// harmlessly ignored by those that don't (the gpt-5.6 family). Unknown models
// default to "auto".
func (p *Provider) summaryFor(model string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, m := range p.catalog {
		if m.Slug == model {
			if m.SummarySupported {
				return "auto"
			}
			return ""
		}
	}
	return "auto"
}

func (p *Provider) Name() string               { return displayName }
func (p *Provider) Slug() string               { return slug }
func (p *Provider) BrandColor() lipgloss.Color { return brandColor }

// ValidateKey ignores the key argument (Codex is keyless) and instead confirms
// that a ChatGPT subscription login is present in auth.json. It does not force
// a token refresh: an expired access token is refreshed reactively on the first
// request, so startup does not fail just because the token has aged out.
func (p *Provider) ValidateKey(_ context.Context, _ string) error {
	if err := p.store.Available(); err != nil {
		return err
	}
	return nil
}

// ListModels returns the account's Codex models, read from the Codex CLI's
// live models_cache.json when available and a static fallback otherwise. It
// performs no network call — the ChatGPT backend exposes no model-listing
// endpoint for subscription auth. The cache is re-read each call so newly
// available models appear without restarting packetcode.
func (p *Provider) ListModels(_ context.Context) ([]provider.Model, error) {
	catalog := loadCatalog(p.authPath)
	p.mu.Lock()
	p.catalog = catalog
	p.mu.Unlock()
	return toProviderModels(catalog), nil
}

func (p *Provider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	if req.ReasoningEffort != "" {
		p.mu.RLock()
		model, ok := p.lookup(req.Model)
		p.mu.RUnlock()
		if !ok || !supportsReasoningEffort(model, req.ReasoningEffort) {
			return nil, fmt.Errorf("reasoning effort is not available for %s", req.Model)
		}
	}
	return p.client.ChatCompletion(ctx, req)
}

// Pricing reports $0 — a ChatGPT subscription bills a flat rate, not per token.
func (p *Provider) Pricing(string) (float64, float64) { return 0, 0 }
func (p *Provider) PricingSource() string             { return "subscription" }

func (p *Provider) ContextWindow(modelID string) int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, m := range p.catalog {
		if m.Slug == modelID && m.Context > 0 {
			return m.Context
		}
	}
	return defaultContextWindow
}

func (p *Provider) SupportsTools(string) bool { return true }

// Subscription capabilities come from the active account's model cache.
// A missing modalities list or a static fallback cannot authorize upload.
func (p *Provider) SupportsVision(modelID string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	m, ok := p.lookup(modelID)
	return ok && m.Vision
}

// authAdapter bridges codexauth.Store to the responses.Auth interface,
// projecting the token struct down to the two strings the wire client needs.
type authAdapter struct {
	store *codexauth.Store
}

func (a authAdapter) Token(ctx context.Context) (string, string, error) {
	t, err := a.store.Token(ctx)
	if err != nil {
		return "", "", err
	}
	return t.AccessToken, t.AccountID, nil
}

func (a authAdapter) Refresh(ctx context.Context) (string, string, error) {
	t, err := a.store.Refresh(ctx)
	if err != nil {
		return "", "", fmt.Errorf("refresh codex token: %w", err)
	}
	return t.AccessToken, t.AccountID, nil
}
