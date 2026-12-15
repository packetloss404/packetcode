package hooks

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/diaglog"
)

func TestHookCredentialsStayOutOfResultsAndLog(t *testing.T) {
	const key = "synthetic/only+hook"
	encoded := base64.RawURLEncoding.EncodeToString([]byte(key))
	t.Setenv("PACKETCODE_TEST_API_KEY", key)
	path := filepath.Join(t.TempDir(), "diag.log")
	require.NoError(t, diaglog.Init(path))
	t.Cleanup(diaglog.Close)
	good := "echo 'ok " + key + " " + encoded + "'"
	bad := "echo 'output " + encoded + "'; echo 'blocked synthetic%2fonly%2bhook' >&2; exit 3"
	if runtime.GOOS == "windows" {
		bad = "'output " + encoded + "'; [Console]::Error.Write('blocked synthetic%2fonly%2bhook'); exit 3"
	}
	r := New(config.HooksConfig{
		UserPromptSubmit: []config.HookConfig{{Command: good, TimeoutSec: 30}},
		PreToolUse:       []config.HookConfig{{Command: bad, TimeoutSec: 30}},
		PostToolUse:      []config.HookConfig{{Command: bad, TimeoutSec: 30}},
	}, t.TempDir()).WithCWD(t.TempDir())
	out, err := r.RunUserPromptSubmit(t.Context(), PromptPayload{})
	require.NoError(t, err)
	require.Equal(t, "ok [REDACTED] [REDACTED]", out)
	out, err = r.RunPreToolUse(t.Context(), ToolPayload{})
	require.Equal(t, "output [REDACTED]", out)
	require.EqualError(t, err, "hook 1 failed: blocked [REDACTED]")
	out, err = r.RunPostToolUse(t.Context(), ToolPayload{})
	require.NoError(t, err)
	require.Contains(t, out, "hook 1 failed: blocked [REDACTED]")
	diaglog.Close()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), "hook.run")
	for _, secret := range []string{key, encoded, "synthetic%2fonly", "command"} {
		require.NotContains(t, string(data), secret)
		require.NotContains(t, out, secret)
	}
}
