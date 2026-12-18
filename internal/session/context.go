package session

import (
	"fmt"
	"slices"

	"github.com/packetcode/packetcode/internal/provider"
)

// Keep diagnostic history small even for long-running tool loops. The session
// already owns the transcript. Samples contain only counters and flags.
const contextSampleLimit = 32

// RequestContext carries the active window and optional local estimates.
// Estimates never enter provider.Usage, the cost tracker or job budgets.
type RequestContext struct {
	Quote           *provider.Quote // Captured for this request only, never an extrapolation from the context gauge.
	Measured        bool            // Inclusive totals present, including a real zero.
	Unconfirmed     bool            // Dispatched without a trustworthy final receipt.
	Window          int
	EstimatedInput  int
	EstimatedOutput int
}

// ContextSample describes one model request. Cached input and reasoning are
// subsets of the two counts, never additional occupancy.
type ContextSample struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	Window          int  `json:"window,omitempty"`
	CacheRead       int  `json:"cache_read,omitempty"`
	CacheCreation   int  `json:"cache_creation,omitempty"`
	Reasoning       int  `json:"reasoning,omitempty"`
	InputEstimated  bool `json:"input_estimated,omitempty"`
	OutputEstimated bool `json:"output_estimated,omitempty"`
}

// RecordEstimatedContext updates only the local gauge and request history.
func (m *Manager) RecordEstimatedContext(request RequestContext) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == nil {
		return fmt.Errorf("record estimated context: no current session")
	}
	next := *m.current
	next.ContextSamples = slices.Clone(next.ContextSamples)
	next.recordContext(provider.Usage{}, request)
	return m.publishSessionLocked(next)
}

func (s *Session) recordContext(usage provider.Usage, request RequestContext) {
	if request.Unconfirmed {
		s.TokenUsage.UnconfirmedRequests++
	}
	sample := ContextSample{
		InputTokens:   usage.InputTokens,
		OutputTokens:  usage.OutputTokens,
		Window:        request.Window,
		CacheRead:     usage.CacheReadInputTokens,
		CacheCreation: usage.CacheCreationInputTokens,
		Reasoning:     usage.ReasoningTokens,
	}
	if !request.Measured && sample.InputTokens == 0 && request.EstimatedInput > 0 {
		sample.InputTokens = request.EstimatedInput
		sample.InputEstimated = true
	}
	if !request.Measured && sample.InputTokens <= 0 {
		// An output-only report without request data cannot replace the gauge.
		return
	}
	if !request.Measured && sample.OutputTokens == 0 && request.EstimatedOutput > 0 {
		sample.OutputTokens = request.EstimatedOutput
		sample.OutputEstimated = true
	}
	s.TokenUsage.ContextTokens = sample.InputTokens + sample.OutputTokens
	s.TokenUsage.ContextEstimated = sample.InputEstimated || sample.OutputEstimated
	s.TokenUsage.ContextCacheCreation = sample.CacheCreation
	s.TokenUsage.ContextCacheRead = sample.CacheRead

	if len(s.ContextSamples) >= contextSampleLimit {
		copy(s.ContextSamples, s.ContextSamples[len(s.ContextSamples)-contextSampleLimit+1:])
		s.ContextSamples = s.ContextSamples[:contextSampleLimit-1]
	}
	s.ContextSamples = append(s.ContextSamples, sample)
}
