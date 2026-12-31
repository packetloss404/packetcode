package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
)

// injectJobResultForAgent explicitly marks one terminal job result as
// injected and appends it as a user-role context message. The agent's
// next ChatRequest picks it up via buildMessages. We deliberately use
// RoleUser (not RoleSystem) so providers that disallow multi-system
// messages still accept the payload.
func (a *App) injectJobResultForAgent(id string) bool {
	if a.jobs == nil {
		return false
	}
	_, ok, err := a.jobs.InjectResult(id, a.addJobResultToSession)
	return ok && err == nil
}

func (a *App) addJobResultToSession(r jobs.Result) error {
	if a.deps.Sessions == nil {
		return fmt.Errorf("sessions not available")
	}
	return a.deps.Sessions.AddMessage(provider.Message{
		Role:    provider.RoleUser,
		Content: agentResultBody(r),
	})
}

// handleJobUpdate is the UI-side handler for a jobs.Snapshot transition.
// Refreshes the top bar counter and, on terminal states, appends a
// system message summarising the outcome.
func (a *App) handleJobUpdate(snap jobs.Snapshot) (tea.Model, tea.Cmd) {
	if snap.Seq > 0 {
		if a.jobSeqSeen == nil {
			a.jobSeqSeen = map[string]int64{}
		}
		prev, seen := a.jobSeqSeen[snap.ID]
		if seen && snap.Seq <= prev {
			return a, nil
		}
		// A worker can finish before the queued update reaches the UI.
		if !seen && !a.jobAnnounced[snap.ID] {
			a.announceJobModelNotices(snap)
		}
		a.jobSeqSeen[snap.ID] = snap.Seq
	}
	a.refreshTopBar()
	if wt := worktreeSummary(snap); wt != "" {
		if a.jobWorktreeSeen == nil {
			a.jobWorktreeSeen = map[string]bool{}
		}
		// A job that is already finished when its worktree is first seen gets
		// no separate line: the outcome line below names the worktree, and
		// printing both put the same path on two consecutive lines.
		if !a.jobWorktreeSeen[snap.ID] && !snap.State.IsTerminal() {
			a.conversation.AppendSystem(fmt.Sprintf("[job:%s worktree] %s", snap.ID, wt))
		}
		a.jobWorktreeSeen[snap.ID] = true
	}
	if snap.State.IsTerminal() {
		if a.jobTerminalSeen == nil {
			a.jobTerminalSeen = map[string]bool{}
		}
		if !a.jobTerminalSeen[snap.ID] {
			// A bundled review displays its synthesized findings once. Keep
			// failures visible and individual transcripts available in /agents.
			if !snap.Summarized || snap.State != jobs.StateCompleted {
				a.conversation.AppendSystem(a.terminalJobLine(snap))
			}
			a.jobTerminalSeen[snap.ID] = true
		}
		if a.jobs != nil {
			a.jobs.MarkResultSeen(snap.ID)
		}
	}
	return a, nil
}

func (a *App) announceJobModelNotices(snap jobs.Snapshot) {
	for _, notice := range snap.ModelNotices {
		a.conversation.AppendSystem(fmt.Sprintf("[job:%s model] %s", snap.ID, notice))
	}
}

// hasErrorDetail reports whether a snapshot's Error text should be surfaced.
// Abandoned jobs qualify alongside failed ones: the transport or shutdown
// error is preserved on the record and is usually the only evidence the user
// has about why the outcome was never confirmed.
func hasErrorDetail(snap jobs.Snapshot) bool {
	if strings.TrimSpace(snap.Error) == "" {
		return false
	}
	return snap.State == jobs.StateFailed || snap.State == jobs.StateAbandoned
}

// formatTerminalJobLine renders a single-line inline notification for a
// job that has just reached a terminal state. Matches the spec:
//
//	[job:7f3a — done · 12s · local · gemini/2.5-flash · $0.0031]
//	14 call sites in 8 files; …
func formatTerminalJobLine(snap jobs.Snapshot) string {
	return formatJobOutcome(snap, true)
}

