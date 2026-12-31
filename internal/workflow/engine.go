package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
)

// DefaultWorkflowMaxAgents bounds how many agents a single run may spawn. It
// guards against a run consuming the whole jobs.Manager MaxTotal budget. A run
// that would exceed it fails with a clear error before spawning.
const DefaultWorkflowMaxAgents = 16

// defaultJobWaitTimeout bounds normal execution after all agents have spawned.
const defaultJobWaitTimeout = 30 * time.Minute

// terminalDrainTimeout is shared by all children once cancellation starts.
const terminalDrainTimeout = 5 * time.Second

// Engine orchestrates workflow runs over a jobs.Manager. It owns no
// agent-execution machinery: every agent is spawned as an ordinary background
// job and joined via WaitForJob.
type Engine struct {
	jobs *jobs.Manager

	mu    sync.Mutex
	runs  map[string]*Run
	order []string // run ids, oldest-first
	subs  []func(RunUpdate)

	maxAgents   int
	tokenBudget int
	waitTimeout time.Duration
}

// NewEngine constructs an Engine bound to the given jobs.Manager.
func NewEngine(m *jobs.Manager) *Engine {
	return &Engine{
		jobs:        m,
		runs:        map[string]*Run{},
		maxAgents:   DefaultWorkflowMaxAgents,
		waitTimeout: defaultJobWaitTimeout,
	}
}

// SetTokenBudget sets an aggregate input+output boundary budget per workflow
// run. Zero disables the budget. A concurrently running fan-out step may
// finish above the boundary; no later step is spawned after the boundary is
// observed.
func (e *Engine) SetTokenBudget(n int) {
	if n < 0 {
		n = 0
	}
	e.mu.Lock()
	e.tokenBudget = n
	e.mu.Unlock()
}

// SetMaxAgents overrides the per-run agent cap. Values <= 0 are ignored.
func (e *Engine) SetMaxAgents(n int) {
	if n <= 0 {
		return
	}
	e.mu.Lock()
	e.maxAgents = n
	e.mu.Unlock()
}

// Subscribe registers a callback fired on every run state change. Callbacks
// run on their own goroutine so a slow subscriber cannot block the driver.
func (e *Engine) Subscribe(fn func(RunUpdate)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.subs = append(e.subs, fn)
	e.mu.Unlock()
}

// Run is the live, mutable state of a workflow run. It is returned from Start
// for callers that want the id; UI code should consume RunSnapshot instead.
type Run struct {
	ID         string
	Workflow   string
	StartedAt  time.Time
	FinishedAt time.Time
	Computer   string // requested selector; empty inherits manager default

	mu           sync.Mutex
	workspace    jobs.Workspace // fixed before the first preview or dispatch
	sessionID    string
	state        RunState
	err          error
	phases       []PhaseResult
	stages       []StageSnapshot
	stage        int // one-based, zero for a phase-only run
	confirmation *Confirmation
	approved     chan struct{}
	cancel       context.CancelFunc
	cancelled    bool
	group        *jobs.WorkflowGroup

	truncatedReviewJobIDs []string
}

// Start validates wf, registers a new run, and launches its driver goroutine
// against the jobs.Manager's default workspace. It remains the compatibility
// entry point for callers that do not need explicit placement.
func (e *Engine) Start(ctx context.Context, wf Workflow) (*Run, error) {
	return e.StartWithOptions(ctx, wf, RunOptions{})
}

