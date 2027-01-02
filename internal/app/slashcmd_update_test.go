package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/ui/components/input"
	"github.com/packetcode/packetcode/internal/update"
)

type testUpdater struct {
	*update.Client
	automatic, checks, installs int
	err                         error
	admin                       bool
}

func (u *testUpdater) AutomaticEnabled() bool { return true }
func (u *testUpdater) AdminCommand() *exec.Cmd {
	if u.admin {
		return exec.Command("unused-test-command")
	}
	return nil
}
func (u *testUpdater) Check(ctx context.Context, auto bool) (update.Release, error) {
	if auto {
		u.automatic++
	} else {
		u.checks++
	}
	return update.Release{Tag: "v0.10.0", Notes: "Important changes"}, ctx.Err()
}
func (u *testUpdater) Install(ctx context.Context, r update.Release) error {
	u.installs++
	return u.err
}

func updateRig(t *testing.T) (*App, *testUpdater) {
	t.Helper()
	a := newTestApp(t).app
	return a, wireTestUpdater(t, a)
}

func wireTestUpdater(t *testing.T, a *App) *testUpdater {
	t.Helper()
	u := &testUpdater{Client: update.New("0.9.1", t.TempDir())}
	a.deps.Updater = u
	a.resize(95, 32)
	return u
}

func TestUpdateNoticeAndCommands(t *testing.T) {
	a, u := updateRig(t)
	cmd := a.automaticUpdateCheck()
	require.NotNil(t, cmd)
	_, next := a.updateInner(cmd())
	require.NotNil(t, next)
	require.Contains(t, a.View(), "v0.10.0")
	require.Contains(t, a.View(), "/update notes")
	require.Equal(t, 1, u.automatic)
	require.Zero(t, u.installs)
	for _, suffix := range []string{"check", "notes"} {
		_, cmd = a.updateInner(input.SubmitMsg{Text: "/update " + suffix})
		require.NotNil(t, cmd)
		_, next = a.updateInner(cmd())
		require.Nil(t, next)
	}
	convContains(t, a, "Important changes")
	require.Zero(t, u.installs)
	require.Equal(t, 2, u.checks)
	_, cmd = a.updateInner(input.SubmitMsg{Text: "/update anything"})
	require.Nil(t, cmd)
	_, cmd = a.updateInner(input.SubmitMsg{Text: "/loop 1m /update"})
	require.Nil(t, cmd)
	require.Empty(t, a.loops)
}

func TestUpdateRestartsOnlySavedChat(t *testing.T) {
	a, u := updateRig(t)
	id := a.deps.Sessions.Current().ID
	typeRunes(t, a, "/update")
	_, submit := a.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, submit)
	_, cmd := a.updateInner(submit())
	require.NotNil(t, cmd)
	require.True(t, a.updates.installing)
	_, quit := a.updateInner(cmd())
	require.Equal(t, 1, u.installs)
	require.NotNil(t, quit)
	require.IsType(t, tea.QuitMsg{}, quit())
	require.Equal(t, id, a.UpdateRestart().SessionID)
	require.Equal(t, u.Executable(), a.UpdateRestart().Path)
	require.False(t, a.UpdateRestart().InPlace)
}

func TestUpdateRechecksSavedChat(t *testing.T) {
	for _, change := range []string{"deleted", "unreadable", "changed"} {
		t.Run(change, func(t *testing.T) {
			r := newTestApp(t)
			a := r.app
			u := wireTestUpdater(t, a)
			id := r.sessions.Current().ID
			dir := filepath.Join(r.tmp, "sessions")
			other := session.NewManager(dir)
			_, cmd := a.handleUpdate(nil)
			require.NotNil(t, cmd)
			msg := cmd()

			switch change {
			case "deleted":
				require.NoError(t, other.Delete(id))
			case "unreadable":
				require.NoError(t, os.WriteFile(filepath.Join(dir, id+".json"), []byte("{"), 0600))
			case "changed":
				_, err := other.Load(id)
				require.NoError(t, err)
				require.NoError(t, other.Rename("elsewhere"))
			}

			_, quit := a.updateInner(msg)
			require.Nil(t, quit)
			require.Empty(t, a.UpdateRestart())
			require.Equal(t, id, r.sessions.Current().ID)
			convContains(t, a, "Installed v0.10.0")
			convContains(t, a, "/sessions health")
			require.NotContains(t, convText(a), "--resume")
			_, blocked := a.handleUpdate(nil)
			require.Nil(t, blocked)
			require.False(t, a.updates.installing)
			require.Equal(t, 1, u.checks)
			if change == "deleted" {
				require.NoFileExists(t, filepath.Join(dir, id+".json"))
			}
		})
	}
}

