package jobs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManagedWorktreeApplyPreviewAndRecovery(t *testing.T) {
	root, dir := initTestGitRepo(t), t.TempDir()
	ctx := context.Background()
	const id = "a1b2c3d4"
	w, err := createWorktree(ctx, root, dir, id)
	require.NoError(t, err)
	job := &Job{ID: id, State: StateRunning, AllowWrite: true, WorktreePath: w.Path, WorktreeBranch: w.Branch, WorktreeBase: w.Base}
	m := &Manager{jobs: map[string]*Job{id: job}}
	act := func(action, confirm string) (string, error) {
		p, err := m.ManageWorktree(ctx, root, dir, id, action, confirm)
		return p.Fingerprint, err
	}
	_, err = act("apply", "")
	require.ErrorContains(t, err, "finished")
	job.State = StateCompleted
	list, err := ManagedWorktrees(ctx, root, dir)
	require.NoError(t, err)
	require.Equal(t, []string{id}, list)
	require.NoError(t, os.WriteFile(filepath.Join(w.Path, "README.md"), []byte("agent changed\n"), 0600))
	runGit(t, w.Path, "add", "README.md")
	extra := filepath.Join(w.Path, "extra file.txt")
	require.NoError(t, os.WriteFile(extra, []byte("new"), 0600))
	_, err = act("merge", "")
	require.ErrorContains(t, err, "commit worktree changes")
	p, err := act("apply", "")
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(root, "extra file.txt"))
	require.NoError(t, os.WriteFile(extra, []byte("changed again"), 0600))
	_, err = act("apply", p)
	require.ErrorContains(t, err, "preview again")
	p, err = act("apply", "")
	require.NoError(t, err)
	_, err = act("apply", p)
	require.NoError(t, err)
	b, err := os.ReadFile(filepath.Join(root, "extra file.txt"))
	require.NoError(t, err)
	require.Equal(t, "changed again", string(b))
	b, err = os.ReadFile(filepath.Join(root, "README.md"))
	require.NoError(t, err)
	require.Contains(t, string(b), "agent changed")
	runGit(t, root, "diff", "--cached", "--exit-code")
	runGit(t, w.Path, "diff", "--exit-code", "--", "README.md")
	_, err = act("cleanup", "")
	require.ErrorContains(t, err, "cleanup refused")
	_, err = act("apply", "")
	require.ErrorContains(t, err, "destination")
}

func TestManagedForkMergeAndClean(t *testing.T) {
	root, dir := initTestGitRepo(t), t.TempDir()
	ctx := context.Background()
	const id = "fork-01020304"
	w, err := createWorktree(ctx, root, dir, id)
	require.NoError(t, err)
	var m *Manager
	act := func(action, confirm string) (string, error) {
		p, err := m.ManageWorktree(ctx, root, dir, id, action, confirm)
		return p.Fingerprint, err
	}
	runGit(t, w.Path, "update-index", "--assume-unchanged", "README.md")
	require.NoError(t, os.WriteFile(filepath.Join(w.Path, "README.md"), []byte("unreported edit"), 0600))
	_, err = act("cleanup", "")
	require.ErrorContains(t, err, "index flags")
	runGit(t, w.Path, "update-index", "--no-assume-unchanged", "README.md")
	require.NoError(t, os.Remove(filepath.Join(w.Path, "README.md")))
	require.NoError(t, os.WriteFile(filepath.Join(w.Path, ".gitignore"), []byte("local.tmp\n"), 0600))
	runGit(t, w.Path, "add", "-A")
	runGit(t, w.Path, "commit", "-m", "change")
	p, err := act("merge", "")
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(root, "README.md"))
	_, err = act("merge", p)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(root, "README.md"))
	require.FileExists(t, filepath.Join(root, ".gitignore"))
	p, err = act("cleanup", "")
	require.NoError(t, err)
	ignored := filepath.Join(w.Path, "local.tmp")
	require.NoError(t, os.WriteFile(ignored, []byte("precious"), 0600))
	_, err = act("cleanup", p)
	require.ErrorContains(t, err, "cleanup refused")
	require.FileExists(t, ignored)
	require.NoError(t, os.Remove(ignored))
	_, err = act("cleanup", p)
	require.NoError(t, err)
	require.NoDirExists(t, w.Path)
	runGit(t, root, "rev-parse", "--verify", w.Branch)
	ids, err := ManagedWorktrees(ctx, root, dir)
	require.NoError(t, err)
	require.Empty(t, ids)
}

func TestManagedWorktreeRefusesProtectedOrForgedPaths(t *testing.T) {
	root, dir := initTestGitRepo(t), t.TempDir()
	ctx := context.Background()
	const id = "fork-01234567"
	w, err := createWorktree(ctx, root, dir, id)
	require.NoError(t, err)
	var m *Manager
	_, err = m.ManageWorktree(ctx, root, dir, "../"+id, "cleanup", "")
	require.Error(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(w.Path, ".env"), []byte("never transfer"), 0600))
	_, err = m.ManageWorktree(ctx, root, dir, id, "apply", "")
	require.ErrorContains(t, err, "protected")
	runGit(t, w.Path, "switch", "-c", "different")
	_, err = m.ManageWorktree(ctx, root, dir, id, "cleanup", "")
	require.ErrorContains(t, err, "branch changed")
	require.DirExists(t, w.Path)
}