// StartWithOptions binds the target before publishing the run. Each spawn
// checks the current registration against the same binding.
func (e *Engine) StartWithOptions(ctx context.Context, wf Workflow, opts RunOptions) (*Run, error) {
	if e.jobs == nil {
		return nil, fmt.Errorf("workflow: no jobs manager configured")
	}
	if err := validate(wf); err != nil {
		return nil, err
	}
	computer := strings.TrimSpace(opts.Computer)
	workspace, spawnErr := e.jobs.BindWorkspace(computer)
	if spawnErr != nil {
		return nil, fmt.Errorf("workflow: %w", spawnErr)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	driverCtx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	group := e.jobs.NewWorkflowGroup(driverCtx, e.maxAgents, e.tokenBudget)
	e.mu.Unlock()

	run := &Run{
		ID:        newRunID(),
		sessionID: opts.SessionID,
		Workflow:  wf.Name,
		Computer:  computer,
		workspace: workspace,
		StartedAt: time.Now().UTC(),
		state:     RunPending,
		cancel:    cancel,
		group:     group,
	}
	if len(wf.Stages) > 0 {
		wf = freezePipeline(wf)
		pi := 0
		for _, stage := range wf.Stages {
			snap := StageSnapshot{Name: stage.Name, FirstPhase: pi}
			for range stage.Phases {
				for _, step := range wf.Phases[pi].Steps {
					if step.Agent.AllowWrite {
						snap.WriteJobs += workAgents(step)
					}
				}
				pi++
			}
			run.stages = append(run.stages, snap)
		}
		run.requestConfirmation(Confirmation{Stage: 1})
	}
	// Pre-build the phase/step skeleton so snapshots have structure before
	// any agent has been spawned.
	for _, ph := range wf.Phases {
		pr := PhaseResult{Name: ph.Name}
		for _, st := range ph.Steps {
			verification := VerificationUnverified
			if st.Verify != nil {
				verification = VerificationPending
			}
			pr.Steps = append(pr.Steps, StepResult{
				Step: st.Name, Mode: normalizeMode(st.Mode), Verification: verification,
			})
		}
		run.phases = append(run.phases, pr)
	}

	e.mu.Lock()
	e.runs[run.ID] = run
	e.order = append(e.order, run.ID)
	e.mu.Unlock()

	e.emit(run)
	go func() {
		defer cancel()
		e.drive(driverCtx, run, wf)
	}()
	return run, nil
}

// drive executes the workflow: phases sequentially, steps within a phase
// sequentially, and each step's agents per its mode. It fails fast on the
// first step error unless the phase is marked ContinueOnError.
func (e *Engine) drive(ctx context.Context, run *Run, wf Workflow) {
	if len(run.stages) == 0 {
		run.setState(RunRunning)
		e.emit(run)
	}

	steps := map[string]string{}            // bound step summaries for templating
	trees := map[string]verifierWorkspace{} // successful writers in this run only
	var firstErr error                      // first step error seen (fail-fast trigger and run error)

outer:
	for pi, ph := range wf.Phases {
		if len(run.stages) != 0 && pi == run.stages[run.stage-1].FirstPhase {
			if pi > 0 {
				if firstErr = run.group.BudgetError(); firstErr != nil {
					break
				}
				if run.group.RemainingAgents() == 0 {
					firstErr = fmt.Errorf("workflow agent cap reached before stage %d", run.stage)
					break
				}
				run.requestConfirmation(Confirmation{Stage: run.stage})
				e.emit(run)
			}
			if firstErr = e.waitForConfirmation(ctx, run); firstErr != nil {
				break
			}
		}
		for si, st := range ph.Steps {
			if err := run.group.BudgetError(); err != nil {
				// Guarded like the ctx.Err() check below it. In a
				// ContinueOnError phase firstErr may already hold the failure
				// the user actually needs to see; overwriting it reports
				// "token budget exhausted" for a run that really broke for
				// another reason two steps earlier.
				if firstErr == nil {
					firstErr = err
				}
				break outer
			}
			if err := ctx.Err(); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				break outer
			}
			sr := e.runStep(ctx, run, pi, si, st, wf.Inputs, steps, trees[st.ReadWorktreeOf])
			if sr.Err == nil && st.Agent.AllowWrite && normalizeMode(st.Mode) == StepSingle {
				trees[st.BindKey()] = workspaceForVerifier(sr.Agents)
			}

			// Only the bundled synthesis gets more than display summaries.
			// A TOML workflow can use the same name and bindings.
			if wf.IsBuiltinReview() && st.Mode == StepParallel && sr.Err == nil {
				evidence, truncated := reviewEvidenceOf(run.group, st.FanOut, sr.Agents)
				steps[st.BindKey()] = evidence
				run.mu.Lock()
				run.truncatedReviewJobIDs = truncated
				run.mu.Unlock()
			} else {
				steps[st.BindKey()] = summariesOf(sr)
			}

			if sr.Err != nil {
				_, unconfirmed := errors.AsType[*unconfirmedExitError](sr.Err)
				if firstErr == nil {
					firstErr = sr.Err
				} else if unconfirmed {
					firstErr = fmt.Errorf("%w · earlier failure: %v", sr.Err, firstErr)
				}
				// Never continue with a lost workspace or a job that may still be live.
				if !ph.ContinueOnError || unconfirmed || workspaceFailure(sr.Err) {
					break outer
				}
			}
		}
		if run.stage < len(run.stages) && run.stages[run.stage].FirstPhase == pi+1 {
			run.mu.Lock()
			run.stage++
			run.mu.Unlock()
		}
	}

	// Determine final state.
	run.mu.Lock()
	cancelled := run.cancelled
	run.mu.Unlock()

	switch {
	case cancelled || ctx.Err() != nil:
		run.finish(RunCancelled, firstErr)
	case firstErr != nil:
		run.finish(RunFailed, firstErr)
	default:
		run.finish(RunCompleted, nil)
	}
	e.emit(run)
}

func workflowTokens(run *Run) int {
	total, _ := run.group.Usage()
	return total
}

