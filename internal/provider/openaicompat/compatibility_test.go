package openaicompat

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
	body, err := marshalChatRequest(chatBody(req), map[string]any{"reasoning_effort": "high"})
	require.NoError(t, err)
	assert.Contains(t, string(body), "9007199254740993")
	assert.NotContains(t, string(body), "private-")
	var base, extra map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(standard, &base))
	require.NoError(t, json.Unmarshal(body, &extra))
	delete(extra, "reasoning_effort")
	assert.Equal(t, base, extra)
	_, err = marshalChatRequest(chatBody(req), map[string]any{"model": "different"})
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
