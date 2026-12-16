package prompt

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestPromptPasteRevisionAndCancel(t *testing.T) {
	m := New("provider-key")
	m.Open("fake", "Set API key", "Paste your token", true)
	before := m.Revision()
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("synthetic-token\r\n"), Paste: true})
	require.NotEqual(t, before, m.Revision())
	require.NotContains(t, m.View(), "synthetic-token")
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	submitted := cmd().(SubmitMsg)
	require.Equal(t, "synthetic-token", submitted.Value)
	require.Equal(t, m.Revision(), submitted.Revision)
	m.SetError("stale error")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlH})
	require.NotEqual(t, submitted.Revision, m.Revision())
	require.NotContains(t, m.View(), "stale error")
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	require.False(t, m.Visible())
	require.Empty(t, m.value)
	cancellation := cmd().(CancelMsg)
	require.Equal(t, m.Revision(), cancellation.Revision)
	m.Open("fake", "Set API key", "", true)
	require.NotEqual(t, cancellation.Revision, m.Revision())
	require.NotEqual(t, submitted.Revision, m.Revision())
	next := New("provider-key")
	next.Open("fake", "Set API key", "", true)
	require.NotEqual(t, m.Revision(), next.Revision())
}

func TestPromptLiteralTextAndUnsafePaste(t *testing.T) {
	m := New("provider-key")
	m.Open("fake", "Set API key", "", true)
	for _, value := range []string{"enter", "esc", "space", "ctrl+u", "backspace"} {
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value)})
		require.Nil(t, cmd)
		require.Equal(t, value, string(next.value))
	}
	for _, value := range []string{"key-a\nkey-b", "bad\x1b[2Jpaste", "prefix\x00suffix"} {
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value), Paste: true})
		require.Nil(t, cmd)
		require.Empty(t, next.value)
		require.Contains(t, ansi.Strip(next.View()), "single line")
	}
}

func TestPromptGeometryAndSanitization(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {80, 24}, {40, 12}, {28, 8}, {20, 6}, {12, 4}, {5, 3}, {1, 1}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := New("fake")
			m.Resize(size[0], size[1])
			m.Open("fake", "API key\x1b]52;c;UNSAFE\a", "Enter a token for the selected provider.", true)
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(strings.Repeat("synthetic", 80))})
			m.SetError("invalid key \x1b[2J" + strings.Repeat("错", 200))
			text := m.View()
			require.NotContains(t, text, "synthetic")
			require.NotContains(t, text, "UNSAFE")
			require.NotContains(t, text, "\x1b[2J")
			require.LessOrEqual(t, lipgloss.Width(text), size[0])
			require.LessOrEqual(t, lipgloss.Height(text), size[1])
			if size[0] >= 20 {
				for _, want := range []string{"API key", "invalid key", "•", "Esc"} {
					require.Contains(t, ansi.Strip(text), want)
				}
			}
		})
	}
}

func TestPromptResizeKeepsWideInputAndCursorOnOneLine(t *testing.T) {
	m := New("short-answer")
	m.Open("fake", "标题", "A single line", false)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("字形宽度👩🏽‍💻答")})
	for w := 1; w <= 40; w++ {
		field := m.renderField(w)
		require.Equal(t, w, lipgloss.Width(field), "width %d: %q", w, field)
		if w >= 3 {
			require.Contains(t, ansi.Strip(field), "答")
		}
	}
}