// runStep executes a single step and records its result into the run at
// [pi][si], emitting a snapshot as spawns land and after the join.
func (e *Engine) runStep(
	ctx context.Context,
	run *Run,
	pi, si int,
	st Step,
	inputs, steps map[string]string,
	shared verifierWorkspace,
) StepResult {
	mode := normalizeMode(st.Mode)
	verification := VerificationUnverified
	if st.Verify != nil {
		verification = VerificationPending
	}
	sr := StepResult{Step: st.Name, Mode: mode, Verification: verification}
	publish := func() { e.publishStep(run, pi, si, sr) }
	if st.ReadWorktreeOf != "" && shared.WorktreeJobID == "" {
		sr.Err = fmt.Errorf("step %q: no successful worktree for %q", st.Name, st.ReadWorktreeOf)
		publish()
		return sr
	}

	maxAttempts := st.Retry.Max + 1
	lastVerifyReason := ""
	staged := len(run.stages) != 0
	verifierOnly := false
	for attemptNumber := 1; attemptNumber <= maxAttempts; attemptNumber++ {
		if err := run.group.BudgetError(); err != nil {
			sr.Err = err
			if st.Verify != nil {
				sr.Verification = VerificationFailed
				sr.VerifyReason = err.Error()
			}
			publish()
			return sr
		}

		progress := func(current AttemptResult) {
			preview := cloneStepResult(sr)
			preview.Attempts = append(preview.Attempts, cloneAttemptResult(current))
			preview.Agents = append([]jobs.Result(nil), current.Agents...)
			preview.JobIDs = append([]string(nil), current.JobIDs...)
			e.publishStep(run, pi, si, preview)
		}
		// A verifier recovery reuses the original worktree and evidence.
		// Its own attempt contains only the new verifier's usage and job.
		attempt := AttemptResult{Number: attemptNumber}
		if !verifierOnly {
			attempt = e.runWorkAttempt(
				ctx, run, st, inputs, steps, shared, attemptNumber, lastVerifyReason,
				progress,
			)
			sr.Agents = append([]jobs.Result(nil), attempt.Agents...)
			sr.JobIDs = append([]string(nil), attempt.JobIDs...)
		}
		sr.Attempts = append(sr.Attempts, attempt)
		if attempt.Err != nil {
			sr.Err = attempt.Err
			if st.Verify != nil {
				sr.Verification = VerificationFailed
				sr.VerifyReason = "work attempt failed before verification: " + attempt.Err.Error()
			}
			publish()
			if staged && attemptNumber < maxAttempts && recoverableReadFailure(st, attempt) {
				sr.Err = e.waitForRecovery(ctx, run, st, attemptNumber+1, sr.VerifyReason, false)
				if sr.Err == nil {
					sr.Verification = VerificationPending
					lastVerifyReason = ""
					continue
				}
				publish()
			}
			return sr
		}

		if st.Verify == nil {
			sr.Verification = VerificationUnverified
			publish()
			return sr
		}

		// Work usage is now known. Refuse to launch a verifier when the work
		// attempt already exhausted the approved aggregate budget.
		if err := run.group.BudgetError(); err != nil {
			sr.Err = err
			sr.Verification = VerificationFailed
			sr.VerifyReason = err.Error()
			publish()
			return sr
		}

		workEvidence := verifierEvidenceOf(sr.Agents)
		if strings.TrimSpace(workEvidence) == "" {
			workEvidence = "(the work agents returned no evidence)"
		}
		workspace := shared
		if workspace.WorktreeJobID == "" {
			workspace = workspaceForVerifier(sr.Agents)
		}
		verifierResult, verifierID, verifierErr := e.runVerifier(
			ctx, run, st, inputs, steps, workEvidence, workspace, attemptNumber,
			func(id string) {
				sr.Attempts[len(sr.Attempts)-1].VerifierJobID = id
				publish()
			},
		)
		current := &sr.Attempts[len(sr.Attempts)-1]
		current.VerifierJobID = verifierID
		if verifierResult.JobID != "" {
			resultCopy := verifierResult
			current.Verifier = &resultCopy
		}

		verdict := VerificationFailed
		reason := ""
		inconclusive := verifierErr != nil
		if verifierErr != nil {
			reason = verifierErr.Error()
		} else {
			verdictText := e.verifierOutput(verifierResult)
			parsed, parsedReason, parseErr := ParseVerdict(st.Verify.PassContract, verdictText)
			verdict = parsed
			reason = parsedReason
			if parseErr != nil {
				inconclusive = true
				reason = parseErr.Error()
			}
		}
		// A cancelled verifier produced no verdict. Preserve the typed cause,
		// including any unconfirmed exits, without offering another attempt.
		if errors.Is(verifierErr, context.Canceled) {
			current.Err = verifierErr
			sr.Err = verifierErr
			publish()
			return sr
		}
		current.Verdict = verdict
		current.Reason = reason
		sr.Verification = verdict
		sr.VerifyReason = reason
		// Never replay work while a verifier may still be running.
		_, unconfirmed := errors.AsType[*unconfirmedExitError](verifierErr)
		if unconfirmed || workspaceFailure(verifierErr) {
			sr.Err = verifierErr
			publish()
			return sr
		}
		publish()
		if _, usageErr := run.group.Usage(); usageErr != nil {
			sr.Err = fmt.Errorf("step %q: verifier: %w", st.Name, usageErr)
			publish()
			return sr
		}
		if verdict == VerificationPassed {
			return sr
		}
		lastVerifyReason = firstNonEmpty(reason, "verifier returned fail")
		if attemptNumber < maxAttempts && staged {
			// Never turn an explicit rejection into a re-vote on unchanged
			// work. A revised attempt is only safe for read-only agents.
			verifierOnly = inconclusive
			if (!inconclusive && st.Agent.AllowWrite) || (verifierErr != nil && verifierResult.State != jobs.StateFailed) {
				sr.Err = fmt.Errorf("step %q: verification failed: %s", st.Name, lastVerifyReason)
				publish()
				return sr
			}
			if err := e.waitForRecovery(ctx, run, st, attemptNumber+1, lastVerifyReason, verifierOnly); err != nil {
				sr.Err = err
				publish()
				return sr
			}
		}
		if attemptNumber < maxAttempts {
			sr.Verification = VerificationPending
			sr.VerifyReason = fmt.Sprintf("attempt %d failed verification: %s; retrying", attemptNumber, lastVerifyReason)
			publish()
			continue
		}

		sr.Err = fmt.Errorf(
			"step %q: verification failed after %d attempt(s): %s",
			st.Name, attemptNumber, lastVerifyReason,
		)
		publish()
		return sr
	}

	// maxAttempts is always at least one after validation; retain a defensive
	// fail-closed terminal path for programmatic specs.
	sr.Err = fmt.Errorf("step %q: no workflow attempt executed", st.Name)
	publish()
	return sr
}

