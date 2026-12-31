package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

type turnMarks struct {
	id         string
	generation int
	points     map[int]session.Checkpoint
}

func (a *App) markTurn() {
	if a.backups == nil || a.deps.RemoteWorkspace {
		return
	}
	s := a.deps.Sessions.Current()
	if s == nil {
		return
	}
	if a.marks.id != s.ID || a.marks.generation != s.Cache.CompactionGeneration {
		a.marks = turnMarks{s.ID, s.Cache.CompactionGeneration, make(map[int]session.Checkpoint)}
	}
	a.marks.points[len(s.Messages)] = a.backups.Checkpoint()
}

func (a *App) withFileCheckpoints(ctx context.Context) context.Context {
	if a.backups == nil || a.deps.RemoteWorkspace || tools.ShellJobsFor(a.deps.Tools).Running() {
		return ctx
	}
	return session.WithFileCheckpoints(ctx, a.backups, a.deps.WorkingDir, a.deps.Config.OutputFilter())
}

type rewindTarget struct {
	session    string
	version    time.Time
	index      int
	checkpoint session.Checkpoint
}

func (a *App) canRewind() bool {
	busy := a.streaming || a.fork != nil || a.side != nil || tools.ShellJobsFor(a.deps.Tools).Running() || a.review != nil || len(a.queuedInputs) != 0 || len(a.loops) != 0 || a.jobs != nil && a.jobs.ActiveCount() > 0
	if a.workflow != nil {
		for _, r := range a.workflow.List() {
			if !r.State.IsTerminal() {
				busy = true
				break
			}
		}
	}
	if busy {
		a.conversation.AppendSystem("rewind: finish active work and clear queued prompts first")
	}
	return !busy
}

func (a *App) handleRewind(args []string) (tea.Model, tea.Cmd) {
	if len(args) != 0 {
		a.conversation.AppendSystem("usage: /rewind")
		return a, nil
	}
	if !a.canRewind() {
		return a, nil
	}
	s := a.deps.Sessions.Current()
	var items []picker.Item
	filter := a.deps.Config.OutputFilter()
	if s != nil {
		for i := len(s.Messages) - 1; i >= 0; i-- {
			msg := s.Messages[i]
			if msg.Role != provider.RoleUser {
				continue
			}
			target := rewindTarget{session: s.ID, version: s.UpdatedAt, index: i}
			if s.ID == a.marks.id && s.Cache.CompactionGeneration == a.marks.generation && !a.deps.RemoteWorkspace {
				target.checkpoint = a.marks.points[i]
				if point, ok := a.backups.TurnCheckpoint(s.ID, s.Cache.CompactionGeneration, i); ok {
					target.checkpoint = point
				}
			}
			title := truncOneLine(terminaltext.Clean(filter.Text(msg.Content)), 120)
			items = append(items, picker.Item{ID: strconv.Itoa(i + 1), Label: title, Detail: fmt.Sprintf("Keep the preceding %d messages", i), Extra: target})
		}
	}
	if len(items) == 0 {
		a.conversation.AppendSystem("rewind: no earlier user prompts in this session")
		return a, nil
	}
	a.picker.Hide()
	a.picker = picker.New("rewind", "Rewind to before a prompt")
	a.picker.SetSubtitle("Choose a prompt to preview · Esc cancels")
	a.picker.SetItems(items)
	a.picker.Resize(a.width, a.height)
	return a, a.picker.Open(nil)
}

func (a *App) canRestoreFiles() bool {
	return !a.deps.RemoteWorkspace && !a.planMode && a.currentPermissionPolicy().Profile() != permissions.ProfileSafe
}

func (a *App) selectRewind(msg picker.SelectMsg) (tea.Model, tea.Cmd) {
	if !a.canRewind() {
		return a, nil
	}
	target, ok := msg.Item.Extra.(rewindTarget)
	if !ok {
		return a, nil
	}
	if msg.PickerID == "rewind" {
		choices := []picker.Item{
			{ID: "cancel", Label: "Cancel", Detail: "Leave the session and files unchanged"},
			{ID: "chat", Label: "Conversation only", Detail: "Keep current files and save the earlier chat as a new session", Extra: target},
		}
		report := target.checkpoint.Report()
		if report.Available {
			a.conversation.AppendSystem(fmt.Sprintf("Checkpoint · captured files %d · excluded shell paths %d (once per turn) · ignored %d, private %d, unsupported %d, over budget %d, ambiguous %d, storage failure %d",
				len(report.Paths), report.Excluded, report.Ignored, report.Private, report.Unsupported, report.Budget, report.Ambiguous, report.Storage))
			a.conversation.AppendSystem(fmt.Sprintf("Shell limits · %d paths / %d MiB per scan and turn · retain up to %d batches / %d MiB",
				report.PathLimit, report.ByteLimit>>20, report.BatchLimit, report.HistoryByteLimit>>20))
			if report.FailedScans != 0 || report.Truncated {
				a.conversation.AppendSystem(fmt.Sprintf("Exclusion count incomplete · %d failed scans (%d over budget)", report.FailedScans, report.BudgetStops))
			}
		}
		if report.Incomplete {
			a.conversation.AppendSystem("Some shell changes have no checkpoint. Only listed files can be restored.")
		}
		if files := report.Paths; len(files) > 0 && a.canRestoreFiles() {
			for i, path := range files {
				if rel, err := filepath.Rel(a.deps.WorkingDir, path); err == nil {
					files[i] = rel
				}
			}
			names := a.deps.Config.OutputFilter().Text(terminaltext.Clean(strings.Join(files, ", ")))
			detail := "Restore verified native file edits"
			if report.Shell {
				detail = "Restore listed files, including local shell changes"
				a.conversation.AppendSystem("Git checkpoint includes changes made while shell commands ran. Check for concurrent editor changes. Git history, staging, jobs and external effects stay unchanged.")
			}
			a.conversation.AppendSystem("Files to restore (new files will be removed) · " + names)
			choices = append(choices, picker.Item{ID: "files", Label: fmt.Sprintf("Conversation and %d local files", len(files)), Detail: detail, Extra: target})
		}
		a.picker = picker.New("confirm-rewind", "Confirm rewind · original session retained")
		a.picker.SetSubtitle("Before " + msg.Item.Label)
		a.picker.SetItems(choices)
		a.picker.Resize(a.width, a.height)
		return a, a.picker.Open(nil)
	}
	var checkpoint *session.Checkpoint
	switch msg.Item.ID {
	case "chat":
	case "files":
		if !a.canRestoreFiles() {
			return a, nil
		}
		checkpoint = &target.checkpoint
	default:
		return a, nil
	}
	next, err := a.deps.Sessions.Rewind(target.session, target.version, target.index, a.deps.WorkingDir, checkpoint)
	if err != nil {
		a.conversation.AppendSystem("rewind: " + a.deps.Config.OutputFilter().Text(err.Error()))
		return a, nil
	}
	a.showResumedSession(next)
	if err := a.rebindSessionScopedTools(next.ID); err != nil {
		a.conversation.AppendSystem("rewind: " + err.Error())
	}
	a.resetChatState(nil, next.ID)
	status := "files unchanged"
	if checkpoint != nil {
		status = "local files restored"
	}
	a.conversation.AppendSystem(fmt.Sprintf("Rewound · %d messages retained · %s · /transcript to view · /resume %s for original chat", target.index, status, shortID(target.session)))
	return a, a.renderStatusLine(false)
}
