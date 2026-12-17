// Package anthropic implements provider.Provider for the Claude Messages API.
package anthropic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/packetcode/packetcode/internal/provider"
)

const (
	defaultBaseURL   = "https://api.anthropic.com/v1"
	anthropicVersion = "2023-06-01"
	DefaultModel     = "claude-opus-4-8"
	defaultMaxTokens = 8192
	slug             = "anthropic"
	displayName      = "Anthropic"
)

var brandColor = lipgloss.Color("#D97757")

type Provider struct {
	provider.CatalogMetadata
	baseURL    string
	apiKey     string
	httpClient *http.Client
	maxTokens  int
	mu         sync.RWMutex
	discovered map[string]modelLimits
}

type modelLimits struct {
	input, output int
	vision        bool
	tools         *bool
}

// NewWithMaxTokens applies an optional per-generation ceiling.
func NewWithMaxTokens(apiKey string, ceiling int) *Provider {
	p := New(apiKey)
	p.maxTokens = max(0, ceiling)
	return p
}

func New(apiKey string) *Provider {
	return NewWithBaseURL(defaultBaseURL, apiKey)
}

func NewWithBaseURL(baseURL, apiKey string) *Provider {
	return &Provider{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		httpClient: &http.Client{},
	}
}

func (p *Provider) Name() string               { return displayName }
func (p *Provider) Slug() string               { return slug }
func (p *Provider) BrandColor() lipgloss.Color { return brandColor }

func (p *Provider) ValidateKey(ctx context.Context, apiKey string) error {
	if apiKey == "" {
		return fmt.Errorf("api key is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/models", nil)
	if err != nil {
		return err
	}
	p.setHeaders(req, apiKey)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("validate key: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		return fmt.Errorf("validate key: status %d: %s", resp.StatusCode, message)
	}
	return nil
}

type modelsResponse struct {
	Data []struct {
		ID             string `json:"id"`
		DisplayName    string `json:"display_name"`
		MaxInputTokens int    `json:"max_input_tokens"`
		MaxTokens      int    `json:"max_tokens"`
		Capabilities   struct {
			Tools      *bool `json:"tools"`
			ImageInput *struct {
				Supported bool `json:"supported"`
			} `json:"image_input"`
		} `json:"capabilities"`
	} `json:"data"`
}

func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	p.setHeaders(req, p.apiKey)
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		return nil, fmt.Errorf("list models: status %d: %s", resp.StatusCode, message)
	}

	var parsed modelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode models: %w", err)
	}

	out := make([]provider.Model, 0, len(parsed.Data))
	discovered := make(map[string]modelLimits, len(parsed.Data))
	for _, m := range parsed.Data {
		vision := catalogVision(m.ID)
		if m.Capabilities.ImageInput != nil {
			vision = m.Capabilities.ImageInput.Supported
		}
		discovered[m.ID] = modelLimits{input: m.MaxInputTokens, output: m.MaxTokens, vision: vision, tools: m.Capabilities.Tools}
		in, outRate := p.Pricing(m.ID)
		ctxWindow := p.CatalogWindow(slug, m.ID, catalogWindow(m.ID), m.MaxInputTokens)
		supportsTools := p.supportsTools(m.ID, m.Capabilities.Tools)
		display := m.DisplayName
		if display == "" {
			display = m.ID
		}
		out = append(out, provider.Model{
			ID:            m.ID,
			DisplayName:   display,
			ContextWindow: ctxWindow,
			SupportsTools: supportsTools,
			Catalog:       provider.CatalogInfo{Vision: vision},
			InputPer1M:    in,
			OutputPer1M:   outRate,
		})
	}
	p.mu.Lock()
	p.discovered = discovered
	p.mu.Unlock()
	return prioritizeDefaultModel(out), nil
}

func (p *Provider) SupportsInputTokenCount(modelID string) bool {
	return modelID != ""
}

