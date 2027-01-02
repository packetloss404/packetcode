// Package subq implements SubQ Savant via stateless Chat Completions.
package subq

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
)

const (
	Slug           = "subq"
	DefaultBaseURL = "https://api.subq.ai/v1"
	Savant14       = "subq-savant-1.4"
	Savant15       = "subq-savant-1.5"
	DefaultModel   = Savant15
	LatestModel    = "subq-savant-latest"
	ModelChoices   = Savant15 + ", " + Savant14 + " or " + LatestModel
	contextWindow  = openaicompat.SavantWindow
	// Non-promotional estimates per million text tokens. See docs/research/subq-provider.md.
	inputRate  = 0.10
	cacheRate  = 0.01
	outputRate = 0.50
)

type Provider struct {
	client *openaicompat.Client
	mu     sync.RWMutex
	effort string
	// catalogErr is the last discovery failure which fell back to the
	// pinned model. It is a notice, not a hard error: the key can still
	// work while the catalog is momentarily unavailable.
	catalogErr     error
	catalogVersion uint64
}

func New(key string) *Provider { return NewWithBaseURL(DefaultBaseURL, key) }

func NewWithBaseURL(baseURL, key string) *Provider {
	client := openaicompat.NewClient(baseURL, strings.TrimSpace(key))
	p := &Provider{client: client, effort: "high"}
	client.StrictStream = true
	client.HTTPClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Negotiate HTTP/2 where supported. The Savant sender makes generation
	// bodies non-rewindable, including when a peer resets an HTTP/2 stream.
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if defaults, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = defaults.Clone()
	}
	transport.DisableKeepAlives = true
	transport.Protocols = new(http.Protocols)
	transport.Protocols.SetHTTP1(true)
	transport.Protocols.SetHTTP2(true)
	client.HTTPClient.Transport = transport
	client.ExtraChatFields = p.chatFields
	return p
}

// ForJob freezes effort at spawn. The HTTP client is immutable and safe to share.
func (p *Provider) ForJob() provider.Provider {
	bound := NewWithBaseURL(p.client.BaseURL, p.client.APIKey)
	bound.client.HTTPClient = p.client.HTTPClient
	bound.effort = p.ReasoningEffort(DefaultModel)
	return bound
}

func (*Provider) Name() string               { return "SubQ" }
func (*Provider) Slug() string               { return Slug }
func (*Provider) BrandColor() lipgloss.Color { return "#27B6A1" }

// /models reports IDs without endpoint or tool capabilities. Only enable
// reviewed chat models. Snap is a Decisions model, even on the same account.
func IsChatModel(id string) bool { return id == Savant15 || id == Savant14 || id == LatestModel }

func (*Provider) RecognizesModel(id string) bool { return IsChatModel(id) }
func (*Provider) DefaultModelID() string         { return DefaultModel }
func (*Provider) ValidateModel(id string) error {
	if !IsChatModel(id) {
		return fmt.Errorf("unsupported SubQ chat model %q; choose %s", id, ModelChoices)
	}
	return nil
}
func (*Provider) SupportsTools(id string) bool { return IsChatModel(id) }

// ModelNotices reports a discovery failure which left the pinned model as the
// only choice, so the picker's short list is not mistaken for the real catalog.
func (p *Provider) ModelNotices(id string) []string {
	if !IsChatModel(id) {
		return nil
	}
	p.mu.RLock()
	err := p.catalogErr
	p.mu.RUnlock()
	if err == nil {
		return nil
	}
	return []string{"SubQ model list unavailable. The picker shows " + DefaultModel + " as a fallback: " + provider.SanitizeDiagnostic(err.Error(), p.client.APIKey)}
}
func (*Provider) ContextWindow(id string) int {
	if IsChatModel(id) {
		return contextWindow
	}
	return 0
}

func (*Provider) Pricing(id string) (float64, float64) {
	if IsChatModel(id) {
		return inputRate, outputRate
	}
	return 0, 0
}
func (*Provider) CacheMultipliers(string) (float64, float64) { return cacheRate / inputRate, 1 }

func (p *Provider) ValidateKey(ctx context.Context, key string) error {
	return p.client.ValidateKey(ctx, strings.TrimSpace(key))
}

