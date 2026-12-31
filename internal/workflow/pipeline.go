package workflow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/jobs"
)

const confirmationTimeout = 5 * time.Minute

func validateStages(wf Workflow) error {
	if wf.Stages == nil {
		return nil
	}
	stages, phases := map[string]bool{}, map[string]bool{}
	pi := 0
	for _, stage := range wf.Stages {
		if strings.TrimSpace(stage.Name) == "" || stages[stage.Name] || len(stage.Phases) == 0 {
			return fmt.Errorf("workflow %q: stage %q needs a unique name and at least one phase", wf.Name, stage.Name)
		}
		stages[stage.Name] = true
		for _, name := range stage.Phases {
			if pi >= len(wf.Phases) || wf.Phases[pi].Name != name || strings.TrimSpace(name) == "" || phases[name] {
				return fmt.Errorf("workflow %q: stage %q must list unique, named phases in declaration order, got %q", wf.Name, stage.Name, name)
			}
			if wf.Phases[pi].ContinueOnError {
				return fmt.Errorf("workflow %q: pipeline phase %q cannot use continue_on_error", wf.Name, name)
			}
			phases[name] = true
			pi++
		}
	}
	if pi != len(wf.Phases) {
		return fmt.Errorf("workflow %q: stages must cover every phase", wf.Name)
	}
	return nil
}

// Freeze the programmatic spec too. A caller retaining its own slices or
// input map cannot change a pending stage after it has been previewed.
func freezePipeline(wf Workflow) Workflow {
	wf.Inputs = maps.Clone(wf.Inputs)
	wf.Stages = slices.Clone(wf.Stages)
	for i, stage := range wf.Stages {
		wf.Stages[i].Phases = slices.Clone(stage.Phases)
	}
	wf.Phases = slices.Clone(wf.Phases)
	for i, phase := range wf.Phases {
		steps := slices.Clone(phase.Steps)
		for j, step := range steps {
			steps[j].FanOut = slices.Clone(step.FanOut)
			if step.Verify != nil {
				v := *step.Verify
				steps[j].Verify = &v
			}
		}
		wf.Phases[i].Steps = steps
	}
	return wf
}

// Confirm authorizes exactly the next stage. Recover only accepts the
// separate code offered for a particular failed step and attempt.
func (e *Engine) Confirm(id string, stage int) error {
	if stage < 1 {
		return fmt.Errorf("expected a positive stage number")
	}
	return e.approve(id, stage, "")
}

func (e *Engine) Recover(id, code string) error {
	if code == "" {
		return fmt.Errorf("expected a recovery code")
	}
	return e.approve(id, 0, code)
}

func (e *Engine) approve(id string, stage int, code string) error {
	e.mu.Lock()
	run := e.runs[id]
	e.mu.Unlock()
	if run == nil {
		return fmt.Errorf("run %q not found", id)
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	c := run.confirmation
	if c == nil || run.cancelled || !time.Now().Before(c.Expires) ||
		c.RecoveryCode != code || (stage != 0 && c.Stage != stage) {
		return fmt.Errorf("no matching pending confirmation for %s", id)
	}
	run.confirmation = nil
	run.state = RunRunning
	close(run.approved)
	return nil
}

func (r *Run) requestConfirmation(c Confirmation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c.Expires = time.Now().Add(confirmationTimeout)
	r.stage = c.Stage
	r.state = RunWaiting
	r.confirmation = &c
	r.approved = make(chan struct{})
}

// Only the driver installs a new channel. Approval closes it under run.mu
// and consumes the request before unblocking the driver.
func (e *Engine) waitForConfirmation(ctx context.Context, r *Run) error {
	r.mu.Lock()
	c := r.confirmation
	r.mu.Unlock()
	if c != nil {
		timer := time.NewTimer(time.Until(c.Expires))
		defer timer.Stop()
		select {
		case <-r.approved:
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			r.mu.Lock()
			pending := r.confirmation != nil
			r.mu.Unlock()
			if pending {
				return fmt.Errorf("stage %d confirmation expired", c.Stage)
			}
		}
	}
	e.emit(r)
	return ctx.Err()
}

func (e *Engine) waitForRecovery(ctx context.Context, run *Run, st Step, attempt int, reason string, verifierOnly bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := run.group.BudgetError(); err != nil {
		return err
	}
	needed := 1 // every recovery must still be verified
	if !verifierOnly {
		if st.Agent.AllowWrite {
			return fmt.Errorf("step %q: cannot replay a write", st.Name)
		}
		needed += workAgents(st)
	}
	if run.group.RemainingAgents() < needed {
		return fmt.Errorf("workflow agent cap reached: recovery for step %q requires %d agents", st.Name, needed)
	}
	run.requestConfirmation(Confirmation{
		Stage: run.stage, RecoveryCode: uuid.NewString()[:8], Step: st.Name, Reason: reason,
		Attempt: attempt, MaxAttempts: st.Retry.Max + 1, VerifierOnly: verifierOnly,
	})
	e.emit(run)
	return e.waitForConfirmation(ctx, run)
}

func workAgents(st Step) int {
	if st.Mode == StepParallel {
		return len(st.FanOut)
	}
	return 1
}

// Require known terminal outcomes for the entire read-only fan-out. A
// partial spawn, cancellation, missing usage or lost job is not recoverable.
func recoverableReadFailure(st Step, attempt AttemptResult) bool {
	// Direct work may have finished while a descendant is still stopping.
	if _, unconfirmed := errors.AsType[*unconfirmedExitError](attempt.Err); unconfirmed {
		return false
	}
	if st.Agent.AllowWrite || len(attempt.JobIDs) != workAgents(st) || len(attempt.Agents) != len(attempt.JobIDs) {
		return false
	}
	failed := false
	for _, result := range attempt.Agents {
		if result.UsageUnconfirmed {
			return false
		}
		if result.State == jobs.StateFailed {
			failed = true
		} else if !result.State.IsSuccess() {
			return false
		}
	}
	return failed
}
