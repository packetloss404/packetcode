package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestVerboseDisplayOnly(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.spinner.Start("Working…")
	ev := agent.AgentEvent{Type: agent.EventReasoningDelta, Text: "detailed reasoning"}
	a.handleAgentEvent(ev)
	require.True(t, a.spinner.Active())
	require.NotContains(t, convText(a), ev.Text)
	a.Update(input.SubmitMsg{Text: "/verbose on"})
	require.True(t, a.conversation.Verbose())
	a.handleAgentEvent(ev)
	require.False(t, a.spinner.Active())
	require.Contains(t, convText(a), ev.Text)
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventTextDelta, Text: "Review finding"})
	a.Update(input.SubmitMsg{Text: "/verbose off"})
	require.NotContains(t, convText(a), ev.Text)
	require.Contains(t, convText(a), "Review finding")
	require.Equal(t, "Review finding", a.lastAgentText)
	a.Update(input.SubmitMsg{Text: "/verbose invalid"})
	require.False(t, a.conversation.Verbose())
	convContains(t, a, "usage: /verbose")
	a.Update(input.SubmitMsg{Text: "/verbose"})
	a.handleClearCommand(nil)
	require.True(t, a.conversation.Verbose())
	a.showResumedSession(r.sessions.Current())
	require.True(t, a.conversation.Verbose())
	require.Empty(t, r.sessions.Current().Messages)
}

func TestConciseTurnSummaryCountsActualWorkOnce(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	for _, tc := range []struct {
		name, path string
		failed     bool
	}{
		{"patch_file", "main.go", false},
		{"patch_file", "main.go", false},
		{"write_file", "test.go", false},
		{"write_file", "missing.go", true},
		{"execute_command", "", true},
		{"execute_command", "", false},
	} {
		call := provider.ToolCall{Name: tc.name, Arguments: "{}"}
		a.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallProposed, ToolCall: call})
		a.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallExecuted, ToolCall: call, ToolResult: tools.ToolResult{IsError: tc.failed, Content: "result", Metadata: map[string]any{"path": tc.path}}})
	}
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventTextDelta, Text: "Review complete."})
	a.Update(agentDoneMsg{})
	convContains(t, a, "Review complete.")
	convContains(t, a, "2 files edited · 2 commands · 1 failed")
	require.Empty(t, a.activity.summary())
	require.Empty(t, a.activity.edited)
}

func TestQuietProgressRestartsAfterAToolAndStopsOnAnswer(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	a.streaming = true
	a.cancelTurn = func() {}
	a.spinner.Start("Working…")
	call := provider.ToolCall{ID: "read", Name: "read_file", Arguments: `{"path":"main.go"}`}
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallProposed, ToolCall: call})
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallExecuted, ToolCall: call, ToolResult: tools.ToolResult{Content: "file body"}})
	_, start := a.handleAgentEvent(agent.AgentEvent{Type: agent.EventReasoningDelta, Text: "details"})
	require.NotNil(t, start)
	_, again := a.handleAgentEvent(agent.AgentEvent{Type: agent.EventReasoningDelta, Text: "more details"})
	require.Nil(t, again)
	require.True(t, a.spinner.Active())
	require.NotContains(t, convText(a), "details")
	require.NotContains(t, convText(a), "file body")
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventTextDelta, Text: "Done."})
	require.False(t, a.spinner.Active())
	a.Update(agentDoneMsg{})
	convContains(t, a, "Read(main.go)")
	convContains(t, a, "Done.")
}
