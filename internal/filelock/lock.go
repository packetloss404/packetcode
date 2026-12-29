// Package filelock coordinates independent processes writing local state.
package filelock

import (
	"errors"
	"os"
)

var ErrBusy = errors.New("file is locked by another owner")

// TryExclusive locks a stable sidecar without blocking. Keep the pathname
// intact and close f to release the lock, including on failure. The error
// matches errors.ErrUnsupported where the filesystem has no lock support.
func TryExclusive(f *os.File) error {
	return tryExclusive(f)
}

// Unlock releases the lock at once. Closing f alone is not enough on Unix:
// a child process between fork and exec holds a copy of the descriptor, and
// the lock belongs to all copies. Call it before Close for short-lived locks.
func Unlock(f *os.File) error {
	return unlock(f)
}
