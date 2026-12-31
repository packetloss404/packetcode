package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
)

func TestSourcePreviewScopeSafetyRankingAndCitations(t *testing.T) {
	root := t.TempDir()
	for i := range 24 {
		writeTestFile(t, root, fmt.Sprintf("lib/a%02d.go", i), strings.Repeat("line data\n", 100))
	}
	writeTestFile(t, root, "lib/z_test.go", strings.Repeat("line data\n", 85)+"func TestCancel() { /* private-value */ }\n")
	writeTestFile(t, root, "lib/.env", "hidden value")
	writeTestFile(t, root, "lib/binary", "binary value\x00")
	writeTestFile(t, root, "other/pkg.go", "out of scope")
	_ = os.Symlink(filepath.Join(root, "other", "pkg.go"), filepath.Join(root, "lib", "link.go"))
	filter := redact.New("private-value")
	p, err := BuildSourcePreview(t.Context(), root, "lib", "cancel", false, filter)
	require.NoError(t, err)
	require.LessOrEqual(t, len(p.Payload()), sourceBudget)
	require.Contains(t, p.Coverage, "excerpt budget")
	require.Contains(t, p.Coverage, "partial")
	require.Equal(t, "lib/z_test.go", p.Excerpts[0].Path)
	require.Contains(t, p.Payload(), "86 | func TestCancel()")
	for _, s := range []string{"hidden value", "binary value", "private-value", "out of scope"} {
		require.NotContains(t, p.Payload(), s)
	}
	report := p.CheckCitations("[E001:L86] [E001:L74] [E001:L76-L86] [E999:L1] [E001:L86-L79]")
	require.Contains(t, report, "2/5")
	require.Contains(t, report, "unknown or omitted")
	require.Contains(t, report, "outside excerpt")
	for _, path := range []string{"../", filepath.Join(root, "lib"), "lib/.env", "lib/link.go"} {
		_, err := BuildSourcePreview(t.Context(), root, path, "", false, filter)
		require.Error(t, err)
	}
}

func TestSourcePreviewRefusesStateDirectoryAsRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PACKETCODE_HOME", home)
	writeTestFile(t, home, "sessions/saved.json", "saved chat")
	_, err := BuildSourcePreview(t.Context(), filepath.Join(home, "sessions"), ".", "", false, nil)
	require.ErrorContains(t, err, "state directories")
	writeTestFile(t, home, "worktrees/job1/source.go", "package test")
	_, err = BuildSourcePreview(t.Context(), filepath.Join(home, "worktrees", "job1"), ".", "", false, nil)
	require.NoError(t, err)
}
