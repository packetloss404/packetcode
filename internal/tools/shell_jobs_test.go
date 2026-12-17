package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/toolout"
)

const fakeJobKey = "test-job-key-9e53"

func TestShellStopPendingUntilExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	j := &shellJob{id: "sh_test", status: "running", cancel: cancel, done: make(chan struct{})}
	s := &ShellJobs{jobs: []*shellJob{j}}
	expired, expire := context.WithCancel(context.Background())
	expire()
	_, err := s.Stop(expired, j.id)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, ctx.Err())
	pending, wait, err := s.RequestStop(j.id)
	require.NoError(t, err)
	require.True(t, pending)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.True(t, s.Running())
	_, err = wait(expired)
	require.ErrorContains(t, err, "teardown unconfirmed")
	status, err := s.Status(j.id)
	require.NoError(t, err)
	require.Contains(t, status, "waiting for exit")
	output, err := s.Output(j.id, 0, 0)
	require.NoError(t, err)
	require.Contains(t, output, "waiting for exit")
	j.status = "shell exited · process tree NOT confirmed stopped"
	close(j.done)
	pending, _, err = s.RequestStop(j.id)
	require.NoError(t, err)
	require.False(t, pending)
	s.jobs = nil // a chat switch cannot redirect the original waiter
	status, err = wait(context.Background())
	require.NoError(t, err)
	require.Contains(t, status, "NOT confirmed stopped")
	require.NotContains(t, status, "waiting")
}

