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

func lockSidecar(root *os.Root, name string) (*filelock.Lock, error) {
	return filelock.Sidecar(root, name, lockWait, tryExclusive)
}

func (m *Manager) lockSession(id string) (*filelock.Lock, error) {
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
func (m *Manager) lockRevision(s *Session) (*filelock.Lock, error) {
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
