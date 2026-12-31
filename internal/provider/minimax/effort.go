package minimax

import (
	"fmt"
	"strings"

	"github.com/packetcode/packetcode/internal/provider"
)

// MiniMax documents two distinct controls. Never infer support by prefix.
// https://platform.minimax.io/docs/api-reference/text-openai-api
func (*Provider) ReasoningEfforts(model string) []provider.ReasoningEffort {
	switch model {
	case "MiniMax-M3":
		return []provider.ReasoningEffort{{ID: "off", Description: "Disable thinking"}, {ID: "adaptive", Description: "Let the model decide"}}
	case "MiniMax-M4", "MiniMax-M4-Highspeed", "MiniMax-M3.1-Flash":
		return []provider.ReasoningEffort{{ID: "low"}, {ID: "medium"}, {ID: "high"}, {ID: "xhigh"}, {ID: "max"}}
	}
	return nil
}

func (p *Provider) supports(model, effort string) bool {
	for _, option := range p.ReasoningEfforts(model) {
		if option.ID == effort {
			return true
		}
	}
	return false
}

func normalize(effort string) string {
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "auto" || effort == "default" {
		return ""
	}
	return effort
}

// The active model may come from a restored chat or --model, after
// construction. Validate the configured preference against each request.
func (p *Provider) SetConfiguredReasoningEffort(effort string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.effort = normalize(effort)
}

func (p *Provider) configured() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.effort
}

func (p *Provider) SetReasoningEffort(model, effort string) error {
	effort = normalize(effort)
	if effort != "" && !p.supports(model, effort) {
		return fmt.Errorf("unsupported MiniMax setting for this model, use /effort to list choices")
	}
	p.SetConfiguredReasoningEffort(effort)
	return nil
}

func (p *Provider) ReasoningEffort(model string) string {
	if len(p.ReasoningEfforts(model)) == 0 {
		return ""
	}
	if e := p.configured(); p.supports(model, e) {
		return e
	}
	return "default"
}

func (p *Provider) ModelNotices(model string) []string {
	if e := p.configured(); e != "" && !p.supports(model, e) {
		return []string{"The configured MiniMax effort is unavailable on this model. Using the model default."}
	}
	return nil
}

func (p *Provider) chatFields(req provider.ChatRequest) (map[string]any, error) {
	effort := p.ReasoningEffort(req.Model)
	if req.ReasoningEffort != "" {
		effort = req.ReasoningEffort
		if !p.supports(req.Model, effort) {
			return nil, fmt.Errorf("invalid MiniMax effort for this model")
		}
	}
	switch effort {
	case "", "default":
		return nil, nil
	case "off":
		return map[string]any{"thinking": map[string]string{"type": "disabled"}}, nil
	case "adaptive":
		return map[string]any{"thinking": map[string]string{"type": "adaptive"}}, nil
	default:
		return map[string]any{"reasoning_effort": effort}, nil
	}
}

// A later /effort change must not affect an already running job.
func (p *Provider) ForJob() provider.Provider {
	bound := NewWithBaseURL(p.client.BaseURL, p.client.APIKey)
	bound.client.HTTPClient = p.client.HTTPClient
	bound.CatalogMetadata = p.CatalogMetadata
	bound.effort = p.configured()
	return bound
}
