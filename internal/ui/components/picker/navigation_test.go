package picker

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestFilterChoosesExactModelBeforeLongerMatches(t *testing.T) {
	items := []Item{{ID: "sample-fast", Label: "sample-fast"}, {ID: "sample", Label: "sample"}, {ID: "sample-pro", Label: "sample-pro"}}
	for _, async := range []bool{false, true} {
		m := New("model", "Select")
		if !async {
			m.SetItems(items)
		}
		m.SetActive("sample-pro")
		load := m.Open(func(context.Context) ([]Item, error) { return items, nil })
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sample")})
		m, _ = m.Update(load())
		require.Equal(t, "sample", m.CursorID(), "async=%v", async)
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		require.NotNil(t, cmd)
		require.Equal(t, "sample", cmd().(SelectMsg).Item.ID)
	}
}

func TestFilterPasteAndClearKeepSelectedID(t *testing.T) {
	m := openSync(threeItems())
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" bravo\r\n"), Paste: true})
	require.Equal(t, "bravo", m.CursorID())
	require.Equal(t, "bravo", m.filter)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	require.Equal(t, "bravo", m.CursorID(), "clearing should not select an unrelated row at the same offset")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("br")})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlH})
	require.Equal(t, "b", m.filter)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	require.Equal(t, "bravo", m.CursorID())
}

func TestLiteralFilterTextNeverRunsShortcuts(t *testing.T) {
	for _, text := range []string{"esc", "enter", "home", "up", "down", "tab", "space", "ctrl+u", "backspace", "end"} {
		m := openSync([]Item{{ID: text, Label: text}})
		m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
		require.Nil(t, cmd, text)
		require.True(t, m.Visible())
		require.Equal(t, text, m.filter)
	}
}

func TestRefreshFallbackDoesNotSelectUnrelatedRowAtOldOffset(t *testing.T) {
	m := openSync(threeItems())
	m.SetActive("alpha")
	load := m.Open(func(context.Context) ([]Item, error) {
		return []Item{{ID: "alpha", Label: "Alpha"}, {ID: "charlie", Label: "Charlie"}}, nil
	})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	require.Equal(t, "bravo", m.CursorID())
	m, _ = m.Update(load())
	require.Equal(t, "alpha", m.CursorID())
}

func TestPickerMessagesBelongToOneOpening(t *testing.T) {
	m := openSync(threeItems())
	initial := m.Instance()
	m, selectRow := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, initial, m.Instance())
	m.Open(nil)
	require.NotEqual(t, m.Instance(), selectRow().(SelectMsg).Instance)
	m, closeModal := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, m.Instance(), closeModal().(CloseMsg).Instance)
}

func TestPickerCompactGeometry(t *testing.T) {
	m := openSync(threeItems())
	m.SetHelp("Ctrl+A API key")
	for _, size := range [][2]int{{40, 12}, {12, 6}, {8, 5}, {4, 4}, {2, 2}, {1, 1}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m.Resize(size[0], size[1])
			view := m.View()
			require.LessOrEqual(t, lipgloss.Width(view), size[0])
			require.LessOrEqual(t, lipgloss.Height(view), size[1])
			if size[0] == 40 {
				require.Contains(t, ansi.Strip(view), "Ctrl+A")
			}
		})
	}
}

func TestCompactModelRowKeepsBillingVisible(t *testing.T) {
	m := openSync([]Item{{ID: "model", Label: strings.Repeat("model", 7), CompactStatus: "Plan first, may meter"}})
	m.Resize(40, 12)
	view := ansi.Strip(m.View())
	require.Contains(t, view, "may meter")
	require.Contains(t, view, "model")
}

func TestRefreshPreservesExplicitSelectionAfterExactSearch(t *testing.T) {
	items := []Item{{ID: "model", Label: "model"}, {ID: "model-pro", Label: "model-pro"}}
	m := openSync(items)
	cmd := m.Open(func(context.Context) ([]Item, error) { return []Item{items[1], items[0]}, nil })
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("MODEL")})
	require.Equal(t, "model", m.CursorID())
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m, _ = m.Update(cmd())
	require.Equal(t, "model-pro", m.CursorID())
	_, choose := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, choose)
	require.Equal(t, "model-pro", choose().(SelectMsg).Item.ID)
}
