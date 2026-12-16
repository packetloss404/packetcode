// Package autocomplete renders a small filter-as-you-type list above
// the input bar whenever the user has typed "/" but not yet completed a
// verb with whitespace. The App drives open/close based on the input
// buffer; this component owns presentation, filter bucketing, and
// cursor navigation.
//
// Deliberately NOT a reuse of internal/ui/components/picker: the
// geometry is different (borderless-ish helper above the input, not a
// centred modal) and the accept / dismiss semantics live at the App
// layer (Tab and Enter coordinate with the input buffer). We reuse the
// picker's Normalize helper so "does the filter match the haystack?"
// stays in one place.
package autocomplete

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/ui/components/picker"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// Kind selects the popup's matching semantics. KindSlash drives the
// "/command" completer (a leading "/" on the filter is stripped before
// matching); KindFile drives the "@file" fuzzy-find (no strip, plus a
// basename prefix boost so "@input" ranks .../input.go). The App swaps kind
// as it swaps the entry list.
type Kind int

const (
	KindSlash Kind = iota
	KindFile
)

// Entry is a single popup row. For slash commands: Verb is the completion
// payload ("spawn", no slash), Usage the display label ("/spawn <prompt>"),
// Desc the short description. For file mentions: Verb and Usage are the
// relative path and Desc is its directory.
type Entry struct {
	Verb  string
	Usage string
	Desc  string
}

// SelectMsg is reserved for symmetry with picker.SelectMsg, but the App
// currently handles Tab / Enter directly rather than routing a message.
// Kept exported so future refactors can switch to the message path
// without breaking callers.
type SelectMsg struct{ Verb string }

// Model is the popup state. Construct with New(entries); drive open /
// close via the helpers. The zero value is a valid hidden model.
type Model struct {
	entries  []Entry
	filter   string
	filtered []int
	cursor   int
	visible  bool
	width    int
	kind     Kind
}

// New returns a hidden Model seeded with the given entries. The entry
// list is the canonical order used when the filter is empty.
func New(entries []Entry) Model {
	cp := make([]Entry, len(entries))
	copy(cp, entries)
	return Model{entries: cp}
}

// Open makes the popup visible and applies the given filter. Resets
// cursor to 0 (best match).
func (m *Model) Open(filter string) {
	m.visible = true
	m.SetFilter(filter)
}

// Close hides the popup. Safe to call when already hidden.
func (m *Model) Close() { m.visible = false }

// SetEntries replaces the canonical entry list (used by the App to swap
// between the slash-command set and the file-mention set) and resets the
// filtered index and cursor. The stored filter is re-applied so the visible
// list reflects the new entries immediately.
func (m *Model) SetEntries(entries []Entry) {
	cp := make([]Entry, len(entries))
	copy(cp, entries)
	m.entries = cp
	m.rebuild()
	m.cursor = 0
}

// SetKind selects the matching semantics (slash vs file). See Kind.
func (m *Model) SetKind(k Kind) { m.kind = k }

// Kind reports the popup's current matching semantics.
func (m Model) Kind() Kind { return m.kind }

// Visible reports whether the popup is currently on-screen.
func (m Model) Visible() bool { return m.visible }

// SetFilter applies a new filter string, rebuilds the bucketed filtered
// index, and resets the cursor to the top (best match). A leading "/"
// on the filter is stripped so callers can pass the raw input buffer.
func (m *Model) SetFilter(filter string) {
	m.filter = filter
	m.rebuild()
	m.cursor = 0
}

// Filter returns the current filter string (verbatim, with any leading
// "/" still present — we only strip it for matching).
func (m Model) Filter() string { return m.filter }

// Count reports how many entries currently pass the filter.
func (m Model) Count() int { return len(m.filtered) }

// SelectedVerb returns the verb under the cursor, or "" when the
// filtered list is empty.
func (m Model) SelectedVerb() string {
	if len(m.filtered) == 0 {
		return ""
	}
	if m.cursor < 0 || m.cursor >= len(m.filtered) {
		return ""
	}
	return m.entries[m.filtered[m.cursor]].Verb
}

// SetWidth stores the available terminal columns for the popup.
func (m *Model) SetWidth(w int) { m.width = w }

// Update handles navigation keys (arrows / Ctrl+N/P / Ctrl+J/K). Tab,
// Enter, and Esc are deliberately NOT handled here — the App layer
// coordinates those with the input buffer.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if !m.visible {
		return m, nil
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok || km.Alt {
		return m, nil
	}
	switch km.Type {
	case tea.KeyUp, tea.KeyCtrlP, tea.KeyCtrlK:
		if m.cursor > 0 {
			m.cursor--
		}
	case tea.KeyDown, tea.KeyCtrlN, tea.KeyCtrlJ:
		if m.cursor < len(m.filtered)-1 {
			m.cursor++
		}
	}
	return m, nil
}

