package openaicompat

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestProviderFieldsKeepSchemasAndPrivateMetadataSeparate(t *testing.T) {
	req := provider.ChatRequest{
		Model: "fake", SessionID: "private-session",
		SugarCache: &provider.SugarCacheMetadata{ConversationID: "private-routing-data"},
		Messages:   []provider.Message{{Role: provider.RoleUser, Content: "hello"}},
		Tools:      []provider.ToolDefinition{{Name: "lookup", Parameters: json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer","maximum":9007199254740993}}}`)}},
	}
	standard, err := MarshalChatRequest(req)
	require.NoError(t, err)
	body, err := marshalChatRequest(chatBody(req, ""), map[string]any{"reasoning_effort": "high"})
	require.NoError(t, err)
	assert.Contains(t, string(body), "9007199254740993")
	assert.NotContains(t, string(body), "private-")
	var base, extra map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(standard, &base))
	require.NoError(t, json.Unmarshal(body, &extra))
	delete(extra, "reasoning_effort")
	assert.Equal(t, base, extra)
	_, err = marshalChatRequest(chatBody(req, ""), map[string]any{"model": "different"})
	require.ErrorContains(t, err, "conflicts")
}

func TestDefaultStreamStillAcceptsUsageWithoutTerminator(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"answer","reasoning":{"provider":"opaque"}}}],"usage":{"prompt_tokens":12,"completion_tokens":1}}

`)
	}))
	defer srv.Close()
	stream, err := NewClient(srv.URL, "").ChatCompletion(t.Context(), provider.ChatRequest{Model: "local"})
	require.NoError(t, err)
	assert.Equal(t, "answer", (<-stream).TextDelta)
	event := <-stream
	assert.Equal(t, provider.EventDone, event.Type)
	assert.Equal(t, &provider.Usage{InputTokens: 12, OutputTokens: 1}, event.Usage)
	_, ok := <-stream
	assert.False(t, ok)
}

// The strict scanner must accept a line up to twice the assembled tool bound,
// so a large tool argument chunk surfaces as a stream error at worst, never as
// a scanner overflow which hides the real reason.
func TestSavantStreamLineBound(t *testing.T) {
	serve := func(stream string) *Client {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, stream)
		}))
		t.Cleanup(srv.Close)
		c := NewClient(srv.URL, "")
		c.StrictStream = true
		return c
	}
	for _, tc := range []struct {
		name  string
		size  int
		valid bool
	}{
		{"below cap", maxSSELine / 2, true},
		{"above cap", maxSSELine + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := `data: {"choices":[{"delta":{"content":"` + strings.Repeat("x", tc.size) + `"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
			events, err := serve(stream).ChatCompletion(t.Context(), provider.ChatRequest{Model: "local"})
			require.NoError(t, err)
			var last provider.StreamEvent
			for event := range events {
				last = event
			}
			if tc.valid {
				require.Equal(t, provider.EventDone, last.Type)
				return
			}
			require.Equal(t, provider.EventError, last.Type)
			require.ErrorContains(t, last.Error, "token too long")
		})
	}
}
