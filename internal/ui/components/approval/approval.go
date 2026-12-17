// Package approval renders the destructive-action confirmation prompt
// the agent loop pauses on for write_file, patch_file, and execute_command.
//
// The component is presentation-only: it has no opinions about
// approver bookkeeping. The App shell wires the result back to the
// agent's Approver.
package approval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// Result is what bubbles out of the approval prompt's Update.
type Result int

const (
	Pending Result = iota
	Approved
	Rejected
)

// ResultMsg is the tea.Msg the App listens for to know an approval has
// resolved. It carries a copy of the originating tool call so the App
// can route the decision to the right pending Approver call.
type ResultMsg struct {
	Remote   permissions.RemoteTarget
	Result   Result
	ToolCall provider.ToolCall
	// RequestID identifies the approver envelope this prompt was raised for.
	// The App refuses a decision whose id is no longer the displayed one, so a
	// prompt that was replaced between the keypress and the message cannot
	// have the user's answer applied to its successor.
	RequestID uint64
	// Remember is set when the user chose a session allowance — the App adds a
	// session permission rule so this tool (or command) isn't asked again.
	Remember bool
}

type Model struct {
	visible    bool
	tool       tools.Tool
	toolCall   provider.ToolCall
	requestID  uint64
	width      int
	height     int
	preview    string
	page       page
	offset     int
	result     Result
	queueDepth int
	cursor     int
}

func New() Model { return Model{} }

// Show makes the prompt visible for the given tool call. The caller
// should ensure no other modal is competing for input — App handles that.
func (m *Model) Show(tool tools.Tool, call provider.ToolCall) {
	m.tool = tool
	m.toolCall = call
	// Cleared, not carried over: a stale id would let this prompt's answer
	// resolve the envelope the previous one belonged to.
	m.requestID = 0
	m.visible = true
	m.result = Pending
	m.queueDepth = 1
	m.cursor = 0
	m.offset = 0
	// A diff preview can involve a remote read. Capture it once per
	// request, then page and reflow those same details without more I/O.
	m.preview = ""
	if tool != nil {
		if render, ok := renderers[tool.Name()]; ok {
			m.preview = render(RenderContext{Tool: tool, Arguments: call.Arguments, Width: m.contentWidth()})
		} else {
			m.preview = summariseParams(call.Arguments)
		}
		if target := permissions.RemoteTargetFor(tool); target.Origin != "" {
			m.preview = fmt.Sprintf("Remote MCP · %s · %s/%s\nArguments sent to this origin:\n%s",
				target.Origin, target.Server, target.Name, visibleApprovalText(call.Arguments))
		}
		if shell, ok := tool.(*tools.ExecuteCommandTool); ok && shell.SandboxNotice() != "" {
			m.preview = shell.SandboxNotice() + "\n" + m.preview
		}
	}
	m.reflow()
}

// SetRequestID binds the visible prompt to the approver envelope it was
// raised for. Call it immediately after Show.
func (m *Model) SetRequestID(id uint64) { m.requestID = id }

// RequestID reports the envelope the visible prompt belongs to.
func (m Model) RequestID() uint64 { return m.requestID }

func (m *Model) Hide() {
	m.visible = false
	m.preview = ""
	m.page = page{}
	m.offset = 0
}

func (m *Model) Visible() bool { return m.visible }

// SetWidth also supports unconstrained fixture renders before a terminal
// size has been reported. Resize always supplies a real viewport.
func (m *Model) SetWidth(w int) {
	if w != m.width {
		m.width = w
		m.reflow()
	}
}

func (m *Model) Resize(w, h int) {
	// A minimized terminal has no room for a decision. Do not treat a
	// zero-size event as the unconstrained fixture mode.
	w, h = max(1, w), max(1, h)
	if w != m.width || h != m.height {
		m.width, m.height = w, h
		m.reflow()
	}
}

func (m *Model) SetQueueDepth(n int) {
	if n < 1 {
		n = 1
	}
	if n != m.queueDepth {
		m.queueDepth = n
		m.reflow()
	}
}

