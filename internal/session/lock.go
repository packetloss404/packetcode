package session

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/packetcode/packetcode/internal/atomicfile"
	"github.com/packetcode/packetcode/internal/filelock"
)

// The JSON file is replaced on each save. Keep the lock on a stable file
// across replacements and process exits. Closing the handle releases it.
func lockSidecar(root *os.Root, name string) (*os.File, error) {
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
	if err := filelock.TryExclusive(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	st, err := f.Stat()
	current, pathErr := root.Lstat(name)
	if err != nil || pathErr != nil || !st.Mode().IsRegular() || !os.SameFile(st, current) {
		_ = f.Close()
		return nil, errors.New("lock file changed")
	}
	return f, nil
}

func (m *Manager) lockSession(id string) (*os.File, error) {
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
func (m *Manager) lockRevision(s *Session) (*os.File, error) {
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
