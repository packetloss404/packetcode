// Package jobs renders the `/jobs <id>` transcript modal: a bordered
// overlay showing one background agent's full message history,
// including user prompts, assistant replies, and tool calls.
//
// The component is presentation-only: it does not call into
// jobs.Manager. Callers (App) resolve the Snapshot and transcript via
// jobs.Manager.Get / Transcript and pass them to Show(). Esc or `q`
// closes the panel; `j/k` scroll, `/` searches and `G` follows the latest output.
//
// Styling deliberately mirrors the conversation pane so the transcript
// feels familiar — user messages in an accent-bordered bubble,
// assistant messages in a neutral-bordered bubble, tool messages as a
// dim `[tool:<name>]` line. The outer frame uses a rounded cyan
// border (theme.AccentPrimary) to distinguish it as a modal.
package jobs

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// Model is the modal component. Construct with New(); show with
// Show(snap, msgs). Keep as a value type (not a pointer) to match the
// Bubble Tea component conventions already used by approval and
// spinner.
type Model struct {
	visible      bool
	live         bool
	snap         jobs.Snapshot
	msgs         []provider.Message
	vp           viewport.Model
	width        int
	height       int
	mode         string
	title        string
	meta         string
	manifest     string
	messageStart int
	search       transcriptSearch
}

// New returns an empty, hidden Model. The caller typically holds it as
// a field on the App struct and toggles visibility via Show / Hide.
func New() Model {
	vp := viewport.New(0, 0)
	return Model{vp: vp}
}

// Show makes the panel visible for the given job snapshot and its
// transcript. The transcript slice is copied defensively so later
// mutations by the caller don't race with rendering.
func (m *Model) Show(snap jobs.Snapshot, msgs []provider.Message) {
	m.live = false
	m.search = transcriptSearch{}
	m.snap = snap
	m.manifest = jobs.ArtifactManifest(snap.Artifacts, 12)
	m.msgs = cloneMessages(msgs)
	m.mode = "job"
	m.title = ""
	m.meta = ""
	m.visible = true
	m.refresh()
}

// ShowLive opens a job's redacted stream. Keep using that source through
// completion, even after the live header marker disappears.
func (m *Model) ShowLive(snap jobs.Snapshot, msgs []provider.Message) {
	m.Show(snap, msgs)
	m.live = true
}

// Live reports whether refreshes should read the redacted stream.
func (m Model) Live() bool { return m.live }

// ShowSession opens the same transcript viewer for the active chat
// session. The header stays outside the viewport, which gives the
// modal a useful sticky anchor while the body scrolls.
func (m *Model) ShowSession(title, meta string, msgs []provider.Message) {
	m.live = false
	m.search = transcriptSearch{}
	m.manifest = ""
	m.snap = jobs.Snapshot{}
	m.msgs = cloneMessages(msgs)
	m.mode = "session"
	m.title = title
	m.meta = meta
	m.visible = true
	m.refresh()
}

// ShowPatch reuses transcript scrolling and search for a local Git patch.
func (m *Model) ShowPatch(title, patch string) {
	m.Hide()
	m.mode = "patch"
	m.title = title
	m.visible = true
	m.manifest = terminaltext.Clean(patch)
	m.refreshContent(false)
	m.vp.GotoTop()
}

// Hide closes the panel. No-op if already hidden.
func (m *Model) Hide() {
	// Release the transcript and search index when the overlay closes.
	*m = Model{width: m.width, height: m.height, vp: viewport.New(m.vp.Width, m.vp.Height)}
}

// Visible reports whether the panel is currently on-screen. Used by
// the App to gate overlay precedence and message routing.
func (m Model) Visible() bool { return m.visible }

// JobID returns the job shown by the live transcript panel. Session mode has
// no job id and returns an empty string.
func (m Model) JobID() string {
	if m.mode != "job" {
		return ""
	}
	return m.snap.ID
}

// RefreshJob replaces a visible job transcript without stealing the user's
// scroll position. A viewer already following the bottom keeps following;
// someone reading earlier output stays where they are.
func (m *Model) RefreshJob(snap jobs.Snapshot, msgs []provider.Message) bool {
	if !m.visible || m.mode != "job" || m.snap.ID != snap.ID {
		return false
	}
	if snap.Seq > 0 && snap.Seq < m.snap.Seq {
		return false
	}
	// Status and cost updates still refresh the header, but needn't render
	// and re-index every message again.
	manifest := jobs.ArtifactManifest(snap.Artifacts, 12)
	unchanged := manifest == m.manifest && slices.Equal(snap.ModelNotices, m.snap.ModelNotices) &&
		slices.EqualFunc(m.msgs, msgs, sameMessage)
	m.snap = snap
	if !unchanged {
		m.manifest = manifest
		m.msgs = cloneMessages(msgs)
		m.refreshContent(m.vp.AtBottom() && !m.search.active())
	}
	return true
}

