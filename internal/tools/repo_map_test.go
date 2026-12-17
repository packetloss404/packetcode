package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/redact"
)

func TestRepoMapNamesLineNumbersAndRanking(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "main.go", "package main\n//line fake.go:999\nfunc main() { Start() }\n")
	writeTestFile(t, root, "lib/http.go", `package lib
type Server struct{}
func (s *Server) Start() { println("body marker") }
// comment marker
`)
	writeTestFile(t, root, "lib/names.ts", "export interface Account {}\nexport function register() {}\n")
	writeTestFile(t, root, "src/example with space.py", "class  Widget:\n    def render(self): pass\n")
	writeTestFile(t, root, "aaa_test.go", "package main\nfunc TestStart() {}\n")
	writeTestFile(t, root, "lib/other.go", "package lib\nfunc LocalThing() {}\nfunc SharedThing() {}\n")
	writeTestFile(t, root, "lib/caller.go", "package lib\nfunc Call() { SharedThing() }\n")

	got, err := BuildRepoMap(t.Context(), root, 0)
	require.NoError(t, err)
	for _, s := range []string{`"main.go" 3:main()`, "3:*Server.Start()", "2:Server", "1:Account", "2:register()", `"src/example with space.py"`, "2:render()"} {
		require.Contains(t, got, s)
	}
	require.Contains(t, got, "3:SharedThing() 2:LocalThing()")
	require.Less(t, strings.Index(got, "main.go"), strings.Index(got, "aaa_test.go"))
	for _, s := range []string{root, "comment marker", "body marker", "println"} {
		require.NotContains(t, got, s)
	}
	tool := NewRepoMapTool(root)
	require.Equal(t, "repo_map", tool.Name())
	require.False(t, tool.RequiresApproval())
	require.True(t, json.Valid(tool.Schema()))
	result, err := tool.Execute(t.Context(), json.RawMessage(`{}`))
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Equal(t, got, result.Content)
	require.Equal(t, len(got), result.Metadata["bytes"])
	require.Equal(t, DefaultRepoMapTokens, result.Metadata["token_budget"])
}

func TestRepoMapBoundsAndValidation(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 12; i++ {
		writeTestFile(t, root, string(rune('a'+i))+"/server.go", "package server\nfunc 世界() {}\nfunc Start() {}\n")
	}
	tool := NewRepoMapTool(root)
	for _, raw := range []string{`{"token_budget":127}`, `{"token_budget":8193}`, `{"token_budget":-1}`, `{"token_budget":0}`,
		`{"token_budget":true}`, `{"token_budget":null}`, `{"token_budget":"512"}`, `{"token_budget":1.5}`,
		`{"root":"../"}`, `{}{}`, `null`, `{`} {
		res, err := tool.Execute(t.Context(), json.RawMessage(raw))
		require.NoError(t, err)
		require.True(t, res.IsError, raw)
	}
	if _, err := BuildRepoMap(t.Context(), root, MaxRepoMapTokens+1); err == nil {
		t.Fatal("expected invalid budget")
	}
	res, err := tool.Execute(t.Context(), json.RawMessage(`{"token_budget":128}`))
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.True(t, utf8.ValidString(res.Content))
	require.LessOrEqual(t, len(res.Content), 128)
	require.Equal(t, true, res.Metadata["truncated"])
	require.Contains(t, res.Content, "partial")
	require.Contains(t, res.Content, "a/server.go")
	for range 3 {
		got, err := BuildRepoMap(t.Context(), root, 128)
		require.NoError(t, err)
		require.Equal(t, res.Content, got)
	}
}

func TestRepoMapCancellationAndMissingRoot(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err := BuildRepoMap(ctx, root, 0)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, got)
	_, err = NewRepoMapTool(root).Execute(ctx, nil)
	require.ErrorIs(t, err, context.Canceled)
	for _, p := range []string{"", filepath.Join(root, "missing")} {
		res, err := NewRepoMapTool(p).Execute(t.Context(), nil)
		require.NoError(t, err)
		require.True(t, res.IsError)
		require.NotContains(t, res.Content, root)
	}
	empty, err := BuildRepoMap(t.Context(), root, 0)
	require.NoError(t, err)
	require.Contains(t, empty, "No eligible source files")
}