func (e *Engine) runWorkAttempt(
	ctx context.Context,
	run *Run,
	st Step,
	inputs, steps map[string]string,
	shared verifierWorkspace,
	attemptNumber int,
	previousVerifyReason string,
	onProgress func(AttemptResult),
) AttemptResult {
	mode := normalizeMode(st.Mode)
	attempt := AttemptResult{Number: attemptNumber, Verdict: VerificationUnverified}

	var items []string
	if mode == StepParallel {
		items = st.FanOut
		if len(items) == 0 {
			attempt.Err = fmt.Errorf("step %q: parallel step has no fan-out items", st.Name)
			return attempt
		}
	} else {
		items = []string{""}
	}
	if remaining := run.group.RemainingAgents(); len(items) > remaining {
		attempt.Err = fmt.Errorf(
			"workflow agent cap reached: step %q attempt %d would spawn %d agents with %d remaining",
			st.Name, attemptNumber, len(items), remaining,
		)
		return attempt
	}

	ids := make([]string, 0, len(items))
	finish := func(cause error) AttemptResult {
		attempt.JobIDs = ids
		attempt.Agents, attempt.Err = e.waitAll(ctx, run.group, ids, cause, func(result jobs.Result) error {
			return e.agentOutcomeError(st.Name, "agent "+result.JobID, result)
		})
		return attempt
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		prompt, err := renderPrompt(st.Agent.Prompt, inputs, steps, item)
		if err != nil {
			return finish(fmt.Errorf("step %q: render prompt: %w", st.Name, err))
		}
		if attemptNumber > 1 && previousVerifyReason != "" {
			prompt += fmt.Sprintf(
				"\n\nThis is retry attempt %d. The previous verifier failed the work: %s\nAddress that evidence before returning a revised result.",
				attemptNumber, previousVerifyReason,
			)
		}
		if shared.WorktreeJobID != "" {
			prompt += fmt.Sprintf("\n\nYour read-only workspace is the isolated git worktree from job %s. Inspect the files directly.", shared.WorktreeJobID)
		}
		snap, spawnErr := e.spawn(run, jobs.SpawnRequest{
			ReviewProvider:   st.Agent.reviewProvider,
			VerifyWorktreeOf: shared.WorktreeJobID,
			Summarized:       st.Agent.summarized,
			Prompt:           prompt,
			Provider:         st.Agent.Provider,
			Model:            st.Agent.Model,
			SystemPrompt:     st.Agent.SystemPrompt,
			AllowWrite:       st.Agent.AllowWrite,
		})
		if spawnErr != nil {
			return finish(fmt.Errorf("step %q: spawn failed: %w", st.Name, spawnErr))
		}
		ids = append(ids, snap.ID)
		attempt.JobIDs = append([]string(nil), ids...)
		if onProgress != nil {
			onProgress(attempt)
		}
	}

	attempt = finish(nil)
	if onProgress != nil {
		onProgress(attempt)
	}
	return attempt
}

