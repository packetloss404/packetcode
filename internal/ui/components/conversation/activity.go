package conversation

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/ui/theme"
)

// Verbose controls only the interactive display. It never changes provider
// effort, the model's tool results, or the saved transcript.
func (m Model) Verbose() bool { return m.verbose }

func (m *Model) SetVerbose(enabled bool) {
	if m.verbose == enabled {
		return
	}
	m.flushExploration()
	m.verbose = enabled
	if !enabled && m.pending != nil && !m.pending.summary {
		m.ClearPendingReasoning()
	}
}

func (m *Model) ClearPendingReasoning() {
	if m.pending != nil && m.pending.Kind == KindAgent {
		m.pending.summary = false
		m.pending.Reasoning = ""
		if m.pending.Content == "" {
			m.pending = nil
		}
	}
}

// Keep a run of successful inspections in the live region. Only its final
// summary enters native scrollback. Never retain file contents in this buffer.
type exploration struct {
	reads, searches, listings, lookups int
	single                             string
	truncated                          int
}

func (e *exploration) add(msg Message) bool {
	switch msg.ToolName {
	case "read_file":
		e.reads++
	case "search_codebase":
		e.searches++
	case "list_directory":
		e.listings++
	case "list_symbols", "repo_map", "find_references", "find_definition":
		e.lookups++
	default:
		return false
	}
	if e.reads+e.searches+e.listings+e.lookups == 1 {
		e.single = toolDisplay(msg.ToolName, msg.ToolArgs)
	} else {
		e.single = ""
	}
	return true
}

func (e exploration) view(width int) string {
	if e == (exploration{}) {
		return ""
	}
	text := e.single
	if text == "" {
		var parts []string
		add := func(n int, one, many string) {
			if n == 1 {
				parts = append(parts, "1 "+one)
			} else if n > 1 {
				parts = append(parts, fmt.Sprintf("%d %s", n, many))
			}
		}
		add(e.reads, "read", "reads")
		add(e.searches, "search", "searches")
		add(e.listings, "directory listing", "directory listings")
		add(e.lookups, "symbol lookup", "symbol lookups")
		text = strings.Join(parts, " · ")
	}
	if e.truncated > 0 {
		text += fmt.Sprintf(" · %d truncated", e.truncated)
	}
	return flatBlock("·", theme.TextDim, theme.StyleDim.Render(text), width)
}

func (m *Model) flushExploration() {
	if m.explored == (exploration{}) {
		return
	}
	summary := m.explored.view(m.contentWidth())
	m.explored = exploration{}
	m.commit(summary)
}

// Saved messages have no success flag. On resume, show a preview instead
// of assuming an old error or refusal was a successful inspection.
func (m *Model) AppendRecordedTool(name, args, content string) {
	m.flushPending()
	msg := Message{Kind: KindToolCall, ToolName: name, ToolArgs: args, ToolResult: terminaltext.Clean(content)}
	if !m.verbose && !strings.Contains(content, "[PostToolUse hook ") {
		switch name {
		case "read_file", "search_codebase", "list_directory", "list_symbols", "repo_map", "find_references", "find_definition", "execute_command":
			msg.ToolResult = outputPreview(msg.ToolResult, m.contentWidth()-6, false)
		}
	}
	m.emit(renderMessage(msg, m.contentWidth()))
}

// Bound both long logs and single-line output, such as generated JSON.
// Call only on sanitized display text, never on the underlying tool result.
func outputPreview(text string, width int, live bool) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if live && len(lines) > 3 {
		lines = lines[len(lines)-3:]
	} else if !live && len(lines) > 6 {
		// Keep context at the start and test totals / exit status at the end.
		lines = []string{lines[0], lines[1], fmt.Sprintf("… %d lines hidden · /transcript", len(lines)-5),
			lines[len(lines)-3], lines[len(lines)-2], lines[len(lines)-1]}
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, max(1, width), "…")
	}
	return strings.Join(lines, "\n")
}
