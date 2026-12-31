package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAcquireWaitsThenReportsBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.json")
	held, err := Acquire(path, 0)
	require.NoError(t, err)
	_, err = Acquire(path, 20*time.Millisecond)
	require.ErrorIs(t, err, ErrBusy)

	time.AfterFunc(20*time.Millisecond, func() { _ = held.Close() })
	next, err := Acquire(path, 5*time.Second)
	require.NoError(t, err)
	require.NoError(t, next.Close())
	require.NoFileExists(t, path)
}

func TestSidecarHandlesFilesystemsWithoutLocks(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	lock, err := Sidecar(root, ".lock", 0, func(*os.File) error { return errors.ErrUnsupported })
	require.NoError(t, err)
	require.NoError(t, lock.Close())
	_, err = Sidecar(root, ".lock", 0, func(*os.File) error { return os.ErrPermission })
	require.ErrorIs(t, err, os.ErrPermission)
}
