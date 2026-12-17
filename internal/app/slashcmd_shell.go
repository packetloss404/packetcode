package app

import (
	"context"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const shellUsage = "/shell [list|status <id>|output <id> [offset]|stop <id> --yes]"

type shellStopped struct{ session, text string }

func (a *App) handleShell(args []string) (tea.Model, tea.Cmd) {
	jobs := tools.ShellJobsFor(a.deps.Tools)
	if jobs == nil {
		a.conversation.AppendSystem("shell: background commands require an interactive local workspace")
		return a, nil
	}
	var text string
	var err error
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "list":
		text, err = jobs.Status("")
	case len(args) == 2 && args[0] == "status":
		text, err = jobs.Status(args[1])
	case (len(args) == 2 || len(args) == 3) && args[0] == "output":
		offset := int64(-1)
		if len(args) == 3 {
			offset, err = strconv.ParseInt(args[2], 10, 64)
			if err != nil || offset < 0 {
				a.conversation.AppendSystem("shell: output offset must be a non-negative byte position")
				return a, nil
			}
		}
		text, err = jobs.Output(args[1], offset, 0)
	case len(args) == 3 && args[0] == "stop" && args[2] == "--yes":
		pending, wait, stopErr := jobs.RequestStop(args[1])
		if stopErr != nil {
			err = stopErr
			break
		}
		if pending {
			a.conversation.AppendSystem(terminaltext.Clean(args[1] + " · stop requested · waiting for exit"))
		}
		session := a.deps.Sessions.Current().ID
		return a, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			result, err := wait(ctx)
			if err != nil {
				result = err.Error()
			}
			return shellStopped{session, result}
		}
	default:
		text = "usage: " + shellUsage
	}
	if err != nil {
		text = "shell: " + err.Error()
	}
	a.conversation.AppendSystem(terminaltext.Clean(text))
	return a, nil
}