// Update handles approve/reject keys.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if !m.visible {
		return m, nil
	}
	if km, ok := msg.(tea.KeyMsg); ok {
		// Literal pasted text such as "enter" must never be a decision.
		if km.Paste || (km.Type == tea.KeyRunes && len(km.Runes) != 1) {
			return m, nil
		}
		key := km.String()
		switch key {
		case "3", "n", "N", "esc":
			return m.resolve(Rejected, false)
		}
		if m.page.rows == 0 {
			return m, nil
		}
		switch key {
		case "pgup", "ctrl+u":
			m.offset = max(0, m.offset-m.page.rows)
		case "pgdown", "ctrl+d":
			m.offset = min(m.page.last(), m.offset+m.page.rows)
		case "home":
			m.offset = 0
		case "end":
			m.offset = m.page.last()
		case "up", "k", "shift+tab":
			m.cursor = (m.cursor + 2) % 3
		case "down", "j", "tab":
			m.cursor = (m.cursor + 1) % 3
		case "enter":
			return m.resolveCursor()
		case "1", "y", "Y":
			return m.resolve(Approved, false)
		case "2", "a", "A":
			return m.resolve(Approved, true)
		}
	}
	return m, nil
}

func (m Model) resolveCursor() (Model, tea.Cmd) {
	switch m.cursor {
	case 0:
		return m.resolve(Approved, false)
	case 1:
		return m.resolve(Approved, true)
	default:
		return m.resolve(Rejected, false)
	}
}

func (m Model) resolve(result Result, remember bool) (Model, tea.Cmd) {
	m.result = result
	m.Hide()
	return m, emit(ResultMsg{Remote: permissions.RemoteTargetFor(m.tool), Result: result, ToolCall: m.toolCall, RequestID: m.requestID, Remember: remember})
}

func emit(msg ResultMsg) tea.Cmd {
	return func() tea.Msg { return msg }
}

// Only the detail rows scroll. Keep the choices and navigation in the same
// place on every page, independent of the selected choice and cursor.
type page struct {
	header, question, scope, hint string
	choices                       [3]string
	lines                         []string
	rows                          int
}

func (p page) last() int { return max(0, len(p.lines)-p.rows) }

func (m Model) contentWidth() int {
	if m.width <= 0 {
		return 76
	}
	if m.width < 40 {
		return m.width
	}
	return m.width - 4
}

func (m *Model) reflow() {
	if !m.visible || m.tool == nil {
		m.page = page{}
		return
	}
	width := m.contentWidth()
	if width < 12 || (m.height > 0 && m.height < 5) {
		m.page = page{}
		m.offset = 0
		return
	}
	atEnd := m.offset > 0 && m.offset == m.page.last()
	wrap := func(s string) string { return ansi.Wrap(s, width, "") }
	displayName := visibleApprovalText(m.tool.Name())
	if m.toolCall.Name != "" && m.toolCall.Name != displayName {
		displayName = visibleApprovalText(m.toolCall.Name)
	}
	source, action := splitApprovalDisplay(displayName)
	action = approvalActionLabel(action)
	headerText := action
	if source != "" {
		headerText = source + " · " + action
	}
	header := theme.LabelBadge(headerText, theme.Warning)
	if m.queueDepth > 1 {
		header += " " + theme.StyleDim.Render(fmt.Sprintf("1 of %d pending approvals", m.queueDepth))
	}
	rememberLabel := "Allow this tool this session"
	scope := "Option 2 covers all arguments and paths for " + visibleApprovalText(m.tool.Name()) + "."
	if m.tool.Name() == "execute_command" {
		rememberLabel = "Allow exact command this session"
		scope = "Option 2 matches the exact command text, in any working directory."
	} else if m.tool.Name() == "web_search" {
		rememberLabel = "Allow all web searches this session"
		scope = "Option 2 lets the agent send later queries to Brave without asking."
	} else if target := permissions.RemoteTargetFor(m.tool); target.Origin != "" {
		scope = "Option 2 allows further calls to this exact tool at " + target.Origin + " with any arguments."
	}
	if source != "" {
		scope += " Running jobs keep their existing permission policy."
	}
	revoke := "/permissions reviews rules · /permissions reset revokes all session rules"
	p := page{
		header:   wrap(header) + "\n\n",
		question: "\n" + theme.StylePrimary.Bold(true).Render(wrap("Allow this request?")) + "\n",
		choices:  [3]string{"1. Allow once", "2. " + rememberLabel, "3. Reject this request"},
		scope:    "\n" + theme.StyleDim.Render(wrap(scope+"\n"+revoke)) + "\n",
		hint:     wrap("Esc rejects this request · ↑/↓ select · Enter confirms"),
	}
	// Hard-wrap the exact preview, including repeated spaces and long words.
	// Narrow diffs must retain the remainder of each line for inspection.
	details := indent(ansi.Hardwrap(strings.ReplaceAll(m.preview, "\t", "    "), width-2, true), "  ")
	p.lines = strings.Split(details, "\n")
	p.rows = len(p.lines)
	if m.height > 0 {
		fixed := strings.Count(p.header, "\n") + lipgloss.Height(p.menu(0, width))
		if fixed+p.rows+lipgloss.Height(p.hint) > m.height {
			p.rows = m.height - fixed - 1
			if p.rows < 3 {
				// On short screens make the scope and reset instructions
				// scrollable too. Keep all three actions on separate rows.
				p.question, p.scope = "", ""
				if lipgloss.Width(p.menu(0, 0)) > width {
					p.choices = [3]string{"1. Once", "2. Session", "3. Reject"}
					scope = "2. " + rememberLabel + "\n" + scope
				}
				p.header = wrap(header) + "\n"
				if strings.Count(p.header, "\n") > m.height-5 {
					details = p.header + details
					p.header = ""
				}
				p.lines = strings.Split(details+"\n"+theme.StyleDim.Render(wrap(scope+"\n"+revoke)), "\n")
				p.rows = m.height - strings.Count(p.header, "\n") - 4
			}
			p.hint = "Esc rejects · ↑/↓ select · Enter confirms"
		}
	}
	m.page = p
	m.offset = min(m.offset, p.last())
	if atEnd {
		m.offset = p.last()
	}
}

