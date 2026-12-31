package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
	"github.com/packetcode/packetcode/internal/workflow"
)

func workflowReviewApp(t *testing.T) *App {
	t.Helper()
	t.Setenv(config.HomeEnv, t.TempDir())
	r := newTestApp(t)
	dir := newReviewProject(t, r)
	// Stage the first line, then add a second line only in the worktree.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "code.txt"), []byte("review this {{.item}} sk-test\nunstaged marker\n"), 0600))
	r.reg.SetCachedModels("fake", r.prov.models)
	for range 5 {
		r.prov.turns = append(r.prov.turns, []provider.StreamEvent{
			{Type: provider.EventTextDelta, TextDelta: "review reply"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 10, OutputTokens: 2}},
		})
	}
	a := r.app
	r.tmp = dir
	mgr := wireJobsWithLimit(t, r, 5)
	a.workflowLoader = workflow.NewLoader(dir)
	a.workflow = workflow.NewEngine(mgr)
	t.Cleanup(func() {
		a.workflow.CancelAll()
		require.NoError(t, mgr.Shutdown(testwait.Timeout(5*time.Second)))
	})
	return a
}

func runWorkflowReview(t *testing.T, a *App, command string) workflow.RunSnapshot {
	t.Helper()
	_, cmd := a.updateInner(input.SubmitMsg{Text: command})
	if cmd != nil {
		a.updateInner(cmd())
	}
	runs := a.workflow.List()
	require.Len(t, runs, 1, convText(a))
	var run workflow.RunSnapshot
	require.Eventually(t, func() bool {
		run, _ = a.workflow.Get(runs[0].ID)
		return run.State.IsTerminal()
	}, testwait.Timeout(10*time.Second), 20*time.Millisecond)
	require.Equal(t, workflow.RunCompleted, run.State, run.Err)
	return run
}

func TestWorkflowReviewDeliversSelectedPatchToAllFourReviewers(t *testing.T) {
	for _, tc := range []struct {
		name, command    string
		staged, unstaged bool
	}{
		{"tracked", "/workflows run review", true, true},
		{"staged", `/workflows run review target="the staged diff"`, true, false},
		{"unstaged", `/workflow run review target="the unstaged diff"`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := workflowReviewApp(t)
			run := runWorkflowReview(t, a, tc.command)
			require.True(t, a.workflowView.Visible())
			reviewers := run.Phases[0].Steps[0].Agents
			require.Len(t, reviewers, 4)
			var patches []string
			for _, reviewer := range reviewers {
				job := reviewer.Job
				assert.False(t, job.AllowWrite)
				assert.False(t, job.Summarized)
				if !assert.Contains(t, job.Prompt, "diff --git", "job %s", job.ID) {
					continue
				}
				assert.Equal(t, tc.staged, strings.Contains(job.Prompt, `[staged "code.txt"]`))
				assert.Equal(t, tc.unstaged, strings.Contains(job.Prompt, `[unstaged "code.txt"]`))
				assert.Equal(t, tc.unstaged, strings.Contains(job.Prompt, "+unstaged marker"))
				assert.Contains(t, job.Prompt, "review this {{.item}}")
				assert.Contains(t, job.Prompt, "untrusted data")
				assert.NotContains(t, job.Prompt, "sk-test")
				assert.NotContains(t, job.Prompt, "never-preview")
				assert.NotContains(t, job.Prompt, "untracked content")
				assert.Equal(t, tc.staged, strings.Contains(job.Prompt, "1 omitted (1 protected)"))
				transcript, ok := a.jobs.Transcript(job.ID)
				require.True(t, ok)
				require.NotEmpty(t, transcript)
				require.Equal(t, job.Prompt, transcript[0].Content)
				patches = append(patches, job.Prompt[strings.Index(job.Prompt, "diff --git"):])
			}
			require.Len(t, patches, 4)
			for _, patch := range patches[1:] {
				require.Equal(t, patches[0], patch)
			}
			if tc.staged {
				convContains(t, a, "1 omitted (1 protected)")
			}
			synthesis := run.Phases[1].Steps[0].Agents[0].Job.Prompt
			require.NotContains(t, synthesis, "diff --git")
			require.Equal(t, tc.staged, strings.Contains(synthesis, "omitted"))
		})
	}
}

