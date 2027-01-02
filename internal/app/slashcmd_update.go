package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/update"
)

const (
	updateUsage = "/update [check|notes]"
	updateBusy  = "Finish active work and resolve drafts, queued prompts, plans and attachments."
)

// Updater is optional for embedded TUIs and deterministic fixtures.
type Updater interface {
	AutomaticEnabled() bool
	Check(context.Context, bool) (update.Release, error)
	Status(update.Release) string
	Newer(string) bool
	Install(context.Context, update.Release) error
	Executable() string
	AdminCommand() *exec.Cmd
}

type UpdateRestart struct {
	Path, SessionID, Mode string
	InPlace               bool
}

type updateState struct {
	automatic, cancel context.CancelFunc
	installing        bool
	available         string
	admin             update.Release
	restart           UpdateRestart
}

func (s *updateState) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.automatic != nil {
		s.automatic()
	}
}

func (a *App) UpdateRestart() UpdateRestart { return a.updates.restart }

type updateTick struct{}
type updateDone struct {
	action  string
	release update.Release
	session string
	err     error
}

func (a *App) automaticUpdateCheck() tea.Cmd {
	u := a.deps.Updater
	if u == nil || !u.AutomaticEnabled() || a.updates.automatic != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.updates.automatic = cancel
	return func() tea.Msg {
		r, err := u.Check(ctx, true)
		return updateDone{action: "auto", release: r, err: err}
	}
}

func (a *App) updateHint() string {
	line := "  ↑ PacketCode " + a.updates.available + " available · /update to install · /update notes"
	if len(line) > a.width {
		line = "  ↑ " + a.updates.available + " · /update"
	}
	return ansi.Truncate(line, max(a.width, 1), "…")
}

func (a *App) updateIdle() bool {
	return a.canManageWorktrees() && !a.worktreeBusy && a.side == nil && a.reading == nil &&
		a.ollamaPull == nil && a.ollamaRemoval == nil && len(a.parkedInputs) == 0 &&
		len(a.images.input.Images) == 0 && !a.planMode && a.plan.text == "" && a.plan.pending == nil &&
		a.plan.running == nil && a.input.Value() == ""
}

// Check both before installation and immediately before quitting. The
// in-memory session can outlive its saved file in a second window.
func (a *App) updateChat() (id, reason string) {
	h := a.deps.Sessions.Health()
	switch {
	case h.ID == "":
		return "", "No saved chat to resume. Use /sessions to choose another chat."
	case h.Missing || h.Unreadable:
		return "", "The saved chat is missing or unreadable. Keep this window open and use /sessions health to check storage."
	case h.Busy || h.Changed:
		return "", "Another window is saving this chat or has changed it. Check /sessions health before reloading."
	case h.LocalUsage != h.SavedUsage || h.LocalCost != h.SavedCost:
		return "", "This chat has unsaved usage. Keep this window open and check /sessions health."
	case a.jobs != nil && !a.jobs.RecordsSaved():
		return h.ID, "Job records are still saving or unsaved. Keep this window open. Check /jobs and use /jobs retry after fixing storage."
	}
	return h.ID, ""
}

func (a *App) handleUpdate(args []string) (tea.Model, tea.Cmd) {
	reject := func(msg string) (tea.Model, tea.Cmd) { a.conversation.AppendSystem(msg); return a, nil }
	action := "install"
	if len(args) > 0 {
		if len(args) != 1 || args[0] != "check" && args[0] != "notes" && args[0] != "sudo" {
			return reject("usage: " + updateUsage)
		}
		action = args[0]
	}
	u := a.deps.Updater
	if u == nil {
		return reject("This build has no updater. Use the PacketCode installer.")
	}
	if a.updates.cancel != nil || a.updates.installing {
		return reject("An update request is already in progress.")
	}
	var sessionID string
	if action == "install" || action == "sudo" {
		if !a.updateIdle() {
			return reject(updateBusy)
		}
		var reason string
		sessionID, reason = a.updateChat()
		if reason != "" {
			return reject(reason)
		}
		if action == "sudo" {
			release := a.updates.admin
			cmd := u.AdminCommand()
			if cmd == nil || release.Tag == "" {
				return reject("Run /update first. Administrator updates are only offered for protected system installations.")
			}
			a.updates.admin = update.Release{}
			a.updates.installing = true
			// Bubble Tea hands the terminal to sudo. PacketCode never sees
			// the password and only the installer runs with elevated rights.
			return a, tea.ExecProcess(cmd, func(err error) tea.Msg {
				return updateDone{action: "install", release: release, session: sessionID, err: err}
			})
		}
		a.updates.installing = true
	}
	a.updates.admin = update.Release{}
	ctx, cancel := context.WithCancel(context.Background())
	a.updates.cancel = cancel
	a.updates.available = ""
	return a, func() tea.Msg {
		r, err := u.Check(ctx, false)
		if err == nil && action == "install" && u.Newer(r.Tag) {
			err = u.Install(ctx, r)
		}
		return updateDone{action: action, release: r, err: err, session: sessionID}
	}
}

