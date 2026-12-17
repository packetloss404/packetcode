// Package filelock coordinates independent processes writing local state.
package filelock

import (
	"errors"
	"os"
)

var ErrBusy = errors.New("file is locked by another owner")

// TryExclusive locks a stable sidecar without blocking. Keep the pathname
// intact and close f to release the lock, including on failure.
func TryExclusive(f *os.File) error {
	return tryExclusive(f)
}
