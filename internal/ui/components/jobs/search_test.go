package jobs

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/require"

	jobspkg "github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
)

func sendKey(m *Model, code tea.KeyType) {
	*m, _ = m.Update(tea.KeyMsg{Type: code})
}

func typeText(m *Model, text string) {
	for _, c := range text {
		*m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{c}})
	}
}

func TestTranscriptSearchAndResume(t *testing.T) {
	m := New()
	m.Resize(86, 12)
	s := fakeSnap()
	padding := strings.Repeat("line\n", 14)
	msgs := []provider.Message{{Role: provider.RoleTool, Content: "first Query\n" + padding + "second QUERY\n" + padding + "tail"}}
	m.Show(s, msgs)
	typeText(&m, "/query")
	require.True(t, m.Visible(), "q must stay in the search field")
	require.Contains(t, m.View(), "first Query")
	require.Contains(t, m.View(), "1/2")
	sendKey(&m, tea.KeyEnter)
	typeText(&m, "n")
	require.Contains(t, m.View(), "second QUERY")
	require.Contains(t, m.View(), "2/2")
	typeText(&m, "n")
	require.Contains(t, m.View(), "first Query")
	typeText(&m, "N")
	require.Contains(t, m.View(), "second QUERY")

	typeText(&m, "j")
	before := m.vp.YOffset
	msgs = append(msgs, provider.Message{Role: provider.RoleAssistant, Content: "third query"})
	require.True(t, m.RefreshJob(s, msgs))
	require.Equal(t, before, m.vp.YOffset)
	require.Contains(t, m.View(), "second QUERY")
	require.Contains(t, m.View(), "2/3")
	m.Resize(54, 13)
	require.Contains(t, m.View(), "second QUERY")
	typeText(&m, "n")
	require.Contains(t, m.View(), "third query")
	msgs = append(msgs, provider.Message{Role: provider.RoleAssistant, Content: padding + "after match"})
	require.True(t, m.RefreshJob(s, msgs))
	require.Contains(t, m.View(), "third query", "a match near the end should not follow new output")
	typeText(&m, "G")
	require.Contains(t, m.View(), "after match")
	require.NotContains(t, m.View(), "3/3")
	require.True(t, m.vp.AtBottom())
	msgs = append(msgs, provider.Message{Role: provider.RoleTool, Content: "more output"})
	require.True(t, m.RefreshJob(s, msgs))
	require.Contains(t, m.View(), "more output")
	typeText(&m, "g")
	sendKey(&m, tea.KeyEnd)
	require.True(t, m.vp.AtBottom())
}

func TestTranscriptSearchKeepsMessageWhenCompletionAddsArtifacts(t *testing.T) {
	for _, file := range []string{"target.go", "other.go"} {
		t.Run(file, func(t *testing.T) {
			m := New()
			m.Resize(86, 14)
			s := fakeSnap()
			s.State = jobspkg.StateRunning
			padding := strings.Repeat("context\n", 16)
			msgs := []provider.Message{{Role: provider.RoleTool, Content: padding + "first target.go\n" + padding + "second target.go\n" + padding}}
			m.Show(s, msgs)
			typeText(&m, "/target.go")
			sendKey(&m, tea.KeyEnter)
			typeText(&m, "nj")
			before, _, ok := strings.Cut(m.View(), "second target.go")
			require.True(t, ok)
			s.State = jobspkg.StateCompleted
			s.Artifacts = []jobspkg.Artifact{{ID: "A1", Kind: "file_change", Path: file}}
			require.True(t, m.RefreshJob(s, msgs))
			after, _, ok := strings.Cut(m.View(), "second target.go")
			require.True(t, ok)
			require.Equal(t, strings.Count(before, "\n"), strings.Count(after, "\n"))
			if file == "target.go" {
				require.Contains(t, m.View(), "3/3")
			} else {
				require.Contains(t, m.View(), "2/2")
			}
			typeText(&m, "N")
			require.Contains(t, m.View(), "first target.go")
		})
	}
}

