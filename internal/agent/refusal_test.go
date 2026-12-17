package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/openai"
	"github.com/packetcode/packetcode/internal/provider/responses"
)

func TestRefusalAfterToolSkipsExecutionAndRecordsOneReceipt(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) != 1 {
			http.Error(w, "unexpected follow-up", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}}

data: {"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"refusal","refusal":"Cannot help."}]}],"usage":{"input_tokens":80,"output_tokens":8,"input_tokens_details":{"cached_tokens":60}}}}

`)
	}))
	defer srv.Close()
	tool := &recordingTool{name: "lookup"}
	prov := openai.NewWithBaseURL(srv.URL, "synthetic-key")
	a, sm, tracker := newAgentRig(t, prov, tool)
	require.NoError(t, a.registry.SetActive(prov.Slug(), "gpt-5.6-sol"))
	events := collect(a.Run(t.Context(), "try lookup"))
	require.Len(t, events, 2)
	require.Equal(t, EventUsageUpdate, events[0].Type)
	require.Equal(t, EventError, events[1].Type)
	require.ErrorIs(t, events[1].Error, responses.ErrRefusal)
	require.EqualValues(t, 1, requests.Load())
	require.Zero(t, tool.executed)
	cur := sm.Current()
	require.Len(t, cur.Messages, 1)
	require.Equal(t, provider.RoleUser, cur.Messages[0].Role)
	require.Equal(t, 80, cur.TokenUsage.TotalInput)
	require.Equal(t, 8, cur.TokenUsage.TotalOutput)
	require.Zero(t, cur.TokenUsage.UnconfirmedRequests)
	rows := tracker.Breakdown()
	require.Len(t, rows, 1)
	require.Equal(t, 80, rows[0].Input)
	require.Equal(t, 8, rows[0].Output)
	require.Equal(t, 60, rows[0].CacheRead)
}
