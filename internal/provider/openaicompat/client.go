// Package openaicompat implements the request, response, and SSE streaming
// logic shared by every OpenAI-compatible chat-completions endpoint.
//
// Built-in providers wrap a Client with their own base URL, headers, model
// list and pricing. The wrapper implements the public
// provider.Provider interface; this package never imports lipgloss or
// otherwise concerns itself with branding or UI.
package openaicompat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/provider"
)

// HeaderFunc lets a wrapper inject extra headers (e.g. OpenRouter's
// HTTP-Referer and X-Title) on every outbound request.
type HeaderFunc func(req *http.Request)

// ExtraChatFieldsFunc lets a wrapper add explicitly provider-scoped top-level
// request fields. The generic client never reflects arbitrary ChatRequest
// metadata onto the wire, which prevents Sugar-only governor data leaking to
// other OpenAI-compatible vendors.
type ExtraChatFieldsFunc func(req provider.ChatRequest) (map[string]any, error)

// Client speaks the OpenAI chat-completions protocol against a configurable
// base URL. It is safe for concurrent use.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	// Only adapters with verified image support can opt in.
	VisionFor func(model string) bool
	// ExtraHeaders is invoked just before each request is sent. Wrappers
	// use it to add provider-specific headers without mutating Client state.
	ExtraHeaders HeaderFunc
	// ExtraChatFields is nil for ordinary OpenAI-compatible providers.
	// Wrappers supply only fields supported by their endpoint.
	ExtraChatFields ExtraChatFieldsFunc
	// StrictStream opts into Savant's SSE contract: preserve mixed text and
	// tool deltas, read separate reasoning and require an explicit [DONE].
	// Other endpoints can also finish on a finish reason or final text usage.
	StrictStream bool
	// RequireOfferedTools rejects unsolicited calls even on text-only turns.
	// With any tools offered the compatible parser always checks exact names.
	RequireOfferedTools bool
	// InterleavedThinking enables <think>-block handling for backends whose
	// models stream their reasoning chain inline in `content` (MiniMax M2.x/M3).
	// When set, reasoning is split out of the visible transcript and reported as
	// EventReasoningDelta, and SendReasoning governs echoing it back.
	//
	// Off by default: OpenAI and OpenRouter do not use this convention, and a
	// literal "<think>" in ordinary prose must stay visible for them.
	InterleavedThinking bool
	// SendReasoning re-wraps Message.Reasoning in <think> tags on outbound
	// assistant messages, which is how the OpenAI-native format preserves an
	// interleaved-thinking chain across tool calls. Kept separate from
	// InterleavedThinking so a session that switches providers never ships
	// one backend's reasoning to another that would reject it.
	SendReasoning bool
}

// NewClient returns a Client with a sensible default HTTP client. A nil
// HTTPClient is replaced lazily on first use.
func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		HTTPClient: &http.Client{
			Timeout: 0, // streaming — no overall timeout, rely on context
		},
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient == nil {
		return http.DefaultClient
	}
	return c.HTTPClient
}

// modelsResponse is the OpenAI /v1/models payload.
type modelsResponse struct {
	Data []struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		OwnedBy string `json:"owned_by"`
	} `json:"data"`
}

// ModelListError distinguishes rejected credentials from a catalog outage.
type ModelListError struct {
	Status  int
	Message string
}

func (e *ModelListError) Error() string {
	return fmt.Sprintf("list models: status %d: %s", e.Status, e.Message)
}

// ListModels calls GET <base>/models. The response is intentionally
// model-agnostic: each wrapper layers its own filtering, pricing, and
// context-window metadata on top of the bare ID list.
func (c *Client) ListModels(ctx context.Context) ([]provider.Model, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req, false)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		message := provider.HTTPErrorMessage(resp)
		return nil, &ModelListError{Status: resp.StatusCode, Message: message}
	}

	var parsed modelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode models: %w", err)
	}
	out := make([]provider.Model, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		out = append(out, provider.Model{
			ID:          m.ID,
			DisplayName: m.ID,
		})
	}
	return out, nil
}

