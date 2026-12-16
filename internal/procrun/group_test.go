package procrun

import (
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGroupMembersShareCancellation(t *testing.T) {
	command := func() *exec.Cmd {
		if runtime.GOOS == "windows" {
			return exec.Command("cmd", "/C", "ping -n 31 127.0.0.1 >NUL")
		}
		return exec.Command("sleep", "30")
	}
	var group Group
	t.Cleanup(func() { _, _ = group.Close() })
	results := make(chan error, 2)
	for range 2 {
		cmd := command()
		require.NoError(t, group.Start(cmd))
		go func() { results <- cmd.Wait() }()
	}
	select {
	case err := <-results:
		t.Fatalf("group member exited before cancellation: %v", err)
	default:
	}
	got, err := group.Close()
	require.NoError(t, err)
	if runtime.GOOS == "windows" {
		require.Equal(t, KillMethodJobObject, got.Method)
	} else {
		require.Equal(t, KillMethodProcessGroup, got.Method)
	}
	for range 2 {
		select {
		case <-results:
			// Windows can report exit code zero when a kill-on-close job
			// is released. Returning from Wait is the evidence we need.
		case <-time.After(4 * time.Second):
			t.Fatal("process group member still running")
		}
	}
	again, err := group.Close()
	require.NoError(t, err)
	require.Equal(t, got, again)
	require.Error(t, group.Start(command()))
}
