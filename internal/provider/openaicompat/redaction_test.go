package openaicompat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestChatCompletionMasksReflectedKeyAcrossWireChunks(t *testing.T) {
	const key = "synthetic-sse/key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("missing synthetic authorization")
		}
		for _, piece := range []string{"prefix synthetic-sse%", "2fk", "ey suffix"} {
			content, _ := json.Marshal(piece)
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", content)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	stream, err := NewClient(server.URL, key).ChatCompletion(t.Context(), provider.ChatRequest{Model: "test", Stream: true})
	require.NoError(t, err)
	var got string
	for ev := range stream {
		require.NoError(t, ev.Error)
		got += ev.TextDelta
	}
	require.Equal(t, "prefix [REDACTED] suffix", got)
}
