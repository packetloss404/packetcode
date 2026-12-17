package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/filelock"
)

func TestBackupBudgetNeverEvictsUndoOrRewind(t *testing.T) {
	base, dir := t.TempDir(), t.TempDir()
	b := NewBackupManager(base, "active")
	require.Equal(t, DefaultBackupMaxBytes, b.maxBytes)
	b.SetByteLimit(6)
	target := filepath.Join(dir, "edit.txt")
	require.NoError(t, os.WriteFile(target, []byte("one"), 0600))
	change := func(text string) {
		require.NoError(t, b.Backup(target))
		require.NoError(t, os.WriteFile(target, []byte(text), 0600))
		b.RecordWrite(target, []byte(text))
	}
	change("two")
	p := b.Checkpoint()
	change("end")
	first, second := b.stack[0].backupPath, b.stack[1].backupPath
	require.ErrorContains(t, b.Backup(target), "backup_max_bytes")
	require.Equal(t, 2, b.Depth())
	require.Equal(t, []string{target}, p.Paths())
	require.Equal(t, "one", string(mustReadRewind(t, first)))
	require.Equal(t, "two", string(mustReadRewind(t, second)))
	require.ErrorContains(t, p.restore("active", dir, func() error { return errors.New("save failed") }), "save failed")
	require.Equal(t, "end", string(mustReadRewind(t, target)))
	require.ErrorContains(t, b.Backup(target), "undo budget")
	require.NoError(t, p.restore("active", dir, func() error { return nil }))
	require.NoFileExists(t, second)
	require.FileExists(t, first)
	require.Equal(t, "two", string(mustReadRewind(t, target)))
	require.NoError(t, b.Backup(target))
	require.NoError(t, b.RollbackBackup(target))
	require.Equal(t, 1, b.Depth())
	_, err := b.Undo()
	require.NoError(t, err)
	require.NoFileExists(t, first)
	require.Equal(t, "one", string(mustReadRewind(t, target)))
	require.NoError(t, b.Backup(target))
	require.NoError(t, b.Backup(target))
}

func TestBackupBudgetSessionIsolationAndExistingImages(t *testing.T) {
	base, dir := t.TempDir(), t.TempDir()
	b := NewBackupManager(base, "one")
	b.SetByteLimit(4)
	target := filepath.Join(dir, "edit.txt")
	require.NoError(t, os.WriteFile(target, []byte("data"), 0600))
	require.NoError(t, b.Backup(target))
	fresh := filepath.Join(dir, "new.txt")
	require.NoError(t, b.Backup(fresh), "creation stores no bytes")
	require.NoError(t, os.WriteFile(fresh, []byte("new"), 0600))
	_, err := b.Undo()
	require.NoError(t, err)
	require.NoFileExists(t, fresh)
	resumed := NewBackupManager(base, "one")
	resumed.SetByteLimit(5)
	require.ErrorContains(t, resumed.Backup(target), "undo budget")
	require.Zero(t, resumed.Depth())
	require.Equal(t, 1, b.Depth())
	require.NoError(t, b.SwitchSession("two"))
	legacy := filepath.Join(base, "two", "nested")
	require.NoError(t, os.MkdirAll(legacy, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "legacy.bak"), []byte("x"), 0600))
	require.ErrorContains(t, b.Backup(target), "undo budget")
	require.NoError(t, b.SwitchSession("three"))
	require.NoError(t, b.Backup(target))
	require.NoError(t, b.SwitchSession("one"))
	require.ErrorContains(t, b.Backup(target), "undo budget")
	b.SetByteLimit(-1)
	require.Equal(t, DefaultBackupMaxBytes, b.maxBytes)
	require.NoError(t, b.Backup(target))
}

func TestBackupBudgetLocksAndRefusesInvalidSidecars(t *testing.T) {
	base := t.TempDir()
	b := NewBackupManager(base, "one")
	target := filepath.Join(t.TempDir(), "edit.txt")
	require.NoError(t, os.WriteFile(target, []byte("data"), 0600))
	require.NoError(t, os.Mkdir(b.root, 0700))
	root, err := os.OpenRoot(b.root)
	require.NoError(t, err)
	defer root.Close()
	lock, err := lockBackupBudget(root)
	require.NoError(t, err)
	require.ErrorIs(t, b.Backup(target), filelock.ErrBusy)
	require.NoError(t, lock.Close())
	require.Zero(t, b.Depth())
	require.NoError(t, b.Backup(target))
	require.NoError(t, b.SwitchSession("other"))
	require.NoError(t, os.MkdirAll(filepath.Join(b.root, ".undo.lock"), 0700))
	require.ErrorContains(t, b.Backup(target), "lock session budget")
	require.Zero(t, b.Depth())
}

func TestBackupBudgetCorruptImageKeepsCheckpoint(t *testing.T) {
	b := NewBackupManager(t.TempDir(), "one")
	b.SetByteLimit(3)
	target := filepath.Join(t.TempDir(), "edit.txt")
	require.NoError(t, os.WriteFile(target, []byte("one"), 0600))
	p := b.Checkpoint()
	require.NoError(t, b.Backup(target))
	require.NoError(t, os.WriteFile(target, []byte("two"), 0600))
	b.RecordWrite(target, []byte("two"))
	saved := b.stack[0].backupPath
	require.NoError(t, os.WriteFile(saved, []byte("bad"), 0600))
	_, err := b.Undo()
	require.ErrorContains(t, err, "invalid snapshot")
	require.Equal(t, "two", string(mustReadRewind(t, target)))
	require.Equal(t, []string{target}, p.Paths())
	require.ErrorContains(t, b.Backup(target), "undo budget")
	require.NoError(t, os.WriteFile(saved, []byte("one"), 0600))
	_, err = b.Undo()
	require.NoError(t, err)
	require.NoError(t, b.Backup(target))
}
