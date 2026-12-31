package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/conversation"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
)

const resumeTranscriptLimit = 20

// resumeSessionByID loads a saved session and makes it current. Both
// `/sessions resume <id>` and the `/resume` picker use it, so the
// workspace, provider and tool checks live in one place.
// label names the command in messages.
func (a *App) resumeSessionByID(fullID, label string) (tea.Model, tea.Cmd) {
	if a.streaming {
		a.conversation.AppendSystem(label + ": turn already running; press Ctrl+C to cancel before resuming")
		return a, nil
	}
	prev := a.deps.Sessions.Current()
	changed := prev == nil || prev.ID != fullID
	s, loadErr := a.deps.Sessions.LoadChat(fullID, a.workspace(), func(next *session.Session) error {
		if next.Provider == "" || next.Model == "" {
			return fmt.Errorf("resumed session has no provider/model metadata")
		}
		previousProvider, previousModel := a.deps.Registry.Active()
		if err := a.deps.Registry.SetActive(next.Provider, next.Model); err != nil {
			return err
		}
		if changed {
			if err := a.rebindSessionScopedTools(next.ID); err != nil {
				if previousProvider != nil {
					_ = a.deps.Registry.SetActive(previousProvider.Slug(), previousModel)
				}
				return err
			}
		}
		return nil
	})
	if loadErr != nil {
		a.conversation.AppendSystem(label + ": " + loadErr.Error())
		return a, nil
	}
	a.showResumedSession(s)
	if changed {
		a.resetChatState(prev, s.ID)
	} else {
		a.refreshTopBar()
	}
	a.announceModelNotices()
	return a, a.renderStatusLine(false)
}

// handleSessionsCommand lists, resumes, or deletes sessions. The bare
// form shows the top 20 newest-first; resume/delete accept either a
// full ID or any unique 8-char prefix; delete is gated on --yes because
// it is irreversible.
func (a *App) handleSessionsCommand(args []string) (tea.Model, tea.Cmd) {
	sub, id, name, yes, err := parseSessionsArgs(args)
	if err != nil {
		a.conversation.AppendSystem("sessions: " + err.Error())
		return a, nil
	}

	if sub == "health" {
		a.conversation.AppendSystem(sessionHealth(a.deps.Sessions.Health(), a.deps.CostTracker))
		return a, nil
	}
	if sub == "" {
		summaries, problems, listErr := a.deps.Sessions.ListWithProblems()
		if listErr != nil {
			a.conversation.AppendSystem("sessions: list failed: " + listErr.Error())
			return a, nil
		}
		// Reported, not swallowed. A session file that cannot be read used to
		// vanish from this list, which is indistinguishable from a session
		// that never existed -- and this is the command someone runs when they
		// know it did.
		a.reportSessionProblems("sessions", problems)
		currentID := ""
		if cur := a.deps.Sessions.Current(); cur != nil {
			currentID = cur.ID
		}
		a.conversation.AppendSystem(renderSessionsTable(summaries, currentID))
		return a, nil
	}

	if sub == "rename" {
		if err := a.deps.Sessions.Rename(name); err != nil {
			a.conversation.AppendSystem("sessions: " + err.Error())
			return a, nil
		}
		cur := a.deps.Sessions.Current()
		if cur == nil {
			a.conversation.AppendSystem("sessions: renamed")
			return a, nil
		}
		a.conversation.AppendSystem(fmt.Sprintf("renamed session %s to %s", shortID(cur.ID), cur.Name))
		return a, nil
	}

	resolve := a.deps.Sessions.ResolveChatID
	if sub == "delete" {
		resolve = a.deps.Sessions.ResolveID
	}
	fullID, resolveErr := resolve(id)
	if resolveErr != nil {
		a.conversation.AppendSystem("sessions: " + resolveErr.Error())
		return a, nil
	}

	switch sub {
	case "resume":
		return a.resumeSessionByID(fullID, "sessions")

	case "delete":
		if !yes {
			a.conversation.AppendSystem(fmt.Sprintf(
				"sessions: refusing to delete without --yes; re-run: /sessions delete %s --yes",
				id,
			))
			return a, nil
		}
		current := a.deps.Sessions.Current()
		deletingActive := current != nil && current.ID == fullID
		if deletingActive && a.streaming {
			a.conversation.AppendSystem("sessions: turn already running; press Ctrl+C to cancel before deleting the active session")
			return a, nil
		}
		var replacement *session.Session
		if deletingActive {
			providerSlug, modelID := current.Provider, current.Model
			if providerSlug == "" || modelID == "" {
				if prov, activeModel := a.deps.Registry.Active(); prov != nil {
					providerSlug = prov.Slug()
					modelID = activeModel
				}
			}
			if providerSlug == "" || modelID == "" {
				a.conversation.AppendSystem("sessions: cannot delete active session without provider/model metadata")
				return a, nil
			}
			var newErr error
			replacement, newErr = a.deps.Sessions.NewForWorkspace(providerSlug, modelID, a.workspace())
			if newErr != nil {
				a.conversation.AppendSystem("sessions: create replacement session: " + newErr.Error())
				return a, nil
			}
		}
		if delErr := a.deps.Sessions.Delete(fullID); delErr != nil {
			if replacement != nil {
				if _, restoreErr := a.deps.Sessions.Load(fullID); restoreErr == nil {
					_ = a.deps.Sessions.Delete(replacement.ID)
				} else {
					a.activateFreshSession(current, replacement)
				}
			}
			a.conversation.AppendSystem("sessions: " + delErr.Error())
			return a, nil
		}
		delete(a.parkedInputs, fullID)
		if replacement != nil {
			a.activateFreshSession(nil, replacement)
		}
		if cleanupErr := a.cleanupSessionBackups(fullID); cleanupErr != nil {
			a.conversation.AppendSystem("sessions: backup cleanup failed: " + cleanupErr.Error())
		}
		a.refreshTopBar()
		a.conversation.AppendSystem("deleted session " + shortID(fullID))
		return a, nil
	}

	// Unreachable: parseSessionsArgs rejects anything else.
	a.conversation.AppendSystem("sessions: unexpected subcommand " + sub)
	return a, nil
}

