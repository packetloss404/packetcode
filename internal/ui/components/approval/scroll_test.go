package approval

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
)

func navigate(t *testing.T, m *Model, key tea.KeyType) {
	t.Helper()
	next, cmd := m.Update(tea.KeyMsg{Type: key})
	require.Nil(t, cmd)
	require.True(t, next.Visible())
	require.Equal(t, m.RequestID(), next.RequestID())
	*m = next
}

func screen(t *testing.T, m Model) string {
	t.Helper()
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	require.LessOrEqual(t, len(rows), m.height, "%dx%d: %v", m.width, m.height, rows)
	for i, row := range rows {
		require.LessOrEqual(t, ansi.StringWidth(row), m.width, "%dx%d: %q", m.width, m.height, row)
		rows[i] = strings.TrimRight(row, " ")
	}
	return strings.Join(rows, "\n")
}

func TestApprovalNarrowPagesGolden(t *testing.T) {
	m := New()
	m.Resize(22, 8)
	m.Show(fakeTool{name: "example"}, provider.ToolCall{Arguments: strings.Repeat("ABC\nDEF\nGHI\n", 30) + "TAIL"})
	m.SetRequestID(42)
	first := screen(t, m)
	require.Equal(t, "example\n  ABC\n  DEF\n  GHI\n❯ 1. Once\n  2. Session\n  3. Reject", first[:strings.LastIndexByte(first, '\n')])
	require.Contains(t, first, "PgUp/PgDn 1–3/")
	navigate(t, &m, tea.KeyDown)
	navigate(t, &m, tea.KeyPgDown)
	require.Contains(t, screen(t, m), "❯ 2. Session")
	require.Contains(t, screen(t, m), "PgUp/PgDn 4–6/")
	navigate(t, &m, tea.KeyCtrlU)
	require.Zero(t, m.offset)
	navigate(t, &m, tea.KeyCtrlD)
	require.Equal(t, 3, m.offset)
	navigate(t, &m, tea.KeyEnd)
	require.Contains(t, screen(t, m), "session rules")
	navigate(t, &m, tea.KeyPgDown)
	require.Equal(t, m.page.last(), m.offset)
	m.Resize(65, 18)
	require.Equal(t, m.page.last(), m.offset)
	require.Contains(t, screen(t, m), "TAIL")
	navigate(t, &m, tea.KeyHome)
	navigate(t, &m, tea.KeyPgUp)
	require.Zero(t, m.offset)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	result := cmd().(ResultMsg)
	require.Equal(t, uint64(42), result.RequestID)
	require.Equal(t, Approved, result.Result)
	require.True(t, result.Remember)
}

func TestApprovalResizeAndNewPrompt(t *testing.T) {
	m := New()
	m.Show(fakeTool{name: "execute_command"}, provider.ToolCall{
		Name:      "[job:12345678] execute_command",
		Arguments: `{"command":"echo 中文👩‍💻\tend\nmany many many repeated words\none\ntwo\nthree\nfour\nfive\nsix\nseven\neight"}`,
	})
	m.SetQueueDepth(3)
	m.SetRequestID(10)
	for _, width := range []int{12, 13, 16, 22, 27, 36, 39, 40, 44, 64, 80} {
		for _, height := range []int{5, 7, 10, 14, 17, 24, 40} {
			m.Resize(width, height)
			for i := 0; i < 3; i++ {
				navigate(t, &m, tea.KeyDown)
				navigate(t, &m, tea.KeyEnd)
				last := screen(t, m)
				require.Contains(t, last, fmt.Sprintf("❯ %d.", m.cursor+1), "%dx%d:\n%s", width, height, last)
				navigate(t, &m, tea.KeyHome)
				require.Contains(t, screen(t, m), "[job:")
			}
		}
	}
	m.Resize(26, 9)
	navigate(t, &m, tea.KeyEnd)
	navigate(t, &m, tea.KeyDown)
	require.Positive(t, m.offset)
	m.Show(fakeTool{name: "other"}, provider.ToolCall{Arguments: "new details"})
	require.Zero(t, m.RequestID())
	require.Zero(t, m.offset)
	require.Zero(t, m.cursor)
	require.Contains(t, screen(t, m), "new details")
}

