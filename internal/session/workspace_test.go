package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
)

func TestWorkspaceListAndContinue(t *testing.T) {
	m := NewManager(t.TempDir())
	root, err := CanonicalLocalRoot(t.TempDir())
	require.NoError(t, err)
	local := Workspace{WorkingDir: root}
	remote := Workspace{WorkingDir: "/srv/app", ComputerID: "dev", WorkspaceIdentity: "pinned"}
	// Newer excluded sessions must never supersede an eligible chat.
	write := func(id string, ws Workspace, empty bool, age int) {
		s := &Session{
			ID: id, Name: "chat", FormatVersion: currentFormatVersion, Provider: "provider", Model: "model",
			WorkingDir: ws.WorkingDir, ComputerID: ws.ComputerID, WorkspaceIdentity: ws.WorkspaceIdentity,
			UpdatedAt: time.Unix(0, int64(age)),
		}
		if !empty {
			s.Messages = []provider.Message{{Role: provider.RoleUser, Content: id}}
		}
		require.NoError(t, writeSessionFile(m.dir, s))
	}
	write("local-old", local, false, 1)
	write("local", local, false, 2)
	write("remote", remote, false, 3)
	write("empty", local, true, 4)
	write("local-job-worker", local, false, 5)
	write("legacy", Workspace{}, false, 6)
	write("other", Workspace{WorkingDir: t.TempDir()}, false, 7)
	write("changed-key", Workspace{WorkingDir: "/srv/app", ComputerID: "dev", WorkspaceIdentity: "other"}, false, 8)
	write("remote-legacy", Workspace{WorkingDir: "/srv/app", ComputerID: "dev"}, false, 9)
	write("remote-job-id", remote, false, 10)
	write("remote-new", Workspace{WorkingDir: "/srv/other", ComputerID: "dev", WorkspaceIdentity: "pinned"}, false, 11)
	list, problems, err := m.ListWorkspace(local, false)
	require.NoError(t, err)
	require.Empty(t, problems)
	require.Len(t, list, 3)
	require.Equal(t, "empty", list[0].ID)
	list, _, err = m.ListWorkspace(local, true)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "legacy", list[0].ID)
	list, _, err = m.ListWorkspace(remote, false)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "remote", list[0].ID)
	fresh, err := m.Continue(local)
	require.NoError(t, err)
	require.Equal(t, "local", fresh.ID)
	fresh, err = m.Continue(remote)
	require.NoError(t, err)
	require.Equal(t, "remote", fresh.ID)
	_, err = m.Continue(Workspace{WorkingDir: t.TempDir()})
	require.ErrorContains(t, err, "no nonempty chats")
	require.Equal(t, "remote", m.Current().ID)
}

func TestWorkspaceCanonicalAliasAndSeparateWorktree(t *testing.T) {
	m := NewManager(t.TempDir())
	root, checkout := t.TempDir(), t.TempDir()
	source, err := m.NewForWorkspace("provider", "model", Workspace{WorkingDir: root})
	require.NoError(t, err)
	source.Messages = []provider.Message{{Role: provider.RoleUser, Content: "turn"}}
	child, err := m.SaveFork(source, checkout)
	require.NoError(t, err)
	got, err := m.Continue(Workspace{WorkingDir: checkout})
	require.NoError(t, err)
	require.Equal(t, child.ID, got.ID)
	_, err = m.Continue(Workspace{WorkingDir: root})
	require.Error(t, err)
	alias := filepath.Join(root, "alias")
	if os.Symlink(checkout, alias) == nil {
		got, err = m.Continue(Workspace{WorkingDir: alias})
		require.NoError(t, err)
		require.Equal(t, child.ID, got.ID)
	}
}

func TestNewWorkspaceFailureDoesNotSwitchChats(t *testing.T) {
	m := NewManager(t.TempDir())
	current, err := m.New("provider", "model")
	require.NoError(t, err)
	_, err = m.NewForWorkspace("provider", "model", Workspace{WorkingDir: filepath.Join(t.TempDir(), "missing")})
	require.Error(t, err)
	require.Equal(t, current, m.Current())
}
