// Package prompt renders a small centred modal that asks the user for a
// single line of text (API keys, quick answers). It lives in the same
// overlay slot as the approval and picker modals.
//
// Submission routes back to the App via SubmitMsg; Esc routes via
// CancelMsg. PromptID and Context let a single App-level handler
// disambiguate multiple prompt use cases.
package prompt

import (
	"strings"
	"sync/atomic"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// SubmitMsg is emitted when the user presses Enter. Value is the raw
// entered text (not masked even when the input is rendered masked).
type SubmitMsg struct {
	PromptID string
	Context  string
	Value    string
	Revision uint64
}

// CancelMsg is emitted when the user presses Esc.
type CancelMsg struct {
	PromptID string
	Context  string
	Revision uint64
}

var nextRevision atomic.Uint64

// Model is a hidden-by-default single-line entry modal. Construct with
// New(); show with Open(...).
type Model struct {
	id       string
	visible  bool
	revision uint64

	title   string
	desc    string
	context string
	value   []rune
	masked  bool
	errMsg  string

	width  int
	height int
}

// New returns a hidden model keyed by id. The id flows through to
// SubmitMsg/CancelMsg so the App can route multiple prompts through one
// handler.
func New(id string) Model {
	return Model{id: id}
}

// Open shows the prompt. `context` is caller-owned metadata (e.g. a
// provider slug) that rides back in SubmitMsg/CancelMsg. `title` is the
// bold header; `desc` is the subline under it (hint text).
func (m *Model) Open(context, title, desc string, masked bool) {
	m.visible = true
	m.revision = nextRevision.Add(1)
	m.context = context
	m.title = singleLine(title)
	m.desc = singleLine(desc)
	m.masked = masked
	m.value = nil
	m.errMsg = ""
}

// Hide closes the prompt without emitting CancelMsg. Use when the
// caller has already handled the close (e.g. after SubmitMsg).
func (m *Model) Hide() {
	m.visible = false
	m.revision = nextRevision.Add(1)
	m.value = nil
	m.errMsg = ""
}

// Visible reports whether the prompt is on-screen.
func (m Model) Visible() bool { return m.visible }

// Context returns the context string the caller passed to Open. Used by
// handlers that need to know which prompt invocation is active (e.g.
// to cancel validation after the user hits Esc).
func (m Model) Context() string { return m.context }

// Revision identifies the current field contents, even across a reopen of
// the same prompt. Validation results belong only to the submitted revision.
func (m Model) Revision() uint64 { return m.revision }

// SetError replaces the error line. Empty string clears it. Does not
// dismiss the prompt — the user can edit their input and retry.
func (m *Model) SetError(s string) {
	m.errMsg = singleLine(s)
}

func singleLine(s string) string {
	return strings.Join(strings.Fields(terminaltext.Clean(s)), " ")
}

// Resize stores the viewport for centred rendering.
func (m *Model) Resize(w, h int) {
	m.width = w
	m.height = h
}

// Update routes input while the prompt is visible.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if !m.visible {
		return m, nil
	}
	km, ok := msg.(tea.KeyMsg)
	if !ok || km.Alt {
		return m, nil
	}
	// Bubble Tea can deliver several ordinary runes in one event. Literal
	// words such as "enter" or "esc" are input, never control keys.
	switch km.Type {
	case tea.KeyEsc:
		m.Hide()
		cancelled := CancelMsg{PromptID: m.id, Context: m.context, Revision: m.revision}
		return m, func() tea.Msg { return cancelled }
	case tea.KeyEnter:
		submitted := SubmitMsg{PromptID: m.id, Context: m.context, Value: string(m.value), Revision: m.revision}
		return m, func() tea.Msg { return submitted }
	case tea.KeyBackspace, tea.KeyCtrlH:
		if len(m.value) == 0 {
			return m, nil
		}
		m.value = m.value[:len(m.value)-1]
	case tea.KeyCtrlU:
		m.value = nil
	case tea.KeyRunes:
		// A trailing newline from copying a whole line is harmless.
		// Never silently concatenate multiple keys or accept controls.
		input := strings.Trim(string(km.Runes), "\r\n")
		if input == "" {
			return m, nil
		}
		if strings.IndexFunc(input, unicode.IsControl) >= 0 {
			m.SetError("Paste a single line without control characters.")
			return m, nil
		}
		m.value = append(m.value, []rune(input)...)
	case tea.KeySpace:
		m.value = append(m.value, ' ')
	default:
		return m, nil
	}
	m.errMsg = ""
	m.revision = nextRevision.Add(1)
	return m, nil
}