func TestApprovalFullPreviewReachable(t *testing.T) {
	for _, name := range []string{"write", "fallback", "web_search"} {
		t.Run(name, func(t *testing.T) {
			m := New()
			m.Resize(36, 12)
			marker := strings.Repeat("x", 90) + "MIDDLE"
			if name == "web_search" {
				query := strings.Repeat("q", 588) + "private-tail"
				args, err := json.Marshal(map[string]string{"query": query})
				require.NoError(t, err)
				m.Show(tools.NewWebSearchTool("fixture", nil), provider.ToolCall{Name: name, Arguments: string(args)})
			} else {
				path := "file.go"
				if name == "fallback" {
					path = "../escape.go"
				}
				content := "FIRST\n" + strings.Repeat("a\n", 70) + marker + "\n" + strings.Repeat("b\n", 70) + "LAST"
				args, err := json.Marshal(map[string]string{"path": path, "content": content})
				require.NoError(t, err)
				m.Show(tools.NewWriteFileTool(t.TempDir(), nil), provider.ToolCall{Name: "write_file", Arguments: string(args)})
			}
			var all strings.Builder
			for {
				view := screen(t, m)
				require.Contains(t, view, "3. Reject")
				lines := strings.Split(view, "\n")
				for _, line := range lines[1 : len(lines)-4] {
					all.WriteString(strings.TrimSpace(line))
				}
				if m.offset == m.page.last() {
					break
				}
				before := m.offset
				navigate(t, &m, tea.KeyPgDown)
				require.Greater(t, m.offset, before)
			}
			if name == "web_search" {
				require.Contains(t, all.String(), "private-tail")
				require.Contains(t, all.String(), "Brave")
				require.Contains(t, all.String(), "charges")
			} else {
				require.Contains(t, all.String(), marker)
				require.Contains(t, all.String(), "FIRST")
				require.Contains(t, all.String(), "LAST")
			}
		})
	}
}

func TestApprovalRejectsBlindKeysAndIgnoresPaste(t *testing.T) {
	m := New()
	m.Resize(9, 3)
	m.Show(fakeTool{name: "example"}, provider.ToolCall{Arguments: "details"})
	require.Contains(t, screen(t, m), "Resize")
	navigate(t, &m, tea.KeyEnter)
	_, approve := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	require.Nil(t, approve)
	_, reject := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, Rejected, reject().(ResultMsg).Result)
	m.Resize(0, 0)
	navigate(t, &m, tea.KeyEnter)
	m.Resize(80, 24)
	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("enter")},
		{Type: tea.KeyRunes, Runes: []rune("y"), Paste: true},
	} {
		_, cmd := m.Update(key)
		require.Nil(t, cmd)
	}
}

func TestApprovalReflowUsesOnePreviewPerRequest(t *testing.T) {
	m := New()
	m.Resize(42, 10)
	tool := &recordedPreviewTool{fakeTool: fakeTool{name: "write_file"}}
	args, err := json.Marshal(map[string]string{"path": "file.go", "content": strings.Repeat("text\n", 100)})
	require.NoError(t, err)
	call := provider.ToolCall{Name: "write_file", Arguments: string(args)}
	m.Show(tool, call)
	require.Equal(t, "file.go", tool.path)
	tool.path = ""
	navigate(t, &m, tea.KeyPgDown)
	m.Resize(80, 20)
	m.SetQueueDepth(2)
	require.Contains(t, screen(t, m), "1 of 2 pending approvals")
	require.Empty(t, tool.path, "a redraw must not repeat a filesystem or SSH read")
	m.Show(tool, call)
	require.Equal(t, "file.go", tool.path)
}

func TestApprovalGenericPreviewPreservesArguments(t *testing.T) {
	text := showFor(t, fakeTool{name: "other"}, "{\"id\":9007199254740993,\"id\":\"before\u202eafter\"}")
	require.Contains(t, text, "9007199254740993")
	require.Equal(t, 2, strings.Count(text, `"id"`))
	require.Contains(t, text, `before\u202eafter`)
}