func (a *App) workspace() session.Workspace {
	return session.Workspace{ComputerID: a.deps.ComputerID, WorkingDir: a.deps.WorkingDir, WorkspaceIdentity: a.deps.WorkspaceIdentity}
}

func (a *App) activateFreshSession(previous, next *session.Session) {
	a.handleClearCommand(nil)
	if err := a.rebindSessionScopedTools(next.ID); err != nil {
		a.conversation.AppendSystem("sessions: " + err.Error())
	}
	a.resetChatState(previous, next.ID)
}

// Only user drafts can survive a switch. Automatic turns depend on the
// originating loop or goal and must never start when a chat is reopened.
// A nil previous session means it was deleted or there was no active chat.
func (a *App) resetChatState(previous *session.Session, nextID string) {
	a.clearInstructions()
	a.plan = planState{}
	a.images = imageDraft{}
	if len(a.loops) > 0 {
		a.stopLoop(nil)
	}
	a.activeLoopID = ""
	a.goal = nil
	drafts := slices.DeleteFunc(a.queuedInputs, queuedInput.generated)
	if previous != nil && len(drafts) > 0 {
		if a.parkedInputs == nil {
			a.parkedInputs = make(map[string][]queuedInput)
		}
		a.parkedInputs[previous.ID] = drafts
		a.conversation.AppendSystem(fmt.Sprintf("Kept %d queued prompts in session %s until exit", len(drafts), shortID(previous.ID)))
	}
	a.queuedInputs = a.parkedInputs[nextID]
	delete(a.parkedInputs, nextID)
	a.queuePaused = len(a.queuedInputs) > 0
	if a.queuePaused {
		a.conversation.AppendSystem("Saved prompts are paused. Use /queue to review and /queue resume to send.")
	}
	if a.side != nil {
		a.side.cancel()
		a.side = nil
	}
	if a.review != nil {
		a.review.cancel()
		a.review = nil
	}
	a.input.Reset()
	a.promptHistory, a.historyIdx, a.historyDraft = nil, 0, ""
	a.lastAgentText = ""
	a.sourcePlan = nil
	a.marks = turnMarks{}
	a.transfer = transferPreview{}
	a.statusSeq++
	a.statusLineInFlight = 0
	a.statusLineLastRun = time.Time{}
	a.topbar.SetCustomLine("")

	active := a.sessionPermissionPolicy()
	policy := active.ForFork()
	// Keep the startup Auto mode across chats, never a one-off escalation.
	// ForFork still removes remembered grants and preserves denies.
	if a.permissionBase != nil && a.permissionBase.Profile() == permissions.ProfileAuto && active.Profile() == permissions.ProfileAuto {
		policy = policy.WithProfile(permissions.ProfileAuto)
	}
	a.activeSkillGrant = nil
	a.preTrustPolicy = nil
	// Leaving plan mode in the next chat cannot restore a bypass or
	// weaken a read-only profile that was active before planning began.
	if a.planPrevProfile != permissions.ProfileSafe {
		a.planPrevProfile = permissions.ProfileAsk
	}
	if a.approver != nil {
		a.approver.SetTrust(false)
	}
	a.setPermissionMode(policy, a.planMode, "session")
}