// Use the account catalog when available. The fallback covers only
// documented Claude vision models that can be selected before discovery.
func (p *Provider) SupportsVision(modelID string) bool {
	p.mu.RLock()
	entry, ok := p.discovered[modelID]
	p.mu.RUnlock()
	if ok {
		return entry.vision
	}
	return catalogVision(modelID)
}

func catalogVision(modelID string) bool {
	switch modelID {
	case "claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5",
		"claude-fable-5", "claude-opus-4-8", "claude-opus-4-7", "claude-opus-4-6", "claude-opus-4-5",
		"claude-sonnet-5", "claude-sonnet-4-6", "claude-sonnet-4-5", "claude-haiku-4-5", "claude-haiku-4-5-20251001":
		return true
	}
	return false
}

func (p *Provider) CountInputTokens(ctx context.Context, req provider.ChatRequest) (int, error) {
	if provider.ValidateImages(req, p.SupportsVision) != nil {
		return 0, provider.ErrTokenCountUnavailable
	}
	wire, err := wireInput(req)
	if err != nil {
		return 0, provider.ErrTokenCountUnavailable
	}
	body := struct {
		Model    string            `json:"model"`
		Messages []wireMessage     `json:"messages"`
		System   []wireSystemBlock `json:"system,omitempty"`
		Tools    []wireTool        `json:"tools,omitempty"`
	}{wire.Model, wire.Messages, wire.System, wire.Tools}
	return provider.PostTokenCount(ctx, p.httpClient, p.baseURL+"/messages/count_tokens", body, "input_tokens", func(r *http.Request) {
		p.setHeaders(r, p.apiKey)
	})
}

func (p *Provider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	ctx = provider.WithImagePrivacy(ctx, req)
	wire, err := p.toWireRequest(req)
	if err != nil {
		return nil, err
	}
	buf, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}

	// Build the stall guard BEFORE issuing the request and bind the streaming
	// request/body to the derived context (sctx). When the guard fires on a
	// silent stall it cancels sctx, which closes the connection and unblocks
	// the parse loop's blocked read. sctx derives from ctx, so Ctrl+C still
	// propagates.
	guard, sctx := provider.NewStallGuard(ctx, provider.ConfiguredStallTimeout())

	newReq := func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(sctx, http.MethodPost, p.baseURL+"/messages", bytes.NewReader(buf))
		if err != nil {
			return nil, err
		}
		p.setHeaders(httpReq, p.apiKey)
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		return httpReq, nil
	}
	resp, err := provider.DoWithRetry(sctx, p.httpClient, provider.ConfiguredRetry(), newReq)
	if err != nil {
		guard.Stop()
		return nil, fmt.Errorf("request: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		_ = resp.Body.Close()
		guard.Stop()
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, message)
	}

	ch := make(chan provider.StreamEvent, 8)
	go parseSSE(ctx, sctx, guard, resp.Body, ch, wire.MaxTokens, provider.RequestCredentials(resp.Request)...)
	return ch, nil
}

// CacheMultipliers implements provider.CacheRated.
//
// Anthropic is the reason that interface exists: a cache read costs a tenth of
// fresh input, like everyone else, but a cache WRITE costs a premium over it.
// Costing writes at the plain input rate would understate a prompt that is
// being cached for the first time, which is every prompt at the start of a
// conversation.
func (p *Provider) CacheMultipliers(string) (read, write float64) {
	return 0.10, 1.25
}

func (p *Provider) Pricing(modelID string) (float64, float64) {
	entry := pricingTable[modelID]
	return p.CatalogPricing(slug, modelID, entry.Input, entry.Output)
}

func (p *Provider) ContextWindow(modelID string) int {
	return p.limits(modelID).input
}

func (p *Provider) OutputTokenLimit(modelID string) int {
	limit := p.limits(modelID).output
	if p.maxTokens > 0 {
		return min(p.maxTokens, limit)
	}
	return limit
}

