package permissions

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestOverridePreservesOperatorDenies(t *testing.T) {
	cfg := config.Default()
	cfg.Behavior.TrustMode = true
	cfg.Permissions.Profile = "custom"
	cfg.Permissions.Profiles["custom"] = config.PermissionProfile{
		"default": "allow", "execute_command": "deny", "read_file": "ask",
	}
	cfg.Permissions.Tools["write_file"] = "deny"
	for _, mode := range []Profile{"", ProfileFull, ProfileAuto, ProfileAsk, ProfileSafe} {
		server, err := FromConfigWithProfile(cfg, mode)
		require.NoError(t, err)
		for _, name := range []string{"write_file", "execute_command"} {
			assertDecision(t, server, Request{ToolName: name, RequiresApproval: true}, DecisionDeny)
		}
	}
	require.Equal(t, "custom", cfg.Permissions.Profile)
	require.True(t, cfg.Behavior.TrustMode)
	base, err := FromConfig(cfg)
	require.NoError(t, err)
	for _, mode := range []Profile{ProfileSafe, ProfileAsk} {
		client, err := base.ForACPSession(mode)
		require.NoError(t, err)
		assertDecision(t, client, Request{ToolName: "read_file"}, DecisionAsk)
		assertDecision(t, client, Request{ToolName: "execute_command", RequiresApproval: true}, DecisionDeny)
	}
}

func TestACPSessionKeepsInlineRestrictionsAndDropsDefaultGrants(t *testing.T) {
	for _, tc := range []struct {
		setting string
		want    Decision
	}{
		{"allow", DecisionAllow}, {"ask", DecisionAsk}, {"deny", DecisionDeny},
	} {
		cfg := config.Default()
		cfg.Permissions.Default = tc.setting
		base, err := FromConfig(cfg)
		require.NoError(t, err)
		p, err := base.ForACPSession(ProfileAsk)
		require.NoError(t, err)
		assertDecision(t, p, Request{ToolName: "read_file"}, tc.want)
		if tc.setting == "allow" {
			assertDecision(t, p, Request{ToolName: "write_file", RequiresApproval: true}, DecisionAsk)
		}
	}
}
