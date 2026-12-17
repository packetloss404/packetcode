package app

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/ui/components/agentview"
)

func TestApp_AgentViewBudgetsForComposerHeight(t *testing.T) {
	a := newTestApp(t).app
	a.resize(72, 24)
	a.input.SetMaxRows(10)
	a.agentView.Show([]agentview.Job{
		{ID: "working1", State: agentview.StateRunning},
		{ID: "done1111", State: agentview.StateCompleted},
	})
	view := a.View()
	require.Contains(t, view, "working1")
	require.Contains(t, view, "done1111")
	require.LessOrEqual(t, lipgloss.Height(view), 24)

	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	a.input.SetValue(strings.Repeat("draft line\n", 9) + "final line")
	view = a.View()
	require.Contains(t, view, "working1")
	require.Contains(t, view, "final line")
	require.LessOrEqual(t, lipgloss.Height(view), 24)

	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	require.Contains(t, a.View(), "done1111")
}
