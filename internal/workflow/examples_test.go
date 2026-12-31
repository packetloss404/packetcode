package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/provider"
)

// The examples use an explicit verifier. Exercise the distributed TOML
// unchanged against an offline provider registered under its configured slug.
type exampleVerifier struct{ fakeProvider }

func (*exampleVerifier) Slug() string { return "codex" }
func (*exampleVerifier) ListModels(context.Context) ([]provider.Model, error) {
	return []provider.Model{{ID: "gpt-6.3-astra"}}, nil
}
func (*exampleVerifier) ChatCompletion(_ context.Context, _ provider.ChatRequest) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 2)
	ch <- provider.StreamEvent{Type: provider.EventTextDelta, TextDelta: `<packetcode-workflow-verdict>{"version":1,"verdict":"pass","reason":"scripted review"}</packetcode-workflow-verdict>`}
	ch <- provider.StreamEvent{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}}
	close(ch)
	return ch, nil
}

func TestWorkflowExamplesLoadAndRunOffline(t *testing.T) {
	t.Setenv("PACKETCODE_HOME", t.TempDir())
	examples, err := filepath.Glob(filepath.Join("..", "..", "examples", "workflows", "*.toml"))
	require.NoError(t, err)
	want := map[string]struct{ jobs, stages, writers, verified int }{
		"change-impact":    {4, 0, 0, 0},
		"release-evidence": {5, 2, 0, 1},
		"docs-candidate":   {5, 2, 1, 1},
	}
	require.Len(t, examples, len(want))
	for _, file := range examples {
		name := strings.TrimSuffix(filepath.Base(file), ".toml")
		t.Run(name, func(t *testing.T) {
			expected, ok := want[name]
			require.True(t, ok)
			root := initWorkflowGitRepo(t)
			dir := filepath.Join(root, ".packetcode", "workflows")
			require.NoError(t, os.MkdirAll(dir, 0700))
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.Base(file)), data, 0600))
			loader := NewLoader(root)
			require.Contains(t, loader.List(), name)
			wf, err := loader.Load(name)
			require.NoError(t, err)
			require.Equal(t, CurrentSchemaVersion, wf.SchemaVersion)
			require.Equal(t, name, wf.Name)
			require.Len(t, wf.Stages, expected.stages)
			mgr := newTestManager(t, &fakeProvider{}, func(cfg *jobs.Config) {
				cfg.Root, cfg.WorktreesDir, cfg.Tools = root, t.TempDir(), workflowToolRegistry(root)
				cfg.Registry.Register(&exampleVerifier{})
			})
			e := NewEngine(mgr)
			run, err := e.Start(t.Context(), wf)
			require.NoError(t, err)
			for i := range wf.Stages {
				s := waitRun(t, e, run.ID, RunWaiting, 20*time.Second)
				require.Equal(t, i+1, s.Confirmation.Stage)
				if i == 0 {
					require.Empty(t, mgr.List())
				}
				require.NoError(t, e.Confirm(run.ID, i+1))
			}
			done := waitRun(t, e, run.ID, RunCompleted, 20*time.Second)
			require.Len(t, mgr.List(), expected.jobs)
			writers, verified := 0, 0
			for _, job := range mgr.List() {
				if job.AllowWrite {
					writers++
					require.NotEmpty(t, job.WorktreePath)
				}
				require.NotContains(t, job.Prompt, "<no value>")
			}
			for _, phase := range done.Phases {
				for _, step := range phase.Steps {
					if step.Verification == VerificationPassed {
						verified++
					}
				}
			}
			require.Equal(t, expected.writers, writers)
			require.Equal(t, expected.verified, verified)
		})
	}
}
