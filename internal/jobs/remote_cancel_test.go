package jobs

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/computers"
)

func TestRemoteWorktreeCancelDoesNotSpawnCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	backend := &fakeRemoteBackend{root: "/repo"}
	backend.executeFn = func(_ context.Context, command, _ string, out io.Writer) (computers.ExecResult, error) {
		require.NoError(t, ctx.Err(), "unexpected command after cancellation: %s", command)
		switch {
		case strings.Contains(command, "--show-toplevel"):
			_, _ = io.WriteString(out, backend.root)
		case strings.Contains(command, "rev-parse --verify"):
			_, _ = io.WriteString(out, "deadbeef")
		case strings.Contains(command, "$HOME"):
			_, _ = io.WriteString(out, "/home/test")
		case strings.Contains(command, "worktree add"):
			cancel()
		}
		return computers.ExecResult{}, nil
	}
	_, err := createRemoteWorktree(ctx, backend, "worker")
	require.ErrorIs(t, err, context.Canceled)
}

func TestRemoteBackendCancellationGrace(t *testing.T) {
	for _, scenario := range []string{"drained", "stalled"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				backend := &fakeRemoteBackend{}
				ctx, cancel := context.WithCancel(t.Context())
				stop := closeBackendOnCancel(ctx, backend)
				defer stop()
				cancel()
				synctest.Wait()
				time.Sleep(computers.SSHCancelDrainTimeout - time.Millisecond)
				require.Zero(t, backend.closed.Load(), "keep SSH open for supervisor proof")
				if scenario == "drained" {
					stop()
				}
				time.Sleep(time.Millisecond)
				synctest.Wait()
				if scenario == "stalled" {
					require.Equal(t, int32(1), backend.closed.Load())
				} else {
					require.Zero(t, backend.closed.Load())
				}
			})
		})
	}
}
