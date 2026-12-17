package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/packetcode/packetcode/internal/filelock"
)

// DefaultBackupMaxBytes bounds native undo images per session. Shell Git
// checkpoints have separate limits in checkpoints.go.
const DefaultBackupMaxBytes int64 = 128 << 20

// SetByteLimit applies even when the manager switches sessions. A smaller
// limit can block new snapshots but never invalidates an active checkpoint.
func (b *BackupManager) SetByteLimit(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 {
		n = DefaultBackupMaxBytes
	}
	b.maxBytes = n
}

// Serialize the disk scan and snapshot creation across CLI, ACP and TUI
// instances that resumed the same session. No durable reservation is needed.
func lockBackupBudget(root *os.Root) (*os.File, error) {
	const name = ".undo.lock"
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrExist) {
		st, err := root.Lstat(name)
		if err != nil || !st.Mode().IsRegular() {
			return nil, errors.New("invalid undo lock")
		}
		f, err = root.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := filelock.TryExclusive(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	st, err := f.Stat()
	current, pathErr := root.Lstat(name)
	if err != nil || pathErr != nil || !st.Mode().IsRegular() || !os.SameFile(st, current) {
		_ = f.Close()
		return nil, errors.New("undo lock changed")
	}
	return f, nil
}

// Count disk bytes, including earlier runs, failed cleanups and legacy nested
// snapshots. Another live manager can own any of them, so never evict a
// snapshot to make room. Only rollback, undo, rewind and retention release it.
func checkBackupBudget(root *os.Root, size, limit int64) error {
	if size == 0 {
		return nil
	}
	full := fmt.Errorf("session undo budget of %d bytes exceeded. Undo recent edits, start a new session or increase [behavior] backup_max_bytes", limit)
	if size > limit {
		return full
	}
	left := limit - size
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("backup: cannot measure session snapshots: %w", err)
		}
		if d.IsDir() && strings.HasPrefix(path, "checkpoint-") && !strings.Contains(path, "/") {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".bak") {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
			return errors.New("backup: cannot measure a session snapshot")
		}
		if info.Size() > left {
			return full
		}
		left -= info.Size()
		return nil
	})
}
