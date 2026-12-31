package app

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/workflow"
)

// handleWorkflowCommand dispatches /workflows (alias /workflow):
//
//	/workflows                 open the live run view
//	/workflows list            list saved specs and active runs
//	/workflows validate <name> validate a spec without executing it
//	/workflows run [--computer <name>] <name>  start a workflow by name
//	/workflows confirm <id> <stage-number>     authorize one pending stage
//	/workflows recover <id> <code>             authorize one offered retry
//	/workflows stop [id|all]   cancel a run (or every run)
//	/workflows <id>            open the view focused on a run
func (a *App) handleWorkflowCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 0 && strings.EqualFold(args[0], "validate") {
		return a.handleWorkflowValidate(args[1:])
	}
	if a.workflow == nil {
		a.conversation.AppendSystem("workflows: engine is disabled (no workflow.Engine wired)")
		return a, nil
	}

	if len(args) == 0 {
		a.workflowView.Show(a.workflow.List())
		return a, nil
	}

	switch strings.ToLower(args[0]) {
	case "discover":
		return a.discoverWorkflows()
	case "receipt":
		if len(args) != 2 {
			a.conversation.AppendSystem("usage /workflows receipt <id>")
			return a, nil
		}
		run, found := a.workflow.Get(args[1])
		if !found {
			a.conversation.AppendSystem("Workflow run not found.")
			return a, nil
		}
		a.conversation.AppendSystem(a.deps.Config.OutputFilter().Text(formatWorkflowReceipt(run)))
		return a, nil
	case "list", "ls":
		return a.handleWorkflowList()
	case "run", "start":
		return a.handleWorkflowRun(args[1:])
	case "confirm", "recover":
		return a.handleWorkflowApproval(strings.ToLower(args[0]), args[1:])
	case "stop", "cancel":
		return a.handleWorkflowStop(args[1:])
	default:
		// Treat a bare argument as a run id to open in the view.
		return a.handleWorkflowOpen(args[0])
	}
}

func (a *App) handleWorkflowValidate(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		a.conversation.AppendSystem("workflows validate: missing name")
		return a, nil
	}
	wf, err := a.workflowLoader.Load(args[0])
	if err != nil {
		a.conversation.AppendSystem("workflows validate: " + err.Error())
		return a, nil
	}
	steps := 0
	verified := 0
	retries := 0
	for _, phase := range wf.Phases {
		for _, step := range phase.Steps {
			steps++
			if step.Verify != nil {
				verified++
				retries += step.Retry.Max
			}
		}
	}
	a.conversation.AppendSystem(fmt.Sprintf(
		"workflows validate: %s is valid (schema v%d, %d phases, %d steps, %d verified, %d unverified, retry cap %d)",
		wf.Name, wf.SchemaVersion, len(wf.Phases), steps, verified, steps-verified, retries,
	))
	if len(wf.Stages) > 0 {
		a.conversation.AppendSystem(a.workflowPreview(wf))
	}
	return a, nil
}

func (a *App) handleWorkflowList() (tea.Model, tea.Cmd) {
	var b strings.Builder
	b.WriteString("workflows:")

	specs := a.workflowLoader.List()
	if len(specs) == 0 {
		b.WriteString("\n  (no saved workflows)")
	} else {
		b.WriteString("\n  saved: " + strings.Join(specs, ", "))
	}

	runs := a.workflow.List()
	if len(runs) == 0 {
		b.WriteString("\n  no runs yet — /workflows run <name>")
	} else {
		b.WriteString("\n  runs:")
		for _, r := range runs {
			b.WriteString(fmt.Sprintf("\n    %s  %-14s %-10s target=%s", r.ID, r.Workflow, r.State, workflowRunTarget(r)))
			if strings.TrimSpace(r.Err) != "" {
				b.WriteString(" — " + firstLine(r.Err))
			}
			if r.Confirmation != nil {
				b.WriteString("\n" + a.workflowDecision(r))
			}
		}
	}
	a.conversation.AppendSystem(b.String())
	return a, nil
}

func (a *App) handleWorkflowRun(args []string) (tea.Model, tea.Cmd) {
	name, opts, inputArgs, parseErr := parseWorkflowRunArgs(args)
	if parseErr != nil {
		a.conversation.AppendSystem("workflows run: " + parseErr.Error())
		return a, nil
	}
	if name == "" {
		names := a.workflowLoader.List()
		a.conversation.AppendSystem("workflows run: missing name. available: " + strings.Join(names, ", "))
		return a, nil
	}
	if strings.HasPrefix(name, "remote/") && (!a.deps.RemoteWorkspace || opts.Computer != "") {
		a.conversation.AppendSystem("Remote project workflows run only on their originating SSH workspace.")
		return a, nil
	}
	wf, err := a.workflowLoader.Load(name)
	if err != nil {
		a.conversation.AppendSystem("workflows run: " + err.Error())
		return a, nil
	}

	// Overlay key=value overrides; quote multiword values, e.g.
	// /workflows run review target="the staged diff".
	overrides := parseInputOverrides(inputArgs)
	if len(overrides) > 0 {
		if wf.Inputs == nil {
			wf.Inputs = map[string]string{}
		}
		for k, v := range overrides {
			wf.Inputs[k] = v
		}
	}

	if wf.IsBuiltinReview() {
		_, explicit := overrides["target"]
		return a.runBuiltinReview(wf, opts, explicit)
	}
	return a.startWorkflow(wf, opts)
}

