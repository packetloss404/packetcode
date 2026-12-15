package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// InputTokenCounter is optional. The model check matters for providers that
// route different models to different APIs. A count is advisory, never Usage.
type InputTokenCounter interface {
	SupportsInputTokenCount(modelID string) bool
	CountInputTokens(context.Context, ChatRequest) (int, error)
}

var ErrTokenCountUnavailable = errors.New("input token count unavailable")

// PostTokenCount sends one bounded JSON request. Do not forward the prompt or
// credentials through redirects, retry a count, or include the server's body
// in an error. The caller supplies the deadline for the whole preflight.
func PostTokenCount(ctx context.Context, client *http.Client, endpoint string, body any, field string, authorize func(*http.Request)) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	data, err := json.Marshal(body)
	if err != nil {
		return 0, ErrTokenCountUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return 0, ErrTokenCountUnavailable
	}
	authorize(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	single := *client
	single.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := single.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, ErrTokenCountUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return 0, fmt.Errorf("%w (HTTP %d)", ErrTokenCountUnavailable, resp.StatusCode)
	}
	const limit = 64 << 10
	data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var fields map[string]json.RawMessage
	var n int32
	if err != nil || len(data) > limit || json.Unmarshal(data, &fields) != nil || json.Unmarshal(fields[field], &n) != nil || n <= 0 {
		return 0, ErrTokenCountUnavailable
	}
	return int(n), nil
}
