package sandbox

import (
	"os/exec"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProfiles(t *testing.T) {
	for raw, want := range map[string]Profile{"": Off, "off": Off, "read-only": ReadOnly, "workspace-write": WorkspaceWrite} {
		profile, err := Parse(raw)
		require.NoError(t, err)
		require.Equal(t, want, profile)
		require.Equal(t, want != Off, profile.Enabled())
	}
	for _, raw := range []string{" ", "disabled", "read_only", "no-sandbox", "off\n--args"} {
		p, err := Parse(raw)
		require.Error(t, err)
		require.True(t, p.Enabled())
		require.Error(t, p.Check())
		require.Error(t, p.Wrap(exec.Command("sh", "-c", ":"), t.TempDir()))
	}
}

func TestOffDoesNotChangeCommand(t *testing.T) {
	for _, p := range []Profile{"", Off} {
		cmd := exec.Command("sh", "-c", "printf '%s' foo")
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"FIXTURE=1"}
		before := *cmd
		require.NoError(t, p.Check())
		require.NoError(t, p.Probe(t.Context(), cmd.Dir))
		require.NoError(t, p.Wrap(cmd, cmd.Dir))
		Release(cmd)
		require.Equal(t, before, *cmd)
	}
}

func TestUnsupportedPlatformsRefuseShellSandbox(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("covered by profile_linux_test.go")
	}
	for _, p := range []Profile{ReadOnly, WorkspaceWrite} {
		cmd := exec.Command("sh", "-c", ":")
		cmd.Dir = t.TempDir()
		require.ErrorContains(t, p.Check(), runtime.GOOS)
		require.ErrorContains(t, p.Probe(t.Context(), cmd.Dir), runtime.GOOS)
		require.ErrorContains(t, p.Wrap(cmd, cmd.Dir), runtime.GOOS)
	}
}
