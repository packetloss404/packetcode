package app

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/git"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const diffUsage = "/diff [--staged|--unstaged|--untracked]"

func (a *App) handleDiffCommand(args []string) (tea.Model, tea.Cmd) {
	scope := ""
	if len(args) == 1 {
		scope = strings.TrimPrefix(args[0], "--")
	}
	if len(args) > 0 && (len(args) != 1 || args[0] != "--"+scope || (scope != git.Staged && scope != git.Unstaged && scope != git.Untracked)) {
		a.conversation.AppendSystem("usage: " + diffUsage)
		return a, nil
	}
	if a.deps.RemoteWorkspace {
		a.conversation.AppendSystem("diff: only available in a local Git worktree")
		return a, nil
	}
	dir, filter := a.deps.WorkingDir, a.deps.Config.OutputFilter()
	a.picker.Hide()
	title := "Worktree changes"
	if scope != "" {
		title += " · " + scope
	}
	a.picker = picker.New("diff", title)
	a.picker.Resize(a.width, a.height)
	a.picker.SetSubtitle("Enter opens a patch · Ctrl+R refreshes · partially staged files appear twice")
	a.picker.SetHelp("Ctrl+R refresh")
	return a, a.picker.Open(func(ctx context.Context) ([]picker.Item, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		changes, err := git.Changes(ctx, dir, scope)
		if err != nil {
			return nil, errors.New(filter.Text(err.Error()))
		}
		items := make([]picker.Item, 0, len(changes))
		for _, c := range changes {
			label := filter.Text(terminaltext.Clean(c.Path))
			if tools.IsSecretFilePath(c.Path) {
				c.Stats = "protected"
			}
			items = append(items, picker.Item{ID: c.Group + "/" + c.Path, Label: label, Detail: c.Group, Status: c.Stats, CompactStatus: c.Group + " " + c.Stats, Extra: c})
		}
		return items, nil
	})
}

// The panel owns one preview. Late reads cannot replace a different file.
type patchPreview struct {
	cancel context.CancelFunc
	title  string
}
type patchReady struct {
	request *patchPreview
	body    string
}

func (a *App) openPatch(item picker.Item) tea.Cmd {
	c, ok := item.Extra.(git.Change)
	if !ok || a.deps.RemoteWorkspace {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	p := &patchPreview{cancel: cancel, title: c.Group + " · " + item.Label}
	a.patch = p
	a.jobsPanel.ShowPatch(p.title, "Reading patch…")
	filter := a.deps.Config.OutputFilter()
	return func() tea.Msg {
		defer cancel()
		if tools.IsSecretFilePath(c.Path) {
			return patchReady{p, "Preview hidden for a credential file."}
		}
		body, err := c.Patch(ctx)
		if err != nil {
			body = "Preview unavailable: " + err.Error()
		}
		return patchReady{p, filter.Text(terminaltext.Clean(body))}
	}
}

func (a *App) closePatch() {
	a.patch.cancel()
	a.patch = nil
	a.jobsPanel.Hide()
	a.picker.ReturnToList()
}
