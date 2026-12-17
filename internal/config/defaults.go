package config

// Default returns a fresh Config populated with safe defaults.
// First-run setup mutates this and saves it; until a provider is configured,
// Default.Provider and Default.Model are empty strings.
func Default() *Config {
	return &Config{
		Default: DefaultConfig{
			Provider: "",
			Model:    "",
		},
		Providers: map[string]ProviderConfig{},
		MCP:       map[string]MCPServerConfig{},
		StatusLine: StatusLineConfig{
			Command:    "",
			TimeoutSec: 2,
		},
		Sugar: SugarConfig{
			CacheMode:      "auto",
			CacheRetention: "provider_default",
			Privacy:        "standard",
		},
		Conduit: ConduitConfig{
			ShadowEnabled:   false,
			TimeoutMS:       1500,
			CapsuleMaxBytes: 8192,
		},
		Behavior: BehaviorConfig{
			TrustMode:            false,
			AutoCompactThreshold: 80,
			MaxInputRows:         10,

			BackgroundMaxConcurrent:   4,
			BackgroundMaxDepth:        2,
			BackgroundMaxTotal:        32,
			BackgroundDefaultProvider: "",
			BackgroundDefaultModel:    "",
		},
		Permissions: PermissionConfig{
			// Keep an omitted profile distinct from an explicit "balanced".
			// Local interactive sessions and non-interactive clients differ.
			Profiles: map[string]PermissionProfile{},
			Rules:    nil,
			Tools:    map[string]string{},
		},
	}
}
