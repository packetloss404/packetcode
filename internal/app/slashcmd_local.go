package app

import (
	"context"
	"fmt"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// File decoding and repository scans run off the event loop. Reuse the
// foreground cancellation and queue controls without creating a model turn.
type localRead struct {
	session, root string
	apply         func(string) // called on the UI thread only
}

type localReadDone struct {
	request *localRead
	output  string
	err     error
}

func (a *App) startLocalRead(label string, read func(context.Context) (string, error), apply func(string)) (tea.Model, tea.Cmd) {
	cur := a.deps.Sessions.Current()
	if a.deps.RemoteWorkspace || a.deps.ComputerID != "" || cur == nil || cur.ComputerID != "" {
		a.conversation.AppendSystem(label + " requires a local workspace")
		return a, nil
	}
	if a.streaming || a.worktreeBusy || a.fork != nil || a.catalogSwitch != nil {
		a.conversation.AppendSystem("Finish the current operation first.")
		return a, nil
	}
	req := &localRead{session: cur.ID, root: a.deps.WorkingDir, apply: apply}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	a.reading, a.cancelTurn = req, cancel
	a.streaming, a.turnFailed = true, false
	a.setOperation(label)
	return a, tea.Batch(a.spinner.Start(label+"…"), func() tea.Msg {
		defer cancel()
		out, err := read(ctx)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return localReadDone{req, out, err}
	})
}

func (a *App) finishLocalRead(msg localReadDone) (tea.Model, tea.Cmd) {
	req := msg.request
	if req == nil || req != a.reading {
		return a, nil
	}
	a.reading, a.cancelTurn, a.streaming = nil, nil, false
	a.spinner.Stop()
	a.clearOperation()
	cur := a.deps.Sessions.Current()
	switch {
	case a.turnFailed:
		a.conversation.AppendSystem("Local operation cancelled")
	case cur == nil || cur.ID != req.session || req.root != a.deps.WorkingDir || a.deps.RemoteWorkspace || cur.ComputerID != "":
		a.conversation.AppendSystem("Workspace changed. Discarded the local result.")
	case msg.err != nil:
		a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text(terminaltext.Clean(msg.err.Error())))
	default:
		req.apply(msg.output)
		return a.startNextQueuedInput()
	}
	a.pauseQueuedInputs()
	return a, nil
}

func (a *App) handleRepoMap(args []string) (tea.Model, tea.Cmd) {
	budget := tools.DefaultRepoMapTokens
	var err error
	if len(args) == 1 {
		budget, err = strconv.Atoi(args[0])
	}
	if err != nil || len(args) > 1 || budget < tools.MinRepoMapTokens || budget > tools.MaxRepoMapTokens {
		a.conversation.AppendSystem(fmt.Sprintf("Use /map [token-budget] from %d to %d (default %d).",
			tools.MinRepoMapTokens, tools.MaxRepoMapTokens, tools.DefaultRepoMapTokens))
		return a, nil
	}
	root, filter := a.deps.WorkingDir, a.deps.Config.OutputFilter()
	return a.startLocalRead("Mapping repository", func(ctx context.Context) (string, error) {
		return tools.BuildRepoMap(ctx, root, budget, filter)
	}, func(output string) {
		a.conversation.AppendSystem(terminaltext.Clean(output))
	})
}
