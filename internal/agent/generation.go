package agent

import (
	"slices"

	"github.com/packetcode/packetcode/internal/provider"
)

// Generation holds ephemeral overrides for a single chat, provider and
// model. Background agents have their own Agent and cannot inherit them.
type Generation struct {
	MaxTokens int
	Effort    string
}

type generationKey struct{ session, slug, model string }

// Recheck capabilities on every use. Discovery can replace a catalog
// between opening the picker and dispatching a follow-up request.
func (g Generation) supported(p provider.Provider, model string) Generation {
	if g.MaxTokens != 0 {
		if limits, ok := p.(provider.OutputLimiter); ok {
			g.MaxTokens = max(0, min(limits.OutputTokenLimit(model), g.MaxTokens))
		} else {
			g.MaxTokens = 0
		}
	}
	if g.Effort != "" {
		c, ok := p.(provider.ReasoningEffortController)
		if !ok || !slices.ContainsFunc(c.ReasoningEfforts(model), func(e provider.ReasoningEffort) bool { return e.ID == g.Effort }) {
			g.Effort = ""
		}
	}
	return g
}

func (a *Agent) Generation(session string, p provider.Provider, model string) Generation {
	value, _ := a.generation.Load(generationKey{session, p.Slug(), model})
	opts, _ := value.(Generation)
	return opts.supported(p, model)
}

func (a *Agent) SetGeneration(session string, p provider.Provider, model string, g Generation) bool {
	if session == "" || model == "" || g != g.supported(p, model) {
		return false
	}
	key := generationKey{session, p.Slug(), model}
	if g == (Generation{}) {
		a.generation.Delete(key)
	} else {
		a.generation.Store(key, g)
	}
	return true
}