// View renders the centred modal. Returns "" when hidden.
func (m Model) View() string {
	if !m.visible {
		return ""
	}
	w, h := clampModalWidth(m.width), m.height
	if h <= 0 {
		h = 24
	}
	// Reserve the field and dismissal hint before wrapping descriptive text.
	// Lip Gloss includes padding, but not borders, in its width setting.
	frame := lipgloss.NewStyle()
	if h >= 8 && w >= 16 {
		frame = frame.Border(lipgloss.RoundedBorder()).BorderForeground(theme.AccentPrimary).Padding(0, 1)
		if h >= 16 && w >= 40 {
			frame = frame.Padding(1, 2)
		}
	}
	fw, fh := frame.GetFrameSize()
	cols, rows := w-fw, h-fh
	title := theme.StyleAccent.Bold(true).Render(ansi.Truncate(m.title, cols, "…"))
	footer := "Enter submit · Esc cancel"
	if cols < ansi.StringWidth(footer) {
		footer = "Enter · Esc"
	}
	footer = theme.StyleDim.Render(ansi.Truncate(footer, cols, "…"))

	field := m.renderField(cols)
	lines := []string{title, field, footer}
	gap := "\n"
	if rows < 4 {
		// On very short terminals keep the editable field on screen.
		if m.errMsg != "" {
			lines[0] = theme.StyleError.Render(ansi.Truncate(m.errMsg, cols, "…"))
		}
		if rows == 2 {
			lines = lines[:2]
		}
		if rows == 1 {
			lines = lines[1:2]
		}
	} else {
		if rows >= 6 {
			field = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, true, false).BorderForeground(theme.AccentPrimary).Render(field)
		}
		available := rows - lipgloss.Height(field) - 2
		if available >= 7 {
			gap = "\n\n"
			available -= 4 // space between at most five blocks
		}
		// Give a validation error priority over the explanatory text.
		problem := wrappedLines(m.errMsg, cols, available)
		available -= len(problem)
		lines = []string{title}
		if description := wrappedLines(m.desc, cols, available); len(description) > 0 {
			lines = append(lines, theme.StyleSecondary.Render(strings.Join(description, "\n")))
		}
		lines = append(lines, field)
		if len(problem) > 0 {
			lines = append(lines, theme.StyleError.Render(strings.Join(problem, "\n")))
		}
		lines = append(lines, footer)
	}
	box := frame.Width(w - frame.GetHorizontalBorderSize()).Render(strings.Join(lines, gap))
	if m.width <= 0 || m.height <= 0 {
		return box
	}
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

// renderField keeps the cursor and trailing input visible in terminal cells.
func (m Model) renderField(width int) string {
	var display string
	if m.masked {
		display = strings.Repeat("•", min(len(m.value), width-1))
	} else {
		text := string(m.value)
		remove := ansi.StringWidth(text) - (width - 1)
		display = ansi.TruncateLeft(text, remove, "")
		if ansi.StringWidth(display) >= width {
			// The cut fell inside a double-width glyph.
			display = ansi.TruncateLeft(text, remove+1, "")
		}
	}
	return display + lipgloss.NewStyle().Reverse(true).Render(" ") + strings.Repeat(" ", max(0, width-1-ansi.StringWidth(display)))
}

func clampModalWidth(terminal int) int {
	switch {
	case terminal <= 0:
		return 60
	case terminal < 44:
		return terminal
	case terminal < 80:
		return terminal - 4
	default:
		return 72
	}
}

func wrappedLines(s string, width, rows int) []string {
	if s == "" || rows <= 0 {
		return nil
	}
	lines := strings.Split(ansi.Wrap(s, width, ""), "\n")
	if width == 1 {
		// Even a single glyph may be wider than this terminal.
		for i, line := range lines {
			lines[i] = ansi.Truncate(line, width, "…")
		}
	}
	if len(lines) > rows {
		lines = lines[:rows]
		lines[rows-1] = ansi.Truncate(lines[rows-1]+"…", width, "…")
	}
	return lines
}
