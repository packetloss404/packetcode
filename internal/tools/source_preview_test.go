package tools

import (
	"fmt"
	"os"
	"os/exec"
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

func TestSourcePreviewPinnedLineEndings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PACKETCODE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("config", "core.autocrlf", "true")
	git("config", "core.safecrlf", "false")
	const lf = "first\nsecond\n"
	const crlf = "first\r\nsecond\r\n"
	const attributes = "explicit.txt text eol=crlf\nunix.txt text eol=lf\nraw.txt -text\nbinary.txt binary\nfiltered.txt text eol=crlf filter=custom\n"
	writeTestFile(t, dir, ".gitattributes", attributes)
	files := []string{"auto name.txt", "explicit.txt", "unix.txt", "raw.txt", "binary.txt", "filtered.txt", "mixed.txt", "edited.txt", "original.txt"}
	for _, name := range files {
		writeTestFile(t, dir, name, lf)
	}
	git("add", ".")
	git("-c", "user.name=local", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture", "--no-gpg-sign")
	// Ask Git to produce the working files, including both kinds of CRLF checkout.
	for _, name := range files {
		require.NoError(t, os.Remove(filepath.Join(dir, name)))
	}
	git("checkout-index", "--all", "-u")
	for _, name := range []string{"auto name.txt", "explicit.txt"} {
		content, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		require.Equal(t, crlf, string(content))
	}
	require.Empty(t, git("status", "--porcelain"))
	git("config", "filter.custom.clean", "echo invoked > filter-called")
	git("config", "filter.custom.smudge", "echo invoked > filter-called")
	for _, name := range []string{"unix.txt", "raw.txt", "binary.txt"} {
		writeTestFile(t, dir, name, crlf)
	}
	writeTestFile(t, dir, "mixed.txt", "first\r\nsecond\n")
	writeTestFile(t, dir, "edited.txt", "first\r\nchanged\r\n")
	writeTestFile(t, dir, "original.txt", lf)
	preview := func() *SourcePreview {
		t.Helper()
		p, err := BuildSourcePreview(t.Context(), dir, ".", "", true, nil)
		require.NoError(t, err)
		return p
	}
	selected := func(p *SourcePreview) []string {
		var paths []string
		for _, x := range p.Excerpts {
			paths = append(paths, x.Path)
			require.Contains(t, x.Text, "1 | first\n2 | second\n")
		}
		return paths
	}
	first := preview()
	require.Equal(t, []string{"auto name.txt", "explicit.txt", "original.txt"}, selected(first))
	require.Contains(t, first.CheckCitations("[E001:L2] [E002:L1-L2]"), "2/2")
	require.Equal(t, first.Digest, preview().Digest)
	writeTestFile(t, dir, "auto name.txt", lf)
	second := preview()
	require.Equal(t, first.Payload(), second.Payload())
	require.NotEqual(t, first.Digest, second.Digest, "a byte change after preview must invalidate confirmation")
	git("config", "core.autocrlf", "false")
	writeTestFile(t, dir, "auto name.txt", crlf)
	require.Equal(t, []string{"explicit.txt", "original.txt"}, selected(preview()))
	writeTestFile(t, dir, ".gitattributes", attributes+"raw.txt text eol=crlf\n")
	require.Equal(t, []string{"explicit.txt", "original.txt"}, selected(preview()), "working attributes cannot override a committed -text decision")
	require.NoFileExists(t, filepath.Join(dir, "filter-called"))
}