func (a *App) rebindSessionScopedTools(sessionID string) error {
	bk := a.backups
	if bk == nil {
		bk = a.deps.Backups
	}
	if bk == nil {
		tools.ResetSession(a.deps.Tools, sessionID)
		return nil
	}
	if err := bk.SwitchSession(sessionID); err != nil {
		return fmt.Errorf("rebind backups: %w", err)
	}
	tools.ResetSession(a.deps.Tools, sessionID)
	a.backups = bk
	a.deps.Backups = bk
	if a.deps.Tools != nil {
		if t, ok := a.deps.Tools.Get("write_file"); ok {
			if wt, ok := t.(*tools.WriteFileTool); ok {
				wt.Backups = bk
			}
		}
		if t, ok := a.deps.Tools.Get("patch_file"); ok {
			if pt, ok := t.(*tools.PatchFileTool); ok {
				pt.Backups = bk
			}
		}
	}
	return nil
}

func (a *App) cleanupSessionBackups(sessionID string) error {
	bk := a.backups
	if bk == nil {
		bk = a.deps.Backups
	}
	if bk == nil {
		return nil
	}
	return bk.CleanupSession(sessionID)
}

func (a *App) showResumedSession(s *session.Session) {
	conv := conversation.New()
	conv.SetVerbose(a.conversation.Verbose())
	if a.deps.Version != "" {
		conv.SetVersion(a.deps.Version)
	} else {
		conv.SetVersion("v1")
	}
	conv.Resize(a.width, a.height)
	a.conversation = conv
	a.showWelcome = false
	a.conversation.AppendSystem(fmt.Sprintf(
		"resumed session %s (%s) — %s/%s — %d messages",
		s.Name, shortID(s.ID), s.Provider, s.Model, len(s.Messages),
	))
	messages := s.Messages
	if len(messages) > resumeTranscriptLimit {
		omitted := len(messages) - resumeTranscriptLimit
		a.conversation.AppendSystem(fmt.Sprintf(
			"showing last %d messages (%d older available with /transcript)",
			resumeTranscriptLimit, omitted,
		))
		messages = messages[omitted:]
	}
	a.appendSessionTranscript(s.Provider, s.Model, messages)
}

func (a *App) appendSessionTranscript(providerSlug, modelID string, messages []provider.Message) {
	consumedToolResults := map[int]bool{}
	for i, msg := range messages {
		switch msg.Role {
		case provider.RoleUser:
			a.conversation.AppendUser(msg.Content)
		case provider.RoleAssistant:
			if strings.TrimSpace(msg.Content) != "" {
				a.conversation.AppendAgentText(modelID, providerSlug, msg.Content)
				a.conversation.FinaliseAgent()
			}
			for _, call := range msg.ToolCalls {
				res, idx, ok := matchingToolResult(messages, i+1, call)
				// Match the live conversation. Questions and answers belong
				// in the explicit transcript, not the automatic resume preview.
				if call.Name == "ask_user" {
					if ok {
						consumedToolResults[idx] = true
					}
					continue
				}
				if !ok {
					a.conversation.AppendSystem(fmt.Sprintf("tool call pending: %s %s", call.Name, call.Arguments))
					continue
				}
				consumedToolResults[idx] = true
				a.conversation.AppendRecordedTool(call.Name, call.Arguments, res.Content)
			}
		case provider.RoleTool:
			if consumedToolResults[i] || msg.Name == "ask_user" {
				continue
			}
			name := msg.Name
			if name == "" {
				name = "tool"
			}
			a.conversation.AppendSystem(fmt.Sprintf("%s result: %s", name, msg.Content))
		case provider.RoleSystem:
			a.conversation.AppendSystem(msg.Content)
		}
	}
}

