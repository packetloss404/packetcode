// Package minimax implements provider.Provider against MiniMax's
// OpenAI-compatible chat-completions endpoint.
//
// MiniMax's protocol is identical to OpenAI's at the wire level, so this
// package is little more than a thin shell over openaicompat.Client with
// MiniMax-specific identity, base URL, fallback model list, and pricing.
package minimax

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"

	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openaicompat"
)

const (
	defaultBaseURL = "https://api.minimax.io/v1"
	DefaultModel   = "MiniMax-M3"
	slug           = "minimax"
	displayName    = "MiniMax"
)

var brandColor = lipgloss.Color("#FF8C00")

type Provider struct {
	provider.CatalogMetadata
	client *openaicompat.Client
	mu     sync.RWMutex
	effort string
}

func New(apiKey string) *Provider {
	return NewWithBaseURL(defaultBaseURL, apiKey)
}

// NewWithBaseURL builds the client with interleaved thinking enabled. MiniMax's
// M2.x/M3 models reason between tool calls and return that chain inline in
// <think> blocks; their tool-use guide requires the complete response —
// thinking included — to be appended to the conversation history, preserving
// the tags exactly. Without this the reasoning chain both leaks into the
// visible transcript and is lost on every tool-calling turn.
func NewWithBaseURL(baseURL, apiKey string) *Provider {
	client := openaicompat.NewClient(baseURL, apiKey)
	client.InterleavedThinking = true
	p := &Provider{client: client}
	client.ReasoningOrigin = p.ReasoningOrigin
	client.ExtraChatFields = p.chatFields
	return p
}

func (p *Provider) Name() string { return displayName }
func (p *Provider) Slug() string { return slug }

// Only known interleaved-thinking models can replay their own history.
// Bind the endpoint without putting its URL or API key in the session.
func (p *Provider) ReasoningOrigin(modelID string) string {
	if !pricingTable[modelID].ReplayThinking || p.client.BaseURL == "" {
		return ""
	}
	return fmt.Sprintf("minimax/think/v1/%x/%s", sha256.Sum256([]byte(p.client.BaseURL)), modelID)
}

func (p *Provider) ReasoningReplayBytes(modelID string, messages []provider.Message) int {
	return p.client.ReasoningReplayBytes(modelID, messages)
}

func (p *Provider) BrandColor() lipgloss.Color { return brandColor }

func (p *Provider) ValidateKey(ctx context.Context, apiKey string) error {
	return p.client.ValidateKey(ctx, apiKey)
}

// ListModels asks the upstream catalog first; if MiniMax responds with an
// error or an empty list (their /models endpoint is not always available),
// we fall back to the curated list in pricing.go so the selector still
// shows something usable.
func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	raw, err := p.client.ListModels(ctx)
	if err != nil || len(raw) == 0 {
		return p.fallback(), nil
	}
	out := make([]provider.Model, 0, len(raw))
	for _, m := range raw {
		in, outRate := p.Pricing(m.ID)
		out = append(out, provider.Model{
			ID:            m.ID,
			DisplayName:   m.ID,
			ContextWindow: p.ContextWindow(m.ID),
			SupportsTools: p.SupportsTools(m.ID),
			InputPer1M:    in,
			OutputPer1M:   outRate,
		})
	}
	return prioritizeDefaultModel(out), nil
}

func (p *Provider) fallback() []provider.Model {
	out := make([]provider.Model, 0, len(fallbackModels))
	for _, id := range fallbackModels {
		in, outRate := p.Pricing(id)
		out = append(out, provider.Model{
			ID:            id,
			DisplayName:   id,
			ContextWindow: p.ContextWindow(id),
			SupportsTools: p.SupportsTools(id),
			InputPer1M:    in,
			OutputPer1M:   outRate,
		})
	}
	return prioritizeDefaultModel(out)
}

func (p *Provider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	return p.client.ChatCompletion(ctx, req)
}

func (p *Provider) Pricing(modelID string) (float64, float64) {
	entry := pricingTable[modelID]
	return p.CatalogPricing(slug, modelID, entry.Input, entry.Output)
}

func (p *Provider) ContextWindow(modelID string) int {
	fallback := pricingTable[modelID].ContextWindow
	if fallback <= 0 {
		fallback = 245_000
	}
	return p.CatalogWindow(slug, modelID, fallback, 0)
}

func (p *Provider) SupportsTools(modelID string) bool {
	if entry, ok := pricingTable[modelID]; ok {
		return p.CatalogTools(slug, modelID, entry.SupportsTools)
	}
	return p.CatalogTools(slug, modelID, true)
}

func prioritizeDefaultModel(models []provider.Model) []provider.Model {
	for i, m := range models {
		if m.ID != DefaultModel {
			continue
		}
		if i == 0 {
			return models
		}
		out := make([]provider.Model, 0, len(models))
		out = append(out, m)
		out = append(out, models[:i]...)
		out = append(out, models[i+1:]...)
		return out
	}
	return models
}