func (e *Engine) runVerifier(
	ctx context.Context,
	run *Run,
	st Step,
	inputs, steps map[string]string,
	workSummary string,
	workspace verifierWorkspace,
	attemptNumber int,
	onStarted func(string),
) (jobs.Result, string, error) {
	if err := ctx.Err(); err != nil {
		return jobs.Result{}, "", err
	}
	if st.Verify == nil {
		return jobs.Result{}, "", fmt.Errorf("step %q: verifier is not configured", st.Name)
	}
	if run.group.RemainingAgents() == 0 {
		return jobs.Result{}, "", fmt.Errorf("workflow agent cap reached before verifier for step %q attempt %d", st.Name, attemptNumber)
	}
	prompt, err := renderVerifyPrompt(st.Verify.Prompt, inputs, steps, workSummary, attemptNumber)
	if err != nil {
		return jobs.Result{}, "", fmt.Errorf("step %q: render verifier prompt: %w", st.Name, err)
	}
	prompt += fmt.Sprintf("\n\nCompleted work for attempt %d:\n%s\n\n%s%s",
		attemptNumber, workSummary, workspace.Framing, verifierContractInstruction(st.Verify.PassContract))
	snap, spawnErr := e.spawn(run, jobs.SpawnRequest{
		Prompt:       prompt,
		Provider:     st.Verify.Provider,
		Model:        st.Verify.Model,
		SystemPrompt: st.Verify.SystemPrompt,
		AllowWrite:   false,
		// The verifier reads the candidate change in the work agent's own
		// worktree. Without this its tools are confined to the project root,
		// where the change does not exist, so the only thing it could check
		// is whether the work agent's summary sounds convincing.
		VerifyWorktreeOf: workspace.WorktreeJobID,
	})
	if spawnErr != nil {
		return jobs.Result{}, "", fmt.Errorf("step %q: verifier spawn failed: %w", st.Name, spawnErr)
	}
	if onStarted != nil {
		onStarted(snap.ID)
	}
	results, err := e.waitAll(ctx, run.group, []string{snap.ID}, nil, func(result jobs.Result) error {
		return e.agentOutcomeError(st.Name, "verifier", result)
	})
	if len(results) == 0 {
		return jobs.Result{}, snap.ID, err
	}
	return results[0], snap.ID, err
}

// agentOutcomeError reports why a joined agent result is not a success, and
// nil when it is. The gate is IsSuccess rather than a list of known failure
// states: with a failure list, every terminal state added later falls through
// as a pass and the run advances on work that never succeeded. who is the
// caller's label for the agent ("agent <id>" or "verifier").
func (e *Engine) agentOutcomeError(stepName, who string, result jobs.Result) error {
	if result.State.IsSuccess() {
		return nil
	}
	switch result.State {
	case jobs.StateFailed:
		return fmt.Errorf("step %q: %s failed: %s", stepName, who, firstNonEmpty(result.Error, result.Reason, "unknown error"))
	case jobs.StateCancelled:
		return fmt.Errorf("step %q: %s cancelled", stepName, who)
	case jobs.StateAbandoned:
		cause := ""
		if c := e.abandonCause(result.JobID); c != "" {
			cause = fmt.Sprintf(" (cause: %s)", c)
		}
		return fmt.Errorf("step %q: %s abandoned%s: the outcome could not be confirmed: %s",
			stepName, who, cause, firstNonEmpty(result.Error, result.Reason, "no detail recorded"))
	default:
		return fmt.Errorf("step %q: %s did not succeed: state %s", stepName, who, result.State)
	}
}

// abandonCause reads the cause recorded alongside StateAbandoned. jobs.Result
// carries the state but not the cause, so the job snapshot is the only place
// to ask why the outcome is unknown.
func (e *Engine) abandonCause(jobID string) jobs.AbandonCause {
	snap, ok := e.jobs.Get(jobID)
	if !ok {
		return ""
	}
	return snap.AbandonCause
}

func (e *Engine) verifierOutput(result jobs.Result) string {
	if transcript, ok := e.jobs.Transcript(result.JobID); ok {
		for i := len(transcript) - 1; i >= 0; i-- {
			if transcript[i].Role == provider.RoleAssistant && strings.TrimSpace(transcript[i].Content) != "" {
				return transcript[i].Content
			}
		}
	}
	return result.Summary
}

func (e *Engine) publishStep(run *Run, pi, si int, sr StepResult) {
	run.setStep(pi, si, cloneStepResult(sr))
	e.emit(run)
}

func cloneStepResult(sr StepResult) StepResult {
	out := sr
	out.Agents = append([]jobs.Result(nil), sr.Agents...)
	out.JobIDs = append([]string(nil), sr.JobIDs...)
	out.Attempts = make([]AttemptResult, len(sr.Attempts))
	for i := range sr.Attempts {
		out.Attempts[i] = cloneAttemptResult(sr.Attempts[i])
	}
	return out
}

func cloneAttemptResult(attempt AttemptResult) AttemptResult {
	out := attempt
	out.Agents = append([]jobs.Result(nil), attempt.Agents...)
	out.JobIDs = append([]string(nil), attempt.JobIDs...)
	if attempt.Verifier != nil {
		verifier := *attempt.Verifier
		out.Verifier = &verifier
	}
	return out
}

