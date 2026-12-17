package computers

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/sandbox"
)

func TestSandboxBothShellPathsFailClosed(t *testing.T) {
	root := t.TempDir()
	b, err := NewLocalBackend(root)
	require.NoError(t, err)
	profiles := []sandbox.Profile{"invalid"}
	if runtime.GOOS != "linux" {
		profiles = append(profiles, sandbox.ReadOnly, sandbox.WorkspaceWrite)
	}
	for _, profile := range profiles {
		local := b.WithShellProfile(profile)
		const attempt = "echo unexpected > escaped"
		_, err := local.Execute(t.Context(), attempt, ".", nil)
		require.Error(t, err)
		_, err = local.StartShell(new(procrun.Group), attempt, ".", nil)
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(root, "escaped"))
		require.False(t, b.shellProfile.Enabled())
	}
}

func TestSandboxReadOnlyShellIntegration(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("PACKETCODE_TEST_BWRAP") != "read-only" {
		t.Skip("requires a non-root Linux host with bubblewrap and user namespaces")
	}
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "sub"), 0700))
	b, err := NewLocalBackend(root)
	require.NoError(t, err)
	local := b.WithShellProfile(sandbox.ReadOnly)
	t.Setenv("PC_SHELL_FIXTURE", "should-be-absent")
	const command = `test -z "$PC_SHELL_FIXTURE" && test "$PWD" = /workspace/sub && ! (echo unexpected > escaped) 2>/dev/null && echo confirmed`
	var out bytes.Buffer
	result, err := local.Execute(t.Context(), command, "sub", &out)
	require.NoError(t, err)
	require.Zero(t, result.ExitCode, out.String())
	require.Contains(t, out.String(), "confirmed")
	out.Reset()
	child, err := local.StartShell(new(procrun.Group), command, "sub", &out)
	require.NoError(t, err)
	require.NoError(t, child.Wait(), out.String())
	require.Contains(t, out.String(), "confirmed")
	require.NoFileExists(t, filepath.Join(root, "sub", "escaped"))
}
