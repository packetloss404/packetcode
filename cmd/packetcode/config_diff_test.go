package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestConfigDiffRedactsAndNeverWrites(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.HomeEnv, root)
	saved := filepath.Join(root, "config.toml")
	draft := filepath.Join(root, "draft.toml")
	before := []byte("[providers.secret]\napi_key = 'before-secret'\nheaders = {secret='secret'}\n[behavior]\ntrust_mode = false\n")
	require.NoError(t, os.WriteFile(saved, before, 0600))
	require.NoError(t, os.WriteFile(draft, []byte("[providers.secret]\napi_key = 'new-secret'\n[mcp.secret]\ncommand = 'secret'\nenv = {secret='secret'}\n[secret]\nsecret=456\n"), 0600))
	var out, errs bytes.Buffer
	code, ok := dispatchSubcommand([]string{"config", "diff", draft}, &out, &errs)
	require.True(t, ok)
	require.Zero(t, code)
	require.Empty(t, errs.String())
	require.NotContains(t, out.String(), "secret")
	require.NotContains(t, out.String(), "456")
	for _, want := range []string{"changed providers.#1.api_key", "removed providers.#1.headers", "removed behavior.trust_mode", "added mcp.#1.command", "added mcp.#1.env", "added <unknown>"} {
		require.Contains(t, out.String(), want)
	}
	data, err := os.ReadFile(saved)
	require.NoError(t, err)
	require.Equal(t, before, data)
}

func TestConfigDiffAbsentNoopInvalid(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.HomeEnv, filepath.Join(root, "absent"))
	draft := filepath.Join(root, "secret.toml")
	var out bytes.Buffer
	require.NoError(t, os.WriteFile(draft, []byte("# nothing\n"), 0600))
	require.Zero(t, runConfigCommand([]string{"diff", draft}, &out, &out))
	require.Contains(t, out.String(), "No stored fields changed.")
	for _, bad := range []string{"key='secret", strings.Repeat("a", maxConfigDiffBytes+1)} {
		require.NoError(t, os.WriteFile(draft, []byte(bad), 0600))
		require.Equal(t, 1, runConfigCommand([]string{"diff", draft}, &out, &out))
		require.NotContains(t, out.String(), "secret")
	}
	require.NoDirExists(t, filepath.Join(root, "absent"))
}
