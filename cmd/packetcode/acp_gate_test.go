package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestACPStdioReportsEffectivePermissionCeiling(t *testing.T) {
	for _, tc := range []struct {
		name, config, flag, mode string
		allowed                  []string
	}{
		{"default", "", "", "ask", []string{"ask", "read-only"}},
		{"operator restricts trust", "[behavior]\ntrust_mode = true\n", "read-only", "read-only", []string{"read-only"}},
		{"custom", "[permissions]\nprofile = 'team'\n[permissions.profiles.team]\nexecute_command = 'deny'\n", "", "ask", []string{"ask", "read-only"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv(config.HomeEnv, home)
			t.Setenv("PACKETCODE_ACP_ENABLED", "true")
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.config), 0o600))
			var args []string
			if tc.flag != "" {
				args = []string{"--permission-mode", tc.flag}
			}
			const init = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}`
			var stdout, stderr bytes.Buffer
			code := runACPCommand(args, strings.NewReader(init+"\n"), &stdout, &stderr)
			require.Zero(t, code, stderr.String())
			var response struct {
				Result struct {
					AgentCapabilities struct {
						Extension struct {
							Default string   `json:"defaultPermissionMode"`
							Modes   []string `json:"permissionModes"`
						} `json:"_packetcode"`
					} `json:"agentCapabilities"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &response))
			ext := response.Result.AgentCapabilities.Extension
			require.Equal(t, tc.mode, ext.Default)
			require.Equal(t, tc.allowed, ext.Modes)
		})
	}
}

func TestACPDisabledFailsBeforeStartingProtocol(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[acp]\nenabled = false\n"), 0o600))

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := runACPCommand(nil, strings.NewReader(""), &stdout, &stderr)

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout.String(), "disabled ACP must not emit protocol output")
	assert.Contains(t, stderr.String(), "ACP integration is disabled")
}
