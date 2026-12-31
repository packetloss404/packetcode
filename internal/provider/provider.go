package provider

import (
	"context"

	"github.com/charmbracelet/lipgloss"
)

// Provider is the contract every LLM backend implements. Implementations
// must be safe for concurrent use — the agent loop can issue parallel
// ListModels and ChatCompletion calls during startup.
type Provider interface {
	// Identity. Slug is the lowercase token used in config files and slash
	// commands; Name is the human display label; BrandColor is the dot in
	// the provider selector and top bar.
	Name() string
	Slug() string
	BrandColor() lipgloss.Color

	// ValidateKey performs a cheap authenticated request (typically a
	// model list) to confirm the key is accepted. Returns nil on success.
	// Keyless providers can use this to validate reachability instead.
	ValidateKey(ctx context.Context, apiKey string) error

	// ListModels enumerates models available to the current key. The
	// result populates the model selector and the cost tracker pricing
	// fallback.
	ListModels(ctx context.Context) ([]Model, error)

	// ChatCompletion opens a streaming completion. The returned channel is
	// closed by the provider when the stream terminates (Done or Error
	// event). Cancelling ctx must close the channel promptly.
	ChatCompletion(ctx context.Context, req ChatRequest) (<-chan StreamEvent, error)

	// Pricing returns USD per 1M input/output tokens for the named model.
	// Returns (0, 0) for free or local models, or for unknown IDs.
	Pricing(modelID string) (inputPer1M float64, outputPer1M float64)

	// ContextWindow returns the model's maximum input context in tokens.
	// Returns 0 if unknown.
	ContextWindow(modelID string) int

	// SupportsTools reports whether the model can handle native function
	// calling. False for some local Ollama models; callers omit native
	// tool definitions and may warn the model that tools are unavailable.
	SupportsTools(modelID string) bool
}

// ModelPreparer resolves catalog-dependent capabilities off the UI loop.
type ModelPreparer interface {
	PrepareModel(context.Context, string)
}

// ModelMetadataReporter returns one local snapshot without starting discovery.
// Check Catalog.ContextReported and Catalog.ToolsReported independently.
// A missing row returns the zero value.
type ModelMetadataReporter interface {
	CachedModel(model string) Model
}

// WindowPreparer runs before an interactive compaction decision. No prompt
// or session content is sent to fetch a model catalog.
type WindowPreparer interface {
	ModelPreparer
	ModelMetadataReporter
	NeedsModelPreparation() bool
}

// OutputLimiter is implemented only when the adapter can send a per-request
// ceiling. The ceiling can be further reduced by the available context.
type OutputLimiter interface {
	OutputTokenLimit(modelID string) int
}

// ReasoningOrigin identifies a compatible replay route. The adapter opts
// in per model. A provider slug or the current session settings alone
// cannot establish where an earlier message came from.
func ReasoningOrigin(p Provider, modelID string) string {
	if replay, ok := p.(interface{ ReasoningOrigin(string) string }); ok {
		return replay.ReasoningOrigin(modelID)
	}
	return ""
}

// ReasoningEffortController is an optional provider capability. The App uses
// it for /effort without widening the base Provider contract for backends that
// do not expose reasoning controls.
type ReasoningEffortController interface {
	ReasoningEffort(modelID string) string
	ReasoningEfforts(modelID string) []ReasoningEffort
	SetReasoningEffort(modelID, effort string) error
}

// ModelRecognizer is an optional provider capability for catalogs that hold
// models ListModels leaves out, such as models the backend hides from pickers
// but still serves. Model validation accepts a recognized ID.
type ModelRecognizer interface {
	RecognizesModel(modelID string) bool
}

// LocalModelCatalog is optional for providers that can select and validate
// a default without an authenticated catalog request. These checks must be
// local, since the registry can hold its lock during activation.
type LocalModelCatalog interface {
	DefaultModelID() string
	ValidateModel(modelID string) error
}

// ModelNoticer is an optional provider capability: warnings to show when a
// model becomes active, such as a scheduled retirement or a configured
// setting the model cannot use. Each notice is one line.
type ModelNoticer interface {
	ModelNotices(modelID string) []string
}
