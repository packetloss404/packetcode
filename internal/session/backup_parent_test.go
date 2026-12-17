package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUndoRefusesRelocatedParentThroughLink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "folder")
	moved := filepath.Join(root, "moved")
	require.NoError(t, os.Mkdir(dir, 0700))
	target := filepath.Join(dir, "created")
	b := NewBackupManager(t.TempDir(), "one")
	require.NoError(t, b.Backup(target))
	require.NoError(t, os.WriteFile(target, []byte("created"), 0600))
	b.RecordWrite(target, []byte("created"))
	require.NoError(t, os.Rename(dir, moved))
	if err := os.Symlink(moved, dir); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	_, err := b.Undo()
	require.ErrorContains(t, err, "parent directory changed")
	require.Equal(t, 1, b.Depth())
	require.FileExists(t, filepath.Join(moved, "created"))
}

func TestUndoRefusesReplacedParent(t *testing.T) {
	for _, kind := range []string{"edit", "create", "alias"} {
		t.Run(kind, func(t *testing.T) {
			root, other := t.TempDir(), t.TempDir()
			b := NewBackupManager(t.TempDir(), "one")
			checkpoint := b.Checkpoint()
			parent := filepath.Join(root, "dir")
			moved := filepath.Join(root, "original")
			target := filepath.Join(parent, "file")
			edit := kind != "create"
			if kind == "alias" {
				require.NoError(t, os.Mkdir(moved, 0700))
				if err := os.Symlink(moved, parent); err != nil {
					t.Skipf("directory symlinks unavailable: %v", err)
				}
			} else if edit {
				require.NoError(t, os.Mkdir(parent, 0700))
			}
			if edit {
				require.NoError(t, os.WriteFile(target, []byte("before"), 0600))
			}
			require.NoError(t, b.Backup(target))
			if !edit {
				// The backend creates missing parents when staging the file.
				require.NoError(t, os.Mkdir(parent, 0700))
			}
			require.NoError(t, b.CheckWrite(target, target, nil))
			require.NoError(t, os.WriteFile(target, []byte("after"), 0600))
			b.RecordWrite(target, []byte("after"))

			if kind == "alias" {
				require.NoError(t, os.Remove(parent))
				require.NoError(t, os.Symlink(other, parent))
			} else {
				require.NoError(t, os.Rename(parent, moved))
				require.NoError(t, os.Mkdir(parent, 0700))
			}
			// Matching contents and permissions must not authorize undo
			// in a different directory.
			require.NoError(t, os.WriteFile(target, []byte("after"), 0600))
			_, err := b.Undo()
			require.ErrorContains(t, err, "parent directory changed")
			require.Error(t, checkpoint.restore("one", root, func() error {
				t.Fatal("saved a rewind under a changed parent")
				return nil
			}))
			require.Equal(t, 1, b.Depth())
			require.Equal(t, "after", string(mustReadRewind(t, target)))
			require.Equal(t, "after", string(mustReadRewind(t, filepath.Join(moved, "file"))))

			// A failed attempt retains the original undo history.
			if kind == "alias" {
				require.NoError(t, os.Remove(parent))
				require.NoError(t, os.Symlink(moved, parent))
			} else {
				require.NoError(t, os.Rename(parent, filepath.Join(root, "replacement")))
				require.NoError(t, os.Rename(moved, parent))
			}
			_, err = b.Undo()
			require.NoError(t, err)
			if edit {
				require.Equal(t, "before", string(mustReadRewind(t, target)))
			} else {
				require.NoFileExists(t, target)
			}
		})
	}
}