func cloneMessages(msgs []provider.Message) []provider.Message {
	out := slices.Clone(msgs)
	for i := range out {
		out[i].ToolCalls = slices.Clone(out[i].ToolCalls)
	}
	return out
}

func sameMessage(a, b provider.Message) bool {
	return a.Role == b.Role && a.Content == b.Content && a.Name == b.Name && slices.Equal(a.ToolCalls, b.ToolCalls)
}

// Resize updates the outer frame dimensions. Called by App.resize when
// the terminal is resized. The inner viewport sizes itself against
// these bounds on the next View() call.
func (m *Model) Resize(w, h int) {
	follow := m.vp.AtBottom() && !m.search.active()
	m.width = w
	m.height = h
	// Reserve space for borders, horizontal padding, two header lines and the footer.
	m.vp.Width = max(1, w-4)
	m.vp.Height = max(1, h-5)
	if m.visible {
		m.refreshContent(follow)
		if first, last := m.search.matchRows(); first >= 0 && (first < m.vp.YOffset || last >= m.vp.YOffset+m.vp.Height) {
			m.moveMatch(0)
		}
	}
}

// Update handles modal-local input: Esc / q close the panel; j/k and
// arrow keys scroll the viewport.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if !m.visible {
		return m, nil
	}
	if km, ok := msg.(tea.KeyMsg); ok {
		if m.search.editing {
			m.editSearch(km)
			return m, nil
		}
		// Bubble Tea can deliver a slash and following query in a single
		// event. A paste into the viewer must not activate a shortcut.
		if km.Type == tea.KeyRunes && !km.Alt && !km.Paste && len(km.Runes) > 0 && km.Runes[0] == '/' {
			m.search = transcriptSearch{editing: true}
			m.refreshContent(false)
			km.Runes = km.Runes[1:]
			if len(km.Runes) > 0 {
				m.editSearch(km)
			}
			return m, nil
		}
		switch km.String() {
		case "n":
			m.moveMatch(1)
			return m, nil
		case "N":
			m.moveMatch(-1)
			return m, nil
		case "esc", "q", "Q":
			if km.Type == tea.KeyEsc && m.search.active() {
				m.search = transcriptSearch{}
			} else {
				m.Hide()
			}
			return m, nil
		case "j", "down":
			m.vp.ScrollDown(1)
			return m, nil
		case "k", "up":
			m.vp.ScrollUp(1)
			return m, nil
		case "g":
			m.vp.GotoTop()
			return m, nil
		case "G", "end":
			m.search = transcriptSearch{}
			m.vp.GotoBottom()
			return m, nil
		case "pgdown", " ":
			m.vp.HalfPageDown()
			return m, nil
		case "pgup":
			m.vp.HalfPageUp()
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

// View renders the modal. Returns "" when hidden so the layout
// package's overlay slot can elide it. The outer frame uses a rounded
// cyan border to match the design system (AccentPrimary, not purple).
func (m Model) View() string {
	if !m.visible {
		return ""
	}
	width := m.width
	if width <= 0 {
		width = 80
	}

	headerLines := strings.Split(m.renderHeader(), "\n")
	for i, line := range headerLines {
		headerLines[i] = ansi.Truncate(line, m.vp.Width, "…")
	}
	header := strings.Join(headerLines, "\n")
	body := m.search.highlight(m.vp.View(), m.vp.YOffset, m.vp.Width)
	footer := theme.StyleDim.Render(ansi.Truncate(m.renderFooter(), m.vp.Width, "…"))

	content := strings.Join([]string{header, body, footer}, "\n")

	frame := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.AccentPrimary).
		Padding(0, 1)

	// Lipgloss Width includes padding, but excludes the border.
	return frame.Width(max(1, width-2)).Render(content)
}

// renderHeader builds the single-line modal header:
//
//	[job:7f3a] state · provider/model · age · $cost
//
// Each field is rendered in the theme's secondary-text style so the
// ID stays the visual anchor.
func (m Model) renderHeader() string {
	if m.mode == "session" || m.mode == "patch" {
		title := strings.TrimSpace(singleLine(m.title))
		if title == "" {
			title = "current session"
		}
		head := theme.StyleAccent.Render(title)
		meta := strings.TrimSpace(singleLine(m.meta))
		if meta == "" {
			return head
		}
		return head + " " + theme.StyleSecondary.Render(meta)
	}
	s := m.snap
	prov := s.Provider
	if s.Model != "" {
		if prov != "" {
			prov += "/" + s.Model
		} else {
			prov = s.Model
		}
	}
	age := ""
	if !s.CreatedAt.IsZero() {
		ref := s.FinishedAt
		if ref.IsZero() {
			ref = time.Now()
		}
		age = shortDuration(ref.Sub(s.CreatedAt))
	}
	state := s.DisplayState()
	if m.live && !s.State.IsTerminal() {
		state = "live · " + state
	}
	id := theme.StyleAccent.Render(fmt.Sprintf("[job:%s]", singleLine(s.ID)))
	rest := theme.StyleSecondary.Render(fmt.Sprintf(
		"%s · %s · %s · %s",
		state, singleLine(prov), age, cost.FormatEstimate(s.CostUSD, s.CostUnpriced),
	))
	header := id + " " + rest
	if wt := m.renderWorktreeLine(); wt != "" {
		header += "\n" + theme.StyleDim.Render(singleLine(wt))
	}
	return header
}

func (m Model) renderWorktreeLine() string {
	s := m.snap
	if s.WorktreePath == "" {
		if s.AllowWrite && s.WorktreeNote != "" {
			return "worktree unavailable: " + s.WorktreeNote
		}
		return ""
	}
	parts := []string{"worktree: " + s.WorktreePath}
	if s.WorktreeBranch != "" {
		parts = append(parts, "branch "+s.WorktreeBranch)
	}
	if s.WorktreeBase != "" {
		parts = append(parts, "base "+s.WorktreeBase)
	}
	return strings.Join(parts, " · ")
}

func (m Model) renderFooter() string {
	if m.search.active() {
		return m.search.footer(m.vp.Width)
	}
	total := m.vp.TotalLineCount()
	top := m.vp.YOffset + 1
	bottom := min(total, m.vp.YOffset+m.vp.Height)
	hint := "Esc / q close · / find · j/k scroll · g top · G newest"
	if m.mode == "patch" {
		hint = "Esc files · / find · j/k scroll · g/G top/end"
	}
	if total > m.vp.Height {
		hint += fmt.Sprintf(" · lines %d-%d/%d", top, bottom, total)
	}
	if ansi.StringWidth(hint) <= m.vp.Width {
		return hint
	}
	if bottom < total {
		if m.mode == "patch" {
			return fmt.Sprintf("Esc files · / find · %d below", total-bottom)
		}
		return fmt.Sprintf("G newest · / find · %d below", total-bottom)
	}
	if m.mode == "patch" {
		return "Esc files · / find"
	}
	return "/ find · G newest · Esc close"
}

// refresh opens a transcript at its most recent output.
func (m *Model) refresh() {
	m.refreshContent(true)
}

func (m *Model) refreshContent(followBottom bool) {
	if m.vp.Width <= 0 {
		return
	}
	b := transcriptBuilder{width: m.vp.Width, indexing: m.search.active()}
	if m.mode == "job" {
		for _, notice := range m.snap.ModelNotices {
			b.block(theme.StyleWarning, "model: "+terminaltext.Clean(notice))
		}
		if manifest := m.manifest; manifest != "" {
			b.block(theme.StyleSecondary.Bold(true), "artifacts")
			b.block(theme.StyleDim, terminaltext.Clean(manifest))
			if len(m.msgs) > 0 {
				b.block(theme.StyleDim, "")
			}
		}
	}
	top := m.vp.YOffset
	if top >= m.messageStart {
		top += b.row - m.messageStart
	}
	m.messageStart = b.row
	messageOffset := b.text.Len()
	for _, msg := range m.msgs {
		b.message(msg)
	}
	if m.mode == "patch" {
		b.hardWrap = true
		for line := range strings.SplitSeq(m.manifest, "\n") {
			style := theme.StylePrimary
			switch {
			case strings.HasPrefix(line, "+"):
				style = theme.StyleDiffAdded
			case strings.HasPrefix(line, "-"):
				style = theme.StyleDiffRemoved
			case strings.HasPrefix(line, "@@"):
				style = theme.StyleAccent
			}
			b.block(style, line)
		}
	} else if len(m.msgs) == 0 {
		b.block(theme.StyleDim, "(no messages yet)")
	}
	oldRow, oldLast := m.search.matchRows()
	screenRow := oldRow - m.vp.YOffset
	fullyVisible := screenRow >= 0 && oldLast < m.vp.YOffset+m.vp.Height
	m.vp.SetContent(b.body.String())
	m.vp.SetYOffset(top)
	if b.indexing {
		selected := m.search.reindex(&b, messageOffset)
		if m.findMatches(selected) {
			// Keep the selection on the same screen row, including any
			// manual scrolling for context since the last navigation.
			newRow, newLast := m.search.matchRows()
			if fullyVisible {
				// Streaming the rest of a word can wrap the end of a match.
				screenRow = min(screenRow, max(0, m.vp.Height-(newLast-newRow+1)))
			}
			m.vp.SetYOffset(newRow - screenRow)
		}
	}
	if followBottom {
		m.vp.GotoBottom()
	}
}

// Wrap the same sanitized text we search, before adding frame and padding.
// This keeps user newlines distinct from layout breaks at every width.
type transcriptBuilder struct {
	body, text         strings.Builder
	width, row         int
	indexing, hardWrap bool
	rows               []searchRow
}

func (b *transcriptBuilder) block(style lipgloss.Style, content string) {
	if b.row > 0 {
		b.body.WriteByte('\n')
	}
	width := max(1, b.width-style.GetHorizontalFrameSize())
	left := style.GetBorderLeftSize() + style.GetPaddingLeft()
	b.row += style.GetBorderTopSize()
	var lines strings.Builder
	first := true
	for line := range strings.SplitSeq(content, "\n") {
		if !first {
			lines.WriteByte('\n')
		}
		first = false
		var wrapped string
		if b.hardWrap {
			wrapped = ansi.Hardwrap(line, width, true)
		} else {
			wrapped = ansi.Wrap(line, width, "")
			// A breakpoint such as a trailing hyphen can overflow a full
			// word-wrapped row. Include it in the next searchable row.
			if len(wrapped) > width && lipgloss.Width(wrapped) > width {
				wrapped = ansi.Hardwrap(wrapped, width, true)
			}
		}
		if b.indexing {
			b.indexLine(line, wrapped, left)
		}
		lines.WriteString(wrapped)
		b.row += 1 + strings.Count(wrapped, "\n")
	}
	b.row += style.GetBorderBottomSize()
	body := lines.String()
	if style.GetHorizontalBorderSize() > 0 {
		body = lipgloss.PlaceHorizontal(width, lipgloss.Left, body)
	}
	b.body.WriteString(style.Render(body))
}

func (b *transcriptBuilder) message(msg provider.Message) {
	switch msg.Role {
	case provider.RoleUser:
		b.bubble("user", theme.AccentPrimary, terminaltext.Clean(msg.Content), theme.StyleUserMessage)
	case provider.RoleAssistant:
		content := strings.TrimSpace(terminaltext.Clean(msg.Content))
		if content == "" && len(msg.ToolCalls) > 0 {
			names := make([]string, 0, len(msg.ToolCalls))
			for _, tc := range msg.ToolCalls {
				names = append(names, singleLine(tc.Name))
			}
			content = theme.StyleDim.Render(
				fmt.Sprintf("(tool calls: %s)", strings.Join(names, ", ")),
			)
		}
		b.bubble("assistant", theme.TextPrimary, content, theme.StyleAgentMessage)
	case provider.RoleTool:
		name := msg.Name
		if name == "" {
			name = "tool"
		}
		b.block(theme.StyleDim, fmt.Sprintf("[tool:%s]", singleLine(name)))
		body := strings.TrimSpace(terminaltext.Clean(msg.Content))
		if body != "" {
			b.block(theme.StyleDim, body)
		}
	case provider.RoleSystem:
		b.block(theme.StyleSystemMessage, terminaltext.Clean(msg.Content))
	default:
		b.block(theme.StyleSecondary, terminaltext.Clean(msg.Content))
	}
}

func (b *transcriptBuilder) bubble(author string, color lipgloss.Color, body string, base lipgloss.Style) {
	header := lipgloss.NewStyle().Foreground(color).Bold(true).Render(author)
	b.block(base, header+"\n"+body)
}

// shortDuration renders a duration as "12s" / "1m03s" — same shape as
// the inline job notifications in the conversation pane.
func shortDuration(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := int(d / time.Minute)
	s := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", m, s)
}
