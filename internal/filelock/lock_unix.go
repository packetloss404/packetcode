//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package filelock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func tryExclusive(f *os.File) error {
	return lockError(unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB))
}

func unlock(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}

// Network and FUSE mounts report missing lock support in several ways. NFS
// uses ENOLCK when no lock service is reachable.
func lockError(err error) error {
	switch err {
	case unix.EWOULDBLOCK:
		return ErrBusy
	case unix.ENOLCK:
		return fmt.Errorf("%w: %w", errors.ErrUnsupported, err)
	}
	return err
}
