package openaicompat

import (
	"bytes"
	"context"
	"crypto/tls"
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

func usageOptionRejected(root map[string]json.RawMessage) bool {
	fields := uniqueObject(root["error"])
	var code, param string
	return json.Unmarshal(fields["code"], &code) == nil && code == "unsupported_parameter" &&
		json.Unmarshal(fields["param"], &param) == nil && (param == "stream_options" || param == "stream_options.include_usage")
}

func (c *Client) sendSavant(ctx context.Context, payload []byte, body chatRequestBody, extra map[string]any, build func([]byte) (*http.Request, error)) (*http.Response, error) {
	cfg := provider.ConfiguredRetry()
	limit := min(3, max(1, cfg.MaxAttempts))
	cfg.MaxAttempts = limit
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := build(payload)
		if err != nil {
			return nil, err
		}
		// A body with no GetBody prevents net/http from replaying the POST
		// on HTTP/2 stream resets and GOAWAY after the body was sent.
		req.GetBody = nil
		var protocol atomic.Pointer[string]
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			name := "HTTP/1.1"
			if conn, ok := info.Conn.(*tls.Conn); ok && conn.ConnectionState().NegotiatedProtocol == "h2" {
				name = "HTTP/2"
			}
			protocol.Store(&name)
		}}
		resp, err := c.httpClient().Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
		if err != nil {
			var op *net.OpError
			if negotiated := protocol.Load(); negotiated != nil {
				return nil, fmt.Errorf("%s response not received: %w", *negotiated, ErrSavantUncertain)
			}
			if !errors.As(err, &op) || op.Op != "dial" {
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
		provider.ObserveSuccessfulLimits(ctx, resp)
		code := resp.StatusCode
		if code >= 500 && code != 529 || code == 408 {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("HTTP %d: %w", code, ErrSavantUncertain)
		}
		if (code == 400 && attempt >= limit) || (code != 400 && code != 429 && code != 529) {
			return resp, nil
		}

		const maxError = 32 << 10
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxError+1))
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(data))
		if readErr != nil || len(data) > maxError {
			return resp, nil
		}
		root := uniqueObject(data)
		if root["choices"] != nil || root["usage"] != nil {
			return nil, ErrSavantUncertain
		}
		lower := strings.ToLower(string(data))
		if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") || strings.HasPrefix(strings.TrimSpace(lower), "data:") || strings.Contains(lower, "\ndata:") {
			return nil, ErrSavantUncertain
		}
		quota := provider.QuotaRejection(lower)
		if code == 400 {
			if quota || body.StreamOptions == nil || !usageOptionRejected(root) {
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
		retry, err := cfg.ReportLimit(ctx, attempt, resp, quota)
		if !retry {
			return resp, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
