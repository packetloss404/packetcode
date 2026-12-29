//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A forked child holds a copy of the descriptor until it execs. A duplicate
// reproduces that without depending on process timing.
func TestUnlockReleasesInheritedCopies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, TryExclusive(first))
	inherited, err := unix.Dup(int(first.Fd()))
	require.NoError(t, err)
	defer unix.Close(inherited)

	next, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	defer next.Close()
	require.ErrorIs(t, TryExclusive(next), ErrBusy)
	require.NoError(t, Unlock(first))
	require.NoError(t, first.Close())
	require.NoError(t, TryExclusive(next))
}

func TestLockErrorNamesUnsupportedFilesystems(t *testing.T) {
	require.NoError(t, lockError(nil))
	require.ErrorIs(t, lockError(unix.EWOULDBLOCK), ErrBusy)
	for _, err := range []error{unix.ENOLCK, unix.ENOTSUP, unix.EOPNOTSUPP, unix.ENOSYS} {
		require.ErrorIs(t, lockError(err), errors.ErrUnsupported)
	}
	require.NotErrorIs(t, lockError(unix.EIO), errors.ErrUnsupported)
}
