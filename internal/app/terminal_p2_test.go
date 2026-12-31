package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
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

func TestSpawnNewlineWhileAutocompleteIsVisible(t *testing.T) {
	a := newTestApp(t).app
	a.resize(80, 24)
	typeRunes(t, a, "/spawn")
	require.True(t, a.autocomplete.Visible())
	sendKey(t, a, tea.KeyCtrlJ)
	a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("    inspect\n\n    ✓ last"), Paste: true})
	require.Equal(t, "/spawn\n    inspect\n\n    ✓ last", a.input.Value())
	require.False(t, a.autocomplete.Visible())
	require.Contains(t, a.input.View(), "/spawn")
	require.Contains(t, a.input.View(), "last")
}

func TestSpawnCommandLineEndsAtNewline(t *testing.T) {
	for _, body := range []string{
		"--write\nexplain this option", "    --computer elsewhere\nreview this", "\n\t--provider other --model x", "--\n--write", "--unknown\nexplain",
	} {
		raw := "/spawn --model chosen\r\n" + body
		_, args, ok := ParseSlashCommand(raw)
		require.True(t, ok)
		got, err := parseSpawnOptions(args, raw)
		require.NoError(t, err)
		require.Equal(t, SpawnOptions{Model: "chosen", Prompt: body}, got)
	}
	for _, flag := range []string{"--provider", "--computer", "--model"} {
		raw := "/spawn " + flag + "\nnot-a-value\nreview"
		_, args, ok := ParseSlashCommand(raw)
		require.True(t, ok)
		_, err := parseSpawnOptions(args, raw)
		require.ErrorContains(t, err, flag+" requires a value")
	}
	raw := "/spawn --write --computer chosen review this\n\n --write stays literal"
	_, args, ok := ParseSlashCommand(raw)
	require.True(t, ok)
	got, err := parseSpawnOptions(args, raw)
	require.NoError(t, err)
	require.Equal(t, SpawnOptions{AllowWrite: true, Computer: "chosen", Prompt: "review this\n\n --write stays literal"}, got)
}