func TestUpdateWaitsForUnsavedJob(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	u := wireTestUpdater(t, a)
	m := wireJobsManagerForSlashTest(t, r)
	timeout := testwait.Timeout(5 * time.Second)
	t.Cleanup(func() { require.NoError(t, m.Shutdown(timeout)) })
	r.prov.turns = [][]provider.StreamEvent{{
		{Type: provider.EventTextDelta, TextDelta: "complete"},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 2, OutputTokens: 1}},
	}}
	terminal := make(chan struct{})
	ready := sync.OnceFunc(func() { close(terminal) })
	m.Subscribe(func(s jobs.Snapshot) {
		if s.State.IsTerminal() {
			ready()
		}
	})
	job, issue := m.Spawn(jobs.SpawnRequest{Prompt: "check"})
	require.Nil(t, issue)
	select {
	case <-terminal:
	case <-time.After(timeout):
		t.Fatal("job did not finish")
	}
	_, cmd := a.handleUpdate(nil)
	require.NotNil(t, cmd)
	msg := cmd()

	// The completed job is still visible, but saving its new result status
	// fails while the durable record is unavailable.
	path := filepath.Join(r.tmp, "jobs", job.ID+".json")
	require.NoError(t, os.Rename(path, path+".held"))
	t.Cleanup(func() {
		if _, err := os.Stat(path + ".held"); err == nil {
			require.NoError(t, os.Rename(path+".held", path))
		}
	})
	_, ok := m.MarkResultSeen(job.ID)
	require.True(t, ok)
	s, _ := m.Get(job.ID)
	require.True(t, s.Unsaved)
	require.Zero(t, m.ActiveCount())
	_, quit := a.updateInner(msg)
	require.Nil(t, quit)
	require.Empty(t, a.UpdateRestart())
	convContains(t, a, "Installed v0.10.0")
	convContains(t, a, "/jobs retry")
	convContains(t, a, "restart manually with packetcode --resume "+r.sessions.Current().ID)

	_, blocked := a.handleUpdate(nil)
	require.Nil(t, blocked)
	require.Equal(t, 1, u.installs)
	require.False(t, a.updates.installing)
	require.NoError(t, os.Rename(path+".held", path))
	a.handleJobsCommand([]string{"retry"})
	convContains(t, a, "1 saved")
	id, reason := a.updateChat()
	require.Empty(t, reason)
	require.Equal(t, r.sessions.Current().ID, id)
	require.Equal(t, int32(1), atomic.LoadInt32(&r.prov.turnIdx))
}

// The restarted process only gets --permission-mode. It must never end up with
// looser limits than the session it replaces.
func TestUpdateRestartKeepsPermissionLimits(t *testing.T) {
	finish := func(t *testing.T, pc config.PermissionConfig, launch permissions.Profile, change ...string) (*App, bool) {
		t.Helper()
		a, _ := updateRig(t)
		a.deps.Config = config.Default()
		a.deps.Config.Permissions = pc
		policy, err := permissions.ForTUI(a.deps.Config, false, launch)
		require.NoError(t, err)
		a.permissionBase = policy
		a.setPermissionPolicy(policy)
		for _, command := range change {
			a.updateInner(input.SubmitMsg{Text: command})
		}
		_, cmd := a.handleUpdate(nil)
		require.NotNil(t, cmd)
		_, quit := a.finishUpdate(cmd().(updateDone))
		return a, quit != nil
	}
	allowAll := config.PermissionConfig{Default: "allow"}
	for name, tc := range map[string]struct {
		config config.PermissionConfig
		launch permissions.Profile
		change []string
		mode   string
	}{
		"unchanged":                   {},
		"launch flag, same profile":   {config: allowAll, launch: permissions.ProfileAsk, mode: "ask"},
		"mode chosen in the session":  {change: []string{"/permissions profile read_only"}, mode: "read_only"},
		"remembered approval is lost": {change: []string{"/permissions rule write_file allow"}},
		"bypass over a launch flag":   {config: allowAll, launch: permissions.ProfileAsk, change: []string{"/trust on"}, mode: "ask"},
	} {
		t.Run(name, func(t *testing.T) {
			a, restarted := finish(t, tc.config, tc.launch, tc.change...)
			require.True(t, restarted)
			require.Equal(t, tc.mode, a.UpdateRestart().Mode)
		})
	}
	for name, change := range map[string][]string{
		"session deny":              {"/permissions rule write_file deny"},
		"session ask":               {"/permissions rule write_file ask"},
		"session deny under bypass": {"/permissions rule write_file deny", "/trust on"},
	} {
		t.Run(name, func(t *testing.T) {
			a, restarted := finish(t, config.PermissionConfig{}, "", change...)
			require.False(t, restarted)
			require.Empty(t, a.UpdateRestart().Path)
			convContains(t, a, "drop permission limits")
			convContains(t, a, a.deps.Sessions.Current().ID)
		})
	}
}

