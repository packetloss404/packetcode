package tools

import (
	"context"
	"path/filepath"

	"github.com/packetcode/packetcode/internal/computers"
)

func localToolPath(backend computers.RuntimeBackend, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(backend.Root(), name)
}

func writeChecked(ctx context.Context, backend computers.RuntimeBackend, backups BackupManager, path, resolved string, original, data []byte) error {
	local, ok := backend.(*computers.LocalBackend)
	guard, tracked := backups.(interface {
		CheckWrite(string, string, []byte) error
	})
	if !ok || !tracked {
		return backend.WriteFile(ctx, path, data)
	}
	return local.WriteFileChecked(ctx, path, data, func() error { return guard.CheckWrite(resolved, localToolPath(backend, path), original) })
}

// BackupManager is the contract write_file and patch_file use to snapshot
// a file before modifying it. The session package provides the concrete
// implementation; defining the interface here keeps the tools package
// import-free of session and avoids a dependency cycle.
type BackupManager interface {
	// Backup snapshots the file at filePath. Returns nil silently if the
	// file does not exist (a fresh write doesn't need a backup).
	Backup(filePath string) error
}

type rollbackBackupManager interface {
	RollbackBackup(filePath string) error
}

func rollbackBackup(backups BackupManager, filePath string) {
	if rb, ok := backups.(rollbackBackupManager); ok {
		_ = rb.RollbackBackup(filePath)
	}
}

// Only the local session backup manager supports verified multi-edit rewind.
func recordWrite(backups BackupManager, path string, content []byte) {
	if recorder, ok := backups.(interface{ RecordWrite(string, []byte) }); ok {
		recorder.RecordWrite(path, content)
	}
}

// noopBackup is a BackupManager that does nothing — useful in tests and
// in code paths where backups are explicitly unwanted.
type noopBackup struct{}

func (noopBackup) Backup(string) error { return nil }

// NoopBackupManager returns a BackupManager that performs no work. Tests
// for write_file and patch_file use this; production wires in the real
// session.BackupManager.
func NoopBackupManager() BackupManager { return noopBackup{} }
