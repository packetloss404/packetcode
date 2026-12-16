package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// This preference belongs to the running UI, independent of /effort.
func (a *App) handleVerboseCommand(args []string) (tea.Model, tea.Cmd) {
	enabled := !a.conversation.Verbose()
	switch strings.ToLower(strings.Join(args, " ")) {
	case "":
	case "on":
		enabled = true
	case "off":
		enabled = false
	default:
		a.conversation.AppendSystem("usage: /verbose [on|off]")
		return a, nil
	}
	a.conversation.SetVerbose(enabled)
	if enabled {
		a.conversation.AppendSystem("Verbose view on. Showing provider reasoning and detailed tool output.")
	} else {
		a.conversation.AppendSystem("Verbose view off. Use /transcript for saved tool output.")
	}
	return a, nil
}
