package session

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/filelock"
	"github.com/packetcode/packetcode/internal/provider"
)

func userMessage(text string) provider.Message {
	return provider.Message{Role: provider.RoleUser, Content: text}
}

// Starting a process used to leave the previous save's lock held for a few
// milliseconds, so the only window on a chat reported a conflict with itself.
func TestManager_SavesWhileProcessesStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("descriptors are not inherited through fork")
	}
	m := NewManager(t.TempDir())
	_, err := m.New("fake", "model")
	require.NoError(t, err)
	stop, done := make(chan struct{}), make(chan struct{})
	for range 2 {
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command("true").Run()
				}
			}
		}()
	}
	defer func() { close(stop); <-done; <-done }()
	for range 200 {
		require.NoError(t, m.Save())
	}
}

func TestManager_SaveWaitsForABriefOwner(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	s, err := m.New("fake", "model")
	require.NoError(t, err)
	lock, err := NewManager(dir).lockRevision(m.current)
	require.NoError(t, err)
	time.AfterFunc(lockWait/10, func() { _ = lock.Close() })
	require.NoError(t, m.AddMessage(userMessage("kept")))
	saved, err := NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, saved.Messages, 1)
}

func TestManager_SaveRecreatesAMissingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions")
	m := NewManager(dir)
	s, err := m.New("fake", "model")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, m.AddMessage(userMessage("kept")))
	saved, err := NewManager(dir).Load(s.ID)
	require.NoError(t, err)
	require.Len(t, saved.Messages, 1)

	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, m.Delete(s.ID))
	require.Nil(t, m.Current())
	require.NoDirExists(t, dir)
}

// Some network and FUSE home folders have no lock support. Saves must work
// there, and the revision check must still refuse a stale window.
func TestManager_SavesWithoutLockSupport(t *testing.T) {
	previous := tryExclusive
	t.Cleanup(func() { tryExclusive = previous })
	tryExclusive = func(*os.File) error { return errors.ErrUnsupported }

	dir := t.TempDir()
	first, stale := NewManager(dir), NewManager(dir)
	s, err := first.New("fake", "model")
	require.NoError(t, err)
	_, err = stale.Load(s.ID)
	require.NoError(t, err)
	require.NoError(t, first.AddMessage(userMessage("kept")))
	require.ErrorIs(t, stale.AddMessage(userMessage("stale")), ErrSessionChanged)

	// Any other lock failure still stops the save.
	tryExclusive = func(*os.File) error { return os.ErrPermission }
	require.ErrorIs(t, first.Save(), os.ErrPermission)
	tryExclusive = func(*os.File) error { return filelock.ErrBusy }
	require.ErrorIs(t, first.Save(), ErrSessionChanged)
}
