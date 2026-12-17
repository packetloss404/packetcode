package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/input"
)

func TestWorktreeConfirmationGuards(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	t.Setenv(config.HomeEnv, r.tmp)
	a.streaming = true
	_, cmd := a.updateInner(input.SubmitMsg{Text: "/worktree list"})
	require.NotNil(t, cmd)
	require.False(t, a.worktreeBusy)
	_, cmd = a.handleWorktree([]string{"apply", "abcdef12"})
	require.Nil(t, cmd)
	a.streaming = false
	_, cmd = a.handleWorktree([]string{"cleanup", "abcdef12", "--yes"})
	require.Nil(t, cmd)
	convContains(t, a, "preview first")
	a.transfer = transferPreview{"cleanup", "abcdef12", r.sessions.Current().ID, "old", time.Now().Add(-time.Minute)}
	_, cmd = a.handleWorktree([]string{"cleanup", "abcdef12", "--yes"})
	require.Nil(t, cmd)
	a.planMode = true
	_, cmd = a.handleWorktree([]string{"cleanup", "abcdef12", "--yes"})
	require.Nil(t, cmd)
	convContains(t, a, "writable")
	a.planMode = false
	_, cmd = a.handleWorktree([]string{"apply", "abcdef12"})
	require.True(t, a.worktreeBusy)
	require.NotNil(t, cmd)
	a.updateInner(tea.KeyMsg{Type: tea.KeyEsc})
	a.updateInner(cmd())
	require.False(t, a.worktreeBusy)
	require.Empty(t, a.transfer.hash)
	a.deps.RemoteWorkspace = true
	_, cmd = a.handleWorktree(nil)
	require.Nil(t, cmd)
	convContains(t, a, "only local")
}

func TestWorktreeForkApplyAndCleanup(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	t.Setenv(config.HomeEnv, r.tmp)
	dir := newReviewProject(t, r)
	out, err := exec.Command("git", "-C", dir, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-qam", "base").CombinedOutput()
	require.NoError(t, err, string(out))
	require.NoError(t, os.Remove(filepath.Join(dir, "new.txt")))
	_, cmd := a.handleFork([]string{"--worktree"})
	reply := cmd().(forkReady)
	require.NoError(t, reply.err)
	a.updateInner(reply)
	id := filepath.Base(reply.dir)
	run := func(args string) {
		t.Helper()
		_, cmd := a.updateInner(input.SubmitMsg{Text: "/worktree " + args})
		require.NotNil(t, cmd, convText(a))
		a.updateInner(cmd())
		require.False(t, a.worktreeBusy)
	}
	file := filepath.Join(reply.dir, "from-fork.txt")
	require.NoError(t, os.WriteFile(file, []byte("new file"), 0600))
	run("list")
	convContains(t, a, id)
	run("apply " + id)
	require.NotEmpty(t, a.transfer.hash, convText(a))
	require.NoFileExists(t, filepath.Join(dir, "from-fork.txt"))
	run("apply " + id + " --yes")
	require.FileExists(t, filepath.Join(dir, "from-fork.txt"))
	require.Empty(t, a.transfer.hash)
	run("cleanup " + id)
	require.Empty(t, a.transfer.hash)
	require.FileExists(t, file)
	require.NoError(t, os.Remove(file))
	run("cleanup " + id)
	run("cleanup " + id + " --yes")
	require.NoDirExists(t, reply.dir)
}

func TestShellSlashAndCheckpointWiring(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	_, cmd := a.handleShell(nil)
	require.Nil(t, cmd)
	convContains(t, a, "interactive local")
	root := newReviewProject(t, r)
	wireAgent(r, r.prov, tools.NewExecuteCommandTool(root))
	a.agent.SetApprover(agent.AutoApprove())
	shell := tools.EnableShellJobs(a.deps.Tools, r.sessions.Current().ID, r.cfg.OutputFilter())
	require.NotNil(t, shell)
	t.Cleanup(func() { require.NoError(t, shell.Close()) })
	a.updateInner(input.SubmitMsg{Text: "/shell"})
	convContains(t, a, "No background shell jobs")
	a.updateInner(input.SubmitMsg{Text: "/shell output unknown -1"})
	convContains(t, a, "non-negative")
	_, cmd = a.handleShell([]string{"stop", "unknown"})
	require.Nil(t, cmd)
	convContains(t, a, "--yes")
	_, cmd = a.handleShell([]string{"stop", "unknown", "--yes"})
	require.Nil(t, cmd)
	convContains(t, a, "unknown or expired")
	require.NotContains(t, convText(a), "stop requested")
	r.prov.turns = [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{ID: "shell", Name: "execute_command"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{ArgumentsDelta: `{"command":"echo hello > created.txt"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{}},
			{Type: provider.EventDone},
		},
		{{Type: provider.EventTextDelta, TextDelta: "done"}, {Type: provider.EventDone}},
	}
	_, cmd = a.startTurn("write test file", true)
	newDrainPump(t, a, cmd).RunUntil(15*time.Second, func() bool { return !a.streaming })
	require.False(t, a.streaming)
	require.FileExists(t, filepath.Join(root, "created.txt"))
	s := r.sessions.Current()
	point, ok := a.backups.TurnCheckpoint(s.ID, s.Cache.CompactionGeneration, 0)
	require.True(t, ok)
	captured, _ := point.Coverage()
	require.True(t, captured)
	_, err := r.sessions.Rewind(s.ID, s.UpdatedAt, 0, root, &point)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(root, "created.txt"))
	cmdTool, _ := a.deps.Tools.Get("execute_command")
	command := `{"command":"sleep 30","background":true}`
	if runtime.GOOS == "windows" {
		command = `{"command":"ping -n 31 127.0.0.1 >NUL","background":true}`
	}
	result, err := cmdTool.Execute(context.Background(), []byte(command))
	require.NoError(t, err)
	require.False(t, result.IsError)
	id := result.Metadata["id"].(string)
	_, cmd = a.handleShell([]string{"stop", id, "--yes"})
	require.NotNil(t, cmd)
	convContains(t, a, id+" · stop requested · waiting for exit")
	a.updateInner(cmd())
	convContains(t, a, id+" · shell exited after stop request · process tree")
	result, err = cmdTool.Execute(context.Background(), []byte(`{"command":"echo test","background":true}`))
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.NoError(t, a.rebindSessionScopedTools(r.sessions.Current().ID))
	status, err := shell.Status("")
	require.NoError(t, err)
	require.Contains(t, status, "No background shell jobs")
}