func matchingToolResult(messages []provider.Message, start int, call provider.ToolCall) (provider.Message, int, bool) {
	for i := start; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role != provider.RoleTool {
			return provider.Message{}, 0, false
		}
		if call.ID != "" && msg.ToolCallID == call.ID {
			return msg, i, true
		}
		if call.ID == "" && msg.Name == call.Name {
			return msg, i, true
		}
	}
	return provider.Message{}, 0, false
}

// renderSessionsTable formats bare /sessions output. Widths: id=8,
// name=32, age=6, message/token/cost counts, prov/model=22, active=5. The top 20 sessions render;
// any overflow is dropped silently (we only expose this list to guide
// users to a specific id).
func renderSessionsTable(summaries []session.Summary, currentID string) string {
	if len(summaries) == 0 {
		return "no sessions"
	}
	if len(summaries) > 20 {
		summaries = summaries[:20]
	}
	var b strings.Builder
	b.WriteString("  ID       NAME                             AGE    MSGS  TOKENS      COST      PROV/MODEL             ACTIVE\n")
	now := time.Now()
	for _, s := range summaries {
		marker := "  "
		active := "no"
		if s.ID == currentID {
			marker = "* "
			active = "yes"
		}
		// Session names come from /sessions rename, so they are arbitrary user
		// text. Clip by runes: a byte slice would split a multi-byte character
		// and desynchronise the cell from the rune-counting padRight below.
		name := truncOneLine(s.Name, 32)
		provModel := s.Provider
		if s.Model != "" {
			if provModel != "" {
				provModel += "/" + s.Model
			} else {
				provModel = s.Model
			}
		}
		if provModel == "" {
			provModel = "(none)"
		}
		age := roundedAge(s.UpdatedAt, now)
		tokens := s.TokenUsage.TotalInput + s.TokenUsage.TotalOutput
		ref := shortID(s.ID)
		if session.IsJobID(s.ID) {
			ref = "job"
		}
		fmt.Fprintf(&b, "%s%s %s %s %s %s %s %s %s\n",
			marker,
			padRight(ref, 8),
			padRight(name, 32),
			padRight(age, 6),
			padRight(fmt.Sprintf("%d", s.MessageCount), 5),
			padRight(humanCount(tokens), 11),
			padRight(cost.FormatEstimate(s.Cost.TotalUSD, s.Cost.Unpriced), 9),
			padRight(trunc(provModel, 22), 22),
			padRight(active, 5),
		)
		if session.IsJobID(s.ID) {
			fmt.Fprintf(&b, "    Snapshot ID %s\n", s.ID)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func humanCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%dK", n/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// shortID returns the first 8 characters of a session UUID, suitable
// for display in tables.
func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

// roundedAge renders the age of a session as "45s" / "15m" / "2h" / "1d".
func roundedAge(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		s := int(d.Seconds())
		if s < 1 {
			s = 1
		}
		return fmt.Sprintf("%ds", s)
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}

func (a *App) handleNewCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 0 {
		a.conversation.AppendSystem("usage: /new")
		return a, nil
	}
	if a.streaming || a.fork != nil || a.worktreeBusy {
		a.conversation.AppendSystem("new: finish or cancel active work first")
		return a, nil
	}
	p, model := a.deps.Registry.Active()
	if p == nil || model == "" {
		a.conversation.AppendSystem("new: choose a provider and model first")
		return a, nil
	}
	prev := a.deps.Sessions.Current()
	next, err := a.deps.Sessions.NewForWorkspace(p.Slug(), model, a.workspace())
	if err != nil {
		a.conversation.AppendSystem("new: " + err.Error())
		return a, nil
	}
	a.activateFreshSession(prev, next)
	a.conversation.AppendSystem(fmt.Sprintf("New chat %s · %s/%s · /resume to return to a saved chat", shortID(next.ID), next.Provider, next.Model))
	a.announceModelNotices()
	return a, tea.Batch(tea.ClearScreen, a.renderStatusLine(false))
}

// The picker defaults to this project. A typed ID remains an explicit
// request and undergoes the same validation as /sessions resume.
func (a *App) handleResumeCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 1 {
		a.conversation.AppendSystem("usage: /resume [ID | --legacy]")
		return a, nil
	}
	if len(args) == 1 && args[0] == "--legacy" {
		if a.deps.ComputerID != "" {
			a.conversation.AppendSystem("resume: unbound local chats cannot be opened over SSH")
			return a, nil
		}
		return a, a.openSessionPicker(true)
	}
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		fullID, err := a.deps.Sessions.ResolveChatID(strings.TrimSpace(args[0]))
		if err != nil {
			a.conversation.AppendSystem("resume: " + err.Error())
			return a, nil
		}
		return a.resumeSessionByID(fullID, "resume")
	}
	return a, a.openSessionPicker(false)
}

