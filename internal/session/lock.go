package session

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/packetcode/packetcode/internal/atomicfile"
	"github.com/packetcode/packetcode/internal/filelock"
)

// lockWait covers another owner's save, which takes milliseconds. A lock that
// is still busy after this has a real owner.
const lockWait = 250 * time.Millisecond

// Replaced in tests to stand in for filesystems without lock support.
var tryExclusive = filelock.TryExclusive

type sidecarLock struct{ file *os.File }

// Close unlocks explicitly. A child process that is still between fork and
// exec has a copy of the descriptor and would otherwise keep the lock held.
func (l *sidecarLock) Close() error {
	if l == nil {
		return nil
	}
	_ = filelock.Unlock(l.file)
	return l.file.Close()
}

// waitExclusive retries a busy lock for a short time. Where the filesystem
// cannot lock at all it carries on without one: refusing would make every
// save fail, and session saves still compare revisions before writing.
func waitExclusive(f *os.File) error {
	deadline := time.Now().Add(lockWait)
	for {
		err := tryExclusive(f)
		if errors.Is(err, errors.ErrUnsupported) {
			return nil
		}
		if !errors.Is(err, filelock.ErrBusy) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The JSON file is replaced on each save. Keep the lock on a stable file
// across replacements and process exits. Closing the lock releases it.
func lockSidecar(root *os.Root, name string) (*sidecarLock, error) {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if errors.Is(err, os.ErrExist) {
		st, err := root.Lstat(name)
		if err != nil || !st.Mode().IsRegular() {
			return nil, errors.New("invalid lock file")
		}
		f, err = root.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := waitExclusive(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	lock := &sidecarLock{file: f}
	st, err := f.Stat()
	current, pathErr := root.Lstat(name)
	if err != nil || pathErr != nil || !st.Mode().IsRegular() || !os.SameFile(st, current) {
		_ = lock.Close()
		return nil, errors.New("lock file changed")
	}
	return lock, nil
}

func (m *Manager) lockSession(id string) (*sidecarLock, error) {
	if err := validateSessionID(id); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lock, err := lockSidecar(root, ".session."+id+".lock")
	if errors.Is(err, filelock.ErrBusy) {
		return nil, fmt.Errorf("session %s: %w", id, ErrSessionChanged)
	}
	return lock, err
}

// Compare the exact bytes last loaded or published, including for legacy
// sessions with absent or equal timestamps. Hold the lock through the rename.
func (m *Manager) lockRevision(s *Session) (*sidecarLock, error) {
	// The folder may have been removed while this chat was open.
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, err
	}
	lock, err := m.lockSession(s.ID)
	if err != nil {
		return nil, err
	}
	data, err := atomicfile.ReadFile(filepath.Join(m.dir, s.ID+".json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		// An open chat can still save its only copy after external deletion.
		return lock, nil
	case err != nil:
		_ = lock.Close()
		return nil, err
	case sha256.Sum256(data) != s.revision:
		_ = lock.Close()
		return nil, fmt.Errorf("session %s: %w", s.ID, ErrSessionChanged)
	}
	return lock, nil
}
