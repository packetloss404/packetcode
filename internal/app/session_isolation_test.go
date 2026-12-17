package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/toolout"
	"github.com/packetcode/packetcode/internal/tools"
	"github.com/packetcode/packetcode/internal/ui/components/picker"
)

func TestJobSessionIDsNeverShadowOrActivateParent(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	parent := r.sessions.Current().ID
	id := parent + "-job-1234"
	job := session.Session{ID: id, WorkingDir: r.tmp, Provider: "fake", Model: "fake-model", Messages: []provider.Message{{Role: provider.RoleUser, Content: "snapshot only"}}}
	data, err := json.Marshal(job)
	require.NoError(t, err)
	path := filepath.Join(r.tmp, "sessions", id+".json")
	require.NoError(t, os.WriteFile(path, data, 0o600))

	a.handleNewCommand(nil)
	a.handleResumeCommand([]string{parent[:8]})
	require.Equal(t, parent, r.sessions.Current().ID)
	a.handleNewCommand(nil)
	a.handleSessionsCommand([]string{"resume", parent[:8]})
	require.Equal(t, parent, r.sessions.Current().ID)
	a.handleSessionsCommand([]string{"delete", parent[:8], "--yes"})
	convContains(t, a, "ambiguous prefix")
	require.FileExists(t, filepath.Join(r.tmp, "sessions", parent+".json"))
	a.handleResumeCommand([]string{id})
	convContains(t, a, "job histories cannot be resumed")
	require.Equal(t, parent, r.sessions.Current().ID)
	a.handleSessionsCommand([]string{"resume", id})
	require.Equal(t, parent, r.sessions.Current().ID)

	_, cmd := a.handleFork([]string{parent[:8]})
	require.NotNil(t, cmd)
	a.updateInner(cmd())
	require.Equal(t, parent, r.sessions.Current().ForkedFrom)
	_, cmd = a.handleFork([]string{id})
	require.NotNil(t, cmd)
	a.updateInner(cmd())
	child := r.sessions.Current()
	require.NotEqual(t, id, child.ID)
	require.Equal(t, id, child.ForkedFrom)
	require.Equal(t, job.Messages, child.Messages)
	require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "independent chat"}))
	unchanged, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, unchanged, "resuming and forking must never migrate or mutate worker history")
}

func TestForkJobRequiresVerifiedWorkspace(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	current := r.sessions.Current().ID
	id := current + "-job-4321"
	local := a.workspace()
	remote := session.Workspace{ComputerID: "remote", WorkingDir: "/srv/app", WorkspaceIdentity: "approved"}
	for _, tc := range []struct {
		name           string
		active, source session.Workspace
	}{
		{"unbound", local, session.Workspace{}},
		{"other checkout", local, session.Workspace{WorkingDir: t.TempDir()}},
		{"local to SSH", remote, local},
		{"SSH to local", local, remote},
		{"unpinned", remote, session.Workspace{ComputerID: "remote", WorkingDir: "/srv/app"}},
		{"changed endpoint", remote, session.Workspace{ComputerID: "remote", WorkingDir: "/srv/app", WorkspaceIdentity: "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.deps.ComputerID, a.deps.WorkingDir, a.deps.WorkspaceIdentity = tc.active.ComputerID, tc.active.WorkingDir, tc.active.WorkspaceIdentity
			job := session.Session{ID: id, Provider: "fake", Model: "fake-model", ComputerID: tc.source.ComputerID, WorkingDir: tc.source.WorkingDir, WorkspaceIdentity: tc.source.WorkspaceIdentity}
			data, err := json.Marshal(job)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(r.tmp, "sessions", id+".json"), data, 0o600))
			_, cmd := a.handleFork([]string{id})
			require.NotNil(t, cmd)
			msg := cmd().(forkReady)
			require.Error(t, msg.err)
			a.updateInner(msg)
			require.Equal(t, current, r.sessions.Current().ID)
			records, err := r.sessions.List()
			require.NoError(t, err)
			require.Len(t, records, 2)
		})
	}
}