// unconfirmedExitError records what was still outstanding at the deadline.
// A late job result can update the job without rewriting the run's history.
type unconfirmedExitError struct {
	ids   []string
	cause error
}

func (err *unconfirmedExitError) Unwrap() error { return err.cause }

func (err *unconfirmedExitError) Error() string {
	msg := "job exit unconfirmed for " + strings.Join(err.ids, ", ")
	if err.cause != nil && !errors.Is(err.cause, context.Canceled) {
		msg += " · " + err.cause.Error()
	}
	return msg
}

// waitAll joins children in declaration order. An initial error (such as a
// partial spawn), the first failed result, a timeout or a stop request starts
// one shared cancellation deadline. Later child results cannot replace the cause.
func (e *Engine) waitAll(ctx context.Context, group *jobs.WorkflowGroup, ids []string, cause error, outcome func(jobs.Result) error) ([]jobs.Result, error) {
	if len(ids) == 0 {
		return nil, cause
	}
	e.mu.Lock()
	timeout := e.waitTimeout
	e.mu.Unlock()

	// The workflow context signals when to request cancellation. Keep waiting
	// for actual terminal results until the grace period ends.
	waitCtx, stopWaiting := context.WithCancel(context.Background())
	defer stopWaiting()
	// Each waiter can finish even if the deadline wins the final select.
	type report struct {
		result jobs.Result
		ok     bool
	}
	reported := make(chan report, len(ids))
	for _, id := range ids {
		go func() {
			result, ok := e.jobs.WaitForJobContext(waitCtx, id)
			reported <- report{result, ok}
		}()
	}

	got := make(map[string]jobs.Result, len(ids))
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	stop := ctx.Done()
	draining := false
	// Direct results belong to the workflow. A nested result belongs to
	// its parent, so wait only for the group's terminal notification.
	idle := group.Idle()
collect:
	for remaining := len(ids); remaining > 0 || idle != nil; {
		if cause != nil && !draining {
			draining = true
			stop = nil
			timer.Reset(terminalDrainTimeout)
			group.CancelActive()
		}
		select {
		case <-idle:
			idle = nil
		case r := <-reported:
			remaining--
			if r.ok {
				got[r.result.JobID] = r.result
			}
			if draining {
				continue
			}
			switch {
			case !r.ok:
				cause = errors.New("job did not report a result")
			case r.result.State == jobs.StateCancelled && ctx.Err() != nil:
				cause = ctx.Err()
			default:
				cause = outcome(r.result)
			}
		case <-stop:
			cause = ctx.Err()
		case <-timer.C:
			if draining {
				break collect
			}
			cause = errors.New("workflow timed out waiting for jobs")
		}
	}

	results := make([]jobs.Result, 0, len(got))
	var missing []string
	for _, id := range ids {
		if result, ok := got[id]; ok {
			results = append(results, result)
		} else {
			missing = append(missing, id)
		}
	}
	missing = append(missing, group.ActiveDescendants()...)
	if len(missing) != 0 {
		return results, &unconfirmedExitError{ids: missing, cause: cause}
	}
	if cause == nil {
		_, cause = group.Usage()
	}
	return results, cause
}

// Cancel marks the run cancelled, cancels its driver context, and cancels every
// live child job so any in-flight WaitForJob unblocks. Returns false if the id
// is unknown or already terminal.
func (e *Engine) Cancel(id string) bool {
	e.mu.Lock()
	run, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return false
	}

	run.mu.Lock()
	if run.state.IsTerminal() {
		run.mu.Unlock()
		return false
	}
	run.cancelled = true
	cancel := run.cancel
	run.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	run.group.CancelActive()
	e.emit(run)
	return true
}

// CancelAll cancels every non-terminal run. Returns the number cancelled.
func (e *Engine) CancelAll() int {
	e.mu.Lock()
	ids := append([]string(nil), e.order...)
	e.mu.Unlock()
	n := 0
	for _, id := range ids {
		if e.Cancel(id) {
			n++
		}
	}
	return n
}

// List returns snapshots of every run, newest-first.
func (e *Engine) List() []RunSnapshot {
	e.mu.Lock()
	runs := make([]*Run, 0, len(e.order))
	for _, id := range e.order {
		if r, ok := e.runs[id]; ok {
			runs = append(runs, r)
		}
	}
	e.mu.Unlock()

	out := make([]RunSnapshot, 0, len(runs))
	for _, r := range runs {
		out = append(out, e.snapshot(r))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out
}

// Get returns a snapshot of one run.
func (e *Engine) Get(id string) (RunSnapshot, bool) {
	e.mu.Lock()
	run, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return RunSnapshot{}, false
	}
	return e.snapshot(run), true
}