func (a *App) startWorkflow(wf workflow.Workflow, opts workflow.RunOptions) (tea.Model, tea.Cmd) {
	if len(wf.Stages) > 0 {
		session := a.deps.Sessions.Current()
		if session == nil {
			a.conversation.AppendSystem("workflows run: a pipeline needs an active chat")
			return a, nil
		}
		opts.SessionID = session.ID
	}
	run, err := a.workflow.StartWithOptions(context.Background(), wf, opts)
	if err != nil {
		a.conversation.AppendSystem("workflows run: " + err.Error())
		return a, nil
	}
	target := "active workspace"
	if opts.Computer != "" {
		target = opts.Computer
	}
	if len(wf.Stages) > 0 {
		snap, _ := a.workflow.Get(run.ID)
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s preview · %q]\n%s\n%s",
			run.ID, wf.Name, a.workflowPreview(wf), a.workflowDecision(snap)))
		return a, nil
	}
	a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s started — %s · target %s] %s", run.ID, wf.Name, target, workflowShape(wf)))
	a.workflowView.ShowFocused(a.workflow.List(), run.ID)
	return a, nil
}

func (a *App) workflowPreview(wf workflow.Workflow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d stages · each requires confirmation · job permissions still apply", len(wf.Stages))
	if len(wf.Inputs) != 0 {
		fmt.Fprintf(&b, "\nInputs %q", wf.Inputs)
	}
	pi := 0
	for i, stage := range wf.Stages {
		fmt.Fprintf(&b, "\nStage %d %q", i+1, stage.Name)
		for range stage.Phases {
			phase := wf.Phases[pi]
			pi++
			for _, step := range phase.Steps {
				mode, access := "single", "read-only"
				if step.Mode == workflow.StepParallel {
					mode = fmt.Sprintf("parallel ×%d %q", len(step.FanOut), step.FanOut)
				}
				if step.Agent.AllowWrite {
					access = "write · isolated worktree"
				} else if step.ReadWorktreeOf != "" {
					access = fmt.Sprintf("read-only · worktree from %q", step.ReadWorktreeOf)
				}
				fmt.Fprintf(&b, "\n  %q / %q · %s · %s · %q/%q · %q", phase.Name, step.Name, access, mode,
					cmp.Or(step.Agent.Provider, "default"), cmp.Or(step.Agent.Model, "default"), step.Agent.Prompt)
				if step.Agent.SystemPrompt != "" {
					fmt.Fprintf(&b, " · system %q", step.Agent.SystemPrompt)
				}
				if v := step.Verify; v != nil {
					fmt.Fprintf(&b, "\n    read-only verifier receives evidence · %q/%q · %q · retry cap %d",
						v.Provider, v.Model, v.Prompt, step.Retry.Max)
					if v.SystemPrompt != "" {
						fmt.Fprintf(&b, " · system %q", v.SystemPrompt)
					}
				} else {
					b.WriteString(" · unverified")
				}
			}
		}
	}
	return a.deps.Config.OutputFilter().Text(b.String())
}

func (a *App) workflowDecision(run workflow.RunSnapshot) string {
	c := run.Confirmation
	if c == nil {
		return ""
	}
	if cur := a.deps.Sessions.Current(); cur == nil || cur.ID != run.SessionID {
		return "Return to the originating chat to confirm this pipeline."
	}
	stage := run.Stages[c.Stage-1]
	target := cmp.Or(run.TargetLabel(), "active workspace")
	if run.WorkingDir != "" {
		target += " " + run.WorkingDir
	}
	what := fmt.Sprintf("Stage %d %q · target %q", c.Stage, stage.Name, target)
	cmd := fmt.Sprintf("/workflows confirm %s %d", run.ID, c.Stage)
	if c.RecoveryCode != "" {
		action := "retry read-only work and verify"
		if c.VerifierOnly {
			action = "retry only the read-only verifier on existing work"
		}
		what += fmt.Sprintf(" · step %q failed (%q) · %s · attempt %d/%d",
			c.Step, firstLine(c.Reason), action, c.Attempt, c.MaxAttempts)
		cmd = fmt.Sprintf("/workflows recover %s %s", run.ID, c.RecoveryCode)
	} else if stage.WriteJobs > 0 {
		what += fmt.Sprintf(" · %d write-enabled job(s)", stage.WriteJobs)
	} else {
		what += " · read-only"
	}
	return fmt.Sprintf("%s · confirm by %s with %s or /workflows stop %s",
		a.deps.Config.OutputFilter().Text(what), c.Expires.Local().Format("15:04:05"), cmd, run.ID)
}

