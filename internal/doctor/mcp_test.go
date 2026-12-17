package doctor

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDiagnosticURLRedaction(t *testing.T) {
	for _, raw := range []string{
		"https://private-value@example.invalid/v1",
		"https://user:private-value@example.invalid:bad",
		"https://example.invalid?authorization=private-value",
		"https://example.invalid/#token=private-value",
		"http://localhost:11434?access_token=private-value",
	} {
		require.NotContains(t, redactURLUserInfo(raw), "private-value")
	}
}

func TestDiagnosticInlineCredentialsDoNotConsumeNextFlag(t *testing.T) {
	for _, arg := range []string{
		"Authorization: Bearer private-value",
		"--header=Proxy-Authorization: Basic private-value==",
		"Cookie: session=private-value",
		"X-API-Key: private-value",
		"https://user:private-value@example.invalid?api_key=private-value",
		"--endpoint=https://example.invalid?token=private-value",
	} {
		require.Equal(t, []string{"[REDACTED]", "--verbose"}, redactCommandArgs([]string{arg, "--verbose"}))
	}
	require.Equal(t, []string{"/token", "[REDACTED]", "--authorization=[REDACTED]"},
		redactCommandArgs([]string{"/token", "private-value", "--authorization=private-value"}))
}

func TestResolveCommandRejectsNonExecutablePathOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows executability is extension/PATHEXT based")
	}
	path := filepath.Join(t.TempDir(), "mcp-server")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCommand(path, t.TempDir()); err == nil {
		t.Fatal("expected non-executable path command to fail")
	}
}
