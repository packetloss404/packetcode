package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestTerminalWSLOverrides(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.ProviderConfig{"custom": {APIKeyEnv: "MY_KEY"}}}
	require.False(t, hasWSLOverrides(cfg, []string{"WSL_DISTRO_NAME=Ubuntu", "PACKETCODE_HOME=", "TERM=xterm"}))
	for _, entry := range []string{"PACKETCODE_HOME=/tmp/home", "PACKETCODE_SUBQ_API_KEY=test", "MY_KEY=test"} {
		require.True(t, hasWSLOverrides(cfg, []string{entry}))
	}
}

func TestTerminalWSLBridge(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CAPTURE", filepath.Join(dir, "request"))
	req := terminalBridgeRequest{
		User: "example", Distro: "Ubuntu", Directory: "/work/one two", Program: "/bin/packetcode",
		Args: []string{"--model", "démo", "--permission-mode", "ask"},
	}
	require.False(t, runTerminalBridge(req), "missing helper should fall back")
	helper := filepath.Join(dir, "packetcode.exe")
	script := `#!/bin/sh
[ "$#" -eq 1 ] && [ "$1" = "--packetcode-wsl-window" ] || exit 1
/bin/cat > "$CAPTURE"
`
	require.NoError(t, os.WriteFile(helper, []byte(script), 0o700))
	require.True(t, runTerminalBridge(req))
	data, err := os.ReadFile(os.Getenv("CAPTURE"))
	require.NoError(t, err)
	var got terminalBridgeRequest
	require.NoError(t, json.Unmarshal(data, &got))
	require.Equal(t, req, got)
	req.Directory = "/work/\xff"
	require.False(t, runTerminalBridge(req), "an invalid path must not be rewritten by JSON")
}
