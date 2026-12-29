package permissions

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
)

func TestKeepsLimits(t *testing.T) {
	policy := func(profile Profile, rules ...Decision) *Policy {
		p := DefaultPolicy().WithProfile(profile)
		for _, d := range rules {
			p = p.WithRule("execute_command", d)
		}
		return p
	}
	const allow, ask, deny = DecisionAllow, DecisionAsk, DecisionDeny
	for name, tc := range map[string]struct {
		now, next *Policy
		want      bool
	}{
		"same":                       {policy(ProfileAsk, ask, allow, deny), policy(ProfileAsk, ask, allow, deny), true},
		"drops remembered approval":  {policy(ProfileAsk, deny, allow), policy(ProfileAsk, deny), true},
		"drops deny":                 {policy(ProfileAuto, deny), policy(ProfileAuto), false},
		"drops ask":                  {policy(ProfileAuto, ask), policy(ProfileAuto), false},
		"adds allow":                 {policy(ProfileAsk), policy(ProfileAsk, allow), false},
		"allow moves after ask":      {policy(ProfileAsk, allow, ask), policy(ProfileAsk, ask, allow), false},
		"other profile":              {policy(ProfileAsk), policy(ProfileAuto), false},
		"bypass to configured":       {policy(ProfileFull), policy(ProfileAuto), true},
		"bypass with a session deny": {policy(ProfileFull, deny), policy(ProfileAuto), false},
	} {
		require.Equal(t, tc.want, tc.now.KeepsLimits(tc.next), name)
	}
}

// An override removes the configured profile's allow and ask rules, so the
// same profile name does not mean the same limits.
func TestKeepsLimitsSeesDroppedOverride(t *testing.T) {
	cfg := &config.Config{Permissions: config.PermissionConfig{Default: "allow"}}
	launched, err := ForTUI(cfg, false, ProfileAsk)
	require.NoError(t, err)
	configured, err := ForTUI(cfg, false, "")
	require.NoError(t, err)
	require.Equal(t, launched.Profile(), configured.Profile())
	require.False(t, launched.KeepsLimits(configured))
	again, err := ForTUI(cfg, false, ProfileAsk)
	require.NoError(t, err)
	require.True(t, launched.KeepsLimits(again))
}
