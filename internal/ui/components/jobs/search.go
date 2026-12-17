package jobs

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// Offsets are bytes in the case-folded, unwrapped display text. A line can
// span many rows, and wrapping may drop spaces between words.
type searchRow struct {
	start, end int
	row, left  int
}

type transcriptSearch struct {
	editing       bool
	query         string
	text          string
	rows          []searchRow
	messageOffset int
	matches       []int
	selected      int
}

func (b *transcriptBuilder) indexLine(line, wrapped string, left int) {
	text := strings.ToLower(ansi.Strip(line))
	base := b.text.Len()
	b.text.WriteString(text)
	b.text.WriteByte('\n')
	if line == wrapped {
		b.rows = append(b.rows, searchRow{base, base + len(text), b.row, left})
		return
	}
	offset, row := 0, b.row
	for part := range strings.SplitSeq(strings.ToLower(ansi.Strip(wrapped)), "\n") {
		if gap := strings.Index(text[offset:], part); gap >= 0 {
			offset += gap
			b.rows = append(b.rows, searchRow{base + offset, base + offset + len(part), row, left})
			offset += len(part)
		}
		row++
	}
}

func (s *transcriptSearch) reindex(b *transcriptBuilder, messageOffset int) int {
	selected := -1
	if len(s.matches) > 0 {
		selected = s.matches[s.selected]
		// Notices and completion artifacts can prepend matches. Anchor to
		// the message text, independent of that changing prefix.
		if selected >= s.messageOffset {
			relative := selected - s.messageOffset
			old, next := s.text[s.messageOffset:], b.text.String()[messageOffset:]
			if !strings.HasPrefix(next, old[:relative+len(strings.ToLower(s.query))]) {
				// When the live view drops older messages, use the retained
				// suffix to disambiguate repeated lines. Its last line can grow.
				start := strings.LastIndexByte(old[:relative], '\n') + 1
				tail := strings.TrimSuffix(old[start:], "\n")
				if i := strings.Index(next, tail); i >= 0 {
					relative += i - start
				}
			}
			selected = messageOffset + relative
		}
	}
	s.text, s.rows, s.messageOffset = b.text.String(), b.rows, messageOffset
	return selected
}

func (s *transcriptSearch) active() bool {
	return s.editing || s.query != ""
}

func (s transcriptSearch) selection() (rows []searchRow, start, end int) {
	if len(s.matches) == 0 {
		return nil, 0, 0
	}
	start = s.matches[s.selected]
	end = start + len(strings.ToLower(s.query))
	i := sort.Search(len(s.rows), func(i int) bool { return s.rows[i].end > start })
	j := i
	for j < len(s.rows) && s.rows[j].start < end {
		j++
	}
	return s.rows[i:j], start, end
}

func (s transcriptSearch) matchRows() (first, last int) {
	rows, _, _ := s.selection()
	if len(rows) == 0 {
		return -1, -1
	}
	return rows[0].row, rows[len(rows)-1].row
}

// findMatches reports whether the previous occurrence is still selected.
func (m *Model) findMatches(previous int) bool {
	s := &m.search
	s.matches = s.matches[:0]
	query := strings.ToLower(s.query)
	if query == "" {
		return false
	}
	for offset := 0; offset < len(s.text); {
		i := strings.Index(s.text[offset:], query)
		if i < 0 {
			break
		}
		offset += i
		s.matches = append(s.matches, offset)
		offset += len(query)
	}
	if index, ok := slices.BinarySearch(s.matches, previous); ok {
		s.selected = index
		return true
	}
	if previous < 0 || s.selected >= len(s.matches) {
		s.selected = 0
	}
	m.moveMatch(0)
	return false
}

func (m *Model) moveMatch(step int) {
	s := &m.search
	if n := len(s.matches); n > 0 {
		s.selected = (s.selected + step + n) % n
		first, last := s.matchRows()
		m.vp.SetYOffset(first - max(0, m.vp.Height-(last-first+1))/2)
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
	rows, start, end := s.selection()
	if len(rows) == 0 {
		return body
	}
	lines := strings.Split(body, "\n")
	for _, row := range rows {
		line := row.row - top
		if line < 0 || line >= len(lines) {
			continue
		}
		from, to := max(start, row.start)-row.start, min(end, row.end)-row.start
		left, right := matchColumns(lines[line], row.left, from, to)
		selected := theme.Highlight(ansi.Cut(lines[line], left, right), right-left)
		lines[line] = ansi.Cut(lines[line], 0, left) + selected + ansi.Cut(lines[line], right, width)
	}
	return strings.Join(lines, "\n")
}

// Convert folded byte offsets back to cells in the original row. A case
// conversion can change byte length, and a match can touch part of a grapheme.
func matchColumns(line string, left, from, to int) (int, int) {
	text := ansi.TruncateLeft(ansi.Strip(line), left, "")
	right := left
	for len(text) > 0 && to > 0 {
		cluster, width := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(cluster):]
		n := len(strings.ToLower(cluster))
		from, to = from-n, to-n
		right += width
		if from >= 0 {
			left = right
		}
	}
	return left, right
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