// emit fans a fresh snapshot out to every subscriber on its own goroutine.
func (e *Engine) emit(run *Run) {
	snap := e.snapshot(run)
	e.mu.Lock()
	subs := make([]func(RunUpdate), len(e.subs))
	copy(subs, e.subs)
	e.mu.Unlock()
	for _, fn := range subs {
		fn := fn
		go func() {
			defer func() { _ = recover() }()
			fn(RunUpdate{Run: snap})
		}()
	}
}

// snapshot builds a UI-safe RunSnapshot, fetching live job snapshots from the
// manager so the view can render each agent row.
func (e *Engine) snapshot(run *Run) RunSnapshot {
	run.mu.Lock()
	defer run.mu.Unlock()

	rs := RunSnapshot{
		ID:           run.ID,
		SessionID:    run.sessionID,
		Workflow:     run.Workflow,
		State:        run.state,
		StartedAt:    run.StartedAt,
		FinishedAt:   run.FinishedAt,
		Computer:     run.Computer,
		ComputerID:   run.workspace.ComputerID,
		ComputerName: run.workspace.ComputerName,
		WorkingDir:   run.workspace.WorkingDir,

		TruncatedReviewJobIDs: slices.Clone(run.truncatedReviewJobIDs),
	}
	if run.group != nil {
		rs.JobReceipts = run.group.Receipts()
	}
	if run.confirmation != nil && !run.cancelled {
		c := *run.confirmation
		rs.Confirmation = &c
	}
	for i, stage := range run.stages {
		stage.State = RunPending
		if i+1 < run.stage {
			stage.State = RunCompleted
		} else if i+1 == run.stage {
			stage.State = run.state
		}
		rs.Stages = append(rs.Stages, stage)
	}
	if run.err != nil {
		rs.Err = run.err.Error()
		if pending, ok := errors.AsType[*unconfirmedExitError](run.err); ok {
			rs.UnconfirmedJobIDs = slices.Clone(pending.ids)
		}
	}
	for _, ph := range run.phases {
		ps := PhaseSnapshot{Name: ph.Name}
		for _, st := range ph.Steps {
			ss := StepSnapshot{
				Name:         st.Step,
				Mode:         st.Mode,
				Attempts:     len(st.Attempts),
				Verification: st.Verification,
				VerifyReason: st.VerifyReason,
			}
			if st.Err != nil {
				ss.Err = st.Err.Error()
			}
			if rs.FirstFailure == "" {
				if reason := firstStepFailure(st); reason != "" {
					rs.FirstFailure = ph.Name + " / " + st.Step + " · " + reason
				}
			}
			if len(st.Attempts) == 0 {
				for _, jid := range st.JobIDs {
					ss.Agents = append(ss.Agents, e.agentSnapshot(jid, "work", 1))
				}
			} else {
				for _, attempt := range st.Attempts {
					for _, jid := range attempt.JobIDs {
						ss.Agents = append(ss.Agents, e.agentSnapshot(jid, "work", attempt.Number))
					}
					if attempt.VerifierJobID != "" {
						ss.Agents = append(ss.Agents, e.agentSnapshot(attempt.VerifierJobID, "verifier", attempt.Number))
					}
				}
			}
			ps.Steps = append(ps.Steps, ss)
		}
		rs.Phases = append(rs.Phases, ps)
	}
	return rs
}

// The final step state can pass after recovery. Keep the first failed
// attempt visible even when a later attempt succeeded or failed differently.
func firstStepFailure(st StepResult) string {
	cause := st.Err
	for _, attempt := range st.Attempts {
		if attempt.Err != nil {
			cause = attempt.Err
			break
		}
		if attempt.Verdict == VerificationFailed {
			return fmt.Sprintf("attempt %d verification failed · %s", attempt.Number, firstNonEmpty(attempt.Reason, "verifier returned fail"))
		}
	}
	if timeout, ok := errors.AsType[*unconfirmedExitError](cause); ok {
		cause = timeout.cause
	}
	if cause == nil || errors.Is(cause, context.Canceled) {
		return ""
	}
	return cause.Error()
}

func (e *Engine) agentSnapshot(jobID, role string, attempt int) AgentSnapshot {
	as := AgentSnapshot{JobID: jobID, Role: role, Attempt: attempt}
	if snap, ok := e.jobs.Get(jobID); ok {
		as.Job = snap
		as.HasJob = true
	}
	return as
}

// ─────────────────────────────────────────────────────────────────────────
// Run helpers (all take run.mu)
// ─────────────────────────────────────────────────────────────────────────

func (r *Run) setState(s RunState) {
	r.mu.Lock()
	r.state = s
	r.mu.Unlock()
}

func (r *Run) finish(s RunState, err error) {
	r.mu.Lock()
	if r.cancelled {
		s = RunCancelled
	}
	r.confirmation = nil
	r.state = s
	if err != nil {
		r.err = err
	}
	r.FinishedAt = time.Now().UTC()
	r.mu.Unlock()
}

func (r *Run) setStep(pi, si int, sr StepResult) {
	r.mu.Lock()
	if pi >= 0 && pi < len(r.phases) && si >= 0 && si < len(r.phases[pi].Steps) {
		r.phases[pi].Steps[si] = sr
	}
	r.mu.Unlock()
}

