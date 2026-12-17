package app

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// Rebuild the report on demand since a restart can change names, schemas
// or costs. All policy and budget decisions belong to the registry.
type mcpSelection struct {
	policy    session.MCPPolicy
	tools     []tools.MCPToolStatus
	supported bool
}

func (a *App) mcpSelection() mcpSelection {
	var s mcpSelection
	if a.deps.Sessions != nil {
		s.policy = a.deps.Sessions.MCPPolicy()
	}
	if a.deps.Tools != nil {
		s.tools = a.deps.Tools.MCPReport(s.policy)
	}
	if a.deps.Registry != nil {
		p, id := a.deps.Registry.Active()
		s.supported = p != nil && p.SupportsTools(id)
	}
	return s
}

func (s mcpSelection) configured() bool {
	return len(s.tools) != 0 || s.policy.Only || s.policy.Budget != 0
}

func (s mcpSelection) summary() string {
	mode := "all selected"
	if s.policy.Only {
		mode = "none selected"
		if len(s.policy.Names) != 0 {
			mode = fmt.Sprintf("%d selected", len(s.policy.Names))
		}
	}
	budget := "off"
	if s.policy.Budget > 0 {
		budget = strconv.Itoa(s.policy.Budget)
	}
	var included, tokens int
	for _, t := range s.tools {
		if s.supported && t.Included {
			included++
			tokens += t.Tokens
		}
	}
	return fmt.Sprintf("MCP · this chat · %s · %d of %d tools included · ~%d schema tokens · budget %s",
		mode, included, len(s.tools), tokens, budget)
}

func (s mcpSelection) details() string {
	var b strings.Builder
	b.WriteString(s.summary())
	if !s.supported {
		b.WriteString("\nThe current model does not support tool calls.")
	}
	if len(s.tools) == 0 {
		b.WriteString("\nNo MCP tools registered.")
	}
	registered := make(map[string]bool, len(s.tools))
	for _, t := range s.tools {
		registered[t.Name] = true
		state := "included"
		switch {
		case !t.Selected:
			state = "not selected"
		case !t.Included:
			state = "over budget"
		case !s.supported:
			state = "model unsupported"
		}
		fmt.Fprintf(&b, "\n%s · ~%d · %s", t.Name, t.Tokens, state)
	}
	// Never forget an explicit selection because one server failed to start.
	for _, name := range s.policy.Names {
		if !registered[name] {
			fmt.Fprintf(&b, "\n%s · selected, unavailable", name)
		}
	}
	b.WriteString("\n/mcp select all | none | <alias> ... · /mcp budget N | off")
	if registered["all"] || registered["none"] {
		b.WriteString("\nUse /mcp select -- <alias> for a tool named all or none.")
	}
	b.WriteString("\nTools that fit are included in name order. Permissions still apply.")
	return b.String()
}

func (s mcpSelection) changed(sub string, args []string) (session.MCPPolicy, error) {
	p := s.policy
	if sub == "budget" {
		if len(args) == 1 && args[0] == "off" {
			p.Budget = 0
			return p, nil
		}
		if len(args) == 1 {
			n, err := strconv.ParseUint(args[0], 10, 32)
			if err == nil && n > 0 && n <= session.MaxMCPSchemaBudget {
				p.Budget = int(n)
				return p, nil
			}
		}
		return p, fmt.Errorf("use /mcp budget N with 1 to %d tokens or /mcp budget off", session.MaxMCPSchemaBudget)
	}
	if len(args) == 1 && (args[0] == "all" || args[0] == "none") {
		p.Only, p.Names = args[0] == "none", nil
		return p, nil
	}
	// An adapter may produce an alias that is itself a keyword.
	literal := len(args) > 0 && args[0] == "--"
	if literal {
		args = args[1:]
	}
	if len(args) == 0 {
		return p, fmt.Errorf("include at least one alias after /mcp select --")
	}
	available := make(map[string]bool, len(s.tools))
	for _, t := range s.tools {
		available[t.Name] = true
	}
	for i, name := range args {
		if !literal && (name == "all" || name == "none") {
			return p, fmt.Errorf("use all or none alone, or /mcp select -- <alias> ... for literal aliases")
		}
		unused, ok := available[name]
		if !ok {
			return p, fmt.Errorf("argument %d is not a registered MCP alias. Run /mcp select to list names", i+1)
		}
		if !unused {
			return p, fmt.Errorf("argument %d repeats an alias. Include each tool once", i+1)
		}
		available[name] = false
	}
	p.Only, p.Names = true, args
	return p, nil
}

func (a *App) handleMCPSession(sub string, args []string) (tea.Model, tea.Cmd) {
	sm := a.deps.Sessions
	if sm == nil || sm.Current() == nil {
		a.conversation.AppendSystem("mcp: no session loaded")
		return a, nil
	}
	s := a.mcpSelection()
	if len(args) != 0 {
		if a.streaming || a.fork != nil || a.worktreeBusy || a.catalogSwitch != nil {
			a.conversation.AppendSystem("mcp: finish the current operation before changing tools")
			return a, nil
		}
		p, err := s.changed(sub, args)
		if err != nil {
			a.conversation.AppendSystem("mcp: " + err.Error())
			return a, nil
		}
		if err := sm.SetMCPPolicy(p); err != nil {
			a.conversation.AppendSystem("mcp: could not save this chat's tool settings. The previous settings still apply.")
			return a, nil
		}
		a.refreshTopBar()
		s = a.mcpSelection()
	}
	a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text(terminaltext.Clean(s.details())))
	return a, nil
}
