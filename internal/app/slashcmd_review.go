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

const (
	reviewUsage      = "/review [--staged|--include-untracked] [--include-nits]"
	includeUntracked = "include-untracked"
)

type reviewRequest struct {
	source               *sourcePlan
	question             string
	confirm              bool
	cancel               context.CancelFunc
	session, slug, model string
	scope                string
	nits                 bool
	workflow             *workflow.Workflow // nil for the /review shortcut
}
type reviewReady struct {
	preview *tools.SourcePreview
	request *reviewRequest
	spec    workflow.Workflow
	note    string
	err     error
}

func (a *App) runBuiltinReview(wf workflow.Workflow, opts workflow.RunOptions, explicitTarget bool) (tea.Model, tea.Cmd) {
	scope := git.Tracked
	if explicitTarget {
		var err error
		scope, err = workflowReviewScope(wf.Inputs["target"])
		if err != nil {
			a.conversation.AppendSystem("workflows run: " + err.Error())
			return a, nil
		}
		if scope == "" {
			return a.startWorkflow(wf, opts)
		}
	}

	// The Git reader is local. Never prepare a controller-side patch for
	// a remote run, whether inherited or explicitly placed.
	if a.deps.RemoteWorkspace || opts.Computer != "" {
		if explicitTarget {
			a.conversation.AppendSystem("workflows run: Git diff review requires a local checkout. For remote file inspection use target=\"the deployed checkout\".")
			return a, nil
		}
		wf.Inputs["target"] = "the remote checkout by inspecting files (no Git diff available, state this coverage limit)"
		a.conversation.AppendSystem("Remote review inspects checked-out files. No Git diff is available.")
		return a.startWorkflow(wf, opts)
	}
	return a.beginReview(&reviewRequest{scope: scope, workflow: &wf})
}

// Recognize the documented labels and short scope names. Other subjects
// such as "the test suite" still use the ordinary read-only file tools.
func workflowReviewScope(target string) (string, error) {
	label := strings.TrimPrefix(strings.Join(strings.Fields(strings.ToLower(target)), " "), "the ")
	switch label {
	case "":
		return "", errors.New("missing review target. Omit target to review tracked changes")
	case "staged", "staged diff", "staged changes", "index":
		return git.Staged, nil
	case "unstaged", "unstaged diff", "unstaged changes":
		return git.Unstaged, nil
	case "tracked", "tracked changes", "tracked diff", "diff", "working tree diff", "working tree changes",
		"current working tree changes", "current working tree diff", "staged and unstaged changes", "staged and unstaged diff":
		return git.Tracked, nil
	}
	for _, word := range strings.Fields(label) {
		switch word {
		case "diff", "staged", "unstaged", "untracked":
			return "", errors.New("unsupported review scope. Use target=tracked, target=staged or target=unstaged. Use /review --include-untracked to include new files")
		}
	}
	return "", nil
}

func (a *App) handleReviewCommand(args []string) (tea.Model, tea.Cmd) {
	r := &reviewRequest{scope: git.Tracked}
	for _, arg := range args {
		switch {
		case arg == "--staged" && r.scope == git.Tracked:
			r.scope = git.Staged
		case arg == "--include-untracked" && r.scope == git.Tracked:
			r.scope = includeUntracked
		case arg == "--include-nits" && !r.nits:
			r.nits = true
		default:
			a.conversation.AppendSystem("usage: " + reviewUsage)
			return a, nil
		}
	}
	if a.workflow == nil || a.deps.RemoteWorkspace {
		a.conversation.AppendSystem("review: requires local workflows. Use /workflows run review for remote file inspection.")
		return a, nil
	}
	return a.beginReview(r)
}

func (a *App) beginReview(r *reviewRequest) (tea.Model, tea.Cmd) {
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
	detail := "4 read-only agents + synthesis"
	if r.workflow == nil {
		detail += " · " + r.slug + "/" + id
	}
	if r.source != nil {
		detail = "local source scan · " + r.slug + "/" + id
	}
	a.conversation.AppendSystem("Preparing review · " + detail + " · Esc to cancel")
	return a, func() tea.Msg {
		defer cancel()
		if plan := r.source; plan != nil {
			preview, err := tools.BuildSourcePreview(ctx, dir, plan.scope, plan.terms, plan.pinned, filter)
			return reviewReady{request: r, preview: preview, err: err}
		}
		return r.prepare(ctx, dir, filter)
	}
}