func (e *Engine) spawn(run *Run, req jobs.SpawnRequest) (jobs.Snapshot, *jobs.SpawnError) {
	req.Computer = run.Computer
	req.Workflow = run.group
	req.ExpectedWorkspace = &run.workspace
	return e.jobs.Spawn(req)
}

func workspaceFailure(err error) bool {
	var spawnErr *jobs.SpawnError
	return errors.As(err, &spawnErr) && (spawnErr.Code == "workspace_identity_mismatch" || spawnErr.Code == "workspace_unavailable")
}

func normalizeMode(m StepMode) StepMode {
	if m == StepParallel {
		return StepParallel
	}
	return StepSingle
}

func newRunID() string {
	id := uuid.NewString()
	out := make([]byte, 0, 8)
	for i := 0; i < len(id) && len(out) < 8; i++ {
		if id[i] == '-' {
			continue
		}
		out = append(out, id[i])
	}
	return "wf-" + string(out)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Validate performs structural and template validation without spawning any
// agents. SchemaVersion zero is accepted only for programmatically-created
// workflows retained for Go API compatibility; TOML files must declare the
// current version in Loader.loadTOMLWorkflow.
func Validate(wf Workflow) error {
	if wf.SchemaVersion != 0 && wf.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("workflow: unsupported schema_version %d (current: %d)", wf.SchemaVersion, CurrentSchemaVersion)
	}
	if wf.Name == "" {
		return fmt.Errorf("workflow: missing name")
	}
	if len(wf.Phases) == 0 {
		return fmt.Errorf("workflow %q: no phases", wf.Name)
	}
	if err := validateStages(wf); err != nil {
		return err
	}
	bindings := make(map[string]int)
	writers := make(map[string]bool)
	for _, ph := range wf.Phases {
		for _, st := range ph.Steps {
			bindings[st.BindKey()]++
		}
	}
	for _, ph := range wf.Phases {
		if len(ph.Steps) == 0 {
			return fmt.Errorf("workflow %q: phase %q has no steps", wf.Name, ph.Name)
		}
		for _, st := range ph.Steps {
			if source := st.ReadWorktreeOf; source != "" {
				if st.Agent.AllowWrite || !writers[source] || bindings[source] != 1 {
					return fmt.Errorf("workflow %q: step %q: read_worktree_of requires a read-only step and a unique earlier single writer", wf.Name, st.Name)
				}
			}
			writers[st.BindKey()] = st.Agent.AllowWrite && normalizeMode(st.Mode) == StepSingle
			if st.Name == "" {
				return fmt.Errorf("workflow %q: phase %q has an unnamed step", wf.Name, ph.Name)
			}
			if st.Mode != "" && st.Mode != StepSingle && st.Mode != StepParallel {
				return fmt.Errorf("workflow %q: step %q has unsupported mode %q", wf.Name, st.Name, st.Mode)
			}
			if normalizeMode(st.Mode) == StepParallel && len(st.FanOut) == 0 {
				return fmt.Errorf("workflow %q: parallel step %q has no fan-out items", wf.Name, st.Name)
			}
			if _, err := renderPrompt(st.Agent.Prompt, wf.Inputs, nil, "item"); err != nil {
				return fmt.Errorf("workflow %q: step %q prompt template: %w", wf.Name, st.Name, err)
			}
			if st.Retry.Max < 0 {
				return fmt.Errorf("workflow %q: step %q retry.max must be >= 0", wf.Name, st.Name)
			}
			if st.Verify == nil {
				if st.Retry.Max > 0 {
					return fmt.Errorf("workflow %q: step %q retry.max requires a verify block", wf.Name, st.Name)
				}
				continue
			}
			if strings.TrimSpace(st.Verify.Prompt) == "" {
				return fmt.Errorf("workflow %q: step %q verify.prompt is required", wf.Name, st.Name)
			}
			if strings.TrimSpace(st.Verify.Provider) == "" {
				return fmt.Errorf("workflow %q: step %q verify.provider is required", wf.Name, st.Name)
			}
			if strings.TrimSpace(st.Verify.Model) == "" {
				return fmt.Errorf("workflow %q: step %q verify.model is required", wf.Name, st.Name)
			}
			if st.Verify.PassContract != PassContractV1 {
				return fmt.Errorf(
					"workflow %q: step %q unsupported verify.pass_contract %q (supported: %s)",
					wf.Name, st.Name, st.Verify.PassContract, PassContractV1,
				)
			}
			if _, err := renderVerifyPrompt(st.Verify.Prompt, wf.Inputs, nil, "result", 1); err != nil {
				return fmt.Errorf("workflow %q: step %q verifier prompt template: %w", wf.Name, st.Name, err)
			}
		}
	}
	return nil
}

func validate(wf Workflow) error { return Validate(wf) }