// terminalJobLine is the outcome line for the conversation. A job this
// session queued with /spawn already has a line naming its target and
// provider, so its outcome keeps only what is new: state, duration, cost.
// Jobs started any other way (by the agent, a workflow, or a resubmit) get
// no queued line here, so their outcome line carries everything.
func (a *App) terminalJobLine(snap jobs.Snapshot) string {
	return formatJobOutcome(snap, !a.jobAnnounced[snap.ID])
}

func formatJobOutcome(snap jobs.Snapshot, full bool) string {
	// The default is the state's own name, not "done". A hardcoded success
	// default means any state this switch has not been taught about announces
	// itself in the conversation as a completed run.
	label := snap.State.String()
	switch snap.State {
	case jobs.StateCompleted:
		label = "done"
	case jobs.StateAbandoned:
		// The cause is the only thing that distinguishes "the app exited" from
		// "the transport died and a remote agent may still be running", so it
		// belongs in the line the user actually reads.
		if cause := snap.AbandonCause; cause != "" && cause != jobs.AbandonCauseUnknown {
			label += " (" + string(cause) + ")"
		}
	}
	dur := time.Duration(0)
	if !snap.StartedAt.IsZero() && !snap.FinishedAt.IsZero() {
		dur = snap.FinishedAt.Sub(snap.StartedAt)
	}
	prov := snap.Provider
	if snap.Model != "" {
		if prov != "" {
			prov += "/" + snap.Model
		} else {
			prov = snap.Model
		}
	}
	target := "local"
	if snap.ComputerName != "" {
		target = snap.ComputerName
	}
	head := fmt.Sprintf("[job:%s — %s · %s · %s · %s · %s]",
		snap.ID, label, roundedDuration(dur), target, prov, cost.FormatEstimate(snap.CostUSD, snap.CostUnpriced))
	if !full {
		head = fmt.Sprintf("[job:%s — %s · %s · %s]",
			snap.ID, label, roundedDuration(dur), cost.FormatEstimate(snap.CostUSD, snap.CostUnpriced))
	}
	body := strings.TrimSpace(snap.Summary)
	if hasErrorDetail(snap) {
		if body != "" {
			body += "\n"
		}
		body += "error: " + snap.Error
	}
	// Gather every part before deciding the line is empty, so a job with
	// artifacts but no summary, error or worktree still gets its artifacts
	// line and /agents pointer.
	if body == "" {
		body = worktreeSummary(snap)
	} else if wt := worktreeSummary(snap); wt != "" {
		body += "\n" + wt
	}
	if digest := jobs.ArtifactDigest(snap.Artifacts); digest != "" {
		if body != "" {
			body += "\n"
		}
		body += "artifacts: " + digest + " · /agents " + snap.ID
	}
	if body == "" {
		return head
	}
	return head + "\n" + body
}

func formatAgentPeek(snap jobs.Snapshot) string {
	prov := snap.Provider
	if snap.Model != "" {
		if prov != "" {
			prov += "/" + snap.Model
		} else {
			prov = snap.Model
		}
	}
	body := strings.TrimSpace(snap.Summary)
	if hasErrorDetail(snap) {
		if body != "" {
			body += "\n"
		}
		body += "error: " + snap.Error
	}
	if body == "" {
		body = strings.TrimSpace(snap.Prompt)
	}
	if wt := worktreeSummary(snap); wt != "" {
		if body != "" {
			body += "\n"
		}
		body += wt
	}
	if manifest := jobs.ArtifactManifest(snap.Artifacts, 8); manifest != "" {
		if body != "" {
			body += "\n"
		}
		body += "Artifacts:\n" + manifest
	}
	target := "local"
	if snap.ComputerName != "" {
		target = snap.ComputerName
	}
	head := fmt.Sprintf("[agent:%s — %s · %s · %s]", snap.ID, snap.DisplayState(), target, prov)
	if body == "" {
		return head
	}
	return head + "\n" + body
}

func worktreeSummary(snap jobs.Snapshot) string {
	if snap.WorktreePath != "" {
		parts := []string{"worktree: " + snap.WorktreePath}
		if snap.WorktreeBranch != "" {
			parts = append(parts, "branch "+snap.WorktreeBranch)
		}
		if snap.WorktreeBase != "" {
			parts = append(parts, "base "+snap.WorktreeBase)
		}
		return strings.Join(parts, " · ")
	}
	if snap.AllowWrite && snap.WorktreeNote != "" {
		return "worktree unavailable: " + snap.WorktreeNote
	}
	return ""
}