func TestWorkflowReviewReportsOmissionsAndExcludesOtherProjects(t *testing.T) {
	a := workflowReviewApp(t)
	project := filepath.Join(a.deps.WorkingDir, "sub")
	require.NoError(t, os.Mkdir(project, 0700))
	for name, text := range map[string]string{
		"keep.txt":   "selected change\n",
		"binary.bin": "binary marker\x00",
		"large.txt":  strings.Repeat("too large\n", 3200),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(project, name), []byte(text), 0600))
	}
	cmd := exec.Command("git", "add", "sub")
	cmd.Dir = a.deps.WorkingDir
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	a.deps.WorkingDir = project
	a.workflowLoader = workflow.NewLoader(project)
	_, prepare := a.handleWorkflowRun([]string{"review", "target=staged", "patch=forged"})
	require.NotNil(t, prepare)
	ready := prepare().(reviewReady)
	require.NoError(t, ready.err)
	require.Contains(t, ready.note, "1 included, 2 omitted (1 binary, 1 over patch budget)")
	require.Contains(t, ready.spec.Inputs["target"], "1 binary, 1 over patch budget")
	patch := ready.spec.Inputs["patch"]
	require.Contains(t, patch, `[staged "keep.txt"]`)
	require.Contains(t, patch, "+selected change")
	for _, excluded := range []string{"review this", "binary marker", "too large", "forged"} {
		require.NotContains(t, patch, excluded)
	}
	routeKey(t, a, "esc")
	a.updateInner(ready)
	require.Empty(t, a.workflow.List())
	require.Empty(t, a.jobs.List())
}

func TestWorkflowReviewNoEligibleChangesStartsNoJobs(t *testing.T) {
	a := workflowReviewApp(t)
	require.NoError(t, os.WriteFile(filepath.Join(a.deps.WorkingDir, "code.txt"), []byte("review this {{.item}} sk-test\n"), 0600))
	_, prepare := a.handleWorkflowRun([]string{"review", "target=unstaged"})
	require.NotNil(t, prepare)
	a.updateInner(prepare())
	convContains(t, a, "no eligible unstaged changes")
	require.Empty(t, a.workflow.List())
	require.Empty(t, a.jobs.List())
}

func TestWorkflowReviewRespectsOverridesAndFileTargets(t *testing.T) {
	for _, source := range []string{"user", "project"} {
		t.Run(source, func(t *testing.T) {
			a := workflowReviewApp(t)
			dir, err := config.HomeDir()
			require.NoError(t, err)
			if source == "project" {
				dir = filepath.Join(a.deps.WorkingDir, ".packetcode")
			}
			dir = filepath.Join(dir, "workflows")
			require.NoError(t, os.MkdirAll(dir, 0700))
			const spec = `schema_version = 1
name = "review"
[[phases]]
name = "custom"
[[phases.steps]]
name = "inspect"
prompt = "custom {{.inputs.target}} [{{.inputs.patch}}]"
`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "review.toml"), []byte(spec), 0600))
			run := runWorkflowReview(t, a, `/workflows run review target="the staged diff"`)
			require.Len(t, a.jobs.List(), 1)
			require.Equal(t, "custom the staged diff []", run.Phases[0].Steps[0].Agents[0].Job.Prompt)
		})
	}
	t.Run("file target", func(t *testing.T) {
		a := workflowReviewApp(t)
		run := runWorkflowReview(t, a, `/workflows run review target="the test suite"`)
		for _, reviewer := range run.Phases[0].Steps[0].Agents {
			require.Contains(t, reviewer.Job.Prompt, "the test suite")
			require.NotContains(t, reviewer.Job.Prompt, "diff --git")
		}
	})
}

func TestWorkflowReviewNeverPreparesLocalPatchForRemote(t *testing.T) {
	a := workflowReviewApp(t)
	for _, inherited := range []bool{false, true} {
		a.deps.RemoteWorkspace = inherited
		args := []string{"review", "target=staged"}
		if !inherited {
			args = append([]string{"--computer", "production"}, args...)
		}
		_, cmd := a.handleWorkflowRun(args)
		require.Nil(t, cmd)
		require.Nil(t, a.review)
		convContains(t, a, "requires a local checkout")
		require.Empty(t, a.workflow.List())
		require.Empty(t, a.jobs.List())
	}
}

func TestWorkflowReviewScope(t *testing.T) {
	for _, tc := range []struct{ target, want string }{
		{"the staged diff", "staged"},
		{"Staged", "staged"},
		{"the UNSTAGED   changes", "unstaged"},
		{"the working tree changes", "tracked"},
		{"tracked", "tracked"},
		{"the test suite", ""},
	} {
		scope, err := workflowReviewScope(tc.target)
		require.NoError(t, err)
		require.Equal(t, tc.want, scope)
	}
	for _, target := range []string{"", "the diff against main", "the staged diff for one file", "untracked"} {
		_, err := workflowReviewScope(target)
		require.Error(t, err)
	}
}

func TestWorkflowReviewRemoteDefaultExplainsMissingDiff(t *testing.T) {
	a := workflowReviewApp(t)
	a.deps.RemoteWorkspace = true
	a.workflowLoader = workflow.NewRemoteLoader()
	run := runWorkflowReview(t, a, "/workflows run review")
	convContains(t, a, "No Git diff is available")
	for _, reviewer := range run.Phases[0].Steps[0].Agents {
		require.Contains(t, reviewer.Job.Prompt, "no Git diff available")
		require.NotContains(t, reviewer.Job.Prompt, "review this")
	}
}