func TestSessionTransitionsClearAuthorityAndToolState(t *testing.T) {
	for _, step := range []string{"resume", "rewind", "active delete", "SSH resume", "new", "SSH new"} {
		t.Run(step, func(t *testing.T) {
			r := newTestApp(t)
			a := r.app
			if strings.HasPrefix(step, "SSH ") {
				a.deps.ComputerID, a.deps.WorkingDir, a.deps.WorkspaceIdentity = "pc", "/srv/app", "ssh-key"
				a.deps.RemoteWorkspace = true
				a.backups, a.deps.Backups = nil, nil
			}
			target, err := r.sessions.NewForWorkspace("fake", "fake-model", a.workspace())
			require.NoError(t, err)
			_, err = r.sessions.NewForWorkspace("fake", "fake-model", a.workspace())
			require.NoError(t, err)
			require.NoError(t, r.sessions.Rename("source"))
			require.NoError(t, r.sessions.AddMessage(provider.Message{Role: provider.RoleUser, Content: "private"}))
			before := r.sessions.Current()
			a.conversation.AppendUser("private")
			a.recordHistory("private")
			todos := tools.NewTodoStore()
			a.deps.Tools.Register(tools.NewTodoWriteTool(todos))
			todos.Replace([]tools.TodoItem{{Content: "prior"}})
			output, err := toolout.Open(t.TempDir(), toolout.Options{ExcerptLimit: 512})
			require.NoError(t, err)
			t.Cleanup(func() { _ = output.Close() })
			a.deps.Tools.Register(tools.NewReadToolOutputTool(output))
			_, spilled := output.Capture("run", strings.Repeat("old", 1024))
			require.True(t, spilled)
			entries, err := os.ReadDir(output.Dir())
			require.NoError(t, err)
			require.Len(t, entries, 1)
			a.setSessionPermissionPolicy(permissions.DefaultPolicy().WithRule("write_file", permissions.DecisionAllow).
				WithShellRule("echo ok", permissions.DecisionAllow, true).WithRule("execute_command", permissions.DecisionDeny))
			a.handleTrustCommand([]string{"on"})
			a.approver.SetTrust(true)
			switch step {
			case "new", "SSH new":
				a.handleSlashCommand("new", nil, "/new")
				saved, loadErr := r.sessions.ReadSnapshot(before.ID)
				require.NoError(t, loadErr)
				require.Equal(t, before, saved)
				require.Empty(t, r.sessions.Current().Messages)
			case "rewind":
				a.selectRewind(picker.SelectMsg{PickerID: "confirm-rewind", Item: picker.Item{ID: "chat", Extra: rewindTarget{session: before.ID, version: before.UpdatedAt}}})
			case "active delete":
				a.queueInput("delete this draft")
				a.handleSessionsCommand([]string{"delete", before.ID, "--yes"})
				require.Empty(t, a.parkedInputs)
				require.Empty(t, a.queuedInputs)
			default:
				a.resumeSessionByID(target.ID, "resume")
			}
			after := r.sessions.Current()
			require.NotEqual(t, before.ID, after.ID, convText(a))
			require.NoError(t, session.ValidateWorkspace(after, a.deps.ComputerID, a.deps.WorkingDir, a.deps.WorkspaceIdentity))
			require.NotEmpty(t, after.WorkingDir)
			require.False(t, a.approver.IsTrusted())
			require.Nil(t, a.preTrustPolicy)
			require.Equal(t, permissions.ProfileAsk, a.currentPermissionPolicy().Profile())
			require.Len(t, a.currentPermissionPolicy().Rules(), 1)
			require.Equal(t, permissions.DecisionDeny, a.currentPermissionPolicy().Rules()[0].Decision)
			require.Empty(t, todos.List())
			require.Empty(t, a.promptHistory)
			require.NotContains(t, convText(a), "private")
			entries, err = os.ReadDir(output.Dir())
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}

func TestSessionNewRefusesExtraArgsAndActiveTurns(t *testing.T) {
	r := newTestApp(t)
	before := r.sessions.Current()
	r.app.handleNewCommand([]string{"accidental"})
	require.Equal(t, before, r.sessions.Current())
	r.app.streaming = true
	r.app.handleNewCommand(nil)
	require.Equal(t, before, r.sessions.Current())
	r.app.streaming = false
	r.app.handleClearCommand(nil)
	require.Equal(t, before, r.sessions.Current())
}

func TestSessionSwitchDuringPlanCannotRestoreBypassOrWeakenReadOnly(t *testing.T) {
	for _, profile := range []permissions.Profile{permissions.ProfileFull, permissions.ProfileSafe} {
		r := newTestApp(t)
		a := r.app
		a.setSessionPermissionPolicy(permissions.DefaultPolicy().WithProfile(profile))
		a.handlePlanCommand([]string{"on"})
		a.handleNewCommand(nil)
		require.Equal(t, permissions.ProfileSafe, a.currentPermissionPolicy().Profile())
		a.handlePlanCommand([]string{"off"})
		want := permissions.ProfileAsk
		if profile == permissions.ProfileSafe {
			want = permissions.ProfileSafe
		}
		require.Equal(t, want, a.currentPermissionPolicy().Profile())
	}
}

func TestLoopSessionResumeCannotOwnRestoredDrafts(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	original := r.sessions.Current().ID
	a.queueInput("private draft")
	a.handleNewCommand(nil)
	a.handleLoopCommand([]string{"5m", "/resume", original})
	require.Equal(t, original, r.sessions.Current().ID)
	require.Empty(t, a.loops)
	require.True(t, a.queuePaused)
	require.Len(t, a.queuedInputs, 1)
	require.Empty(t, a.queuedInputs[0].SourceLoopID)
}

func TestResumePickerScopesProjectSearchAndLegacy(t *testing.T) {
	r := newTestApp(t)
	a := r.app
	legacy := r.sessions.Current().ID
	_, err := r.sessions.NewForWorkspace("fake", "fake-model", session.Workspace{WorkingDir: t.TempDir()})
	require.NoError(t, err)
	require.NoError(t, r.sessions.Rename("different"))
	local, err := r.sessions.NewForWorkspace("fake", "fake-model", a.workspace())
	require.NoError(t, err)
	require.NoError(t, r.sessions.Rename("example"))
	a.handleNewCommand(nil)
	a.handleResumeCommand(nil)
	require.True(t, a.picker.Visible())
	a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("example")})
	require.Equal(t, local.ID, a.picker.CursorID())
	a.picker.Hide()
	a.handleResumeCommand([]string{"--legacy"})
	require.True(t, a.picker.Visible())
	require.Equal(t, legacy, a.picker.CursorID())
	a.picker.Hide()
	a.handleResumeCommand([]string{legacy[:8]})
	require.Equal(t, legacy, r.sessions.Current().ID)
}

func TestSessionRefusedResumeLeavesOriginalUntouched(t *testing.T) {
	r := newTestApp(t)
	other, err := r.sessions.NewForWorkspace("fake", "fake-mini", session.Workspace{WorkingDir: t.TempDir()})
	require.NoError(t, err)
	current, err := r.sessions.NewForWorkspace("fake", "fake-model", r.app.workspace())
	require.NoError(t, err)
	// Restoring from disk cannot work if the original file disappeared.
	require.NoError(t, os.Remove(filepath.Join(r.tmp, "sessions", current.ID+".json")))
	r.app.queueInput("pending")
	r.app.handleTrustCommand([]string{"on"})
	r.app.resumeSessionByID(other.ID, "resume")
	convContains(t, r.app, "belongs to local workspace")
	require.Equal(t, current.ID, r.sessions.Current().ID)
	require.True(t, r.app.approver.IsTrusted())
	require.Len(t, r.app.queuedInputs, 1)
	_, active := r.reg.Active()
	require.Equal(t, "fake-model", active)
}