// reportSessionProblems names session files that could not be read. It names
// at most a few, so a corrupt sessions directory cannot flood the pane, and
// still reports the full count.
func (a *App) reportSessionProblems(label string, problems []string) {
	if len(problems) == 0 {
		return
	}
	const show = 3
	shown := problems
	if len(shown) > show {
		shown = shown[:show]
	}
	msg := fmt.Sprintf("%s: %s could not be read and %s not listed:",
		label,
		plural(len(problems), "session file", "session files"),
		map[bool]string{true: "is", false: "are"}[len(problems) == 1])
	for _, p := range shown {
		msg += "\n  " + p
	}
	if len(problems) > show {
		msg += fmt.Sprintf("\n  ... and %d more", len(problems)-show)
	}
	a.conversation.AppendSystem(msg)
}

// openSessionPicker lists saved sessions newest-first for selection. It loads
// the list eagerly rather than through the picker's async Loader: sessions
// come off local disk, so a spinner would only add a frame, and an empty list
// reads better as a message than as an empty overlay.
func (a *App) openSessionPicker(legacy bool) tea.Cmd {
	a.autocomplete.Close()
	summaries, problems, err := a.deps.Sessions.ListWorkspace(a.workspace(), legacy)
	if err != nil {
		a.conversation.AppendSystem("resume: list failed: " + err.Error())
		return nil
	}
	a.reportSessionProblems("resume", problems)
	title := "Resume session · current workspace"
	hint := "Type to search by name, ID or model"
	if legacy {
		title = "Resume unbound local session"
		hint = "Check the chat belongs here before continuing"
	} else if a.deps.ComputerID == "" {
		hint += " · /resume --legacy for older unbound chats"
	}
	if len(summaries) == 0 {
		message := "resume: no saved sessions in this workspace"
		if legacy {
			message = "resume: no unbound local sessions"
		} else if a.deps.ComputerID == "" {
			message += " · use /resume --legacy for older unbound chats"
		}
		a.conversation.AppendSystem(message)
		return nil
	}
	currentID := ""
	if cur := a.deps.Sessions.Current(); cur != nil {
		currentID = cur.ID
	}
	a.picker = picker.New("session", title)
	a.picker.SetSubtitle(hint)
	a.picker.Resize(a.width, a.height)
	a.picker.SetItems(sessionItems(summaries, currentID, time.Now()))
	a.picker.SetActive(currentID)
	return a.picker.Open(nil)
}

// sessionItems projects summaries for the picker. The detail line answers the
// question someone scanning this list is actually asking — when did I last
// touch it, and how big is it — rather than repeating the id already shown.
func sessionItems(summaries []session.Summary, currentID string, now time.Time) []picker.Item {
	items := make([]picker.Item, 0, len(summaries))
	for _, s := range summaries {
		label := strings.TrimSpace(s.Name)
		if label == "" {
			// An unnamed session is identified by the same short id the
			// sessions table shows, so the two surfaces agree.
			label = shortID(s.ID)
		}
		detail := fmt.Sprintf("%s ago · %d msg", roundedAge(s.UpdatedAt, now), s.MessageCount)
		if s.Provider != "" && s.Model != "" {
			detail += " · " + s.Provider + "/" + s.Model
		}
		item := picker.Item{ID: s.ID, Label: label, Detail: detail}
		if s.ID == currentID {
			// Marked rather than hidden: seeing "this is the one you are in"
			// is more useful than silently omitting it and leaving the user
			// wondering where it went.
			item.Marker = "●"
		}
		items = append(items, item)
	}
	return items
}