func agentResultBody(r jobs.Result) string {
	summary := strings.TrimSpace(r.Summary)
	if summary == "" {
		summary = strings.TrimSpace(r.Error)
	}
	if summary == "" {
		summary = strings.TrimSpace(r.Reason)
	}
	if summary == "" {
		summary = "(no summary)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Background job %s handoff]\n", r.JobID)
	fmt.Fprintf(&b, "Outcome: %s\n", r.State.String())
	if r.ComputerName != "" {
		fmt.Fprintf(&b, "Computer: %s (%s)\n", r.ComputerName, r.WorkingDir)
	}
	fmt.Fprintf(&b, "Summary: %s", summary)
	if r.WorktreePath != "" {
		b.WriteString("\n")
		b.WriteString(resultWorktreeSummary(r))
	}
	if manifest := jobs.ArtifactManifest(r.Artifacts, 10); manifest != "" {
		b.WriteString("\nArtifacts:\n")
		b.WriteString(manifest)
	}
	return b.String()
}

func resultWorktreeSummary(r jobs.Result) string {
	if r.WorktreePath == "" {
		return ""
	}
	parts := []string{"worktree: " + r.WorktreePath}
	if r.WorktreeBranch != "" {
		parts = append(parts, "branch "+r.WorktreeBranch)
	}
	if r.WorktreeBase != "" {
		parts = append(parts, "base "+r.WorktreeBase)
	}
	return strings.Join(parts, " · ")
}

// roundedDuration renders a duration as a short "12s" / "1m03s" string
// for the one-line terminal-job notification. We round to the nearest
// second so output doesn't drift between runs.
func roundedDuration(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := int(d / time.Minute)
	s := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", m, s)
}

func (a *App) handleSpawnCommand(args []string) (tea.Model, tea.Cmd) {
	return a.spawnParsed(ParseSpawnOptions(args))
}

func (a *App) spawnParsed(opts SpawnOptions, err error) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("spawn: background jobs are disabled (no jobs.Manager wired)")
		return a, nil
	}
	if err != nil {
		a.conversation.AppendSystem("spawn: " + err.Error())
		return a, nil
	}
	snap, spawnErr := a.jobs.Spawn(jobs.SpawnRequest{
		Prompt:      opts.Prompt,
		Provider:    opts.Provider,
		Model:       opts.Model,
		Computer:    opts.Computer,
		ParentJobID: "",
		ParentDepth: 0,
		AllowWrite:  opts.AllowWrite,
	})
	if spawnErr != nil {
		a.conversation.AppendSystem("spawn failed: " + a.deps.Config.OutputFilter().Text(spawnErr.Error()))
		return a, nil
	}
	prov := snap.Provider
	if snap.Model != "" {
		if prov != "" {
			prov += "/" + snap.Model
		} else {
			prov = snap.Model
		}
	}
	mode := "read-only"
	if opts.AllowWrite {
		mode = "write · worktree pending"
	}
	target := "local"
	if snap.ComputerName != "" {
		target = snap.ComputerName
	}
	a.conversation.AppendSystem(fmt.Sprintf("[job:%s queued — %s · %s · %s] %s", snap.ID, prov, target, mode, snap.Prompt))
	a.announceJobModelNotices(snap)
	if a.jobAnnounced == nil {
		a.jobAnnounced = map[string]bool{}
	}
	a.jobAnnounced[snap.ID] = true
	// Reflect the new job on the top bar immediately. The Subscribe
	// fanout will do this too, but asynchronously on a goroutine —
	// bumping the counter here is synchronous and matches the user's
	// mental model (they typed the command, they see the counter).
	a.refreshTopBar()
	return a, nil
}

func (a *App) handleJobsCommand(args []string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("jobs: background jobs are disabled (no jobs.Manager wired)")
		return a, nil
	}
	if len(args) == 0 {
		a.conversation.AppendSystem(renderJobsTable(a.jobs.List()))
		return a, nil
	}
	if args[0] == "retry" {
		if len(args) != 1 {
			a.conversation.AppendSystem("usage /jobs retry")
			return a, nil
		}
		saved, failed := a.jobs.RetryUnsaved()
		a.conversation.AppendSystem(fmt.Sprintf("Job record retry · %d saved · %d still unsaved", saved, failed))
		return a, nil
	}
	if args[0] == "resubmit" {
		return a.handleJobsResubmit(args[1:])
	}
	return a.openJobTranscript(args[0], "job")
}

