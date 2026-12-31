package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider/openrouter"
)

func TestFirstOpenRouterTurnUsesDiscoveredWindowBeforeCompaction(t *testing.T) {
	r, _ := preflightRig(t)
	r.cfg.Behavior.NativeTokenCount = false
	var gets, posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/models" {
			posts.Add(1)
			w.WriteHeader(500)
			return
		}
		gets.Add(1)
		fmt.Fprint(w, `{"data":[{"id":"hang-model","context_length":1000,"supported_parameters":["temperature"]}]}`)
	}))
	defer srv.Close()
	p := openrouter.NewWithBaseURL(srv.URL, "fixture")
	wireAgent(r, p, r.app.deps.Tools.All()...)
	require.NoError(t, r.sessions.SetContextTokens(950))
	before := r.sessions.Current()
	_, cmd := r.app.startTurn("first", true)
	require.Zero(t, gets.Load())
	result := preflightReply(t, cmd)
	require.True(t, result.turn.metadataOnly)
	require.Equal(t, before, r.sessions.Current())
	require.False(t, p.SupportsTools("hang-model"))
	require.Equal(t, 1000, p.ContextWindow("hang-model"))
	_, compact := r.app.Update(result)
	require.NotNil(t, compact)
	require.Len(t, r.app.queuedInputs, 1)
	require.Equal(t, "first", r.app.queuedInputs[0].Text)
	require.Equal(t, int32(1), gets.Load())
	require.Zero(t, posts.Load())
}