func TestRepoMapProtectsPathsAndSymbols(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PACKETCODE_HOME", filepath.Join(root, "pc-state"))
	for _, name := range []string{
		".env.go", ".ENV.PY", "sub/.env.secret.js", ".ssh/key.rs", ".packetcode/key.go", "pc-state/session.go",
		"vendor/n.go", "third_party/m.py", "node_modules/lib/foo.ts", "src/build/obj.go", "DIST/a.py",
		"target/b.rs", "bin/c.go", ".config/file.go", "id_rsa.go", "not-source.md", "secretvalue.js",
		"nested/.git/HEAD", "nested/inner.go",
	} {
		writeTestFile(t, root, name, "package never\nfunc ExcludedName() {}\n")
	}
	writeTestFile(t, root, "safe.go", "package main\nfunc VisibleName() {}\nfunc secretvalue() {}\n")
	writeTestFile(t, root, "binary.go", "package binary\nfunc ExcludedName() {}\x00")
	writeTestFile(t, root, "big.py", "def ExcludedName(): pass\n"+strings.Repeat("x", maxMapFileBytes))
	writeTestFile(t, root, "bad\u202espoof.py", "def ExcludedName(): pass\n")
	if runtime.GOOS != "windows" {
		writeTestFile(t, root, "spoof\nfake.go", "package spoof\nfunc ExcludedName() {}\n")
		writeTestFile(t, root, "esc\x1b[31m.go", "package spoof\nfunc ExcludedName() {}\n")
	}
	got, err := BuildRepoMap(t.Context(), root, 0, redact.New("secretvalue"))
	require.NoError(t, err)
	require.Contains(t, got, "VisibleName")
	require.NotContains(t, got, "secretvalue")
	require.NotContains(t, got, "ExcludedName")
	require.Equal(t, 1, strings.Count(got, "\n"), got)
}

func TestRepoMapNoSymlinkTraversal(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, outside, "private.go", "package private\nfunc Hidden() {}\n")
	writeTestFile(t, root, ".env.go", "package private\nfunc Hidden() {}\n")
	writeTestFile(t, root, "ok.go", "package ok\nfunc Safe() {}\n")
	if err := os.Symlink(outside, filepath.Join(root, "other")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink(filepath.Join(root, ".env.go"), filepath.Join(root, "alias.go")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "private.go"), filepath.Join(root, "external.go")))
	got, err := BuildRepoMap(t.Context(), root, 0)
	require.NoError(t, err)
	require.Contains(t, got, "Safe()")
	require.NotContains(t, got, "Hidden")
	require.NotContains(t, got, "alias")
	require.NotContains(t, got, "other")
}

func TestRepoMapGitExclusions(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	for _, kind := range []string{"worktree", "source archive"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			writeTestFile(t, home, ".gitconfig", "[core]\n    excludesFile = ~/.globalignore\n")
			writeTestFile(t, home, ".globalignore", "personal.py\n")
			writeTestFile(t, root, "personal.py", "def Hidden(): pass\n")
			git := func(args ...string) {
				cmd := exec.Command("git", args...)
				cmd.Dir = root
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, string(out))
			}
			writeTestFile(t, root, "tracked.go", "package main\nfunc FormerlyVisible() {}\n")
			if kind == "worktree" {
				git("init", "-q")
				git("add", "tracked.go")
				writeTestFile(t, root, ".git/info/exclude", "per-user.go\n")
				writeTestFile(t, root, "per-user.go", "package main\nfunc Hidden() {}\n")
			}
			writeTestFile(t, root, ".gitignore", "/tracked.go\nprivate/\n**/*.tmp.py\n!visible.tmp.py\n")
			writeTestFile(t, root, "visible.tmp.py", "def Public(): pass\n")
			writeTestFile(t, root, "private/class.go", "package main\nfunc Hidden() {}\n")
			writeTestFile(t, root, "nested/.gitignore", "secret.js\n")
			writeTestFile(t, root, "nested/secret.js", "function Hidden() {}\n")
			writeTestFile(t, root, "nested/secrets.tmp.py", "def Hidden(): pass\n")
			writeTestFile(t, root, "nested/script.py", "def Visible(): pass\n")
			got, err := BuildRepoMap(t.Context(), root, 0)
			require.NoError(t, err)
			require.Contains(t, got, "Visible()")
			require.Contains(t, got, "Public()")
			require.NotContains(t, got, "Hidden")
			require.NotContains(t, got, "tracked.go")
			require.NotContains(t, got, "secret")
			if kind == "worktree" {
				sub, err := BuildRepoMap(t.Context(), filepath.Join(root, "nested"), 0)
				require.NoError(t, err)
				require.Contains(t, sub, `"script.py"`)
				require.NotContains(t, sub, "Hidden")
				require.NotContains(t, sub, "Public")
			} else {
				_, err := os.Stat(filepath.Join(root, ".git"))
				require.True(t, os.IsNotExist(err))
			}
		})
	}
}

func TestRepoMapGitUnavailableFailsClosed(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	writeTestFile(t, root, "ignored.go", "package main\nfunc MustNotLeak() {}\n")
	writeTestFile(t, root, ".gitignore", "ignored.go\n")
	got, err := BuildRepoMap(t.Context(), root, 0)
	require.ErrorIs(t, err, errMapExcludes)
	require.Empty(t, got)
}

func TestRepoMapUnreadableIgnoreRulesFailClosed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	root := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, outside, "rules", "private.go\n")
	if err := os.Symlink(filepath.Join(outside, "rules"), filepath.Join(root, ".gitignore")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	writeTestFile(t, root, "private.go", "package main\nfunc Hidden() {}\n")
	got, err := BuildRepoMap(t.Context(), root, 0)
	require.ErrorIs(t, err, errMapExcludes)
	require.Empty(t, got)
}
