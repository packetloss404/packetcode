//go:build linux && openssh

package jobs

import (
	"context"
	"os"
	"path"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
)

// Run only through scripts/test_openssh.py. One disposable account owns the
// loopback sshd, a synthetic checkout and all worktrees created by these jobs.
func TestOpenSSHWorkspace(t *testing.T) {
	const home = "/home/pcverify"
	const project = "worker's files"
	const root = home + "/checkout/" + project
	pin := os.Getenv("PACKETCODE_TEST_SSH_PIN")
	require.NotEmpty(t, pin, "run scripts/test_openssh.py")
	t.Setenv("SSH_AUTH_SOCK", "")
	computer := func(ws Workspace) computers.Computer {
		return computers.Computer{
			Kind: computers.KindSSH, ID: ws.ComputerID, Name: ws.ComputerName,
			SSHHost: "127.0.0.1", SSHPort: 2222, SSHUser: "pcverify",
			SSHIdentityFile: home + "/client", SSHHostFingerprint: pin,
			ProjectRoots: []string{ws.WorkingDir},
		}
	}
	open := func(ctx context.Context, ws Workspace) (computers.RuntimeBackend, error) {
		return computers.NewSSHBackend(ctx, computer(ws))
	}
	workspace := testRemoteWorkspace("fixture", "pc_fixture", root)
	manager := func(t *testing.T, ws Workspace) *Manager {
		t.Helper()
		mgr, _ := newTestManager(t, &verifyRootProvider{}, func(cfg *Config) {
			cfg.DefaultWorkspace = ws
			cfg.OpenBackend = open
			cfg.Tools = makeMainRegistry(t, cfg.Root)
		})
		return mgr
	}

	t.Run("exclusive SSH lease and reuse", func(t *testing.T) {
		pool := computers.NewSSHManager()
		defer pool.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		lease := func() (computers.RuntimeBackend, string) {
			b, err := pool.Open(ctx, computer(workspace), root)
			require.NoError(t, err)
			// OpenSSH supplies the same client address and port on every channel
			// of a single transport. A second simultaneous connection must differ.
			tuple, err := remoteCommandOutput(ctx, b, `printf '%s' "$SSH_CONNECTION"`)
			require.NoError(t, err)
			require.NotEmpty(t, tuple)
			return b, tuple
		}
		first, id := lease()
		other, otherID := lease()
		require.NotEqual(t, id, otherID)
		require.NoError(t, first.Close())
		next, nextID := lease()
		require.Equal(t, id, nextID)
		data, err := next.ReadFile(ctx, "seed.txt")
		require.NoError(t, err)
		require.Equal(t, "seed\n", string(data))
		require.NoError(t, other.Close())
		require.NoError(t, next.Close())
	})

	t.Run("worktree and read-only verifier", func(t *testing.T) {
		mgr := manager(t, workspace)
		work, perr := mgr.Spawn(SpawnRequest{Prompt: "WORK: write a candidate", AllowWrite: true})
		require.Nil(t, perr)
		completed := waitTerminal(t, mgr, work.ID, StateCompleted)
		require.NotEmpty(t, completed.WorktreePath)
		require.NotEmpty(t, completed.WorktreeBranch)
		primary, err := open(t.Context(), workspace)
		require.NoError(t, err)
		defer primary.Close()
		head, err := remoteCommandOutput(t.Context(), primary, "git rev-parse HEAD")
		require.NoError(t, err)
		require.Equal(t, head, completed.WorktreeBase)
		candidate := workspace
		candidate.WorkingDir = path.Join(completed.WorktreePath, project)
		tree, err := open(t.Context(), candidate)
		require.NoError(t, err)
		defer tree.Close()
		branch, err := remoteCommandOutput(t.Context(), tree, "git branch --show-current")
		require.NoError(t, err)
		require.Equal(t, completed.WorktreeBranch, branch)
		data, err := tree.ReadFile(t.Context(), "candidate.txt")
		require.NoError(t, err)
		require.Equal(t, "candidate content", string(data))

		verify, perr := mgr.Spawn(SpawnRequest{Prompt: "VERIFY: inspect the candidate", VerifyWorktreeOf: work.ID})
		require.Nil(t, perr)
		checked := waitTerminal(t, mgr, verify.ID, StateCompleted)
		require.Contains(t, checked.Summary, "candidate content")
		_, err = tree.ReadFile(t.Context(), "pwned.txt")
		require.ErrorIs(t, err, os.ErrNotExist, "verifier must not edit the worktree")
		status, err := remoteCommandOutput(t.Context(), primary, "git status --porcelain")
		require.NoError(t, err)
		require.Empty(t, status, "the primary checkout must remain clean")
	})

	t.Run("no fallback outside git", func(t *testing.T) {
		ws := workspace
		ws.WorkingDir = home + "/nonrepo"
		mgr := manager(t, ws)
		work, perr := mgr.Spawn(SpawnRequest{Prompt: "WORK: write a candidate", AllowWrite: true})
		require.Nil(t, perr)
		failed := waitTerminal(t, mgr, work.ID, StateFailed)
		require.Contains(t, failed.Error, "remote worktree repo check")
		require.Empty(t, failed.WorktreePath)
		require.NoFileExists(t, path.Join(ws.WorkingDir, "candidate.txt"))
	})

	t.Run("replace an existing file over SFTP", func(t *testing.T) {
		ws := workspace
		ws.WorkingDir = home + "/uploads"
		backend, err := open(t.Context(), ws)
		require.NoError(t, err)
		defer backend.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		_, err = remoteCommandOutput(ctx, backend, "printf old > target && chmod 640 target")
		require.NoError(t, err)
		require.NoError(t, backend.WriteFile(ctx, "target", []byte("replacement")))
		data, err := backend.ReadFile(ctx, "target")
		require.NoError(t, err)
		require.Equal(t, "replacement", string(data))
		entries, err := backend.ReadDir(ctx, ".")
		require.NoError(t, err)
		require.Len(t, entries, 1, "unexpected temporary file after rename")
		require.Equal(t, "target", entries[0].Name)
		require.Equal(t, os.FileMode(0o640), entries[0].Mode.Perm())
	})

	t.Run("cancel and reuse transport", func(t *testing.T) {
		backend, err := open(t.Context(), workspace)
		require.NoError(t, err)
		defer backend.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		stopWatcher := closeBackendOnCancel(ctx, backend)
		defer stopWatcher()
		// Only cancel once stdout proves the command has started.
		result, err := backend.Execute(ctx, `sleep 30 & child=$!; kill -0 "$child" && echo "$child" > child.pid && printf ready; wait`, ".", cancelOnOutput{cancel})
		stopWatcher()
		require.NoError(t, err)
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.Equal(t, -1, result.ExitCode)
		require.NotNil(t, result.Teardown)
		require.True(t, result.Teardown.Confirmed, result.Teardown.Reason)
		_, err = remoteCommandOutput(t.Context(), backend, `child=$(cat child.pid) && test "$child" -gt 0 && ! kill -0 "$child" 2>/dev/null`)
		require.NoError(t, err, "the remote child must have stopped")
		branch, err := remoteCommandOutput(t.Context(), backend, "git branch --show-current")
		require.NoError(t, err)
		require.Equal(t, "main", branch)
		data, err := backend.ReadFile(t.Context(), "seed.txt")
		require.NoError(t, err)
		require.Equal(t, "seed\n", string(data))
	})
}

type cancelOnOutput struct{ cancel context.CancelFunc }

func (w cancelOnOutput) Write(data []byte) (int, error) {
	w.cancel()
	return len(data), nil
}
