package jobs

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// Search the same wrapped, sanitized rows the reader sees. Build the plain
// text index only while searching, never from hidden message fields.
type transcriptSearch struct {
	editing  bool
	query    string
	rows     []string
	matches  []int
	selected int
}

func (s *transcriptSearch) index(body string) {
	s.rows = strings.Split(strings.ToLower(ansi.Strip(body)), "\n")
}

func (s *transcriptSearch) active() bool {
	return s.editing || s.query != ""
}

func (s transcriptSearch) currentRow() int {
	if len(s.matches) == 0 {
		return -1
	}
	return s.matches[s.selected]
}

func (m *Model) findMatches(previous int) {
	s := &m.search
	s.matches = s.matches[:0]
	query := strings.ToLower(s.query)
	if query == "" {
		return
	}
	for i, line := range s.rows {
		if strings.Contains(line, query) {
			s.matches = append(s.matches, i)
		}
	}
	// Do not pull a reader back to a match after they scroll for context.
	if index, ok := slices.BinarySearch(s.matches, previous); ok {
		s.selected = index
		return
	}
	if previous < 0 || s.selected >= len(s.matches) {
		s.selected = 0
	}
	m.moveMatch(0)
}

func (m *Model) moveMatch(step int) {
	s := &m.search
	if n := len(s.matches); n > 0 {
		s.selected = (s.selected + step + n) % n
		m.vp.SetYOffset(s.matches[s.selected] - m.vp.Height/2)
	}
}

func (m *Model) editSearch(key tea.KeyMsg) {
	s := &m.search
	switch key.Type {
	case tea.KeyEsc:
		m.search = transcriptSearch{}
		return
	case tea.KeyEnter:
		s.editing = false
		if s.query == "" {
			m.search = transcriptSearch{}
		}
		return
	case tea.KeyBackspace:
		_, size := utf8.DecodeLastRuneInString(s.query)
		s.query = s.query[:len(s.query)-size]
	case tea.KeyCtrlU:
		s.query = ""
	case tea.KeyDown:
		m.moveMatch(1)
		return
	case tea.KeyUp:
		m.moveMatch(-1)
		return
	case tea.KeySpace, tea.KeyRunes:
		// A paste can contain controls or far more text than a query needs.
		const maxQuery = 256
		runes := key.Runes
		if key.Type == tea.KeySpace {
			runes = []rune{' '}
		}
		text := []rune(singleLine(string(runes[:min(len(runes), maxQuery)])))
		room := maxQuery - utf8.RuneCountInString(s.query)
		s.query += string(text[:min(room, len(text))])
	default:
		return
	}
	m.findMatches(-1)
}

func singleLine(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, terminaltext.Clean(text))
}

func (s transcriptSearch) highlight(body string, top, width int) string {
	if len(s.matches) == 0 {
		return body
	}
	lines := strings.Split(body, "\n")
	line := s.matches[s.selected] - top
	if line >= 0 && line < len(lines) {
		lines[line] = theme.Highlight(lines[line], width)
	}
	return strings.Join(lines, "\n")
}

func (s transcriptSearch) footer(width int) string {
	count := "No matches"
	if s.query == "" {
		count = "Find"
	} else if len(s.matches) > 0 {
		count = fmt.Sprintf("%d/%d", s.selected+1, len(s.matches))
	}
	hints := " · n/N next/prev · G newest · Esc clear"
	cursor := ""
	if s.editing {
		hints = " · Enter keep · Esc clear"
		cursor = "▏"
	}
	prefix := count + " /"
	if ansi.StringWidth(prefix+hints+cursor)+12 > width {
		hints = ""
	}
	room := width - ansi.StringWidth(prefix+hints+cursor)
	query := s.query
	if extra := ansi.StringWidth(query) - room; extra > 0 {
		// TruncateLeft keeps a wide glyph that straddles the cut. Reserve
		// a column for that case so the newest typed character stays visible.
		query = ansi.TruncateLeft(query, extra+1, "")
	}
	return prefix + query + cursor + hints
}