func (p *Provider) limits(modelID string) modelLimits {
	p.mu.RLock()
	limits := p.discovered[modelID]
	p.mu.RUnlock()
	limits.input = p.CatalogWindow(slug, modelID, catalogWindow(modelID), limits.input)
	if limits.output <= 0 {
		limits.output = pricingTable[modelID].MaxOutput
	}
	if limits.output <= 0 {
		limits.output = defaultMaxTokens
	}
	return limits
}

func catalogWindow(modelID string) int {
	if entry, ok := pricingTable[modelID]; ok {
		return entry.ContextWindow
	}
	if strings.HasPrefix(modelID, "claude-") {
		return 200_000
	}
	return 0
}

func (p *Provider) SupportsTools(modelID string) bool {
	p.mu.RLock()
	tools := p.discovered[modelID].tools
	p.mu.RUnlock()
	return p.supportsTools(modelID, tools)
}

func (p *Provider) supportsTools(modelID string, discovered *bool) bool {
	if discovered != nil && !*discovered {
		return false
	}
	if entry, ok := pricingTable[modelID]; ok {
		return p.CatalogTools(slug, modelID, entry.SupportsTools)
	}
	return p.CatalogTools(slug, modelID, strings.HasPrefix(modelID, "claude-"))
}

func (p *Provider) setHeaders(req *http.Request, apiKey string) {
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", anthropicVersion)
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

type wireRequest struct {
	Model        string            `json:"model"`
	MaxTokens    int               `json:"max_tokens"`
	Messages     []wireMessage     `json:"messages"`
	System       []wireSystemBlock `json:"system,omitempty"`
	Tools        []wireTool        `json:"tools,omitempty"`
	Stream       bool              `json:"stream"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

type wireCacheControl struct {
	Type string `json:"type"`
}

type wireSystemBlock struct {
	Type         string            `json:"type"`
	Text         string            `json:"text"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

type wireMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type wireContentBlock struct {
	Type      string          `json:"type"`
	Source    *imageSource    `json:"source,omitempty"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

type wireTool struct {
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	InputSchema  json.RawMessage   `json:"input_schema"`
	CacheControl *wireCacheControl `json:"cache_control,omitempty"`
}

func (p *Provider) toWireRequest(req provider.ChatRequest) (wireRequest, error) {
	if err := provider.ValidateImages(req, p.SupportsVision); err != nil {
		return wireRequest{}, err
	}
	wr, err := wireInput(req)
	if err != nil {
		return wr, err
	}
	if req.MaxTokens < 0 {
		return wr, fmt.Errorf("max_tokens cannot be negative")
	}
	limits := p.limits(req.Model)
	wr.MaxTokens = limits.output
	for _, ceiling := range []int{p.maxTokens, req.MaxTokens} {
		if ceiling > 0 {
			wr.MaxTokens = min(wr.MaxTokens, ceiling)
		}
	}
	if limits.input > 0 {
		// Estimate the actual serialized blocks, including tool schemas,
		// using PacketCode's local three-byte heuristic. Never bill this.
		input, err := json.Marshal(wr)
		if err != nil {
			return wr, err
		}
		// Base64 is transport overhead. Reserve Claude's high-resolution
		// visual-token ceiling per image rather than tokenizing its bytes.
		textBytes, visual := len(input), 0
		for _, msg := range req.Messages {
			for _, img := range msg.Images {
				textBytes -= base64.StdEncoding.EncodedLen(len(img.Data))
				visual += 4784
			}
		}
		remaining := limits.input - (textBytes+2)/3 - visual
		if remaining <= 0 {
			return wr, fmt.Errorf("estimated input leaves no room for output in the %d token context window", limits.input)
		}
		wr.MaxTokens = min(wr.MaxTokens, remaining)
	}
	return wr, nil
}

func wireInput(req provider.ChatRequest) (wireRequest, error) {
	wr := wireRequest{
		Model:        req.Model,
		Stream:       true,
		CacheControl: &wireCacheControl{Type: "ephemeral"},
	}

	var system []string
	for _, m := range req.Messages {
		switch m.Role {
		case provider.RoleSystem:
			if strings.TrimSpace(m.Content) != "" {
				system = append(system, m.Content)
			}
		case provider.RoleUser:
			blocks := make([]wireContentBlock, 0, 1+len(m.Images))
			for _, img := range m.Images {
				blocks = append(blocks, wireContentBlock{Type: "image", Source: &imageSource{
					Type: "base64", MediaType: img.MIMEType, Data: img.Data,
				}})
			}
			blocks = append(blocks, wireContentBlock{Type: "text", Text: nonEmpty(m.Content, " ")})
			content, err := marshalBlocks(blocks)
			if err != nil {
				return wr, err
			}
			wr.Messages = append(wr.Messages, wireMessage{Role: "user", Content: content})
		case provider.RoleAssistant:
			blocks := make([]wireContentBlock, 0, 1+len(m.ToolCalls))
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, wireContentBlock{Type: "text", Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				args, err := normalizeToolInput(tc.Arguments)
				if err != nil {
					return wr, fmt.Errorf("tool call %q: %w", tc.Name, err)
				}
				blocks = append(blocks, wireContentBlock{
					Type:  "tool_use",
					ID:    nonEmpty(tc.ID, "toolu_"+tc.Name),
					Name:  tc.Name,
					Input: args,
				})
			}
			if len(blocks) == 0 {
				blocks = append(blocks, wireContentBlock{Type: "text", Text: " "})
			}
			content, err := marshalBlocks(blocks)
			if err != nil {
				return wr, err
			}
			wr.Messages = append(wr.Messages, wireMessage{Role: "assistant", Content: content})
		case provider.RoleTool:
			toolID := m.ToolCallID
			if toolID == "" {
				toolID = "toolu_" + m.Name
			}
			content, err := marshalBlocks([]wireContentBlock{{
				Type:      "tool_result",
				ToolUseID: toolID,
				Content:   m.Content,
			}})
			if err != nil {
				return wr, err
			}
			wr.Messages = append(wr.Messages, wireMessage{Role: "user", Content: content})
		}
	}
	if len(system) > 0 {
		wr.System = []wireSystemBlock{{Type: "text", Text: strings.Join(system, "\n\n"), CacheControl: &wireCacheControl{Type: "ephemeral"}}}
	}

	for _, t := range req.Tools {
		schema := t.Parameters
		if len(strings.TrimSpace(string(schema))) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		wr.Tools = append(wr.Tools, wireTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schema,
		})
	}
	// Anthropic supports explicit ephemeral cache breakpoints. Marking the
	// stable system prompt and final tool definition allows the provider to
	// reuse those prefixes; other providers receive no synthetic parameters.
	if len(wr.Tools) > 0 {
		wr.Tools[len(wr.Tools)-1].CacheControl = &wireCacheControl{Type: "ephemeral"}
	}

	return wr, nil
}

func marshalBlocks(blocks []wireContentBlock) (json.RawMessage, error) {
	buf, err := json.Marshal(blocks)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(buf), nil
}

func normalizeToolInput(args string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return json.RawMessage("{}"), nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return nil, fmt.Errorf("arguments must be a JSON object")
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return nil, err
	}
	return json.RawMessage(trimmed), nil
}

type streamEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock *struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content_block,omitempty"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		// StopReason arrives on message_delta: "end_turn", "tool_use",
		// "max_tokens", "stop_sequence", or "refusal".
		StopReason string `json:"stop_reason"`
	} `json:"delta,omitempty"`
	Message *struct {
		Usage *anthropicUsage `json:"usage"`
	} `json:"message,omitempty"`
	Usage *anthropicUsage `json:"usage,omitempty"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type anthropicUsage struct {
	InputTokens              *int `json:"input_tokens"`
	OutputTokens             *int `json:"output_tokens"`
	CacheCreationInputTokens int  `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int  `json:"cache_read_input_tokens"`
}

// stopReasonError turns a terminal stop reason that means "this reply is not
// what the model meant to say" into an error, matching the openaicompat,
// ollama, and responses adapters. toolOpen reports whether a tool_use block
// was still being streamed, which is the case where a cut-off is most
// damaging: the partial JSON would otherwise be handed to the tool.
func stopReasonError(reason string, toolOpen bool, maxTokens int) error {
	switch reason {
	case "max_tokens":
		if toolOpen {
			return fmt.Errorf("response truncated at max_tokens (%d) while streaming a tool call; the call was not executed", maxTokens)
		}
		return fmt.Errorf("response truncated at max_tokens (%d)", maxTokens)
	case "model_context_window_exceeded":
		return fmt.Errorf("anthropic response truncated at the model context window")
	case "refusal":
		return fmt.Errorf("anthropic declined to continue this response (stop_reason refusal)")
	}
	return nil
}

type activeToolBlock struct {
	id   string
	name string
}

func parseSSE(ctx, sctx context.Context, guard *provider.StallGuard, body io.ReadCloser, ch chan<- provider.StreamEvent, maxTokens int, credentials ...string) {
	// Every event goes through the sink, which observes cancellation. Bare
	// sends could block forever on a full buffer if the consumer ever stopped
	// draining, stranding this goroutine with the response body and the stall
	// guard still held.
	sink := provider.NewStreamSink(ctx, ch, credentials...)
	defer close(ch)
	defer body.Close()
	defer guard.Stop()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	tools := map[int]activeToolBlock{}
	// Accumulated in Anthropic's own shape and converted once, at the end.
	// Merging into a provider.Usage instead meant every message_delta
	// overwrote the cache-inclusive InputTokens with the raw wire value,
	// because Anthropic's input_tokens uniquely EXCLUDES cached input --
	// silently breaking the subset invariant the rest of the chain assumes.
	var rawUsage *anthropicUsage
	var dataLines []string
	// The stop reason is the only way to tell a finished reply from one the
	// output cap cut off. Without it a truncated tool call surfaced as
	// "arguments are invalid JSON" and truncated prose as a complete answer;
	// every other adapter already maps its equivalent to an error.
	var stopReason string

	flush := func() bool {
		if len(dataLines) == 0 {
			return true
		}
		data := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if strings.TrimSpace(data) == "" {
			return true
		}
		var ev streamEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			if !sink.Send(provider.StreamEvent{Type: provider.EventError, Error: fmt.Errorf("parse anthropic chunk: %w", err)}) {
				return false
			}
			return false
		}
		if ev.Error != nil {
			if !sink.Send(provider.StreamEvent{Type: provider.EventError, Error: fmt.Errorf("%s: %s", ev.Error.Type, ev.Error.Message)}) {
				return false
			}
			return false
		}
		if ev.Message != nil && ev.Message.Usage != nil {
			rawUsage = mergeAnthropicUsage(rawUsage, ev.Message.Usage)
		}
		if ev.Usage != nil {
			rawUsage = mergeAnthropicUsage(rawUsage, ev.Usage)
		}
		if ev.Delta != nil && ev.Delta.StopReason != "" {
			stopReason = ev.Delta.StopReason
		}
		switch ev.Type {
		case "content_block_start":
			if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
				block := activeToolBlock{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
				tools[ev.Index] = block
				if !sink.Send(provider.StreamEvent{
					Type: provider.EventToolCallStart,
					ToolCall: &provider.ToolCallDelta{
						Index: ev.Index,
						ID:    block.id,
						Name:  block.name,
					},
				}) {
					return false
				}
			}
		case "content_block_delta":
			if ev.Delta == nil {
				return true
			}
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					if !sink.Send(provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: ev.Delta.Text}) {
						return false
					}
				}
			case "input_json_delta":
				block := tools[ev.Index]
				if !sink.Send(provider.StreamEvent{
					Type: provider.EventToolCallDelta,
					ToolCall: &provider.ToolCallDelta{
						Index:          ev.Index,
						ID:             block.id,
						Name:           block.name,
						ArgumentsDelta: ev.Delta.PartialJSON,
					},
				}) {
					return false
				}
			}
		case "content_block_stop":
			if block, ok := tools[ev.Index]; ok {
				if !sink.Send(provider.StreamEvent{
					Type: provider.EventToolCallEnd,
					ToolCall: &provider.ToolCallDelta{
						Index: ev.Index,
						ID:    block.id,
						Name:  block.name,
					},
				}) {
					return false
				}
				delete(tools, ev.Index)
			}
		case "message_stop":
			if err := stopReasonError(stopReason, len(tools) > 0, maxTokens); err != nil {
				sink.Send(provider.StreamEvent{Type: provider.EventError, Error: err, Usage: toProviderUsage(rawUsage)})
				return false
			}
			if len(tools) > 0 {
				sink.Send(provider.StreamEvent{Type: provider.EventError, Error: fmt.Errorf("anthropic stream ended with an incomplete tool call"), Usage: toProviderUsage(rawUsage)})
				return false
			}
			if !sink.Send(provider.StreamEvent{Type: provider.EventDone, Usage: toProviderUsage(rawUsage)}) {
				return false
			}
			return false
		}
		return true
	}

	for scanner.Scan() {
		if err := provider.StreamHaltError(ctx, sctx); err != nil {
			if !sink.Send(provider.StreamEvent{Type: provider.EventError, Error: err}) {
				return
			}
			return
		}
		line := scanner.Text()
		if line == "" {
			if !flush() {
				return
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			guard.Tick()
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		if haltErr := provider.StreamHaltError(ctx, sctx); haltErr != nil {
			if !sink.Send(provider.StreamEvent{Type: provider.EventError, Error: haltErr}) {
				return
			}
			return
		}
		if !sink.Send(provider.StreamEvent{Type: provider.EventError, Error: err}) {
			return
		}
		return
	}
	if len(dataLines) > 0 {
		if !flush() {
			return
		}
	}
	// EOF is not a Messages API completion marker. In particular, a partial
	// tool proposal can already contain valid JSON, so promoting EOF to Done
	// would let the agent execute it before the provider finished its reply.
	sink.Send(provider.StreamEvent{Type: provider.EventError, Error: fmt.Errorf("anthropic stream ended before completion (missing message_stop)"), Usage: toProviderUsage(rawUsage)})
}

// mergeAnthropicUsage folds one event's usage into the running raw totals.
// Zero fields are treated as "not reported in this event" rather than as a
// reset, which is how message_delta carries a partial update.
func mergeAnthropicUsage(dst, src *anthropicUsage) *anthropicUsage {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = &anthropicUsage{}
	}
	if src.OutputTokens != nil {
		dst.OutputTokens = src.OutputTokens
	}
	if src.InputTokens != nil {
		dst.InputTokens = src.InputTokens
	}
	if src.CacheCreationInputTokens != 0 {
		dst.CacheCreationInputTokens = src.CacheCreationInputTokens
	}
	if src.CacheReadInputTokens != 0 {
		dst.CacheReadInputTokens = src.CacheReadInputTokens
	}
	return dst
}

func toProviderUsage(u *anthropicUsage) *provider.Usage {
	if u == nil || u.InputTokens == nil || u.OutputTokens == nil || *u.InputTokens < 0 || *u.OutputTokens < 0 || u.CacheCreationInputTokens < 0 || u.CacheReadInputTokens < 0 {
		return nil
	}
	return &provider.Usage{
		InputTokens:              *u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens,
		OutputTokens:             *u.OutputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens,
	}
}

func nonEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
