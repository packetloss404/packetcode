package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/stretchr/testify/require"
)

func TestClearKeepsOneAuthoritativeToolError(t *testing.T) {
	a := newTestApp(t).app
	a.conversation.AppendUser("before-clear")
	call := provider.ToolCall{ID: "pc-1", Name: "execute_command", Arguments: `{"command":"go test"}`}
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallProposed, ToolCall: call})
	a.conversation.AppendToolOutput(call.ID, "old-preview")
	a.bufferToolOutput(call.ID, "queued-preview")
	a.handleKey(tea.KeyMsg{Type: tea.KeyCtrlL})
	a.flushToolOutput()
	require.NotContains(t, convText(a), "before-clear")
	require.NotContains(t, convText(a), "preview")
	require.False(t, a.conversation.AppendToolOutput("other", "wrong-call"))
	a.handleAgentEvent(agent.AgentEvent{Type: agent.EventToolCallExecuted, ToolCall: call, ToolResult: tools.ToolResult{IsError: true, Content: "fixture-failure"}})
	a.finishTurnProgress()
	require.Equal(t, 1, strings.Count(convText(a), "fixture-failure"), convText(a))
}
