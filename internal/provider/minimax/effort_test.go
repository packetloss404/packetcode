package minimax

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestModelScopedEffortWireAndJobSnapshot(t *testing.T) {
	bodies := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	send := func(p provider.Provider, model, override string) map[string]any {
		t.Helper()
		events, err := p.ChatCompletion(t.Context(), provider.ChatRequest{Model: model, ReasoningEffort: override, Stream: true})
		require.NoError(t, err)
		for range events {
		}
		return <-bodies
	}
	p := NewWithBaseURL(srv.URL, "test")
	require.NotContains(t, send(p, DefaultModel, ""), "thinking")
	require.NoError(t, p.SetReasoningEffort(DefaultModel, "off"))
	job := p.ForJob()
	require.Equal(t, map[string]any{"type": "adaptive"}, send(p, DefaultModel, "adaptive")["thinking"])
	require.Equal(t, "off", p.ReasoningEffort(DefaultModel))
	for _, id := range []string{"MiniMax-M4", "MiniMax-M3.1-Flash", "MiniMax-M3-unknown", "MiniMax-M2.7"} {
		body := send(p, id, "")
		require.NotContains(t, body, "thinking")
		require.NotContains(t, body, "reasoning_effort")
		require.NotEmpty(t, p.ModelNotices(id))
		require.Error(t, p.SetReasoningEffort(id, "off"))
	}
	require.NoError(t, p.SetReasoningEffort("MiniMax-M4", "xhigh"))
	require.Equal(t, "xhigh", send(p, "MiniMax-M4", "")["reasoning_effort"])
	require.Equal(t, map[string]any{"type": "disabled"}, send(job, DefaultModel, "")["thinking"])
	require.NoError(t, p.SetReasoningEffort(DefaultModel, "default"))
	require.NotContains(t, send(p, DefaultModel, ""), "thinking")
	_, err := p.ChatCompletion(t.Context(), provider.ChatRequest{Model: "MiniMax-M4", ReasoningEffort: "off"})
	require.Error(t, err)
	require.Empty(t, bodies)
}