func (a *App) handleWorkflowApproval(action string, args []string) (tea.Model, tea.Cmd) {
	if len(args) != 2 {
		a.conversation.AppendSystem("workflows: use /workflows confirm <id> <stage-number> or /workflows recover <id> <code>")
		return a, nil
	}
	run, ok := a.workflow.Get(args[0])
	cur := a.deps.Sessions.Current()
	if !ok || run.Confirmation == nil || cur == nil || run.SessionID != cur.ID {
		a.conversation.AppendSystem("workflows: no pending confirmation for that run in this chat")
		return a, nil
	}
	var err error
	if action == "confirm" {
		stage, parseErr := strconv.Atoi(args[1])
		if parseErr != nil {
			a.conversation.AppendSystem("workflows confirm: expected a stage number")
			return a, nil
		}
		err = a.workflow.Confirm(run.ID, stage)
	} else {
		err = a.workflow.Recover(run.ID, args[1])
	}
	if err != nil {
		a.conversation.AppendSystem("workflows: " + err.Error())
	} else {
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s · stage %d confirmed · /workflows %s to inspect]", run.ID, run.Confirmation.Stage, run.ID))
	}
	return a, nil
}

func (a *App) handleWorkflowStop(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 || strings.EqualFold(args[0], "all") {
		n := a.workflow.CancelAll()
		a.conversation.AppendSystem(fmt.Sprintf("workflows stop: cancellation requested for %d run(s)", n))
		if a.workflowView.Visible() {
			a.workflowView.SetRuns(a.workflow.List())
		}
		return a, nil
	}
	id := args[0]
	if a.workflow.Cancel(id) {
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s — cancellation requested]", id))
	} else {
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s not found or already terminal]", id))
	}
	if a.workflowView.Visible() {
		a.workflowView.SetRuns(a.workflow.List())
	}
	return a, nil
}

func (a *App) handleWorkflowOpen(id string) (tea.Model, tea.Cmd) {
	if _, ok := a.workflow.Get(id); !ok {
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s not found]", id))
		return a, nil
	}
	a.workflowView.ShowFocused(a.workflow.List(), id)
	return a, nil
}

func (a *App) handleWorkflowCancel(id string) (tea.Model, tea.Cmd) {
	if a.workflow == nil {
		return a, nil
	}
	if a.workflow.Cancel(id) {
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s — cancellation requested]", id))
	}
	if a.workflowView.Visible() {
		a.workflowView.SetRuns(a.workflow.List())
	}
	return a, nil
}

// handleWorkflowUpdate reacts to a run state change delivered off-thread. On a
// terminal transition it appends a one-line system message summarising the run.
func (a *App) handleWorkflowUpdate(run workflow.RunSnapshot) (tea.Model, tea.Cmd) {
	// The first stage preview is synchronous with /workflows run. Subsequent
	// requests arrive asynchronously and may already have been consumed.
	if c := run.Confirmation; c != nil && (c.Stage > 1 || c.RecoveryCode != "") {
		if current, ok := a.workflow.Get(run.ID); ok && current.Confirmation != nil && *current.Confirmation == *c {
			a.conversation.AppendSystem(a.workflowDecision(run))
		}
	}
	if !run.State.IsTerminal() {
		return a, nil
	}
	if a.workflowTerminalSeen == nil {
		a.workflowTerminalSeen = map[string]bool{}
	}
	if a.workflowTerminalSeen[run.ID] {
		return a, nil
	}
	a.workflowTerminalSeen[run.ID] = true
	if ids := run.TruncatedReviewJobIDs; len(ids) > 0 {
		a.conversation.AppendSystem("Review evidence truncated for " + strings.Join(ids, ", ") + ". Use /jobs <id> to read the full replies.")
	}
	if src, ok := a.reviewRuns[run.ID]; ok {
		if src != nil {
			a.showRepositoryReceipt(run, src)
		}
		delete(a.reviewRuns, run.ID)
		if run.State == workflow.RunCompleted {
			a.showReviewResult(run)
			return a, nil
		}
	}

	switch run.State {
	case workflow.RunCompleted:
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s — %s completed]", run.ID, run.Workflow))
	case workflow.RunFailed:
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s — %s failed: %s]", run.ID, run.Workflow, firstLine(run.Err)))
	case workflow.RunCancelled:
		detail := ""
		if len(run.UnconfirmedJobIDs) > 0 {
			detail = " · " + firstLine(run.Err)
		}
		a.conversation.AppendSystem(fmt.Sprintf("[workflow:%s — %s cancelled%s]", run.ID, run.Workflow, detail))
	}
	return a, nil
}

