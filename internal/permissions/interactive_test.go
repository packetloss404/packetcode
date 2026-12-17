package permissions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestLocalAutoDoesNotChangeOtherClientsOrSavedConfig(t *testing.T) {
	cfg := config.Default()
	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, cfg.SaveTo(path))
	saved, err := config.LoadFrom(path)
	require.NoError(t, err)
	for _, c := range []*config.Config{nil, cfg, saved} {
		local, err := ForTUI(c, false, "")
		require.NoError(t, err)
		require.Equal(t, ProfileAuto, local.Profile())
		for _, tool := range []string{"write_file", "patch_file", "execute_command"} {
			require.Equal(t, DecisionAllow, local.Decide(Request{ToolName: tool, RequiresApproval: true}).Decision)
		}
		for _, tool := range []string{"mcp:vendor:foo", "web_search", "agent"} {
			require.Equal(t, DecisionAsk, local.Decide(Request{ToolName: tool, RequiresApproval: true}).Decision)
		}
		remote, err := ForTUI(c, true, "")
		require.NoError(t, err)
		require.Equal(t, ProfileAsk, remote.Profile())
		headless, err := FromConfig(c)
		require.NoError(t, err)
		require.Equal(t, ProfileAsk, headless.Profile())
		if c != nil {
			require.Empty(t, c.Permissions.Profile)
		}
	}
}

func TestInteractiveSavedPermissions(t *testing.T) {
	for _, tc := range []struct {
		settings string
		want     Profile
	}{
		{`profile = "balanced"`, ProfileAsk},
		{`profile = "ask"`, ProfileAsk},
		{`profile = ""`, ProfileAsk},
		{`profle = "read_only"`, ProfileAsk},
		{`profile = "read_only"`, ProfileSafe},
		{`profile = "auto"`, ProfileAuto},
		{`profile = "accept_edits"`, ProfileEdit},
		{`profile = "bypass"`, ProfileFull},
		{`tools = {write_file = "deny"}`, ProfileAsk},
	} {
		t.Run(tc.settings, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			require.NoError(t, os.WriteFile(path, []byte("[permissions]\n"+tc.settings+"\n"), 0600))
			cfg, err := config.LoadFrom(path)
			require.NoError(t, err)
			p, err := ForTUI(cfg, false, "")
			require.NoError(t, err)
			require.Equal(t, tc.want, p.Profile())
		})
	}
}

func TestExplicitModeReplacesCustomGrantsAndSavedTrustButKeepsDenies(t *testing.T) {
	cfg := config.Default()
	cfg.Behavior.TrustMode = true
	cfg.Permissions = config.PermissionConfig{
		Profile: "custom",
		Profiles: map[string]config.PermissionProfile{
			"custom": {"default": "allow", "execute_command": "allow", "write_file": "deny"},
		},
		Rules: []config.PermissionRule{{Tool: "patch_file", Action: "deny"}},
	}
	ask, err := ForTUI(cfg, false, ProfileAsk)
	require.NoError(t, err)
	require.Equal(t, ProfileAsk, ask.Profile())
	require.Equal(t, DecisionAsk, ask.Decide(Request{ToolName: "execute_command", RequiresApproval: true}).Decision)
	require.Equal(t, DecisionAsk, ask.Decide(Request{ToolName: "web_search", RequiresApproval: true}).Decision)
	for _, tool := range []string{"write_file", "patch_file"} {
		require.Equal(t, DecisionDeny, ask.Decide(Request{ToolName: tool, RequiresApproval: true}).Decision)
	}
	original, err := ForTUI(cfg, false, "")
	require.NoError(t, err)
	require.Equal(t, ProfileFull, original.Profile())
	require.Equal(t, DecisionDeny, original.Decide(Request{ToolName: "write_file"}).Decision)
	require.Equal(t, "custom", cfg.Permissions.Profile)
	require.Equal(t, "allow", cfg.Permissions.Profiles["custom"]["execute_command"])
}
