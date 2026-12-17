package jobs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/filelock"
)

var errLeaseBusy = errors.New("job is owned by another instance")

// The JSON file is replaced on every update. Lock a stable sidecar instead,
// from before the first queued write until the terminal write succeeds.
// Never unlink it while another process could have a handle to the old inode.
// Closing the handle (including on process death) releases the kernel lock.
type jobLease struct {
	file *os.File
}

func (l *jobLease) release() {
	if l != nil {
		_ = l.file.Close()
	}
}

func validJobID(id string) bool {
	return id != "." && filepath.IsLocal(id) && !strings.ContainsAny(id, "/\\:")
}

// A missing or replaced lease is an unknown owner, never proof of an exit.
// Only legacy records lack a token and can create a sidecar during recovery.
func acquireJobLease(dir, id, token string, create bool) (*jobLease, error) {
	if !validJobID(id) || (token != "" && uuid.Validate(token) != nil) {
		return nil, errors.New("invalid job identity or lease")
	}
	path := filepath.Join(dir, ".job."+id+".lock")
	flags := os.O_RDWR
	if create || token == "" {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0o600)
	// Never create a legacy lock through a pre-existing symlink.
	if !create && token == "" && errors.Is(err, os.ErrExist) {
		f, err = os.OpenFile(path, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, err
	}
	if err := filelock.TryExclusive(f); err != nil {
		_ = f.Close()
		if errors.Is(err, filelock.ErrBusy) {
			err = errLeaseBusy
		}
		return nil, err
	}
	if err := checkLeaseFile(f, token, create); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &jobLease{file: f}, nil
}

func checkLeaseFile(f *os.File, token string, create bool) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	entry, err := os.Lstat(f.Name())
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, entry) {
		return errors.New("job lease is not a stable regular file")
	}
	if create {
		if _, err := f.WriteString(token); err != nil {
			return err
		}
		return f.Sync()
	}
	buf := make([]byte, len(token))
	if info.Size() != int64(len(buf)) {
		return errors.New("job lease size mismatch")
	}
	if _, err := io.ReadFull(f, buf); err != nil {
		return err
	}
	if string(buf) != token {
		return errors.New("job lease token mismatch")
	}
	return nil
}

// reserveIDLocked excludes collisions even with records that were skipped on
// startup or created by another process since startup. Caller holds m.mu.
func (m *Manager) reserveIDLocked() (string, string, *jobLease, error) {
	dir := m.cfg.JobsDir
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", "", nil, fmt.Errorf("ensure jobs directory: %w", err)
		}
	}
	for {
		id := newShortID()
		if _, ok := m.jobs[id]; ok {
			continue
		}
		if dir == "" {
			return id, "", nil, nil
		}
		if _, err := os.Lstat(filepath.Join(dir, id+".json")); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", "", nil, err
		}
		token := uuid.NewString()
		lease, err := acquireJobLease(dir, id, token, true)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return id, token, lease, err
	}
}