// handleJobsResubmit re-runs a job abandoned by a previous app exit. The
// original is never resumed — it keeps its cancelled state and evidence,
// and a separate job is spawned from its saved prompt.
func (a *App) handleJobsResubmit(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		pending := a.jobs.RecoveredResubmittable()
		if len(pending) == 0 {
			a.conversation.AppendSystem("jobs resubmit: no recovered jobs are waiting to be resubmitted")
			return a, nil
		}
		var b strings.Builder
		b.WriteString("jobs resubmit: usage /jobs resubmit <id>\nrecovered jobs available to re-run:\n")
		for _, s := range pending {
			fmt.Fprintf(&b, "  /jobs resubmit %s — %s\n", s.ID, truncOneLine(s.Prompt, 60))
		}
		b.WriteString("Inspect /jobs <id> before rerunning: previous work may have changed files or external services.\n")
		a.conversation.AppendSystem(strings.TrimRight(b.String(), "\n"))
		return a, nil
	}
	if len(args) != 1 {
		a.conversation.AppendSystem("jobs resubmit: usage /jobs resubmit <id>; exactly one job can be resubmitted at a time")
		return a, nil
	}
	snap, err := a.jobs.Resubmit(args[0])
	if err != nil {
		a.conversation.AppendSystem("jobs resubmit: " + jobResubmitError(err))
		return a, nil
	}
	a.conversation.AppendSystem(fmt.Sprintf(
		"jobs resubmit: started %s as a new run from %s's saved prompt — %s was not resumed and keeps its own record",
		snap.ID, snap.ResubmitOf, snap.ResubmitOf,
	))
	return a, nil
}

func (a *App) handleAgentsCommand(args []string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("agents: background agents are disabled (no jobs.Manager wired)")
		return a, nil
	}
	if len(args) == 0 {
		a.showAgentView()
		return a, nil
	}
	return a.openJobTranscript(args[0], "agent")
}

func (a *App) showAgentView() {
	if a.jobs == nil {
		return
	}
	a.agentDispatchFocused = false
	a.input.Reset()
	a.input.Blur()
	a.agentView.Show(a.jobs.List())
}

func (a *App) handleAgentPeek(id string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("agents: background agents are disabled (no jobs.Manager wired)")
		return a, nil
	}
	snap, ok := a.jobs.Get(id)
	if !ok {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s not found]", id))
		return a, nil
	}
	a.conversation.AppendSystem(formatAgentPeek(snap))
	return a, nil
}

func (a *App) handleAgentCancel(id string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("agents: background agents are disabled (no jobs.Manager wired)")
		return a, nil
	}
	if a.jobs.Cancel(id) {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s — cancellation requested]", id))
	} else {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s not found or already terminal]", id))
	}
	a.refreshTopBar()
	a.agentView.SetJobs(a.jobs.List())
	return a, nil
}

func (a *App) handleAgentInject(id string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("agents: background agents are disabled (no jobs.Manager wired)")
		return a, nil
	}
	snap, ok := a.jobs.Get(id)
	if !ok {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s not found]", id))
		return a, nil
	}
	if !snap.State.IsTerminal() {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s is %s; wait for completion before injecting]", id, snap.State.String()))
		return a, nil
	}
	if a.deps.Sessions == nil {
		a.conversation.AppendSystem("agents: sessions not available")
		return a, nil
	}
	if !a.injectJobResultForAgent(id) {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s result not available]", id))
		return a, nil
	}
	a.agentView.SetJobs(a.jobs.List())
	a.conversation.AppendSystem(fmt.Sprintf("[agent:%s injected into next turn]", id))
	return a, nil
}

