package app

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/minimax"
	"github.com/packetcode/packetcode/internal/session"
)

func TestContextReportAndPreviewAreLocal(t *testing.T) {
	r := newTestApp(t)
	r.app.deps.SystemPrompt = "system rules"
	r.prov.ctxWindow = 4000000
	require.NoError(t, r.sessions.ReplaceMessages([]provider.Message{
		{Role: provider.RoleUser, Content: "question"},
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{ID: "a", Name: "lookup", Arguments: "{}"}}},
		{Role: provider.RoleTool, ToolCallID: "a", Content: strings.Repeat("x", 20000), ModelContent: "tiny"},
		{Role: provider.RoleAssistant, Content: "done"},
	}))
	require.NoError(t, r.sessions.UpdateUsage(provider.Usage{InputTokens: 27, OutputTokens: 7, CacheReadInputTokens: 15}, 1, 2))
	before := r.sessions.Current()
	_, cmd := r.app.handleSlashCommand("context", nil, "/context")
	require.Nil(t, cmd)
	convContains(t, r.app, "/ 4000000")
	convContains(t, r.app, "System prompt ~5")
	convContains(t, r.app, "tool schemas")
	convContains(t, r.app, "input 27 reported")
	convContains(t, r.app, "cache read 15")
	require.NotContains(t, convText(r.app), "question")
	_, cmd = r.app.handleSlashCommand("compact", []string{"--preview", "--keep", "2"}, "/compact --preview --keep 2")
	require.Nil(t, cmd)
	convContains(t, r.app, "Summarize 1 older message")
	convContains(t, r.app, "keep 3 recent messages")
	require.Equal(t, before, r.sessions.Current())
	require.Zero(t, atomic.LoadInt32(&r.prov.turnIdx))
	require.NoError(t, r.sessions.RecordEstimatedContext(session.RequestContext{EstimatedInput: 43, EstimatedOutput: 3}))
	r.app.handleContext()
	convContains(t, r.app, "input ~43 estimated")
}

func TestContextOnlyCountsReasoningThatWillBeReplayed(t *testing.T) {
	r := newTestApp(t)
	p := minimax.New("fixture")
	const model = minimax.DefaultModel
	history := []provider.Message{
		{Role: provider.RoleAssistant, Content: "answer", Reasoning: strings.Repeat("secret", 500)},
		{Role: provider.RoleAssistant, Content: "another", Reasoning: "display only", ReasoningOrigin: "other"},
	}
	cm := r.app.contextMgr
	local := cm.EstimateRequest("", history, nil)
	require.Equal(t, local, cm.EstimateProviderRequest(p, model, "", history, nil))
	history[0].ReasoningOrigin = p.ReasoningOrigin(model)
	require.Equal(t, local, cm.EstimateProviderRequest(r.prov, model, "", history, nil))
	require.Equal(t, local, cm.EstimateProviderRequest(p, "MiniMax-M2.5", "", history, nil))
	replay := cm.EstimateProviderRequest(p, model, "", history, nil)
	require.Greater(t, replay.Total-local.Total, 1000)
	require.Equal(t, replay.Total, replay.Transcript)
}

func TestCompactRefusesUnrecoverableHistoryBeforeRequest(t *testing.T) {
	r := newTestApp(t)
	// Re-use one string so the size guard can be exercised cheaply.
	unit := strings.Repeat("a", 1<<20)
	history := make([]provider.Message, 65)
	for i := range history {
		history[i] = provider.Message{Role: provider.RoleTool, Content: unit, ModelContent: "small"}
	}
	cmd := runCompact(t.Context(), r.app.contextMgr, r.prov, "test-model", r.sessions.Current().ID, history, 2000, 1)
	msg := cmd().(compactDoneMsg)
	require.ErrorContains(t, msg.err, "64 MiB")
	require.Zero(t, atomic.LoadInt32(&r.prov.turnIdx))
	require.False(t, msg.unconfirmed)
}

func TestCompactRestoreIsLocalAndDoesNotDrainQueue(t *testing.T) {
	r := newTestApp(t)
	for range 12 {
		require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "a prior message"}))
	}
	r.prov.turns = [][]provider.StreamEvent{{
		{Type: provider.EventTextDelta, TextDelta: "short"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 7, OutputTokens: 2}},
	}}
	_, cmd := r.app.handleCompactCommand([]string{"--keep", "3"})
	newDrainPump(t, r.app, cmd).RunUntil(3*time.Second, func() bool { return !r.app.streaming })
	require.True(t, r.sessions.Current().HasCompactionBackup())
	r.app.handleCompactCommand(nil)
	convContains(t, r.app, "nothing to summarize")
	r.app.handleContext()
	convContains(t, r.app, "/compact --restore")
	r.app.queueInput("park this")
	r.app.streaming = true
	r.app.handleCompactCommand([]string{"--restore"})
	require.True(t, r.sessions.Current().HasCompactionBackup())
	r.app.streaming = false
	_, cmd = r.app.handleCompactCommand([]string{"--restore"})
	require.Nil(t, cmd)
	require.True(t, r.app.queuePaused)
	require.Len(t, r.app.queuedInputs, 1)
	require.Len(t, r.sessions.Current().Messages, 12)
	require.Equal(t, 7, r.sessions.Current().TokenUsage.TotalInput)
	require.EqualValues(t, 1, atomic.LoadInt32(&r.prov.turnIdx))
	require.False(t, r.sessions.Current().HasCompactionBackup())
	convContains(t, r.app, "Recovered pre-compaction history")
}