func model(id string) provider.Model {
	name := "SubQ Savant 1.4"
	switch id {
	case Savant15:
		name = "SubQ Savant 1.5"
	case LatestModel:
		name = "SubQ Savant (latest)"
	}
	return provider.Model{ID: id, DisplayName: name, SupportsTools: true, ContextWindow: contextWindow, InputPer1M: inputRate, OutputPer1M: outputRate}
}

func fallbackCatalog() []provider.Model {
	m := model(DefaultModel)
	m.Catalog.Fallback = true
	return []provider.Model{m}
}

func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.client.APIKey == "" {
		return fallbackCatalog(), nil
	}
	// Match the registry's refresh ordering. A late failure must not
	// reintroduce an obsolete warning after a successful refresh.
	p.mu.Lock()
	p.catalogVersion++
	version := p.catalogVersion
	p.mu.Unlock()
	// Leave room to return the pinned fallback before the picker's deadline.
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := p.client.ListModels(listCtx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil && len(raw) == 0 {
		err = errors.New("empty model catalog")
	}
	var status *openaicompat.ModelListError
	rejected := errors.As(err, &status) && (status.Status/100 == 3 || status.Status == http.StatusUnauthorized || status.Status == http.StatusForbidden)
	p.mu.Lock()
	if version == p.catalogVersion {
		p.catalogErr = err
		if rejected {
			p.catalogErr = nil
		}
	}
	p.mu.Unlock()
	if rejected {
		return nil, err
	}
	if err != nil {
		return fallbackCatalog(), nil
	}
	var out []provider.Model
	for _, id := range []string{Savant15, Savant14, LatestModel} {
		for _, m := range raw {
			if m.ID == id {
				out = append(out, model(id))
				break
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("SubQ lists no supported Savant chat models for this key")
	}
	return out, nil
}

func (*Provider) OutputTokenLimit(id string) int {
	if IsChatModel(id) {
		return contextWindow
	}
	return 0
}

func (*Provider) ReasoningEfforts(id string) []provider.ReasoningEffort {
	if !IsChatModel(id) {
		return nil
	}
	return []provider.ReasoningEffort{
		{ID: "low", Description: "Less reasoning"},
		{ID: "high", Description: "Default"},
		{ID: "max", Description: "Most reasoning"},
	}
}

func (p *Provider) ReasoningEffort(id string) string {
	if !IsChatModel(id) {
		return ""
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.effort
}

func (p *Provider) SetReasoningEffort(id, effort string) error {
	if err := p.ValidateModel(id); err != nil {
		return err
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	switch effort {
	case "", "default", "auto":
		effort = "high"
	case "low", "high", "max":
	default:
		return fmt.Errorf("SubQ supports low, high or max reasoning effort")
	}
	p.mu.Lock()
	p.effort = effort
	p.mu.Unlock()
	return nil
}

func (p *Provider) chatFields(req provider.ChatRequest) (map[string]any, error) {
	effort := p.ReasoningEffort(req.Model)
	if req.ReasoningEffort != "" {
		switch req.ReasoningEffort {
		case "low", "high", "max":
			effort = req.ReasoningEffort
		default:
			return nil, fmt.Errorf("unsupported SubQ reasoning effort")
		}
	}
	fields := map[string]any{"reasoning_effort": effort}
	if req.MaxTokens > 0 {
		fields["max_tokens"] = req.MaxTokens
	}
	if req.SessionID != "" {
		// Never expose a raw session identifier, workspace or prompt as a key.
		fields["prompt_cache_key"] = fmt.Sprintf("%x", sha256.Sum256([]byte("packetcode:subq:"+req.SessionID)))
	}
	return fields, nil
}

func (p *Provider) EstimateInput(req provider.ChatRequest) (int, error) {
	return p.client.SavantEstimate(req)
}

func (p *Provider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.client.APIKey == "" {
		return nil, fmt.Errorf("SubQ requires PACKETCODE_SUBQ_API_KEY or a configured API key")
	}
	if err := p.ValidateModel(req.Model); err != nil {
		return nil, err
	}
	if req.MaxTokens < 0 || req.MaxTokens > contextWindow {
		return nil, fmt.Errorf("SubQ output reservation is outside the shared context window")
	}
	return p.client.ChatCompletion(ctx, req)
}
