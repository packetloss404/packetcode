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
		a.conversation.AppendSystem("Verbose view on. Detailed tool output enabled. Use /reasoning for provider summaries.")
	} else {
		a.conversation.AppendSystem("Verbose view off. Use /transcript for saved tool output.")
	}
	return a, nil
}

// Summary detail is a display preference. Never derive a summary from raw
// reasoning, request higher effort, or modify what the next turn replays.
func (a *App) handleReasoningCommand(args []string) (tea.Model, tea.Cmd) {
	switch mode := strings.ToLower(strings.Join(args, " ")); mode {
	case "":
	case "off", "concise", "detailed":
		if mode != a.reasoningMode {
			a.conversation.ClearPendingReasoning()
			a.reasoningMode = mode
		}
	default:
		a.conversation.AppendSystem("usage: /reasoning [off|concise|detailed]")
		return a, nil
	}
	mode := a.reasoningMode
	if mode == "" {
		mode = "off (default)"
	}
	a.conversation.AppendSystem("Provider summaries · " + mode + " · only when supplied by the model · effort unchanged")
	return a, nil
}
