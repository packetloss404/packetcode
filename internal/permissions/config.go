package permissions

import (
	"slices"

	"github.com/packetcode/packetcode/internal/config"
)

func FromConfig(cfg *config.Config) (*Policy, error) {
	return FromConfigWithProfile(cfg, "")
}

// ForTUI resolves interactive permissions without writing session choices
// to the config that onboarding and model selection save. Only a local TUI
// without permission settings gets implicit Auto. Build the configured
// policy before applying a mode so custom deny rules remain in force.
func ForTUI(cfg *config.Config, remote bool, override Profile) (*Policy, error) {
	if !remote && !cfg.HasPermissionSettings() && override == "" && (cfg == nil || !cfg.Behavior.TrustMode) {
		override = ProfileAuto
	}
	return FromConfigWithProfile(cfg, override)
}

// FromConfigWithProfile applies an operator's override without replacing
// the source config. All clients must retain explicit deny rules from the
// selected profile, including when trusted mode is enabled.
func FromConfigWithProfile(cfg *config.Config, override Profile) (*Policy, error) {
	var pc config.PermissionConfig
	if cfg != nil {
		pc = cfg.Permissions
	}
	p, err := New(pc)
	if err != nil {
		return nil, err
	}
	if override != "" {
		return p.overrideProfile(override, false)
	}
	if cfg != nil && cfg.Behavior.TrustMode {
		p = p.WithProfile(ProfileFull)
	}
	return p, nil
}

// ForACPSession narrows the actual startup policy after the server checks
// its ceiling. Do not reload profile settings that the operator replaced.
func (p *Policy) ForACPSession(profile Profile) (*Policy, error) {
	return p.overrideProfile(profile, true)
}

// Both types of override remove profile grants and retain denies. Only
// an operator can also replace the profile's prompts. Preserve global rules.
func (p *Policy) overrideProfile(override Profile, keepPrompts bool) (*Policy, error) {
	profile, err := ParseProfile(string(override))
	if err != nil {
		return nil, err
	}
	out := p.WithProfile(profile)
	out.rules = slices.DeleteFunc(out.rules, func(r Rule) bool {
		return r.profileSetting && (r.Decision == DecisionAllow || (!keepPrompts && r.Decision == DecisionAsk))
	})
	return out, nil
}
