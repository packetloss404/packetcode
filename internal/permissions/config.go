package permissions

import (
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
	var pc config.PermissionConfig
	if cfg != nil {
		pc = cfg.Permissions
	}
	if !remote && !cfg.HasPermissionSettings() {
		pc.Profile = string(ProfileAuto)
	}
	if override != "" {
		return newPolicy(pc, override)
	}
	p, err := New(pc)
	if err == nil && cfg != nil && cfg.Behavior.TrustMode {
		p = p.WithProfile(ProfileFull)
	}
	return p, err
}

func FromConfigWithProfile(cfg *config.Config, override Profile) (*Policy, error) {
	pc := config.PermissionConfig{}
	if cfg != nil {
		pc = cfg.Permissions
	}
	if override != "" {
		pc.Profile = string(NormalizeProfile(override))
	} else if cfg != nil && cfg.Behavior.TrustMode {
		pc.Profile = string(ProfileFull)
	}
	return New(pc)
}