// restartPermissionMode picks the --permission-mode for an automatic restart.
// The new process reloads the configured policy, workspace checks and the
// saved provider/model. Session rules do not survive it, and an override also
// drops the configured profile's own allow and ask rules. Build what the new
// process would enforce and report false if it is looser than this session.
func (a *App) restartPermissionMode() (string, bool) {
	current := a.sessionPermissionPolicy()
	// Never forward a temporary bypass. Return to the policy underneath it.
	if current.Profile() == permissions.ProfileFull && a.preTrustPolicy != nil {
		current = a.preTrustPolicy
	}
	next, err := permissions.ForTUI(a.deps.Config, a.deps.RemoteWorkspace, "")
	if err == nil && current.KeepsLimits(next) {
		return "", true
	}
	if current.Profile() == permissions.ProfileFull {
		return "", false
	}
	next, err = permissions.ForTUI(a.deps.Config, a.deps.RemoteWorkspace, current.Profile())
	return permissions.ProfileConfigName(current.Profile()), err == nil && current.KeepsLimits(next)
}

func (a *App) finishUpdate(msg updateDone) (tea.Model, tea.Cmd) {
	u := a.deps.Updater
	if msg.action == "auto" {
		if a.updates.automatic != nil {
			a.updates.automatic()
			a.updates.automatic = nil
		}
		if msg.err == nil && a.updates.cancel == nil && u.Newer(msg.release.Tag) {
			a.updates.available = msg.release.Tag
		}
		return a, tea.Tick(update.Interval, func(time.Time) tea.Msg { return updateTick{} })
	}
	if a.updates.cancel != nil {
		a.updates.cancel()
		a.updates.cancel = nil
	}
	a.updates.installing = false
	if msg.err != nil {
		if errors.Is(msg.err, update.ErrPermission) && u.AdminCommand() != nil {
			a.updates.admin = msg.release
			a.conversation.AppendSystem("The system install needs administrator permission. Use /update sudo to run sudo -H -- /usr/local/bin/packetcode update and resume this chat.")
			return a, nil
		}
		a.conversation.AppendError("Update failed: " + terminaltext.Clean(msg.err.Error()))
		return a, nil
	}
	if msg.action != "install" || !u.Newer(msg.release.Tag) {
		text := u.Status(msg.release)
		if msg.action == "notes" {
			text += "\n" + msg.release.Notes
		}
		a.conversation.AppendSystem(text)
		return a, nil
	}
	id, reason := a.updateChat()
	if reason == "" {
		switch {
		case id != msg.session:
			reason = "The active chat changed. Check /sessions before restarting."
		case !a.updateIdle():
			reason = updateBusy
		}
	}
	if reason != "" {
		if id != "" && id == msg.session {
			reason += "\nOnce all work is saved, restart manually with\npacketcode --resume " + id
		}
		a.conversation.AppendSystem(fmt.Sprintf("Installed %s. PacketCode stayed open. %s", msg.release.Tag, reason))
		return a, nil
	}
	mode, ok := a.restartPermissionMode()
	if !ok {
		a.conversation.AppendSystem(fmt.Sprintf("Installed %s. PacketCode did not restart because that would drop permission limits set for this session. Exit and reopen the chat with your usual options, then set them again with /permissions.\npacketcode --resume %s", msg.release.Tag, msg.session))
		return a, nil
	}
	// Only installations with automatic window placement need the extra
	// flag. Ordinary terminals can resume using just the session ID.
	cfg := a.deps.Config
	inPlace := a.deps.DedicatedTerminal || cfg != nil && (cfg.Behavior.WindowsHalfScreen || cfg.Behavior.WSLHalfScreen)
	a.updates.restart = UpdateRestart{Path: u.Executable(), SessionID: msg.session, Mode: mode, InPlace: inPlace}
	return a, tea.Quit
}