func (a *App) handleAgentIgnore(id string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("agents: background agents are disabled (no jobs.Manager wired)")
		return a, nil
	}
	snap, ok := a.jobs.Get(id)
	if !ok {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s not found]", id))
		return a, nil
	}
	if !snap.State.IsTerminal() {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s is %s; wait for completion before ignoring]", id, snap.State.String()))
		return a, nil
	}
	if _, ok := a.jobs.MarkResultIgnored(id); !ok {
		a.conversation.AppendSystem(fmt.Sprintf("[agent:%s result not available]", id))
		return a, nil
	}
	a.agentView.SetJobs(a.jobs.List())
	a.conversation.AppendSystem(fmt.Sprintf("[agent:%s ignored]", id))
	return a, nil
}

func (a *App) handleAgentFollow(id string) (tea.Model, tea.Cmd) {
	// A queued key action can arrive after the list closed or selection changed.
	if a.jobs == nil || !a.agentView.Visible() || a.agentDispatchFocused ||
		a.jobsPanel.Visible() || a.agentView.SelectedID() != id {
		return a, nil
	}
	if snap, msgs, ok := a.jobs.LiveTranscript(id); ok && snap.State == jobs.StateRunning {
		a.jobsPanel.ShowLive(snap, msgs)
	}
	return a, nil
}

func (a *App) refreshJobTranscript(snap jobs.Snapshot) {
	if a.jobs == nil || !a.jobsPanel.Visible() || a.jobsPanel.JobID() != snap.ID {
		return
	}
	// Keep the redacted source even on completion and out-of-order updates.
	// Only an explicit open should ever display the saved job history.
	if a.jobsPanel.Live() {
		if current, msgs, ok := a.jobs.LiveTranscript(snap.ID); ok {
			a.jobsPanel.RefreshJob(current, msgs)
		}
		return
	}
	if msgs, ok := a.jobs.Transcript(snap.ID); ok {
		a.jobsPanel.RefreshJob(snap, msgs)
	}
}

func (a *App) openJobTranscript(id, label string) (tea.Model, tea.Cmd) {
	snap, ok := a.jobs.Get(id)
	if !ok {
		a.conversation.AppendSystem(fmt.Sprintf("[%s:%s not found]", label, id))
		return a, nil
	}
	transcript, _ := a.jobs.Transcript(id)
	// /jobs <id> and /agents <id> open the transcript modal. The
	// underlying component is still jobs-oriented because background
	// agents are represented by jobs.Manager snapshots.
	a.jobsPanel.Show(snap, transcript)
	return a, nil
}

func (a *App) handleTranscriptCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 0 {
		a.conversation.AppendSystem("transcript: unexpected argument " + args[0])
		return a, nil
	}
	if a.deps.Sessions == nil {
		a.conversation.AppendSystem("transcript: sessions not available")
		return a, nil
	}
	cur := a.deps.Sessions.Current()
	if cur == nil {
		a.conversation.AppendSystem("transcript: no current session")
		return a, nil
	}
	title := fmt.Sprintf("[session:%s]", shortID(cur.ID))
	prov := cur.Provider
	if cur.Model != "" {
		if prov != "" {
			prov += "/" + cur.Model
		} else {
			prov = cur.Model
		}
	}
	meta := fmt.Sprintf("%s · %d messages · %s", prov, len(cur.Messages), cost.FormatEstimate(cur.Cost.TotalUSD, cur.Cost.Unpriced))
	a.jobsPanel.ShowSession(title, meta, cur.Messages)
	return a, nil
}

func (a *App) handleCancelCommand(args []string) (tea.Model, tea.Cmd) {
	if a.jobs == nil {
		a.conversation.AppendSystem("cancel: background jobs are disabled (no jobs.Manager wired)")
		return a, nil
	}
	if len(args) == 0 {
		a.conversation.AppendSystem("cancel: missing job id (or 'all')")
		return a, nil
	}
	if len(args) != 1 {
		a.conversation.AppendSystem("usage: /cancel <id|all>")
		return a, nil
	}
	target := args[0]
	if target == "all" {
		n := a.jobs.CancelAll()
		a.conversation.AppendSystem(fmt.Sprintf("[cancellation requested for %d %s]", n, plural(n, "job", "jobs")))
		a.refreshTopBar()
		if a.agentView.Visible() {
			a.agentView.SetJobs(a.jobs.List())
		}
		return a, nil
	}
	if a.jobs.Cancel(target) {
		a.conversation.AppendSystem(fmt.Sprintf("[job:%s — cancellation requested]", target))
	} else {
		a.conversation.AppendSystem(fmt.Sprintf("[job:%s not found or already terminal]", target))
	}
	a.refreshTopBar()
	return a, nil
}

