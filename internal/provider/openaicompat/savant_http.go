package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"

	"github.com/packetcode/packetcode/internal/provider"
)

// ErrSavantUncertain means the caller has no proof that generation did not
// start. Cache affinity never constitutes an idempotency key.
var ErrSavantUncertain = errors.New("SubQ delivery uncertain, check provider activity before retrying")

// Map decoding and struct decoding both silently accept duplicate fields.
// Refuse ambiguity where the result authorizes another POST or a charge.
func savantObject(data []byte) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		var raw json.RawMessage
		if err != nil || !ok || out[key] != nil || d.Decode(&raw) != nil {
			return nil
		}
		out[key] = raw
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return out
}

func usageOptionRejected(root map[string]json.RawMessage) bool {
	fields := savantObject(root["error"])
	var code, param string
	return json.Unmarshal(fields["code"], &code) == nil && code == "unsupported_parameter" &&
		json.Unmarshal(fields["param"], &param) == nil && (param == "stream_options" || param == "stream_options.include_usage")
}

func (c *Client) sendSavant(ctx context.Context, payload []byte, body chatRequestBody, extra map[string]any, build func([]byte) (*http.Request, error)) (*http.Response, error) {
	cfg := provider.ConfiguredRetry()
	limit := min(3, max(1, cfg.MaxAttempts))
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := build(payload)
		if err != nil {
			return nil, err
		}
		req.GetBody = nil
		var connected atomic.Bool
		trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
		resp, err := c.httpClient().Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
		if err != nil {
			var op *net.OpError
			if connected.Load() || !errors.As(err, &op) || op.Op != "dial" {
				return nil, ErrSavantUncertain
			}
			if attempt >= limit {
				return nil, fmt.Errorf("SubQ connection failed before sending: %w", err)
			}
			if err := cfg.WaitBounded(ctx, attempt, ""); err != nil {
				return nil, err
			}
			continue
		}
		code := resp.StatusCode
		if code >= 500 && code != 529 || code == 408 {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("HTTP %d: %w", code, ErrSavantUncertain)
		}
		if attempt >= limit || (code != 400 && code != 429 && code != 529) {
			return resp, nil
		}

		const maxError = 32 << 10
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxError+1))
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(data))
		if readErr != nil || len(data) > maxError {
			return resp, nil
		}
		root := savantObject(data)
		if root["choices"] != nil || root["usage"] != nil {
			return nil, ErrSavantUncertain
		}
		lower := strings.ToLower(string(data))
		if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") || strings.HasPrefix(strings.TrimSpace(lower), "data:") || strings.Contains(lower, "\ndata:") {
			return nil, ErrSavantUncertain
		}
		for _, stop := range []string{"quota", "billing", "insufficient", "credit", "balance", "payment", "spend_limit", "budget"} {
			if strings.Contains(lower, stop) {
				return resp, nil
			}
		}
		if code == 400 {
			if body.StreamOptions == nil || !usageOptionRejected(root) {
				return resp, nil
			}
			// Reuse the exact typed messages, schema numbers, effort and key.
			// No negative cache: each independent request asks for usage again.
			body.StreamOptions = nil
			payload, err = marshalChatRequest(body, extra)
			if err != nil {
				return nil, err
			}
			continue
		}
		if err := cfg.WaitBounded(ctx, attempt, resp.Header.Get("Retry-After")); err != nil {
			return nil, err
		}
	}
}
