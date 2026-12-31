package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/provider/sugar"
	"github.com/packetcode/packetcode/internal/testwait"
)

func TestProviderPreviewMatchesDispatch(t *testing.T) {
	r, p := preflightRig(t)
	r.cfg.Behavior.NativeTokenCount = false
	target := &preflightProvider{fakeProvider: &fakeProvider{slug: "other", name: "Other", ctxWindow: 80000, supportsTools: true, turns: p.turns}, generated: make(chan provider.ChatRequest, 1)}
	r.reg.Register(target)
	r.cfg.Providers["other"] = config.ProviderConfig{APIKey: "never-show", DefaultModel: "other-1"}
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "visible-answer", Reasoning: "private-reasoning", ReasoningOrigin: "other-route"}))
	before := r.sessions.Current()
	_, cmd := r.app.handleProviderCommand([]string{"preview", "other"})
	require.Nil(t, cmd)
	require.Contains(t, convText(r.app), "other/other-1")
	require.Contains(t, convText(r.app), "eligible, 1 omitted")
	for _, secret := range []string{"never-show", "private-reasoning", "visible-answer", "private-local-copy"} {
		require.NotContains(t, convText(r.app), secret)
	}
	require.Equal(t, before, r.sessions.Current())
	require.Zero(t, target.listCalls)
	require.Empty(t, target.generated)
	active, _ := r.reg.Active()
	require.Same(t, p, active)
	v, ok := r.app.agent.PreviewHistory(target, "other-1")
	require.True(t, ok)
	require.NoError(t, r.app.applyProviderSwitch("other"))
	_, cmd = r.app.startTurn("next", true)
	newDrainPump(t, r.app, cmd).RunUntil(testwait.Timeout(time.Second), func() bool { return !r.app.streaming })
	require.Len(t, target.generated, 1)
	req := <-target.generated
	require.Equal(t, "other-1", req.Model)
	require.NotZero(t, v.Tools)
	require.Len(t, req.Tools, v.Tools)
	history := req.Messages[:len(req.Messages)-1]
	require.Len(t, history, v.Messages+1) // system prompt
	require.Equal(t, "model excerpt", history[len(history)-2].Content)
	require.Empty(t, history[len(history)-1].Reasoning)
	require.Equal(t, r.app.contextMgr.EstimateProviderRequest(target, req.Model, "", history, req.Tools).Total, v.InputTokens)
}

func TestProviderPreviewReasoningAndTools(t *testing.T) {
	r, _ := preflightRig(t)
	p := minimax.New("private-key")
	r.reg.Register(p)
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleAssistant, Content: "answer", Reasoning: "hidden", ReasoningOrigin: p.ReasoningOrigin(minimax.DefaultModel)}))
	require.Contains(t, r.app.providerPreview([]string{"minimax", minimax.DefaultModel}), "1 eligible, 0 omitted")
	require.Contains(t, r.app.providerPreview([]string{"minimax", "MiniMax-M2.5"}), "0 eligible, 1 omitted")
	r.prov.supportsTools = false
	require.Contains(t, r.app.providerPreview([]string{"fake"}), "unavailable on this model")
	require.Contains(t, r.app.providerPreview([]string{"minimax"}), "no local default")
}

func TestColdSugarPreviewDoesNotClaimToolSupport(t *testing.T) {
	r, _ := preflightRig(t)
	p := sugar.New("fixture")
	r.reg.Register(p)
	report := r.app.providerPreview([]string{p.Slug(), "sugar/conduit"})
	require.Contains(t, report, "Tool support unconfirmed")
	require.Contains(t, report, "window unconfirmed")
	require.NotContains(t, report, "available under current policy")
}

func TestPartialSugarPreviewReportsFieldsIndependently(t *testing.T) {
	t.Setenv("SUGAR_TASK_API_ROOT", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":[
			{"id":"sugar/window","context_window":8192},
			{"id":"sugar/text","capabilities":{"tools":false}},
			{"id":"sugar/complete","context_window":4096,"capabilities":{"tools":true}}
		]}`)
	}))
	t.Cleanup(server.Close)
	r, _ := preflightRig(t)
	p := sugar.NewWithBaseURL(server.URL, "fixture")
	r.reg.Register(p)
	_, err := p.ListModels(t.Context())
	require.NoError(t, err)
	server.Close() // Preview must rely on the cached fields.

	window := r.app.providerPreview([]string{p.Slug(), "sugar/window"})
	require.Contains(t, window, " / 8192")
	require.Contains(t, window, "Tool support unconfirmed")
	require.NotContains(t, window, "available under current policy")
	text := r.app.providerPreview([]string{p.Slug(), "sugar/text"})
	require.Contains(t, text, "window unconfirmed")
	require.Contains(t, text, "unavailable on this model")
	complete := r.app.providerPreview([]string{p.Slug(), "sugar/complete"})
	require.NotContains(t, complete, "unconfirmed")
	require.Contains(t, complete, "available under current policy")
}
