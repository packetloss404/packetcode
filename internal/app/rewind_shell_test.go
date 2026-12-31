package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestRewindForegroundShellCommandThroughPicker(t *testing.T) {
	r := newTestApp(t)
	root := newReviewProject(t, r)
	a := r.app
	a.deps.Tools.Register(tools.NewExecuteCommandTool(root))
	a.agent = agent.New(agent.Config{Registry: r.reg, Session: r.sessions, Tools: a.deps.Tools, Approver: agent.AutoApprove()})
	r.prov.turns = [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "s", Name: "execute_command"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"command":"echo hello > generated.txt"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 5, OutputTokens: 3}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 10, OutputTokens: 4}},
		},
	}
	_, cmd := a.startTurn("make a file", true)
	newDrainPump(t, a, cmd).RunUntil(testwait.Timeout(10*time.Second), func() bool { return !a.streaming })
	require.False(t, a.streaming)
	path := filepath.Join(root, "generated.txt")
	require.FileExists(t, path)
	a.updateInner(input.SubmitMsg{Text: "/rewind"})
	pick := func() {
		enter := routeKey(t, a, "enter")
		require.NotNil(t, enter)
		a.updateInner(enter())
	}
	pick()
	require.Equal(t, "cancel", a.picker.CursorID())
	convContains(t, a, "Git checkpoint")
	convContains(t, a, "captured files 1")
	convContains(t, a, "excluded shell paths")
	convContains(t, a, "10000 paths / 32 MiB")
	convContains(t, a, "generated.txt")
	sendKey(t, a, tea.KeyDown)
	sendKey(t, a, tea.KeyDown)
	require.Equal(t, "files", a.picker.CursorID(), convText(a))
	pick()
	_, err := os.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist, convText(a))
	require.Empty(t, r.sessions.Current().Messages)
}