// rebuild prefers literal matches, then case-insensitive exact matches,
// then prefixes, then substring matches in the name or description.
func (m *Model) rebuild() {
	m.filtered = m.filtered[:0]
	raw := m.filter
	// Only the slash completer carries a leading "/" in its filter; file
	// paths must keep every character (a "/" is a real path separator).
	if m.kind == KindSlash {
		raw = strings.TrimPrefix(raw, "/")
	}
	needle := picker.Normalize(raw)
	if needle == "" {
		// No filter → every entry in original order.
		for i := range m.entries {
			m.filtered = append(m.filtered, i)
		}
		return
	}
	var exact, tier1, tier2 []int
	for i, e := range m.entries {
		if e.Verb == raw {
			m.filtered = append(m.filtered, i)
			continue
		}
		verbNorm := picker.Normalize(e.Verb)
		if verbNorm == needle {
			exact = append(exact, i)
			continue
		}
		if strings.HasPrefix(verbNorm, needle) {
			tier1 = append(tier1, i)
			continue
		}
		// For file mentions, also treat a basename prefix as a tier-1 hit
		// so "@input" ranks "internal/.../input.go" alongside true prefix
		// matches instead of burying it in the substring tier.
		if m.kind == KindFile {
			baseNorm := picker.Normalize(pathBase(e.Verb))
			if strings.HasPrefix(baseNorm, needle) {
				tier1 = append(tier1, i)
				continue
			}
		}
		hay := picker.Normalize(e.Verb + " " + e.Desc)
		if strings.Contains(hay, needle) {
			tier2 = append(tier2, i)
		}
	}
	sort.SliceStable(tier1, func(a, b int) bool {
		return m.entries[tier1[a]].Verb < m.entries[tier1[b]].Verb
	})
	sort.SliceStable(tier2, func(a, b int) bool {
		return m.entries[tier2[a]].Verb < m.entries[tier2[b]].Verb
	})
	m.filtered = append(m.filtered, exact...)
	m.filtered = append(m.filtered, tier1...)
	m.filtered = append(m.filtered, tier2...)
}

// View renders the popup. Returns "" when hidden OR when the filtered
// list is empty; the App submit path renders the friendly unknown-command
// message if the user sends that unmatched slash command.
func (m Model) View() string {
	if !m.visible || len(m.filtered) == 0 {
		return ""
	}
	width := m.clampedWidth()

	const maxRows = 6
	rowsShown := len(m.filtered)
	if rowsShown > maxRows {
		rowsShown = maxRows
	}
	// Scroll so the cursor stays visible inside the window.
	offset := 0
	if m.cursor >= rowsShown {
		offset = m.cursor - rowsShown + 1
	}

	lines := make([]string, 0, rowsShown+1)
	for i := 0; i < rowsShown; i++ {
		idx := offset + i
		if idx >= len(m.filtered) {
			break
		}
		e := m.entries[m.filtered[idx]]
		lines = append(lines, renderRow(e, idx == m.cursor, width))
	}
	if len(m.filtered) > maxRows {
		footer := fmt.Sprintf("  %d/%d", m.cursor+1, len(m.filtered))
		if below := len(m.filtered) - offset - rowsShown; below > 0 {
			footer += fmt.Sprintf(" · %d more ↓", below)
		}
		if offset > 0 {
			footer += fmt.Sprintf(" · %d more ↑", offset)
		}
		lines = append(lines, theme.StyleDim.Render(ansi.Truncate(footer, width, "…")))
	}

	return strings.Join(lines, "\n")
}

// renderRow renders a single usage/desc line with Claude Code-style flat
// indentation. The selected row is identified by its background treatment;
// there is no extra box or marker glyph competing with the input prompt.
func renderRow(e Entry, cursorOn bool, width int) string {
	indent := min(2, width-1)
	available := width - indent
	usageW := available
	if available >= 24 {
		usageW = min(22, available/2)
	}
	usage := popupText(e.Usage, usageW)
	line := strings.Repeat(" ", indent) + theme.StyleAccent.Render(usage)
	if usageW < available {
		line += strings.Repeat(" ", usageW-ansi.StringWidth(usage)+1) +
			theme.StyleSecondary.Render(popupText(e.Desc, available-usageW-1))
	}
	if cursorOn {
		return theme.Highlight(line, width)
	}
	return line
}

// Keep a small gutter where possible, shrinking with narrow terminals.
func (m Model) clampedWidth() int {
	if m.width <= 0 {
		return 40
	}
	return min(m.width, max(40, m.width-4), 60)
}

// Descriptions may come from project markdown. Keep each entry to one
// terminal row and measure display cells rather than bytes or rune count.
func popupText(s string, width int) string {
	s = strings.Join(strings.Fields(terminaltext.Clean(s)), " ")
	return ansi.Truncate(s, width, "…")
}

// pathBase returns the final slash-separated segment of a path, or the whole
// string when it has no "/". Used to prefix-match a file mention's basename.
func pathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
