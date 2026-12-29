package app

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/permissions"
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
	u := &testUpdater{Client: update.New("0.9.1", t.TempDir())}
	a.deps.Updater = u
	a.resize(95, 32)
	return a, u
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
			case "permission":
				convContains(t, a, "/update sudo")
				_, elevate := a.handleUpdate([]string{"sudo"})
				require.NotNil(t, elevate) // never execute an elevated command in tests
			}
		})
	}
}
