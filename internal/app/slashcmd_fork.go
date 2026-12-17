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
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

type forkRequest struct {
	session string
	version time.Time
	cancel  context.CancelFunc
}
type forkReady struct {
	request     *forkRequest
	source      *session.Session
	dir, branch string
	err         error
}

func (a *App) handleFork(args []string) (tea.Model, tea.Cmd) {
	worktree := false
	ref := ""
	for _, arg := range args {
		switch {
		case arg == "--worktree" && !worktree:
			worktree = true
		case !strings.HasPrefix(arg, "-") && ref == "":
			ref = arg
		default:
			a.conversation.AppendSystem("usage: /fork [--worktree] [session-id]")
			return a, nil
		}
	}
	if a.streaming || a.catalogSwitch != nil || a.side != nil || a.review != nil || a.fork != nil || len(a.queuedInputs) > 0 || len(a.loops) > 0 || a.jobs != nil && a.jobs.ActiveCount() != 0 {
		a.conversation.AppendSystem("fork: finish active work and resolve queued prompts first")
		return a, nil
	}
	if worktree && (a.deps.RemoteWorkspace || a.planMode || a.currentPermissionPolicy().Profile() == permissions.ProfileSafe) {
		a.conversation.AppendSystem("fork: worktrees require a writable local workspace")
		return a, nil
	}
	sm, registry := a.deps.Sessions, a.deps.Registry
	cur := sm.Current()
	if cur == nil {
		a.conversation.AppendSystem("fork: no active session")
		return a, nil
	}
	root, computer, identity := a.deps.WorkingDir, a.deps.ComputerID, a.deps.WorkspaceIdentity
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	pending := &forkRequest{cur.ID, cur.UpdatedAt, cancel}
	a.fork = pending
	a.conversation.AppendSystem("Preparing conversation fork…")
	return a, func() tea.Msg {
		defer cancel()
		msg := forkReady{request: pending, source: cur}
		if ref != "" {
			id, err := sm.ResolveChatID(ref)
			if err != nil {
				msg.err = err
				return msg
			}
			msg.source, msg.err = sm.ReadSnapshot(id)
			if msg.err != nil {
				return msg
			}
		}
		msg.err = session.ValidateWorkspace(msg.source, computer, root, identity)
		// Forks of legacy transcripts get today's binding. The source
		// snapshot is a private copy, so the original stays portable.
		if msg.err == nil && !worktree && computer == "" && msg.source.WorkingDir == "" {
			msg.source.WorkingDir, msg.err = session.CanonicalLocalRoot(root)
		}
		if msg.err != nil || !worktree {
			return msg
		}
		if _, ok := registry.Get(msg.source.Provider); !ok || msg.source.Model == "" {
			msg.err = fmt.Errorf("provider or model unavailable for %q", msg.source.Provider)
			return msg
		}
		dir, err := config.WorktreesDir()
		if err != nil {
			msg.err = err
			return msg
		}
		msg.dir, msg.branch, msg.err = jobs.CreateForkWorktree(ctx, root, dir)
		return msg
	}
}

func (a *App) finishFork(msg forkReady) (tea.Model, tea.Cmd) {
	if a.fork == nil || msg.request != a.fork {
		return a, nil
	}
	pending := a.fork
	a.fork = nil
	pending.cancel()
	filter := a.deps.Config.OutputFilter()
	fail := func(err error) (tea.Model, tea.Cmd) {
		text := err.Error()
		if msg.dir != "" {
			text += " · checkout remains at " + msg.dir
		}
		a.conversation.AppendSystem("fork: " + filter.Text(terminaltext.Clean(text)))
		return a, nil
	}
	if msg.err != nil {
		return fail(msg.err)
	}
	if _, ok := a.deps.Registry.Get(msg.source.Provider); !ok {
		return fail(fmt.Errorf("provider %q is unavailable", msg.source.Provider))
	}
	child, err := a.deps.Sessions.SaveFork(msg.source, msg.dir)
	if err != nil {
		return fail(err)
	}
	if msg.dir != "" {
		a.conversation.AppendSystem(terminaltext.Clean(fmt.Sprintf("Forked committed HEAD on %s. Local edits stayed in the original checkout.\nIn %s run packetcode --resume %s", msg.branch, msg.dir, child.ID)))
		return a, nil
	}
	cur := a.deps.Sessions.Current()
	if cur == nil || cur.ID != pending.session || !cur.UpdatedAt.Equal(pending.version) || a.streaming || len(a.queuedInputs) > 0 || a.modalOwnsKeyboard() || a.catalogSwitch != nil || a.review != nil || len(a.loops) > 0 || a.jobs != nil && a.jobs.ActiveCount() != 0 {
		a.conversation.AppendSystem("Conversation changed during fork. Open the saved copy with /resume " + child.ID)
		return a, nil
	}
	_, cmd := a.resumeSessionByID(child.ID, "fork")
	if active := a.deps.Sessions.Current(); active != nil && active.ID == child.ID {
		a.conversation.AppendSystem("Fork active · previous chat /resume " + shortID(cur.ID) + " · session approvals cleared")
	}
	return a, cmd
}