func shellTestRig(t *testing.T) (*Registry, *ShellJobs, *toolout.Store) {
	t.Helper()
	store, err := toolout.Open(t.TempDir(), toolout.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	reg := NewRegistry()
	reg.Register(NewExecuteCommandTool(t.TempDir()))
	reg.Register(NewReadToolOutputTool(store))
	s := EnableShellJobs(reg, "test-session", redact.New(fakeJobKey))
	require.NotNil(t, s)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return reg, s, store
}

func runShellTestTool(t *testing.T, reg *Registry, name string, args map[string]any) ToolResult {
	t.Helper()
	tool, ok := reg.Get(name)
	require.True(t, ok)
	body, err := json.Marshal(args)
	require.NoError(t, err)
	res, err := tool.Execute(context.Background(), body)
	require.NoError(t, err)
	return res
}

func longShellCommand() string {
	if runtime.GOOS == "windows" {
		return "echo ready-" + fakeJobKey + "& ping -n 31 127.0.0.1 >NUL"
	}
	return "echo ready-" + fakeJobKey + "; sleep 30"
}

func TestBackgroundShellLifetimeAndControlTools(t *testing.T) {
	reg, s, _ := shellTestRig(t)
	cmd := shellTool(reg)
	require.True(t, cmd.RequiresApproval())
	require.Contains(t, string(cmd.Schema()), "background")
	stop, _ := reg.Get("job_kill")
	require.True(t, stop.RequiresApproval())
	turn, cancel := context.WithCancel(context.Background())
	args, err := json.Marshal(executeCommandParams{Command: longShellCommand(), Background: true})
	require.NoError(t, err)
	started, err := cmd.Execute(turn, args)
	cancel()
	require.NoError(t, err)
	require.False(t, started.IsError, started.Content)
	id := started.Metadata["id"].(string)
	require.True(t, s.Running())
	require.Eventually(t, func() bool {
		text, err := s.Output(id, -1, 0)
		return err == nil && strings.Contains(text, "\nready-[REDACTED]")
	}, 5*time.Second, 20*time.Millisecond)
	status := runShellTestTool(t, reg, "job_status", map[string]any{})
	require.Contains(t, status.Content, id)
	require.Contains(t, status.Content, "running")
	require.NotContains(t, status.Content, fakeJobKey)
	out := runShellTestTool(t, reg, "job_output", map[string]any{"id": id, "offset": 0, "limit": 5})
	require.True(t, strings.HasSuffix(out.Content, "\nready"), out.Content)
	require.NotContains(t, out.Content, fakeJobKey)
	require.Contains(t, out.Content, "next_offset 5")
	other, _, _ := shellTestRig(t)
	for _, name := range []string{"job_output", "job_status", "job_kill"} {
		require.True(t, runShellTestTool(t, other, name, map[string]any{"id": id}).IsError)
		require.True(t, runShellTestTool(t, reg, name, map[string]any{"id": "1234"}).IsError)
	}
	stopped := runShellTestTool(t, reg, "job_kill", map[string]any{"id": id})
	require.False(t, stopped.IsError, stopped.Content)
	require.Contains(t, stopped.Content, "process tree")
	require.False(t, s.Running())
	ResetShellJobs(reg, "another-session")
	_, err = s.Status(id)
	require.Error(t, err)
}

func TestBackgroundShellDeadlineAndSessionDrain(t *testing.T) {
	reg, s, _ := shellTestRig(t)
	call := func(timeout int) ToolResult {
		return runShellTestTool(t, reg, "execute_command", map[string]any{"command": longShellCommand(), "background": true, "timeout_sec": timeout})
	}
	require.True(t, call(86401).IsError)
	require.True(t, call(-1).IsError)
	timed := call(1)
	require.False(t, timed.IsError, timed.Content)
	require.Eventually(t, func() bool { return !s.Running() }, 6*time.Second, 20*time.Millisecond)
	text, err := s.Status(timed.Metadata["id"].(string))
	require.NoError(t, err)
	require.Contains(t, text, "timed out")
	var done []chan struct{}
	for range maxShellJobs {
		res := call(0)
		require.False(t, res.IsError, res.Content)
		done = append(done, s.jobs[len(s.jobs)-1].done)
	}
	require.True(t, call(0).IsError)
	ResetShellJobs(reg, "new")
	for _, d := range done {
		select {
		case <-d:
		default:
			t.Fatal("command still active after session switch")
		}
	}
	require.False(t, s.Running())
	require.False(t, call(0).IsError)
	require.NoError(t, s.Close())
	require.False(t, s.Running())
	require.True(t, call(0).IsError)
}

func TestBackgroundShellDisabledAndInvalidCWD(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry()
	reg.Register(NewExecuteCommandTool(root))
	require.Nil(t, ShellJobsFor(reg))
	require.False(t, ShellJobsFor(nil).Running())
	require.NotContains(t, string(shellTool(reg).Schema()), "background")
	args := map[string]any{"command": shellEcho("no"), "background": true}
	require.True(t, runShellTestTool(t, reg, "execute_command", args).IsError)
	s := EnableShellJobs(reg, "session", nil)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	args["cwd"] = "../"
	require.True(t, runShellTestTool(t, reg, "execute_command", args).IsError)
	require.False(t, s.Running())
}

func TestShellOutputRedactedBeforeStreamAndSpill(t *testing.T) {
	reg, _, store := shellTestRig(t)
	cmd := shellTool(reg)
	data := strings.Repeat("a", 32764) + fakeJobKey + "\n" + strings.Repeat("test line\n", 32000) + "token=unknown123\nlast line\n"
	require.NoError(t, os.WriteFile(filepath.Join(cmd.Root, "large.txt"), []byte(data), 0600))
	line := "cat large.txt"
	if runtime.GOOS == "windows" {
		line = "type large.txt"
	}
	body, err := json.Marshal(map[string]any{"command": line})
	require.NoError(t, err)
	sink := &recordingSink{}
	result, err := cmd.ExecuteStreaming(context.Background(), body, sink)
	require.NoError(t, err)
	require.False(t, result.IsError, result.Content)
	chunks, _ := sink.snapshot()
	streamed := strings.Join(chunks, "")
	require.NotContains(t, streamed, fakeJobKey)
	require.NotContains(t, streamed, "unknown123")
	require.Contains(t, streamed, "[REDACTED]")
	handle := regexp.MustCompile(`out_[0-9a-f]{32}`).FindString(result.Content)
	require.NotEmpty(t, handle)
	require.Contains(t, result.Content, "last line")
	page, ok := store.Read(handle, 32700, 220)
	require.True(t, ok)
	require.Contains(t, page.Text, "[REDACTED]")
	require.NotContains(t, page.Text, fakeJobKey)
	out := runShellTestTool(t, reg, "read_tool_output", map[string]any{"handle": handle, "offset": page.Total - 200})
	require.NotContains(t, out.Content, "unknown123")
	require.Contains(t, out.Content, "last line")
	ResetShellJobs(reg, "another")
	_, ok = store.Read(handle, 0, 5)
	require.False(t, ok)
}

func TestBackgroundShellFailureExitReadable(t *testing.T) {
	reg, s, _ := shellTestRig(t)
	line := "echo partial; exit 7"
	if runtime.GOOS == "windows" {
		line = "echo partial& exit /b 7"
	}
	result := runShellTestTool(t, reg, "execute_command", map[string]any{"command": line, "background": true})
	require.False(t, result.IsError, result.Content)
	require.Eventually(t, func() bool { return !s.Running() }, 5*time.Second, 10*time.Millisecond)
	out, err := s.Output(result.Metadata["id"].(string), -1, 0)
	require.NoError(t, err)
	require.Contains(t, out, "failed · exit 7")
	require.Contains(t, out, "\npartial")
}

func TestShellOutputHidesCredentialsStraddlingLongLineBoundary(t *testing.T) {
	for _, label := range []string{"password=", "Authorization: Bearer ", "X-API-Key: ", "https://user:"} {
		for _, split := range []int{0, len(label) / 2, len(label)} {
			var dst strings.Builder
			w := &shellOutput{dst: &dst}
			_, err := w.Write([]byte(strings.Repeat("x", 32767-split) + " " + label[:split]))
			require.NoError(t, err)
			_, err = w.Write([]byte(label[split:] + "unseen-credential@example.invalid\nlast message\n"))
			require.NoError(t, err)
			w.finish()
			require.NotContains(t, dst.String(), "unseen-credential")
			require.Contains(t, dst.String(), "last message")
		}
	}
}
