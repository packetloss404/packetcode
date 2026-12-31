package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// SaveWait covers other windows saving a shared file first. Each save takes
// milliseconds.
const SaveWait = 2 * time.Second

// Lock is a held sidecar lock.
type Lock struct{ file *os.File }

// Close unlocks explicitly. A child process that is still between fork and
// exec has a copy of the descriptor and would otherwise keep the lock held.
func (l *Lock) Close() error {
	if l == nil {
		return nil
	}
	_ = Unlock(l.file)
	return l.file.Close()
}

// Acquire serializes a read, change and save of the file at path between
// processes. It waits for another owner, then fails with ErrBusy. The folder
// must exist.
func Acquire(path string, wait time.Duration) (*Lock, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return Sidecar(root, "."+filepath.Base(path)+".lock", wait, TryExclusive)
}

// Sidecar locks name inside root. The file it protects is replaced on each
// save, so the lock stays on a stable file across replacements and process
// exits. try is TryExclusive outside tests.
func Sidecar(root *os.Root, name string, wait time.Duration, try func(*os.File) error) (*Lock, error) {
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
	if err := waitExclusive(f, wait, try); err != nil {
		_ = f.Close()
		return nil, err
	}
	lock := &Lock{file: f}
	st, err := f.Stat()
	current, pathErr := root.Lstat(name)
	if err != nil || pathErr != nil || !st.Mode().IsRegular() || !os.SameFile(st, current) {
		_ = lock.Close()
		return nil, errors.New("lock file changed")
	}
	return lock, nil
}

// waitExclusive retries a busy lock for a short time. Where the filesystem
// cannot lock at all it carries on without one, since refusing would make
// every save fail. Callers still read the file again before they write it.
func waitExclusive(f *os.File, wait time.Duration, try func(*os.File) error) error {
	deadline := time.Now().Add(wait)
	for {
		err := try(f)
		if errors.Is(err, errors.ErrUnsupported) {
			return nil
		}
		if !errors.Is(err, ErrBusy) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}