func TestTranscriptCoalescedSlashQuery(t *testing.T) {
	m := New()
	m.Resize(86, 14)
	m.Show(fakeSnap(), []provider.Message{{Role: provider.RoleTool, Content: "first query\nsecond query"}})
	key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/query"), Paste: true}
	m, _ = m.Update(key)
	require.False(t, m.search.active(), "bracketed paste cannot open search")
	key.Paste, key.Alt = false, true
	m, _ = m.Update(key)
	require.False(t, m.search.active())
	key.Alt = false
	m, _ = m.Update(key)
	require.Contains(t, m.View(), "1/2 /query")
}

func TestSessionTranscriptSearchInputAndEscape(t *testing.T) {
	m := New()
	m.Resize(76, 15)
	m.ShowSession("chat", "", []provider.Message{{Role: provider.RoleUser, Content: "π Queue"}})
	typeText(&m, "/π")
	sendKey(&m, tea.KeySpace)
	typeText(&m, "qUeUex")
	require.Contains(t, m.View(), "No matches")
	sendKey(&m, tea.KeyBackspace)
	require.Contains(t, m.View(), "1/1")
	sendKey(&m, tea.KeyEsc)
	require.True(t, m.Visible())
	require.NotContains(t, m.View(), "1/1")
	typeText(&m, "/nothing")
	sendKey(&m, tea.KeyEnter)
	typeText(&m, "nN")
	require.Contains(t, m.View(), "No matches")
	sendKey(&m, tea.KeyEsc)
	require.True(t, m.Visible())
	sendKey(&m, tea.KeyEsc)
	require.False(t, m.Visible())
	m.Show(fakeSnap(), nil)
	require.NotContains(t, m.View(), "nothing")
}

func TestTranscriptCompactLayoutAndControls(t *testing.T) {
	m := New()
	s := fakeSnap()
	const control = "\x1b]52;c;untrusted\a"
	s.Provider = control + "demo"
	s.WorktreePath = "work\n" + control + strings.Repeat("α", 120)
	msgs := []provider.Message{
		{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{Name: "read" + control}}},
		{Role: provider.RoleTool, Name: control + "read", Content: strings.Repeat("あ", 70) + "result"},
	}
	m.Resize(42, 19)
	m.Show(s, msgs)
	typeText(&m, "/result")
	require.Contains(t, m.View(), "1/1")
	require.Contains(t, m.View(), "result")
	for _, w := range []int{80, 42, 24} {
		m.Resize(w, 14)
		sendKey(&m, tea.KeyCtrlU)
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune(control + strings.Repeat("あ", 80) + "\nend")})
		view := m.View()
		require.NotContains(t, view, "untrusted")
		require.LessOrEqual(t, lipgloss.Width(view), w)
		require.LessOrEqual(t, lipgloss.Height(view), 14)
		require.Contains(t, view, "end")
	}
}

func TestTranscriptStatusRefreshRespectsBodyAndSequence(t *testing.T) {
	m := New()
	m.Resize(95, 22)
	s := fakeSnap()
	s.Seq = 2
	msgs := []provider.Message{{Role: provider.RoleAssistant, ToolCalls: []provider.ToolCall{{Name: "oldTool"}}}}
	m.Show(s, msgs)
	stale := s
	s.Seq++
	s.CostUSD = 123
	require.True(t, m.RefreshJob(s, msgs))
	require.Contains(t, m.View(), "$123.00")
	require.False(t, m.RefreshJob(stale, nil))
	require.Contains(t, m.View(), "oldTool")
	msgs[0].ToolCalls[0].Name = "newTool"
	s.Seq++
	require.True(t, m.RefreshJob(s, msgs))
	require.Contains(t, m.View(), "newTool")
	s.ModelNotices = []string{"retirement notice"}
	s.Seq++
	require.True(t, m.RefreshJob(s, msgs))
	require.Contains(t, m.View(), "retirement notice")
}