// ValidateKey performs a GET /models under a 10-second timeout to confirm the
// key authenticates. Any 2xx is success.
func (c *Client) ValidateKey(ctx context.Context, apiKey string) error {
	if apiKey == "" {
		return fmt.Errorf("api key is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/models", nil)
	if err != nil {
		return err
	}
	c.applyHeadersWithKey(req, false, apiKey)

	resp, err := c.httpClient().Do(req)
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

// chatRequestBody is the wire format for POST /chat/completions.
type chatRequestBody struct {
	Model         string          `json:"model"`
	Messages      []wireMessage   `json:"messages"`
	Tools         []wireTool      `json:"tools,omitempty"`
	Stream        bool            `json:"stream"`
	StreamOptions *wireStreamOpts `json:"stream_options,omitempty"`
}

type wireStreamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	Images     []provider.Image `json:"-"`
	ToolCalls  []wireToolCall   `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
}

func (m wireMessage) MarshalJSON() ([]byte, error) {
	type wireMessageAlias wireMessage
	if len(m.Images) > 0 {
		parts := make([]any, 0, 1+len(m.Images))
		if m.Content != "" {
			parts = append(parts, map[string]string{"type": "text", "text": m.Content})
		}
		for _, img := range m.Images {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": img.DataURL()}})
		}
		return json.Marshal(struct {
			Role    string `json:"role"`
			Content []any  `json:"content"`
			Name    string `json:"name,omitempty"`
		}{m.Role, parts, m.Name})
	}
	if m.Role == string(provider.RoleTool) {
		return json.Marshal(struct {
			Role       string         `json:"role"`
			Content    string         `json:"content"`
			ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
			ToolCallID string         `json:"tool_call_id,omitempty"`
			Name       string         `json:"name,omitempty"`
		}{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  m.ToolCalls,
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		})
	}
	return json.Marshal(wireMessageAlias(m))
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`
}

type wireFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireTool struct {
	Type     string         `json:"type"`
	Function wireToolSchema `json:"function"`
}

type wireToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

func chatBody(req provider.ChatRequest) chatRequestBody {
	return chatRequestBody{
		Model:         req.Model,
		Messages:      toWireMessages(req.Messages, false),
		Tools:         toWireTools(req.Tools),
		Stream:        true,
		StreamOptions: &wireStreamOpts{IncludeUsage: true},
	}
}

// MarshalChatRequest serializes the standard OpenAI-compatible chat body and
// deliberately excludes provider-private metadata such as SugarCache. The
// disabled-by-default Sugar shadow client uses this to mirror the exact
// model/messages/tools request shape only when a caller explicitly opts in.
func MarshalChatRequest(req provider.ChatRequest) ([]byte, error) {
	if req.HasImages() {
		return nil, provider.ErrUnsupportedImages
	}
	return marshalChatRequest(chatBody(req), nil)
}

// ReasoningReplayBytes measures only the added content on transports that
// re-send assistant reasoning. Display-only summaries contribute nothing.
func (c *Client) ReasoningReplayBytes(messages []provider.Message) int {
	if !c.SendReasoning {
		return 0
	}
	total := 0
	for _, m := range messages {
		if m.Role == provider.RoleAssistant && m.Reasoning != "" {
			total += len(openTag) + len(m.Reasoning) + len(closeTag)
		}
	}
	return total
}

// toWireMessages converts unified messages to the wire format. When
// sendReasoning is set, an assistant turn's stored reasoning is re-wrapped in
// <think> tags and prepended to its content, reconstructing the exact shape the
// model emitted so the reasoning chain stays intact across tool calls.
func toWireMessages(msgs []provider.Message, sendReasoning bool) []wireMessage {
	out := make([]wireMessage, 0, len(msgs))
	for _, m := range msgs {
		content := m.Content
		if sendReasoning && m.Role == provider.RoleAssistant && m.Reasoning != "" {
			content = openTag + m.Reasoning + closeTag + content
		}
		wm := wireMessage{
			Role:       string(m.Role),
			Content:    content,
			Images:     m.Images,
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		}
		if len(m.ToolCalls) > 0 {
			wm.ToolCalls = make([]wireToolCall, len(m.ToolCalls))
			for i, tc := range m.ToolCalls {
				wm.ToolCalls[i] = wireToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: wireFunctionCall{
						Name:      tc.Name,
						Arguments: tc.Arguments,
					},
				}
			}
		}
		out = append(out, wm)
	}
	return out
}