// parseInputOverrides parses key=value tokens. Quoted values split by the
// slash parser are reassembled until the closing quote.
func parseInputOverrides(args []string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		k, v, ok := strings.Cut(args[i], "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		if len(v) > 0 && (v[0] == '\'' || v[0] == '"') {
			quote := v[0]
			v = v[1:]
			for !strings.HasSuffix(v, string(quote)) && i+1 < len(args) {
				i++
				v += " " + args[i]
			}
			v = strings.TrimSuffix(v, string(quote))
		}
		out[k] = strings.TrimSpace(v)
	}
	return out
}

// parseWorkflowRunArgs keeps placement flags separate from workflow inputs.
// Flags precede the workflow name so existing `run <name> key=value` syntax
// remains byte-for-byte compatible and a workflow input cannot accidentally
// consume a placement option.
func parseWorkflowRunArgs(args []string) (string, workflow.RunOptions, []string, error) {
	var opts workflow.RunOptions
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "--") {
		switch args[i] {
		case "--computer":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				return "", opts, nil, fmt.Errorf("--computer requires a value")
			}
			opts.Computer = strings.TrimSpace(args[i+1])
			i += 2
		default:
			return "", opts, nil, fmt.Errorf("unknown flag %s", args[i])
		}
	}
	if i >= len(args) {
		return "", opts, nil, nil
	}
	name := args[i]
	inputArgs := args[i+1:]
	for _, arg := range inputArgs {
		if strings.HasPrefix(arg, "--") {
			return "", opts, nil, fmt.Errorf("placement flags must precede the workflow name")
		}
	}
	return name, opts, inputArgs, nil
}

func workflowRunTarget(run workflow.RunSnapshot) string {
	if label := run.TargetLabel(); label != "" {
		return label
	}
	if run.WorkingDir != "" {
		return "local"
	}
	return "default"
}

// workflowShape renders a compact phase/step outline for the start message.
func workflowShape(wf workflow.Workflow) string {
	parts := make([]string, 0, len(wf.Phases))
	for _, ph := range wf.Phases {
		steps := make([]string, 0, len(ph.Steps))
		for _, st := range ph.Steps {
			if st.Mode == workflow.StepParallel {
				steps = append(steps, fmt.Sprintf("%s×%d", st.Name, len(st.FanOut)))
			} else {
				steps = append(steps, st.Name)
			}
		}
		parts = append(parts, ph.Name+"("+strings.Join(steps, ",")+")")
	}
	return strings.Join(parts, " → ")
}

// firstLine keeps multi-line text out of a single-row table.
//
// Splits on CR as well as LF: a skill or command file authored on Windows
// carries CRLF, and stopping only at the LF leaves a stray CR that the
// terminal renders as a carriage return -- the rest of the row overwrites
// itself from column zero.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

func formatWorkflowReceipt(run workflow.RunSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Workflow %s · %q · %s\nWorkspace %q", run.ID, run.Workflow, run.State, workflowRunTarget(run))
	if run.ComputerID != "" {
		fmt.Fprintf(&b, " (%q)", run.ComputerID)
	}
	fmt.Fprintf(&b, " · %q", run.WorkingDir)
	if run.FirstFailure != "" {
		fmt.Fprintf(&b, "\nFirst failure · %s", truncOneLine(run.FirstFailure, 400))
	}
	if run.Err != "" && !strings.Contains(run.FirstFailure, run.Err) {
		fmt.Fprintf(&b, "\nOutcome · %s", truncOneLine(run.Err, 400))
	}
	if len(run.UnconfirmedJobIDs) > 0 {
		fmt.Fprintf(&b, "\nUnconfirmed at deadline · %s", strings.Join(run.UnconfirmedJobIDs, ", "))
	}
	var stops []string
	for _, job := range run.JobReceipts {
		if job.Stopping {
			stops = append(stops, job.JobID)
		}
	}
	fmt.Fprintf(&b, "\nStill stopping · %s", cmp.Or(strings.Join(stops, ", "), "none"))
	for _, job := range run.JobReceipts {
		fmt.Fprintf(&b, "\n  %s · %s", job.JobID, job.State)
		if job.ParentID != "" {
			fmt.Fprintf(&b, " · parent %s", job.ParentID)
		}
		if job.State.IsTerminal() {
			if job.DeliveredTo != "" {
				fmt.Fprintf(&b, " · delivered to %s", job.DeliveredTo)
			} else {
				fmt.Fprintf(&b, " · result %s", job.Status.String())
			}
		}
		if job.Unsaved {
			b.WriteString(" · UNSAVED")
		}
	}
	return terminaltext.Clean(b.String())
}