func TestUpdateKeepsDedicatedWindow(t *testing.T) {
	a, _ := updateRig(t)
	a.deps.DedicatedTerminal = true
	_, cmd := a.handleUpdate(nil)
	_, quit := a.finishUpdate(cmd().(updateDone))
	require.NotNil(t, quit)
	require.True(t, a.UpdateRestart().InPlace)
}

func TestUpdateAutocompleteDoesNotInstallOnPartialOrTab(t *testing.T) {
	for _, tc := range []struct {
		text string
		key  tea.KeyType
	}{{"/upda", tea.KeyEnter}, {"/update", tea.KeyTab}} {
		a, u := updateRig(t)
		typeRunes(t, a, tc.text)
		_, cmd := a.handleKey(tea.KeyMsg{Type: tc.key})
		require.Nil(t, cmd)
		require.Equal(t, "/update ", a.input.Value())
		require.Zero(t, u.installs)
	}
}

func TestUpdateProtectsActiveWork(t *testing.T) {
	for name, busy := range map[string]func(*App){
		"streaming": func(a *App) { a.streaming = true },
		"queue":     func(a *App) { a.queueInput("draft") },
		"parked":    func(a *App) { a.parkedInputs = map[string][]queuedInput{"chat": {{Text: "draft"}}} },
		"plan":      func(a *App) { a.planMode = true },
		"review":    func(a *App) { a.review = &reviewRequest{} },
		"download":  func(a *App) { a.ollamaPull = &ollamaPull{} },
	} {
		t.Run(name, func(t *testing.T) {
			a, u := updateRig(t)
			busy(a)
			_, cmd := a.handleUpdate(nil)
			require.Nil(t, cmd)
			require.Zero(t, u.installs)
			require.False(t, a.updates.installing)
		})
	}
}

func TestUpdateCancellationAndFailureDoNotQuit(t *testing.T) {
	for _, kind := range []string{"escape", "failed", "typing", "permission"} {
		t.Run(kind, func(t *testing.T) {
			a, u := updateRig(t)
			u.admin = true
			_, blocked := a.handleUpdate([]string{"sudo"})
			require.Nil(t, blocked)
			_, cmd := a.handleUpdate(nil)
			require.NotNil(t, cmd)
			switch kind {
			case "escape":
				a.updateInner(tea.KeyMsg{Type: tea.KeyEsc})
			case "failed":
				u.err = errors.New("signature verification failed")
			case "typing":
				a.updateInner(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("draft")})
			case "permission":
				u.err = update.ErrPermission
			}
			_, quit := a.updateInner(cmd())
			require.Nil(t, quit)
			require.False(t, a.updates.installing)
			require.Empty(t, a.UpdateRestart().SessionID)
			switch kind {
			case "escape":
				require.Zero(t, u.installs)
			case "typing":
				require.Equal(t, "draft", a.input.Value())
				convContains(t, a, "restart manually with packetcode --resume "+a.deps.Sessions.Current().ID)
			case "permission":
				convContains(t, a, "/update sudo")
				_, elevate := a.handleUpdate([]string{"sudo"})
				require.NotNil(t, elevate) // never execute an elevated command in tests
			}
		})
	}
}
