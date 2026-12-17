package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOutputFilterUsesConfigAndKeyOverrides(t *testing.T) {
	t.Setenv("PACKETCODE_SUBQ_API_KEY", "fixture-hosted")
	t.Setenv("CUSTOM_TEST_CONFIG", "fixture-custom")
	c := &Config{Providers: map[string]ProviderConfig{"custom": {APIKey: "fixture-saved", APIKeyEnv: "CUSTOM_TEST_CONFIG", Headers: map[string]string{"Authorization": "Bearer fixture-header", "User-Agent": "visible"}}}}
	c.SetDotEnv(&DotEnv{values: map[string]string{"PACKETCODE_OTHER_API_KEY": "fixture-dotenv"}})
	f := c.OutputFilter()
	require.Equal(t, "[REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] visible", f.Text("fixture-hosted fixture-custom fixture-saved fixture-header fixture-dotenv visible"))
}

func TestBraveSearchAPIKeyIndependentFromProviders(t *testing.T) {
	const name = "PACKETCODE_BRAVE_SEARCH_API_KEY"
	t.Setenv(name, "")
	t.Setenv("BRAVE_PROVIDER_KEY", "provider-only")
	c := &Config{Providers: map[string]ProviderConfig{
		"brave-search": {APIKey: "provider-key", APIKeyEnv: "BRAVE_PROVIDER_KEY"},
	}}
	require.Empty(t, c.BraveSearchAPIKey())
	c.SetDotEnv(&DotEnv{values: map[string]string{name: "dotenv-key"}})
	require.Equal(t, "dotenv-key", c.BraveSearchAPIKey())
	t.Setenv(name, " environment-key ")
	require.Equal(t, "environment-key", c.BraveSearchAPIKey())
	require.Equal(t, "[REDACTED] [REDACTED]", c.OutputFilter().Text("environment-key dotenv-key"))
}
