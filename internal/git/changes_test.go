package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChangesFromSubdirectoryAndLiteralPaths(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	run("init", "-q")
	run("config", "core.autocrlf", "false")
	write := func(path, contents string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte(contents), 0600))
	}
	write("file[1].txt", "staged\n")
	write(".gitignore", "ignored\n")
	run("add", ".")
	write("file[1].txt", "pending\n")
	write("ignored", "secret")
	write("file1.txt", "new\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0700))
	changes, err := Changes(t.Context(), filepath.Join(dir, "sub"), "")
	require.NoError(t, err)
	require.Len(t, changes, 4)
	for _, change := range changes {
		require.Empty(t, change.ProjectPath)
		body, err := change.Patch(t.Context())
		require.NoError(t, err)
		switch change.Group {
		case Staged:
			require.Equal(t, "+1 −0", change.Stats)
			require.NotContains(t, body, "pending")
		case Unstaged:
			require.Equal(t, "file[1].txt", change.Path)
			require.Contains(t, body, "-staged")
			require.Contains(t, body, "+pending")
			require.NotContains(t, body, "file1.txt")
		case Untracked:
			require.Equal(t, "file1.txt", change.Path)
			require.Contains(t, body, "+new")
		default:
			t.Fatalf("bad group %q", change.Group)
		}
	}
	// A stale entry must not count as an included patch in a review.
	write("file[1].txt", "staged\n")
	_, err = changes[2].Patch(t.Context())
	require.Error(t, err)
	run("add", "file1.txt")
	_, err = changes[3].Patch(t.Context())
	require.Error(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Changes(ctx, dir, "")
	require.Error(t, err)
}

func TestDiffDisablesExternalCommands(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	run("init", "-q")
	path := filepath.Join(dir, "demo.txt")
	require.NoError(t, os.WriteFile(path, []byte("base\n"), 0600))
	run("add", ".")
	require.NoError(t, os.WriteFile(path, []byte("updated text\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("*.txt filter=test diff=test\n"), 0600))
	for _, key := range []string{"filter.test.clean", "diff.test.textconv", "diff.test.command", "core.fsmonitor"} {
		run("config", key, "echo BAD > ran")
	}
	changes, err := Changes(t.Context(), dir, Unstaged)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	body, err := changes[0].Patch(t.Context())
	require.NoError(t, err)
	require.Contains(t, body, "+updated text")
	require.NoFileExists(t, filepath.Join(dir, "ran"))
}