// renderJobsTable returns a monospace ASCII table of snapshots.
// Newest-first; prompt truncated to 50 chars.
func renderJobsTable(snaps []jobs.Snapshot) string {
	if len(snaps) == 0 {
		return "no background jobs"
	}
	// jobs.Manager.List() already sorts newest-first; still, be defensive
	// if a subset is passed in.
	sort.SliceStable(snaps, func(i, j int) bool {
		return snaps[i].CreatedAt.After(snaps[j].CreatedAt)
	})
	var b strings.Builder
	b.WriteString("ID       STATE      TARGET       ROOT      PROV/MODEL              AGE    TOK(IN/OUT)  PROMPT\n")
	now := time.Now()
	for _, s := range snaps {
		prov := s.Provider
		if s.Model != "" {
			if prov != "" {
				prov += "/" + s.Model
			} else {
				prov = s.Model
			}
		}
		age := roundedDuration(now.Sub(s.CreatedAt))
		tok := fmt.Sprintf("%d/%d", s.Tokens.Input, s.Tokens.Output)
		// truncOneLine, not a byte slice: a prompt is arbitrary user text, so
		// it can carry multi-byte runes (which byte slicing would cut in half)
		// and newlines (which would break the row out of the table).
		prompt := truncOneLine(s.Prompt, 50)
		rootMode := "main"
		if s.WorktreePath != "" {
			rootMode = "worktree"
		} else if s.AllowWrite {
			if s.State.IsTerminal() {
				// Abandoned counts as failed here, not "none". "none" claims
				// the root was released cleanly, and an unconfirmed outcome is
				// exactly the case where that claim cannot be made.
				switch s.State {
				case jobs.StateFailed, jobs.StateAbandoned:
					rootMode = "failed"
				default:
					rootMode = "none"
				}
			} else {
				rootMode = "pending"
			}
		}
		target := "local"
		if s.ComputerName != "" {
			target = s.ComputerName
		}
		fmt.Fprintf(&b, "%-8s %-10s %-12s %-9s %-23s %-6s %-12s %s\n",
			s.ID, trunc(s.DisplayState(), 10), trunc(target, 12), trunc(rootMode, 9), trunc(prov, 23), age, trunc(tok, 12), prompt)
		if s.Unsaved {
			b.WriteString("      UNSAVED · /jobs retry\n")
		}
		if wt := worktreeSummary(s); wt != "" {
			fmt.Fprintf(&b, "      %s\n", wt)
		}
		if digest := jobs.ArtifactDigest(s.Artifacts); digest != "" {
			fmt.Fprintf(&b, "      artifacts: %s\n", digest)
		}
		if line := reconcileSummary(s); line != "" {
			fmt.Fprintf(&b, "      %s\n", line)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// reconcileSummary describes a job's abandoned/resubmitted lineage. It is
// deliberately explicit that nothing resumed: the previous process exited
// and the work was never continued, only re-run as a separate job.
func reconcileSummary(s jobs.Snapshot) string {
	recoveredState := "abandoned at previous app exit"
	if s.State == jobs.StateCancelled {
		recoveredState = "cancelled before starting at previous app exit"
	}
	switch {
	case s.ResubmitOf != "":
		return fmt.Sprintf("resubmitted from recovered job %s (new run, not a resumption)", s.ResubmitOf)
	case s.Recovered && s.ResubmittedAs != "":
		return fmt.Sprintf("%s; resubmitted as %s", recoveredState, s.ResubmittedAs)
	case s.Recovered:
		if s.Prompt == "" {
			return recoveredState + "; no saved prompt to resubmit; inspect /jobs " + s.ID
		}
		if len(s.Prompt) > jobs.MaxResubmitPromptBytes {
			return recoveredState + "; saved prompt is too large to resubmit; inspect /jobs " + s.ID + " and start a new job manually"
		}
		return fmt.Sprintf("%s; inspect /jobs %s before /jobs resubmit %s starts a new run", recoveredState, s.ID, s.ID)
	}
	return ""
}