type reviewCoverage struct {
	included, protected, binary, unavailable, overBudget, overLimit int
}

// Describe gaps without disclosing paths excluded by the filter.
func (c reviewCoverage) omissions() string {
	var reasons []string
	skipped := 0
	add := func(n int, label string) {
		if n > 0 {
			skipped += n
			reasons = append(reasons, fmt.Sprintf("%d %s", n, label))
		}
	}
	add(c.protected, "protected")
	add(c.binary, "binary")
	add(c.unavailable, "unavailable")
	add(c.overBudget, "over patch budget")
	add(c.overLimit, "over entry limit")
	if skipped == 0 {
		return ""
	}
	return fmt.Sprintf("%d included, %d omitted (%s)", c.included, skipped, strings.Join(reasons, ", "))
}

// Read-only jobs cannot run Git. Give each reviewer the same bounded diff
// from the active project, excluding other directories in a parent repo.
func (r *reviewRequest) prepare(ctx context.Context, dir string, filter *redact.Filter) reviewReady {
	result := reviewReady{request: r}
	target := "staged and unstaged changes"
	scope := git.Tracked
	switch r.scope {
	case git.Staged:
		scope = git.Staged
		target = "staged changes"
	case git.Unstaged:
		scope = git.Unstaged
		target = "unstaged changes"
	case includeUntracked:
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
	var coverage reviewCoverage
	attempted := 0
	for _, c := range changes {
		rel := c.ProjectPath
		if rel == "" {
			continue
		}
		switch {
		case tools.IsSecretFilePath(c.Path):
			coverage.protected++
			continue
		case c.Stats == "binary":
			coverage.binary++
			continue
		case attempted >= 64:
			coverage.overLimit++
			continue
		}
		attempted++
		body, err := c.Patch(ctx)
		if err != nil {
			if ctx.Err() != nil {
				result.err = ctx.Err()
				return result
			}
			coverage.unavailable++
			continue
		}
		if body == "Binary file" {
			coverage.binary++
			continue
		}
		part := filter.Text(terminaltext.Clean(fmt.Sprintf("\n[%s %q]\n%s\n", c.Group, filepath.ToSlash(rel), body)))
		if patch.Len()+len(part) > 28<<10 {
			coverage.overBudget++
			continue
		}
		patch.WriteString(part)
		coverage.included++
	}
	if err := ctx.Err(); err != nil {
		result.err = err
		return result
	}
	omissions := coverage.omissions()
	if coverage.included == 0 {
		result.err = errors.New("no eligible " + target + " in the project. Check /diff")
		if omissions != "" {
			result.err = fmt.Errorf("%w · %s", result.err, omissions)
		}
		return result
	}
	if omissions != "" {
		result.note = "Partial review · " + omissions
		target += " (partial coverage, " + omissions + ")"
	}
	if r.workflow != nil {
		result.spec = *r.workflow
		result.spec.SetReviewPatch(target, patch.String())
		return result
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
		a.conversation.AppendSystem("review: session, model or foreground changed. Run the review again.")
		return a, nil
	}
	if msg.err != nil {
		a.conversation.AppendSystem("review: " + a.deps.Config.OutputFilter().Text(msg.err.Error()))
		return a, nil
	}
	if r.source != nil {
		return a.finishSourceReview(msg)
	}
	return a.dispatchReview(msg, 5)
}

func (a *App) dispatchReview(msg reviewReady, jobs int) (tea.Model, tea.Cmd) {
	r := msg.request
	if a.jobs != nil && a.jobs.RemainingJobs() < jobs {
		a.conversation.AppendSystem(fmt.Sprintf("review: requires %d available background jobs for reviewers and synthesis. No jobs started.", jobs))
		return a, nil
	}
	if msg.note != "" {
		a.conversation.AppendSystem(msg.note)
	}
	if r.workflow != nil {
		return a.startWorkflow(msg.spec, workflow.RunOptions{})
	}
	run, err := a.workflow.Start(context.Background(), msg.spec)
	if err != nil {
		a.conversation.AppendSystem("review: " + err.Error())
		return a, nil
	}
	if a.reviewRuns == nil {
		a.reviewRuns = map[string]*tools.SourcePreview{}
	}
	a.reviewRuns[run.ID] = msg.preview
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
