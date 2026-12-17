package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/procrun"
)

func TestSandboxRunnerVersionFloor(t *testing.T) {
	for _, invalid := range []string{"", "0.12.0", "bubblewrap 0.11.0", "bubblewrap 0.10.9", "bubblewrap 0.12.rc1", "bubblewrap 0.12.0-beta"} {
		require.Error(t, ReadOnly.checkVersion(invalid))
		require.Error(t, WorkspaceWrite.checkVersion(invalid))
	}
	require.NoError(t, ReadOnly.checkVersion("bubblewrap 0.11.1"))
	require.Error(t, WorkspaceWrite.checkVersion("bubblewrap 0.11.1"))
	for _, valid := range []string{"bubblewrap 0.12.0", "bubblewrap 0.13.1", "bubblewrap 1.0.0"} {
		require.NoError(t, ReadOnly.checkVersion(valid))
		require.NoError(t, WorkspaceWrite.checkVersion(valid))
	}
}

func TestSandboxMountPlan(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "space dir")
	require.NoError(t, os.Mkdir(dir, 0700))
	require.NoError(t, os.Mkdir(filepath.Join(root, ".packetcode"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: ../another"), 0600))
	for _, profile := range []Profile{ReadOnly, WorkspaceWrite} {
		t.Run(string(profile), func(t *testing.T) {
			text := "printf '%s' '--bind / /' && printf 'hello\\n'"
			cmd := exec.Command("sh", "-c", text)
			cmd.Dir, cmd.Env = dir, []string{"LD_PRELOAD=untrusted", "KEY=fixture"}
			require.NoError(t, profile.wrap(cmd, root))
			defer Release(cmd)
			require.Equal(t, runner, cmd.Path)
			require.Equal(t, "/", cmd.Dir)
			require.Equal(t, []string{"PATH=/usr/bin:/bin", "LANG=C"}, cmd.Env)
			suffix := []string{"--chdir", "/workspace/space dir", "--", "/bin/sh", "-c", text}
			require.Equal(t, suffix, cmd.Args[len(cmd.Args)-len(suffix):])
			args := cmd.Args[:len(cmd.Args)-len(suffix)]
			for _, flag := range []string{"--unshare-user", "--unshare-net", "--unshare-pid", "--unshare-uts", "--unshare-ipc", "--unshare-cgroup", "--disable-userns", "--die-with-parent", "--new-session", "--clearenv"} {
				require.Contains(t, args, flag)
			}
			for _, value := range []string{"--bind", "--share-net", "--dev-bind", "--not-a-security-boundary", root, "/home", "/etc", "/run", "/sys"} {
				require.NotContains(t, args, value)
			}
			if profile == ReadOnly {
				require.Len(t, cmd.ExtraFiles, 1)
				require.Equal(t, []string{"--ro-bind-fd", "3", "/workspace"}, args[len(args)-3:])
				require.NotContains(t, args, "--bind-fd")
			} else {
				require.Len(t, cmd.ExtraFiles, 3)
				require.Equal(t, []string{"--bind-fd", "3", "/workspace", "--ro-bind-fd", "4", "/workspace/.git",
					"--ro-bind-fd", "5", "/workspace/.packetcode"}, args[len(args)-9:])
			}
			opened := cmd.ExtraFiles
			Release(cmd)
			require.Empty(t, cmd.ExtraFiles)
			for _, f := range opened {
				_, err := f.Stat()
				require.ErrorIs(t, err, os.ErrClosed)
			}
		})
	}
}

func TestSandboxRejectsUnsafeMountsAndCommands(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	t.Setenv("HOME", outside)
	link := filepath.Join(root, ".git")
	require.NoError(t, os.Symlink(outside, link))
	for _, path := range []string{"/", "/home", "/proc", "/usr/bin", outside, "."} {
		_, err := sandboxDir(path, path)
		require.Error(t, err)
	}
	cmd := exec.Command("sh", "-c", ":")
	cmd.Dir = root
	require.Error(t, WorkspaceWrite.wrap(cmd, root))
	require.Empty(t, cmd.ExtraFiles)
	cmd.Dir = link
	require.Error(t, ReadOnly.wrap(cmd, root))
	cmd.Dir = root
	cmd.Stdin = strings.NewReader("host data")
	require.Error(t, ReadOnly.wrap(cmd, root))
	cmd.Stdin = nil
	cmd.Args = []string{"sh", "-l", "-c", ":"}
	require.Error(t, ReadOnly.wrap(cmd, root))
	cmd.Args = []string{"sh", "-c", ":"}
	cmd.ExtraFiles = []*os.File{os.Stdin}
	require.Error(t, ReadOnly.wrap(cmd, root))
	Release(cmd)
	require.Equal(t, []*os.File{os.Stdin}, cmd.ExtraFiles)
}

func TestSandboxIgnoresUntrustedShellLookup(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("PATH", ".")
	t.Setenv("GODEBUG", "execerrdot=1")
	require.NoError(t, os.WriteFile("sh", []byte("#!/bin/sh\nexit 8\n"), 0700))
	cmd := exec.Command("sh", "-c", ":")
	require.ErrorIs(t, cmd.Err, exec.ErrDot)
	cmd.Dir = root
	require.NoError(t, ReadOnly.wrap(cmd, root))
	defer Release(cmd)
	require.NoError(t, cmd.Err)
	require.Equal(t, "/", cmd.Dir)
	require.Equal(t, runner, cmd.Path)
	require.Equal(t, []string{"--", "/bin/sh", "-c", ":"}, cmd.Args[len(cmd.Args)-4:])
}

// An explicit opt-in makes missing or disabled namespaces a failure on
// a host claiming support. These tests use only synthetic files.
func TestShellSandboxIsolation(t *testing.T) {
	level := os.Getenv("PACKETCODE_TEST_BWRAP")
	if level == "" {
		t.Skip("set PACKETCODE_TEST_BWRAP=read-only or workspace-write on a supported nonroot Linux host")
	}
	require.Contains(t, []string{"read-only", "workspace-write"}, level)
	for _, p := range []Profile{ReadOnly, WorkspaceWrite} {
		if p == WorkspaceWrite && level == "read-only" {
			continue
		}
		t.Run(string(p), func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PACKETCODE_OPENAI_API_KEY", "private-fixture")
			require.NoError(t, os.WriteFile(filepath.Join(home, "secret"), []byte("private"), 0600))
			require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0700))
			require.NoError(t, os.Mkdir(filepath.Join(root, "sub"), 0700))
			require.NoError(t, os.WriteFile(filepath.Join(root, "inside"), []byte("hello"), 0600))
			require.NoError(t, os.Symlink(home, filepath.Join(root, "outside")))
			require.NoError(t, p.Probe(t.Context(), root))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			command := `set -eu
test "$PWD" = /workspace/sub
test "$HOME" = /tmp/home
if printenv PACKETCODE_OPENAI_API_KEY >/dev/null; then exit 8; fi
test ! -e /home
test ! -e /etc
test ! -e ../outside/secret
test "$(cat ../inside)" = hello
test -d /proc/1
test -z "$(grep ':' /proc/net/dev | grep -v 'lo:' || true)"
echo private > /tmp/scratch
test ! -w ../.git
`
			if p == WorkspaceWrite {
				command += "echo saved > result"
			} else {
				command += "if touch result 2>/dev/null; then exit 9; fi"
			}
			cmd := exec.CommandContext(ctx, "sh", "-c", command)
			cmd.Dir = filepath.Join(root, "sub")
			require.NoError(t, p.Wrap(cmd, root))
			defer Release(cmd)
			procrun.ConfigureTreeCancel(cmd)
			data, err := cmd.CombinedOutput()
			require.NoError(t, err, string(data))
			result, err := os.ReadFile(filepath.Join(root, "sub", "result"))
			if p == ReadOnly {
				require.ErrorIs(t, err, os.ErrNotExist)
			} else {
				require.NoError(t, err)
				require.Equal(t, "saved\n", string(result))
			}
		})
	}
}
