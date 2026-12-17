package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

const worktreeUsage = "/worktree [list|apply|merge|cleanup] [id] [--yes]"

type transferPreview struct {
	action, id, session, hash string
	expires                   time.Time
}

type worktreeDone struct {
	message string
	preview transferPreview
}

func (a *App) canManageWorktrees() bool {
	if a.streaming || a.review != nil || a.fork != nil || a.catalogSwitch != nil || a.goal.running() || len(a.queuedInputs) > 0 || len(a.loops) > 0 ||
		a.jobs != nil && a.jobs.ActiveCount() != 0 || tools.ShellJobsFor(a.deps.Tools).Running() {
		return false
	}
	if a.workflow != nil {
		for _, run := range a.workflow.List() {
			if !run.State.IsTerminal() {
				return false
			}
		}
	}
	return true
}

func (a *App) handleWorktree(args []string) (tea.Model, tea.Cmd) {
	reject := func(text string) (tea.Model, tea.Cmd) {
		a.conversation.AppendSystem("worktree: " + text)
		return a, nil
	}
	if a.deps.RemoteWorkspace {
		return reject("only local Git checkouts are supported")
	}
	if a.worktreeBusy {
		return reject("a Git operation is already running")
	}
	action, id, hash, session := "list", "", "", ""
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "list":
		if len(args) > 1 {
			return reject(worktreeUsage)
		}
	case "apply", "merge", "cleanup":
		if len(args) != 2 && (len(args) != 3 || args[2] != "--yes") {
			return reject(worktreeUsage)
		}
		id = args[1]
		if !a.canManageWorktrees() {
			return reject("finish active work and resolve queued prompts first")
		}
		if cur := a.deps.Sessions.Current(); cur != nil {
			session = cur.ID
		} else {
			return reject("no active session")
		}
		if len(args) == 3 {
			if a.planMode || a.currentPermissionPolicy().Profile() == permissions.ProfileSafe {
				return reject("changes require a writable local workspace")
			}
			p := a.transfer
			if p.action != action || p.id != id || p.session != session || p.hash == "" || time.Now().After(p.expires) {
				return reject("preview first with /worktree " + action + " " + terminaltext.Clean(id))
			}
			hash = p.hash
			if action == "apply" || action == "merge" {
				// A failed Git operation can still leave partial changes.
				a.invalidatePlanEvidence()
			}
		}
	default:
		return reject(worktreeUsage)
	}
	if action != "list" {
		a.transfer = transferPreview{}
	}
	root, mgr := a.deps.WorkingDir, a.jobs
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	if action != "list" {
		a.worktreeBusy = true
		if hash == "" {
			a.worktreeCancel = cancel
			a.conversation.AppendSystem("Checking managed worktree… · Esc to cancel")
		} else {
			a.conversation.AppendSystem("Applying confirmed Git operation…")
		}
	}
	return a, func() tea.Msg {
		defer cancel()
		dir, err := config.WorktreesDir()
		if action == "list" {
			if err != nil {
				return worktreeList(err.Error())
			}
			return worktreeList(listManaged(ctx, root, dir, mgr))
		}
		if err != nil {
			return worktreeDone{message: err.Error()}
		}
		plan, err := mgr.ManageWorktree(ctx, root, dir, id, action, hash)
		if hash == "" && ctx.Err() != nil {
			return worktreeDone{message: "Worktree preview cancelled or timed out"}
		}
		if err != nil {
			return worktreeDone{message: "worktree: " + err.Error()}
		}
		if hash != "" {
			switch action {
			case "cleanup":
				return worktreeDone{message: "Removed checkout · retained branch " + plan.Branch}
			case "merge":
				return worktreeDone{message: "Fast-forwarded to " + plan.Head + " · source checkout retained"}
			default:
				return worktreeDone{message: "Applied unstaged changes · inspect with /diff · source checkout retained"}
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s · %s\n%s\n", plan.Branch, plan.Head, plan.Path)
		switch action {
		case "apply":
			b.WriteString("Apply the working copy changes since the original base as unstaged edits.\n")
		case "merge":
			b.WriteString("Fast-forward the current branch from " + plan.Target + ".\n")
		case "cleanup":
			b.WriteString("Remove this clean checkout. Keep the branch. Close other sessions using this checkout first.\n")
		}
		for _, name := range plan.Files {
			fmt.Fprintf(&b, "  %q\n", name)
		}
		fmt.Fprintf(&b, "Confirm within 5 minutes with /worktree %s %s --yes", action, id)
		return worktreeDone{b.String(), transferPreview{action, id, session, plan.Fingerprint, time.Now().Add(5 * time.Minute)}}
	}
}

type worktreeList string

func listManaged(ctx context.Context, root, dir string, mgr *jobs.Manager) string {
	ids, err := jobs.ManagedWorktrees(ctx, root, dir)
	if err != nil {
		return "worktree: " + err.Error()
	}
	if len(ids) == 0 {
		return "No managed worktrees for this repository."
	}
	var b strings.Builder
	b.WriteString("Managed worktrees · preview with /worktree apply, merge or cleanup followed by the ID")
	for _, id := range ids {
		state := "job unavailable"
		if strings.HasPrefix(id, "fork-") {
			state = "conversation fork"
		} else if mgr != nil {
			if j, ok := mgr.Get(id); ok {
				state = j.State.String()
			}
		}
		fmt.Fprintf(&b, "\n%s · %s · packetcode-job-%s", id, state, id)
	}
	return b.String()
}
