package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/git"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
	"github.com/packetcode/packetcode/internal/workflow"
)

const reviewUsage = "/review [--staged|--include-untracked] [--include-nits]"

type reviewRequest struct {
	cancel                  context.CancelFunc
	session, slug, model    string
	staged, untracked, nits bool
}
type reviewReady struct {
	request *reviewRequest
	spec    workflow.Workflow
	note    string
	err     error
}

func (a *App) handleReviewCommand(args []string) (tea.Model, tea.Cmd) {
	r := &reviewRequest{}
	for _, arg := range args {
		switch {
		case arg == "--staged" && !r.staged && !r.untracked:
			r.staged = true
		case arg == "--include-untracked" && !r.staged && !r.untracked:
			r.untracked = true
		case arg == "--include-nits" && !r.nits:
			r.nits = true
		default:
			a.conversation.AppendSystem("usage: " + reviewUsage)
			return a, nil
		}
	}
	if a.workflow == nil || a.deps.RemoteWorkspace {
		a.conversation.AppendSystem("review: requires local workflows. Use /workflows run review for remote review.")
		return a, nil
	}
	if a.review != nil || a.streaming {
		a.conversation.AppendSystem("review: wait for the foreground operation to finish")
		return a, nil
	}
	p, id := a.deps.Registry.Active()
	cur := a.deps.Sessions.Current()
	if cur == nil || p == nil || id == "" {
		a.conversation.AppendSystem("review: select a provider and model first")
		return a, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	r.cancel, r.session, r.slug, r.model = cancel, cur.ID, p.Slug(), id
	a.review = r
	dir, filter := a.deps.WorkingDir, a.deps.Config.OutputFilter()
	a.conversation.AppendSystem(fmt.Sprintf("Preparing review · 4 read-only agents + synthesis · %s/%s · Esc to cancel", r.slug, id))
	return a, func() tea.Msg {
		defer cancel()
		return r.prepare(ctx, dir, filter)
	}
}

// Read-only jobs cannot run Git. Give each reviewer the same bounded diff
// from the active project, excluding other directories in a parent repo.
func (r *reviewRequest) prepare(ctx context.Context, dir string, filter *redact.Filter) reviewReady {
	result := reviewReady{request: r}
	target := "staged and unstaged changes"
	scope := git.Tracked
	if r.staged {
		scope = git.Staged
		target = "staged changes"
	} else if r.untracked {
		scope = ""
		target = "staged, unstaged and untracked changes"
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		result.err = err
		return result
	}
	changes, err := git.Changes(ctx, root, scope)
	if err != nil {
		result.err = err
		return result
	}
	var patch strings.Builder
	count, skipped, attempted := 0, 0, 0
	for _, c := range changes {
		if c.Group == git.Untracked && !r.untracked {
			continue
		}
		rel := c.ProjectPath
		if rel == "" {
			continue
		}
		if tools.IsSecretFilePath(c.Path) || c.Stats == "binary" || attempted >= 64 {
			skipped++
			continue
		}
		attempted++
		body, err := c.Patch(ctx)
		if err != nil {
			if ctx.Err() != nil {
				result.err = ctx.Err()
				return result
			}
			skipped++
			continue
		}
		part := filter.Text(terminaltext.Clean(fmt.Sprintf("\n[%s %q]\n%s\n", c.Group, filepath.ToSlash(rel), body)))
		if patch.Len()+len(part) > 28<<10 || body == "Binary file" {
			skipped++
			continue
		}
		patch.WriteString(part)
		count++
	}
	if err := ctx.Err(); err != nil {
		result.err = err
		return result
	}
	if count == 0 {
		result.err = errors.New("no eligible " + target + " in the project. Check /diff for protected, binary or oversized files")
		return result
	}
	if skipped > 0 {
		result.note = fmt.Sprintf("Partial review · %d changes included, %d omitted (protected, binary, oversized, unavailable or over budget)", count, skipped)
		target += fmt.Sprintf(" (partial coverage, %d changes omitted)", skipped)
	}
	wf := workflow.PatchReview(target, patch.String(), r.nits)
	for _, phase := range wf.Phases {
		for i := range phase.Steps {
			agent := &phase.Steps[i].Agent
			agent.Provider, agent.Model = r.slug, r.model
		}
	}
	result.spec = wf
	return result
}

func (a *App) startReview(msg reviewReady) (tea.Model, tea.Cmd) {
	r := a.review
	if r == nil || r != msg.request {
		return a, nil
	}
	a.review = nil
	r.cancel()
	cur := a.deps.Sessions.Current()
	p, model := a.deps.Registry.Active()
	if cur == nil || cur.ID != r.session || p == nil || p.Slug() != r.slug || model != r.model || a.streaming {
		a.conversation.AppendSystem("review: session, model or foreground changed. Run /review again.")
		return a, nil
	}
	if msg.err != nil {
		a.conversation.AppendSystem("review: " + a.deps.Config.OutputFilter().Text(msg.err.Error()))
		return a, nil
	}
	if a.jobs != nil && a.jobs.RemainingJobs() < 5 {
		a.conversation.AppendSystem("review: requires 5 available background jobs for four reviewers and synthesis. No jobs started.")
		return a, nil
	}
	if msg.note != "" {
		a.conversation.AppendSystem(msg.note)
	}
	run, err := a.workflow.Start(context.Background(), msg.spec)
	if err != nil {
		a.conversation.AppendSystem("review: " + err.Error())
		return a, nil
	}
	if a.reviewRuns == nil {
		a.reviewRuns = map[string]bool{}
	}
	a.reviewRuns[run.ID] = true
	a.conversation.AppendSystem("Review started · /workflows " + run.ID + " to inspect · /workflows stop " + run.ID + " to cancel")
	return a, nil
}

func (a *App) showReviewResult(run workflow.RunSnapshot) {
	for _, phase := range run.Phases {
		if phase.Name != "synthesis" {
			continue
		}
		for _, step := range phase.Steps {
			for _, agent := range step.Agents {
				if summary := strings.TrimSpace(agent.Job.Summary); summary != "" {
					a.conversation.AppendSystem("Review · /jobs " + agent.JobID + " for full details\n" + a.deps.Config.OutputFilter().Text(terminaltext.Clean(summary)))
					return
				}
			}
		}
	}
	a.conversation.AppendSystem("Review finished without a summary · inspect /workflows " + run.ID)
}
