package app

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/workflow"
)

type workflowDiscoveryMsg struct {
	pending, loaded *workflow.Loader
	err             error
}

func (a *App) discoverWorkflows() (tea.Model, tea.Cmd) {
	src := a.deps.RemoteWorkflows
	if !a.deps.RemoteWorkspace || src == nil || a.deps.ComputerID == "" || src.ComputerID() != a.deps.ComputerID || src.Root() != a.deps.WorkingDir {
		a.conversation.AppendSystem("Workflow discovery requires an active SSH workspace.")
		return a, nil
	}
	// Drop stale snapshots immediately. A late reply cannot supersede a
	// newer refresh or replace the loader of a different workspace.
	pending := workflow.NewRemoteLoader()
	a.workflowLoader = pending
	a.conversation.AppendSystem("Checking remote .packetcode/workflows…")
	return a, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		loaded, err := workflow.DiscoverRemote(ctx, src)
		return workflowDiscoveryMsg{pending: pending, loaded: loaded, err: err}
	}
}

func (a *App) finishWorkflowDiscovery(msg workflowDiscoveryMsg) (tea.Model, tea.Cmd) {
	if a.workflowLoader != msg.pending {
		return a, nil
	}
	if msg.err != nil {
		a.conversation.AppendSystem("Workflow discovery failed · " + msg.err.Error())
		return a, nil
	}
	a.workflowLoader = msg.loaded
	names := msg.loaded.RemoteNames()
	if len(names) == 0 {
		a.conversation.AppendSystem("No remote workflow definitions found.")
	} else {
		a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text("Remote workflow snapshot · " + strings.Join(names, ", ") + "\nReview untrusted prompts, models and permissions with /workflows validate remote/<name> before confirming."))
	}
	return a, nil
}
