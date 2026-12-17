package computers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalConfinementWrite(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	require.NoError(t, os.Mkdir(root, 0700))
	b, err := NewLocalBackend(root)
	require.NoError(t, err)
	for _, name := range []string{"new/sub/file", filepath.Join(root, "new/sub/file")} {
		path, err := b.Resolve(t.Context(), name, true)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(root, "new/sub/file"), path)
	}
	for _, name := range []string{"", "../other", "sub/../../other", filepath.Join(base, "root-copy", "file")} {
		_, err := b.Resolve(t.Context(), name, true)
		require.Error(t, err, name)
	}
	if err := os.Symlink(filepath.Join(base, "absent"), filepath.Join(root, "dangling")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink(base, filepath.Join(root, "out")))
	require.NoError(t, os.Symlink(root, filepath.Join(base, "back")))
	require.NoError(t, os.Symlink(filepath.Join(root, "new"), filepath.Join(root, "internal")))
	for _, name := range []string{"dangling", "dangling/leaf", "out/leaf", "out/back/leaf"} {
		_, err := b.Resolve(t.Context(), name, true)
		require.Error(t, err, name)
		require.Error(t, b.WriteFile(t.Context(), name, []byte("never")))
	}
	require.NoError(t, os.Mkdir(filepath.Join(root, "new"), 0700))
	require.NoError(t, b.WriteFile(t.Context(), "internal/sub/file", []byte("ok")))
	require.NoError(t, os.Symlink(filepath.Join(root, "new/sub/file"), filepath.Join(root, "alias")))
	require.Error(t, b.WriteFile(t.Context(), "alias", []byte("never")))
	data, err := os.ReadFile(filepath.Join(root, "new/sub/file"))
	require.NoError(t, err)
	require.Equal(t, "ok", string(data))
}

func TestLocalConfinementRootReplaced(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	require.NoError(t, os.Mkdir(root, 0700))
	b, err := NewLocalBackend(root)
	require.NoError(t, err)
	require.NoError(t, os.Rename(root, filepath.Join(base, "original")))
	require.NoError(t, os.Mkdir(root, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "file"), []byte("changed"), 0600))
	_, err = b.ReadFile(t.Context(), "file")
	require.ErrorContains(t, err, "project root changed")
	require.ErrorContains(t, b.WriteFile(t.Context(), "file", nil), "project root changed")
	_, err = b.ReadDir(t.Context(), ".")
	require.ErrorContains(t, err, "project root changed")
}

func TestLocalConfinementParentRetargetDuringWrite(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	dir, alias := filepath.Join(root, "dir"), filepath.Join(root, "alias")
	require.NoError(t, os.Mkdir(dir, 0700))
	if err := os.Symlink(dir, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	b, err := NewLocalBackend(root)
	require.NoError(t, err)
	called := false
	err = b.WriteFileChecked(t.Context(), "alias/file", []byte("never"), func() error {
		called = true
		require.NoError(t, os.Remove(alias))
		return os.Symlink(other, alias)
	})
	require.True(t, called)
	require.ErrorContains(t, err, "outside project root")
	for _, path := range []string{dir, other} {
		entries, err := os.ReadDir(path)
		require.NoError(t, err)
		require.Empty(t, entries, "neither the file nor a temp should remain")
	}
}
