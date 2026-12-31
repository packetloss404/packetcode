package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func scanSource(t *testing.T, a *App, command string) tea.Cmd {
	t.Helper()
	_, cmd := a.updateInner(input.SubmitMsg{Text: command})
	require.NotNil(t, cmd, convText(a))
	_, next := a.updateInner(cmd())
	return next
}

func TestEvidencePreviewWireAndHistory(t *testing.T) {
	a, p := instructionRig(t)
	p.turns[0][0].TextDelta = "Look at [E001:L1] and [E002:L2]"
	dir := a.deps.WorkingDir
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.go"), []byte("sample-marker @private.txt sk-test\n"), 0600))
	scanSource(t, a, "/evidence preview sample.go")
	require.NotNil(t, a.sourcePlan, convText(a))
	require.Empty(t, p.requests)
	require.Empty(t, a.deps.Sessions.Current().Messages)
	code := a.sourcePlan.code
	payload := a.sourcePlan.target.Source.Payload()
	require.Contains(t, convText(a), code)
	require.Contains(t, payload, "sample-marker")
	require.NotContains(t, payload, "sk-test")
	cmd := scanSource(t, a, "/evidence ask "+code+" what happened?\n  @private.txt")
	require.True(t, a.streaming, convText(a))
	newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	require.Len(t, p.requests, 1)
	req := p.requests[0]
	text := req.Messages[len(req.Messages)-1].Content
	require.True(t, strings.HasSuffix(text, payload), text)
	require.Contains(t, text, "what happened?\n  @private.txt")
	require.NotContains(t, text, "private content")
	require.Contains(t, convText(a), "1/2")
	require.NotContains(t, a.deps.Sessions.Current().Messages[0].Content, "sample-marker")
	_, cmd = a.startTurn("next", true)
	newDrainPump(t, a, cmd).RunUntil(3*time.Second, func() bool { return !a.streaming })
	require.Len(t, p.requests, 2)
	for _, m := range p.requests[1].Messages {
		require.NotContains(t, m.Content, "sample-marker")
	}
	require.Nil(t, a.sourcePlan)
}

func TestEvidenceRejectsDriftAndPolicyChange(t *testing.T) {
	a, p := instructionRig(t)
	scanSource(t, a, "/evidence preview private.txt")
	require.NotNil(t, a.sourcePlan, convText(a))
	code := a.sourcePlan.code
	require.NoError(t, os.WriteFile(filepath.Join(a.deps.WorkingDir, "private.txt"), []byte("changed"), 0600))
	scanSource(t, a, "/evidence ask "+code+" review")
	require.Contains(t, convText(a), "Stale source")
	require.Empty(t, p.requests)
	scanSource(t, a, "/evidence preview private.txt")
	code = a.sourcePlan.code
	policy, err := permissions.New(config.PermissionConfig{Tools: map[string]string{"read_file": "deny"}})
	require.NoError(t, err)
	a.setSessionPermissionPolicy(policy)
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/evidence ask " + code + " review"})
	require.Nil(t, cmd)
	require.Empty(t, p.requests)
	require.Empty(t, a.deps.Sessions.Current().Messages)
}

func TestRepositoryReviewPinnedComponents(t *testing.T) {
	a := workflowReviewApp(t)
	dir := a.deps.WorkingDir
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "source.go"), []byte("func FromComponent() {}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("before"), 0600))
	git("add", "code.txt", "sub/source.go", "dirty.txt")
	git("-c", "user.name=local", "-c", "user.email=test@example.invalid", "commit", "-qm", "test", "--no-gpg-sign")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("after"), 0600))
	scanSource(t, a, "/repo-review plan .")
	require.NotNil(t, a.sourcePlan, convText(a))
	src := a.sourcePlan.target.Source
	require.Equal(t, git("rev-parse", "HEAD"), src.Commit)
	require.Contains(t, src.Coverage, "1 modified")
	require.Len(t, src.Excerpts, 2)
	require.Empty(t, a.jobs.List())
	run := runWorkflowReview(t, a, "/repo-review run "+a.sourcePlan.code)
	jobs := run.Phases[0].Steps[0].Agents
	require.Len(t, jobs, 2)
	for _, j := range jobs {
		require.Contains(t, j.Job.Prompt, src.Commit)
		require.NotContains(t, j.Job.Prompt, "never-preview")
		require.NotContains(t, j.Job.Prompt, "untracked content")
		require.NotContains(t, j.Job.Prompt, "sk-test")
		require.NotEqual(t, strings.Contains(j.Job.Prompt, "FromComponent"), strings.Contains(j.Job.Prompt, "{{.item}}"))
	}
	summary := run.Phases[1].Steps[0].Agents[0].Job.Prompt
	require.Contains(t, summary, "review reply")
	require.Contains(t, summary, src.Commit)
	require.Contains(t, summary, "source.go")
	require.NotContains(t, summary, "FromComponent")
	a.handleWorkflowUpdate(run)
	require.Contains(t, convText(a), "2/2 component jobs")
	require.Contains(t, convText(a), "/jobs "+jobs[0].JobID)
}