func (p page) menu(cursor, width int) string {
	choices := p.choices
	for i, choice := range choices {
		prefix := "  "
		style := theme.StyleSecondary
		if i == cursor {
			prefix = "❯ "
			style = theme.StyleAccent
		}
		choices[i] = prefix + style.Render(choice)
	}
	return p.question + ansi.Wrap(strings.Join(choices[:], "\n"), width, "") + p.scope
}

func (m Model) View() string {
	if !m.visible || m.tool == nil {
		return ""
	}
	width, p := m.contentWidth(), m.page
	if p.rows == 0 {
		return theme.StyleWarning.Render(ansi.Truncate("Resize · Esc rejects", width, "…"))
	}
	end := min(m.offset+p.rows, len(p.lines))
	hint := p.hint
	if p.last() > 0 {
		progress := fmt.Sprintf("%d–%d/%d", m.offset+1, end, len(p.lines))
		hint = "PgUp/PgDn · Home/End · " + progress + " · Esc rejects"
		if ansi.StringWidth(hint) > width {
			hint = "PgUp/PgDn " + progress
		}
		if ansi.StringWidth(hint) > width {
			hint = fmt.Sprintf("Pg↑↓ %d%%", 100*end/len(p.lines))
		}
	} else if !strings.Contains(hint, "\n") {
		hint = ansi.Truncate(hint, width, "…")
	}
	body := strings.Join(p.lines[m.offset:end], "\n")
	if end < len(p.lines) && strings.Contains(body, "\x1b[") {
		body += ansi.ResetStyle
	}
	content := p.header + body + "\n" + p.menu(m.cursor, width) + "\n" + theme.StyleDim.Render(hint)
	padding := max(0, (m.width-width)/2)
	return lipgloss.NewStyle().Padding(0, padding).Width(width + 2*padding).Render(content)
}

func approvalActionLabel(action string) string {
	switch strings.TrimSpace(action) {
	case "execute_command":
		return "Shell command"
	case "write_file":
		return "Write file"
	case "patch_file":
		return "Edit file"
	case "web_search":
		return "Web search"
	default:
		return action
	}
}

func indent(body, prefix string) string {
	if body == "" {
		return prefix + theme.StyleDim.Render("(no details)")
	}
	lines := strings.Split(body, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

func splitApprovalDisplay(name string) (source, action string) {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "[job:") {
		if end := strings.Index(name, "]"); end >= 0 {
			return name[:end+1], strings.TrimSpace(name[end+1:])
		}
	}
	return "", name
}

// Lip Gloss pads multiline blocks to the longest line. Style raw content
// line by line so a long token does not create pages of empty padding.
func renderLines(style lipgloss.Style, text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = style.Render(line)
	}
	return strings.Join(lines, "\n")
}

// Preserve argument order, repeated keys and exact numbers for unknown tools.
func summariseParams(args string) string {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return theme.StyleDim.Render("(no parameters)")
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, []byte(trimmed), "", "  "); err == nil {
		return renderLines(theme.StylePrimary, visibleApprovalText(pretty.String()))
	}
	return visibleApprovalText(trimmed)
}
