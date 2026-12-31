package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExpandFileMentions(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main(){}"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "internal"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "internal", "util.go"), []byte("package internal"), 0o644))

	prompt := "explain @main.go and @internal/util.go please"
	expanded, attached := expandFileMentions(prompt, root)

	if len(attached) != 2 || attached[0] != "internal/util.go" || attached[1] != "main.go" {
		t.Fatalf("attached wrong: %v", attached)
	}
	if !strings.Contains(expanded, "package main") || !strings.Contains(expanded, "package internal") {
		t.Fatalf("file contents not inlined:\n%s", expanded)
	}
	if !strings.HasSuffix(expanded, prompt) {
		t.Fatalf("original prompt not preserved at end")
	}
	if !strings.Contains(expanded, `<file path="main.go">`) {
		t.Fatalf("file tag missing:\n%s", expanded)
	}
}

func TestExpandFileMentions_TrailingPunctuationAndDedup(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("AAA"), 0o644))
	// Same file twice + trailing period.
	_, attached := expandFileMentions("look at @a.go. and again @a.go", root)
	if len(attached) != 1 || attached[0] != "a.go" {
		t.Fatalf("dedup/punctuation failed: %v", attached)
	}
}

func TestExpandFileMentions_IgnoresMissingAndEscapes(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "real.go"), []byte("X"), 0o644))
	prompt := "email me @someone and read @nope.go and @../../etc/passwd but also @real.go"
	expanded, attached := expandFileMentions(prompt, root)
	if len(attached) != 1 || attached[0] != "real.go" {
		t.Fatalf("should attach only real.go, got %v", attached)
	}
	// Non-file mentions stay as literal text.
	if !strings.Contains(expanded, "@someone") || !strings.Contains(expanded, "@nope.go") {
		t.Fatalf("literal mentions should be preserved")
	}
}

func TestExpandFileMentions_NoMentions(t *testing.T) {
	got, attached := expandFileMentions("just a normal prompt", t.TempDir())
	if got != "just a normal prompt" || attached != nil {
		t.Fatalf("no-mention case altered prompt: %q %v", got, attached)
	}
}

func TestExpandFileMentions_SkipsBinary(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "bin.dat"), []byte{1, 2, 0, 3, 4}, 0o644))
	_, attached := expandFileMentions("check @bin.dat", root)
	if len(attached) != 0 {
		t.Fatalf("binary file should not be attached: %v", attached)
	}
}

func TestExpandFileMentions_RefusesDotEnv(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env"), []byte("PACKETCODE_OPENAI_API_KEY=sk-secret"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env.example"), []byte("PACKETCODE_OPENAI_API_KEY="), 0o600))
	expanded, attached := expandFileMentions("keys in @.env and @.env.example", root)
	if len(attached) != 1 || attached[0] != ".env.example" {
		t.Fatalf("attached = %v, want only .env.example", attached)
	}
	if strings.Contains(expanded, "sk-secret") {
		t.Fatalf("secret leaked into prompt: %q", expanded)
	}
}

func TestExpandFileMentions_RefusesSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	root := t.TempDir()
	secret := filepath.Join(outside, "id_rsa")
	require.NoError(t, os.WriteFile(secret, []byte("PRIVATE KEY MATERIAL"), 0o600))
	link := filepath.Join(root, "notes.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	expanded, attached := expandFileMentions("read @notes.txt", root)
	if len(attached) != 0 {
		t.Fatalf("attached = %v, want none", attached)
	}
	if strings.Contains(expanded, "PRIVATE KEY MATERIAL") {
		t.Fatalf("symlinked file leaked into prompt: %q", expanded)
	}
}

func TestExpandFileMentions_ChecksResolvedDotEnvName(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		alias, target, text string
	}{
		{"notes.txt", ".env", "private fixture"},
		{".env.example", ".env.local", "local fixture"},
		{"sample.txt", ".env.sample", "public fixture"},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, tc.target), []byte(tc.text), 0o600))
		if err := os.Symlink(tc.target, filepath.Join(root, tc.alias)); err != nil {
			t.Skipf("symlinks unavailable here: %v", err)
		}
	}

	prompt := "inspect @notes.txt @.env.example @sample.txt"
	expanded, attached := expandFileMentions(prompt, root)
	require.Equal(t, []string{"sample.txt"}, attached)
	require.NotContains(t, expanded, "private fixture")
	require.NotContains(t, expanded, "local fixture")
	require.Contains(t, expanded, "public fixture")
	require.True(t, strings.HasSuffix(expanded, prompt))
}

func TestExpandFileMentions_AllowsSymlinkInsideRoot(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "real.go"), []byte("package real"), 0o644))
	if err := os.Symlink(filepath.Join(root, "real.go"), filepath.Join(root, "alias.go")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	expanded, attached := expandFileMentions("read @alias.go", root)
	if len(attached) != 1 {
		t.Fatalf("attached = %v, want one file", attached)
	}
	if !strings.Contains(expanded, "package real") {
		t.Fatalf("in-root symlink was not expanded: %q", expanded)
	}
}
