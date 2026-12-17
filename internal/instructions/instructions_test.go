package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
)

func TestChainOrderAndContentIdentity(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "src", "pkg")
	require.NoError(t, os.MkdirAll(subdir, 0o700))
	write := func(name, text string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(text), 0o600))
	}
	write("AGENTS.md", "root rule\r\n")
	write("src/pkg/AGENTS.md", "specific rule\n@secret \x1b[2J\u202e fake-key\npassword=example")
	filter := redact.New("fake-key")
	discovered, err := Discover(root, "src/pkg")
	require.NoError(t, err)
	require.Equal(t, []string{"AGENTS.md", "src/pkg/AGENTS.md"}, discovered)
	snap, err := Read(root, "src/pkg", filter)
	require.NoError(t, err)
	require.Equal(t, discovered, snap.Paths)
	require.Contains(t, snap.Prompt, "root rule")
	require.Greater(t, strings.Index(snap.Prompt, "specific rule"), strings.Index(snap.Prompt, "root rule"))
	require.Contains(t, snap.Prompt, "@secret")
	for _, secret := range []string{"\x1b", "\u202e", "example", "fake-key"} {
		require.NotContains(t, snap.Prompt, secret)
	}
	parent, err := Read(root, "src", filter)
	require.NoError(t, err)
	require.NotContains(t, parent.Prompt, "specific rule")
	otherScope, err := Read(root, ".", filter)
	require.NoError(t, err)
	require.NotEqual(t, otherScope.Digest, parent.Digest, "same files in a different scope require review")
	write("AGENTS.md", "root rule\n")
	changed, err := Read(root, "src/pkg", filter)
	require.NoError(t, err)
	require.Equal(t, snap.Prompt, changed.Prompt)
	require.NotEqual(t, snap.Digest, changed.Digest, "even an invisible source edit invalidates approval")
	write("src/AGENTS.md", "new intermediate rule")
	added, err := Read(root, "src/pkg", filter)
	require.NoError(t, err)
	require.NotEqual(t, added.Digest, changed.Digest)
}

func TestLaunchScopeConfinedToWorkspace(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "src")
	require.NoError(t, os.Mkdir(child, 0o700))
	canonical, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	t.Chdir(child)
	require.Equal(t, "src", DefaultScope(canonical))
	require.Equal(t, ".", DefaultScope(t.TempDir()))
}

func TestRejectInvalidSourcesAndScopes(t *testing.T) {
	root := t.TempDir()
	for _, scope := range []string{"", "..", "src/../.", root, "missing", strings.Repeat("deep/", maxDepth+1)} {
		_, err := Read(root, scope, nil)
		require.Error(t, err, scope)
	}
	for _, data := range [][]byte{{0xff}, {0}, []byte(strings.Repeat("x", maxBytes+1)), []byte(strings.Repeat("\n", maxBytes))} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), data, 0o600))
		_, err := Read(root, ".", nil)
		require.Error(t, err)
	}
	require.NoError(t, os.Mkdir(filepath.Join(root, "src"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(strings.Repeat("a", maxBytes)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "AGENTS.md"), []byte("b"), 0o600))
	_, err := Read(root, "src", nil)
	require.ErrorContains(t, err, "32 KiB")
	other := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(other, "AGENTS.md"), 0o700))
	_, err = Read(other, ".", nil)
	require.ErrorContains(t, err, "regular file")
}

func TestRejectInstructionAndDirectorySymlinks(t *testing.T) {
	other := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(other, "AGENTS.md"), []byte("outside"), 0o600))
	for _, scope := range []string{".", "linked"} {
		t.Run("scope="+scope, func(t *testing.T) {
			root := t.TempDir()
			target, name := other, "linked"
			if scope == "." {
				target, name = filepath.Join(other, "AGENTS.md"), "AGENTS.md"
			}
			if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			snap, err := Read(root, scope, nil)
			require.Error(t, err)
			require.Empty(t, snap.Prompt)
		})
	}
}