func toWireTools(tools []provider.ToolDefinition) []wireTool {
	if len(tools) == 0 {
		return nil
	}
	tools = provider.CanonicalToolDefinitions(tools)
	out := make([]wireTool, len(tools))
	for i, t := range tools {
		out[i] = wireTool{
			Type: "function",
			Function: wireToolSchema{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		}
	}
	return out
}

// SavantEstimate uses the same serialized projection as the dispatch gate.
func (c *Client) SavantEstimate(req provider.ChatRequest) (int, error) {
	buf, _, _, err := c.prepareChat(req)
	return savantTokens(buf), err
}

// Allow one token per three ASCII bytes and one per two non-ASCII
// bytes including JSON framing. This is a local heuristic, not a tokenizer.
func savantTokens(buf []byte) int {
	var weight int64
	for _, b := range buf {
		weight += 2
		if b >= 128 {
			weight++
		}
	}
	return int((weight + 5) / 6)
}

func checkSavantFit(input, reserved int) error {
	if input < 0 || input > SavantWindow || reserved < 0 || reserved > SavantWindow-input {
		return fmt.Errorf("SubQ request estimate %d input + %d reserved output exceeds the shared %d-token window. Reduce the prompt or use /compact before retrying", input, reserved, SavantWindow)
	}
	return nil
}

func (c *Client) prepareChat(req provider.ChatRequest) ([]byte, chatRequestBody, map[string]any, error) {
	if err := provider.ValidateImages(req, c.VisionFor); err != nil {
		return nil, chatRequestBody{}, nil, err
	}
	body := chatBody(req)
	if c.SendReasoning {
		body.Messages = toWireMessages(req.Messages, true)
	}
	var extraFields map[string]any
	var err error
	if c.ExtraChatFields != nil {
		extraFields, err = c.ExtraChatFields(req)
		if err != nil {
			return nil, body, nil, fmt.Errorf("chat request fields: %w", err)
		}
	}
	buf, err := marshalChatRequest(body, extraFields)
	if err != nil {
		return nil, body, nil, fmt.Errorf("marshal chat request: %w", err)
	}

	return buf, body, extraFields, nil
}

// ChatCompletion opens a streaming chat completion. The returned channel is
// closed when the stream terminates. Errors before the first byte arrives
// are returned synchronously; errors mid-stream surface as EventError.
func (c *Client) ChatCompletion(ctx context.Context, req provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	ctx = provider.WithImagePrivacy(ctx, req)
	buf, body, extraFields, err := c.prepareChat(req)
	if err != nil {
		return nil, err
	}
	if c.StrictStream {
		if err := checkSavantFit(savantTokens(buf), req.MaxTokens); err != nil {
			return nil, err
		}
	}

	// Build the stall guard BEFORE issuing the request and bind the streaming
	// request/body to the derived context (sctx) so a stall closes the
	// connection and unblocks the parse loop. sctx derives from ctx, so Ctrl+C
	// still propagates. This is the only per-call deadline: the http.Client
	// Timeout is deliberately left at 0 so healthy long streams are never cut.
	guard, sctx := provider.NewStallGuard(ctx, provider.ConfiguredStallTimeout())

	newReq := func(payload []byte) (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(sctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		c.applyHeaders(httpReq, true)
		httpReq.Header.Set("Accept", "text/event-stream")
		return httpReq, nil
	}
	var resp *http.Response
	if c.StrictStream {
		resp, err = c.sendSavant(sctx, buf, body, extraFields, newReq)
	} else {
		resp, err = provider.DoWithRetry(sctx, c.httpClient(), provider.ConfiguredRetry(), func() (*http.Request, error) { return newReq(buf) })
	}
	if err != nil {
		if halt := provider.StreamHaltError(ctx, sctx); halt != nil {
			if errors.Is(err, provider.ErrDeliveryUncertain) || errors.Is(err, ErrSavantUncertain) {
				err = errors.Join(halt, err)
			} else {
				err = halt
			}
		}
		guard.Stop()
		return nil, fmt.Errorf("request: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		message := provider.HTTPErrorMessage(resp)
		_ = resp.Body.Close()
		guard.Stop()
		return nil, fmt.Errorf("status %d: %s",
			resp.StatusCode, message)
	}

	ch := make(chan provider.StreamEvent, 8)
	if c.StrictStream {
		go parseSavant(ctx, sctx, guard, resp.Body, ch, req.Tools, provider.RequestCredentials(resp.Request)...)
		return ch, nil
	}
	var filter *thinkFilter
	if c.InterleavedThinking {
		filter = &thinkFilter{}
	}
	go c.parseSSE(ctx, sctx, guard, resp.Body, ch, filter, req.Tools, provider.RequestCredentials(resp.Request)...)
	return ch, nil
}

func marshalChatRequest(body chatRequestBody, extra map[string]any) ([]byte, error) {
	if len(extra) == 0 {
		return json.Marshal(body)
	}
	// Keep the typed messages and schemas. Decoding and re-encoding the
	// entire prompt for two extra fields is expensive at millions of tokens
	// and converts large integers in JSON schemas to floating point.
	object := map[string]any{
		"model": body.Model, "messages": body.Messages, "stream": body.Stream,
	}
	if len(body.Tools) > 0 {
		object["tools"] = body.Tools
	}
	if body.StreamOptions != nil {
		object["stream_options"] = body.StreamOptions
	}
	for key, value := range extra {
		if _, exists := object[key]; exists {
			return nil, fmt.Errorf("extra chat field %q conflicts with the base request", key)
		}
		object[key] = value
	}
	return json.Marshal(object)
}

func (c *Client) applyHeaders(req *http.Request, json bool) {
	c.applyHeadersWithKey(req, json, c.APIKey)
}

func (c *Client) applyHeadersWithKey(req *http.Request, json bool, apiKey string) {
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if json {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.ExtraHeaders != nil {
		c.ExtraHeaders(req)
	}
}

// chatStreamChunk is one SSE frame from /chat/completions.
type chatStreamChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index        int             `json:"index"`
		Delta        chatStreamDelta `json:"delta"`
		FinishReason *string         `json:"finish_reason"`
	} `json:"choices"`
	Usage *chatUsage `json:"usage,omitempty"`
}

type chatStreamDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
	// Other providers may return a structured object under this key.
	Reasoning json.RawMessage `json:"reasoning,omitempty"`
	// ReasoningContent is the out-of-band reasoning field used by some
	// OpenAI-compatible backends instead of inline <think> blocks. It is
	// surfaced for display only: we did not receive it as part of `content`,
	// so we do not synthesise a <think> wrapper to echo back.
	ReasoningContent string            `json:"reasoning_content,omitempty"`
	ToolCalls        []json.RawMessage `json:"tool_calls,omitempty"`
}

type chatUsage struct {
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens *int `json:"completion_tokens"`
	// DeepSeek returns these at the usage root. MiniMax and OpenAI
	// instead include cache hits in prompt_tokens_details.
	PromptCacheHit      *int `json:"prompt_cache_hit_tokens"`
	PromptCacheMiss     *int `json:"prompt_cache_miss_tokens"`
	PromptTokensDetails *struct {
		CachedTokens *int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u *chatUsage) receipt() *provider.Usage {
	if u == nil || u.PromptTokens == nil || u.CompletionTokens == nil {
		return nil
	}
	usage := &provider.Usage{InputTokens: *u.PromptTokens, OutputTokens: *u.CompletionTokens}
	if d := u.PromptTokensDetails; d != nil && d.CachedTokens != nil {
		usage.CacheReadInputTokens = *d.CachedTokens
		if u.PromptCacheHit != nil && *u.PromptCacheHit != *d.CachedTokens {
			return nil
		}
	} else if u.PromptCacheHit != nil {
		usage.CacheReadInputTokens = *u.PromptCacheHit
	}
	if d := u.CompletionTokensDetails; d != nil {
		usage.ReasoningTokens = d.ReasoningTokens
	}
	if !usage.Valid() || (u.PromptCacheMiss != nil && *u.PromptCacheMiss != usage.InputTokens-usage.CacheReadInputTokens) {
		return nil
	}
	return usage
}

// parseSSE reads OpenAI-style SSE frames and translates them into
// provider.StreamEvent values on ch. The function closes ch and the body
// before returning.
//
// ctx is checked once per scanner iteration so Ctrl+C from the App layer
// unblocks the parser even when the server's TCP keep-alive hides the
// body close from bufio.Scanner. On cancel we emit EventError with the
// ctx.Err() cause (context.Canceled / DeadlineExceeded) so the agent
// path surfaces the friendlier "turn cancelled" rendering.
// filter is non-nil only for interleaved-thinking backends; it splits inline
// <think> blocks out of the content stream.
func (c *Client) parseSSE(ctx, sctx context.Context, guard *provider.StallGuard, body io.ReadCloser, ch chan<- provider.StreamEvent, filter *thinkFilter, tools []provider.ToolDefinition, credentials ...string) {
	defer close(ch)
	defer body.Close()
	defer guard.Stop()

	// Every event goes through the sink, which observes cancellation. Bare
	// sends could block forever on a full buffer if the consumer ever stopped
	// draining, stranding this goroutine with the response body and the stall
	// guard still held.
	sink := provider.NewStreamSink(ctx, ch, credentials...)

	// emitContent routes one content delta. Without a filter this preserves the
	// original behaviour exactly, including suppressing text that shares a frame
	// with tool calls. With a filter, text is never suppressed: a frame that
	// carries both a closing </think> and a tool call is normal for M3, and
	// dropping it would lose the tail of the reasoning chain.
	// Returns false when the turn was cancelled, which the callers treat as the
	// end of the stream. A closure returning nothing could not report that, so
	// a cancelled turn would have carried on parsing into a channel nobody was
	// reading.
	emitContent := func(text string, hasToolCalls bool) bool {
		if text == "" {
			return true
		}
		if filter == nil {
			if !hasToolCalls {
				return sink.Text(text)
			}
			return true
		}
		visible, reasoning := filter.Write(text)
		if !sink.Reasoning(reasoning) {
			return false
		}
		return sink.Text(visible)
	}

	// flushFilter drains any text held back as a possible partial tag.
	flushFilter := func() bool {
		if filter == nil {
			return true
		}
		visible, reasoning := filter.Flush()
		if !sink.Reasoning(reasoning) {
			return false
		}
		return sink.Text(visible)
	}

	batch := newToolBatch(sink, tools, false)
	var finish string
	var receipt *provider.Usage
	var failure error
	var marker, finalUsage bool
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		if err := provider.StreamHaltError(ctx, sctx); err != nil {
			sink.Fail(err)
			return
		}
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		guard.Tick()
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			marker = true
			break
		}
		var chunk chatStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			sink.Fail(fmt.Errorf("parse SSE chunk: %w", err))
			return
		}
		// Some gateways include running usage on each chunk. It is never
		// a reason to stop reading or release a pending tool call.
		finalUsage = chunk.Usage != nil
		if chunk.Usage != nil {
			receipt = chunk.Usage.receipt()
		} else if len(chunk.Choices) == 1 {
			// A later generation delta invalidates an earlier running
			// count. A separate empty finish frame does not.
			delta := chunk.Choices[0].Delta
			if delta.Content != "" || delta.ReasoningContent != "" || len(delta.ToolCalls) > 0 {
				receipt = nil
			}
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			sink.Send(provider.StreamEvent{Type: provider.EventError, Error: errors.New("provider reported a stream error"), Usage: receipt})
			return
		}
		if failure != nil || len(chunk.Choices) == 0 {
			continue
		}
		if len(chunk.Choices) != 1 || chunk.Choices[0].Index != 0 || finish != "" {
			failure = errors.New("unexpected choice or data after finish")
			continue
		}
		choice := chunk.Choices[0]
		if c.RequireOfferedTools && len(tools) == 0 && len(choice.Delta.ToolCalls) > 0 {
			failure = errors.New("provider returned a tool call when no tools were offered")
			continue
		}
		if !sink.Reasoning(choice.Delta.ReasoningContent) || !emitContent(choice.Delta.Content, len(choice.Delta.ToolCalls) > 0) {
			return
		}
		for _, raw := range choice.Delta.ToolCalls {
			if !batch.append(raw) {
				failure = errors.New("invalid tool call fragment")
				break
			}
		}
		if choice.FinishReason != nil {
			finish = *choice.FinishReason
			switch finish {
			case "tool_calls":
				if len(batch.calls) == 0 {
					failure = errors.New("tool finish without a call")
				}
			case "stop", "":
			default:
				failure = fmt.Errorf("generation stopped with finish_reason %q", finish)
			}
		}
	}
	if err := provider.StreamHaltError(ctx, sctx); err != nil {
		sink.Fail(err)
		return
	}
	if err := scanner.Err(); err != nil {
		sink.Fail(err)
		return
	}
	// Accept the compatible text-only EOF convention when the endpoint
	// supplied a finish or final usage. Tools always require their finish.
	calls, err := batch.batch()
	switch {
	case failure != nil:
	case err != nil:
		failure = err
	case len(calls) > 0 && finish != "tool_calls":
		failure = errors.New("tool call stream ended before completion")
	case !marker && finish == "" && (!finalUsage || receipt == nil):
		failure = errors.New("provider stream ended before completion")
	}
	if failure != nil {
		sink.Send(provider.StreamEvent{Type: provider.EventError, Error: failure, Usage: receipt})
		return
	}
	if !flushFilter() {
		return
	}
	batch.publish(calls, receipt)
}
