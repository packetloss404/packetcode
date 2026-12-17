package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadFrom_MissingFileReturnsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	cfg, err := LoadFrom(path)
	require.NoError(t, err)
	assert.Equal(t, "", cfg.Default.Provider)
	assert.Equal(t, 80, cfg.Behavior.AutoCompactThreshold)
	assert.False(t, cfg.Behavior.NativeTokenCount)
	assert.False(t, cfg.Behavior.WindowsHalfScreen)
	assert.False(t, cfg.Behavior.WSLHalfScreen)
	assert.Equal(t, 10, cfg.Behavior.MaxInputRows)
	assert.False(t, cfg.Behavior.TrustMode)
	assert.NotNil(t, cfg.Providers)
}

func TestLoadFrom_ParsesValidTOML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	contents := `
[default]
provider = "openai"
model = "gpt-4.1"

[providers.openai]
api_key = "sk-test"
default_model = "gpt-4.1"

[providers.codex]
default_model = "gpt-5.6-sol"
reasoning_effort = "high"

[providers.ollama]
host = "http://localhost:11434"
default_model = "qwen2.5-coder:14b"

[behavior]
trust_mode = true
windows_half_screen = true
wsl_half_screen = true
auto_compact_threshold = 75
native_token_count = true
max_input_rows = 8
background_token_budget = 12000
workflow_token_budget = 40000

[permissions]
profile = "balanced"

[permissions.profiles.balanced]
default = "ask"
read_file = "allow"
search_codebase = "allow"
list_directory = "allow"
mcp = "ask"

[[permissions.rules]]
tool = "execute_command"
action = "deny"
command_prefix = ["rm", "-rf"]
reason = "block broad deletes"

[statusline]
command = "echo packetcode"
timeout_sec = 3

[[hooks.user_prompt_submit]]
command = "echo prompt-context"

[[hooks.pre_tool_use]]
matcher = "execute_command"
command = "echo guard"
`
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))

	cfg, err := LoadFrom(path)
	require.NoError(t, err)
	assert.Equal(t, "openai", cfg.Default.Provider)
	assert.Equal(t, "gpt-4.1", cfg.Default.Model)
	assert.Equal(t, "sk-test", cfg.Providers["openai"].APIKey)
	assert.Equal(t, "high", cfg.Providers["codex"].ReasoningEffort)
	assert.Equal(t, "http://localhost:11434", cfg.Providers["ollama"].Host)
	assert.True(t, cfg.Behavior.TrustMode)
	assert.True(t, cfg.Behavior.WindowsHalfScreen)
	assert.True(t, cfg.Behavior.WSLHalfScreen)
	assert.Equal(t, 75, cfg.Behavior.AutoCompactThreshold)
	assert.True(t, cfg.Behavior.NativeTokenCount)
	assert.Equal(t, 12000, cfg.Behavior.BackgroundTokenBudget)
	assert.Equal(t, 40000, cfg.Behavior.WorkflowTokenBudget)
	assert.Equal(t, 8, cfg.Behavior.MaxInputRows)
	assert.Equal(t, "balanced", cfg.Permissions.Profile)
	assert.Equal(t, "allow", cfg.Permissions.Profiles["balanced"]["read_file"])
	require.Len(t, cfg.Permissions.Rules, 1)
	assert.Equal(t, "execute_command", cfg.Permissions.Rules[0].Tool)
	assert.Equal(t, "deny", cfg.Permissions.Rules[0].Action)
	assert.Equal(t, []string{"rm", "-rf"}, cfg.Permissions.Rules[0].CommandPrefix)
	assert.Equal(t, "echo packetcode", cfg.StatusLine.Command)
	assert.Equal(t, 3, cfg.StatusLine.TimeoutSec)
	require.Len(t, cfg.Hooks.UserPromptSubmit, 1)
	assert.Equal(t, "echo prompt-context", cfg.Hooks.UserPromptSubmit[0].Command)
	require.Len(t, cfg.Hooks.PreToolUse, 1)
	assert.Equal(t, "execute_command", cfg.Hooks.PreToolUse[0].Matcher)
}

func TestSaveTo_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	original := Default()
	original.Default.Provider = "gemini"
	original.Default.Model = "gemini-2.5-pro"
	original.Providers["gemini"] = ProviderConfig{
		APIKey:       "AI-test",
		DefaultModel: "gemini-2.5-pro",
	}
	original.Behavior.TrustMode = true
	original.Permissions.Profile = "read_only"
	original.Permissions.Profiles["ci"] = PermissionProfile{"default": "ask", "execute_command": "allow"}
	original.Permissions.Rules = []PermissionRule{{Tool: "spawn_agent", Action: "deny"}}

	require.NoError(t, original.SaveTo(path))

	loaded, err := LoadFrom(path)
	require.NoError(t, err)
	assert.Equal(t, original.Default, loaded.Default)
	assert.Equal(t, original.Providers["gemini"], loaded.Providers["gemini"])
	assert.Equal(t, original.Behavior, loaded.Behavior)
	assert.Equal(t, original.Permissions, loaded.Permissions)
}

func TestSaveTo_FilePermissions0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes are not enforced on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	require.NoError(t, Default().SaveTo(path))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestGetProviderKey_EnvVarOverride(t *testing.T) {
	cfg := Default()
	cfg.Providers["openai"] = ProviderConfig{APIKey: "from-config"}

	t.Setenv("PACKETCODE_OPENAI_API_KEY", "from-env")

	assert.Equal(t, "from-env", cfg.GetProviderKey("openai"))
}

func TestGetProviderKey_FallsBackToConfig(t *testing.T) {
	cfg := Default()
	cfg.Providers["openai"] = ProviderConfig{APIKey: "from-config"}

	t.Setenv("PACKETCODE_OPENAI_API_KEY", "")

	assert.Equal(t, "from-config", cfg.GetProviderKey("openai"))
}

func TestGetProviderKey_MissingProviderReturnsEmpty(t *testing.T) {
	cfg := Default()
	t.Setenv("PACKETCODE_GEMINI_API_KEY", "")
	assert.Equal(t, "", cfg.GetProviderKey("gemini"))
}

func TestGetProviderKey_CustomSlugEnvNormalization(t *testing.T) {
	cfg := Default()
	cfg.Providers["my-provider"] = ProviderConfig{APIKey: "from-config"}

	t.Setenv("PACKETCODE_MY_PROVIDER_API_KEY", "from-env")

	assert.Equal(t, "from-env", cfg.GetProviderKey("my-provider"))
	assert.Equal(t, "PACKETCODE_MY_PROVIDER_API_KEY", cfg.ProviderAPIKeyEnvName("my-provider"))
}

func TestGetProviderKey_CustomAPIKeyEnv(t *testing.T) {
	cfg := Default()
	cfg.Providers["localai"] = ProviderConfig{APIKey: "from-config", APIKeyEnv: "LOCALAI_TOKEN"}

	t.Setenv("LOCALAI_TOKEN", "from-custom-env")

	assert.Equal(t, "from-custom-env", cfg.GetProviderKey("localai"))
	assert.Equal(t, "LOCALAI_TOKEN", cfg.ProviderAPIKeyEnvName("localai"))
}

func TestProviderConfig_RequiresAPIKeyKeepsHostedBuiltInsKeyed(t *testing.T) {
	keyless := false
	cfg := ProviderConfig{Type: "openai_compatible", APIKeyRequired: &keyless}

	assert.True(t, cfg.RequiresAPIKey("openai"))
	assert.True(t, cfg.RequiresAPIKey("anthropic"))
	assert.False(t, cfg.RequiresAPIKey("ollama"))
	assert.False(t, cfg.RequiresAPIKey("localai"))
}

func TestSetProviderKey_PersistsAndUpdates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir) // Windows

	// Ensure no env var override interferes.
	t.Setenv("PACKETCODE_OPENAI_API_KEY", "")

	cfg, err := Load()
	require.NoError(t, err)

	require.NoError(t, cfg.SetProviderKey("openai", "sk-new-key"))

	reloaded, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "sk-new-key", reloaded.GetProviderKey("openai"))
}

func TestIsFirstRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)

	assert.True(t, IsFirstRun(), "fresh temp home should be first run")

	require.NoError(t, Default().Save())

	assert.False(t, IsFirstRun(), "after Save the config should exist")
}

// TestConfig_MCPBlockRoundTrip writes two [mcp.<name>] blocks (one
// disabled, one with default-true) and reads them back verbatim. The
// pointer-bool round-trip is the load-bearing assertion.
func TestConfig_MCPBlockRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	contents := `
[mcp.git]
command = "uvx"
args = ["mcp-server-git", "--repository", "."]
env_from = ["GITHUB_TOKEN"]
timeout_sec = 20

[mcp.disabled-example]
command = "echo"
enabled = false
`
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))

	cfg, err := LoadFrom(path)
	require.NoError(t, err)
	require.Contains(t, cfg.MCP, "git")
	require.Contains(t, cfg.MCP, "disabled-example")

	gitEntry := cfg.MCP["git"]
	assert.Equal(t, "uvx", gitEntry.Command)
	assert.Equal(t, []string{"mcp-server-git", "--repository", "."}, gitEntry.Args)
	assert.Equal(t, []string{"GITHUB_TOKEN"}, gitEntry.EnvFrom)
	assert.Equal(t, 20, gitEntry.TimeoutSec)
	assert.True(t, gitEntry.IsEnabled(), "missing enabled key should default to true")
	assert.Nil(t, gitEntry.Enabled)

	disabled := cfg.MCP["disabled-example"]
	require.NotNil(t, disabled.Enabled)
	assert.False(t, *disabled.Enabled)
	assert.False(t, disabled.IsEnabled())

	// Save + reload preserves the blocks.
	roundTripPath := filepath.Join(dir, "config-out.toml")
	require.NoError(t, cfg.SaveTo(roundTripPath))
	cfg2, err := LoadFrom(roundTripPath)
	require.NoError(t, err)
	require.Contains(t, cfg2.MCP, "git")
	require.Contains(t, cfg2.MCP, "disabled-example")
	assert.Equal(t, gitEntry.Command, cfg2.MCP["git"].Command)
	require.NotNil(t, cfg2.MCP["disabled-example"].Enabled)
	assert.False(t, *cfg2.MCP["disabled-example"].Enabled)
}

func TestConfig_CustomProviderRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	keyless := false
	tools := true

	cfg := Default()
	cfg.Default.Provider = "localai"
	cfg.Default.Model = "coder-large"
	cfg.Providers["localai"] = ProviderConfig{
		Type:           "openai_compatible",
		BaseURL:        "http://localhost:8080/v1",
		DisplayName:    "LocalAI",
		BrandColor:     "#94A3B8",
		APIKeyEnv:      "LOCALAI_API_KEY",
		APIKeyRequired: &keyless,
		DefaultModel:   "coder-large",
		Headers:        map[string]string{"X-Workspace": "packetcode"},
		Models: []ProviderModelConfig{{
			ID:            "coder-large",
			DisplayName:   "Coder Large",
			ContextWindow: 32768,
			SupportsTools: &tools,
			InputPer1M:    0.25,
			OutputPer1M:   0.75,
		}},
	}

	require.NoError(t, cfg.SaveTo(path))
	loaded, err := LoadFrom(path)
	require.NoError(t, err)

	pc := loaded.Providers["localai"]
	require.True(t, pc.IsOpenAICompatible())
	assert.False(t, pc.RequiresAPIKey("localai"))
	assert.Equal(t, "http://localhost:8080/v1", pc.BaseURL)
	assert.Equal(t, "LOCALAI_API_KEY", pc.APIKeyEnv)
	assert.Equal(t, map[string]string{"X-Workspace": "packetcode"}, pc.Headers)
	require.Len(t, pc.Models, 1)
	assert.Equal(t, "coder-large", pc.Models[0].ID)
	require.NotNil(t, pc.Models[0].SupportsTools)
	assert.True(t, *pc.Models[0].SupportsTools)
}

// TestConfig_MCPMapInitialisedOnLoad confirms loading a config file
// with no [mcp] section still yields a non-nil MCP map.
func TestConfig_MCPMapInitialisedOnLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	contents := `
[default]
provider = "openai"
model = "gpt-4.1"
`
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	cfg, err := LoadFrom(path)
	require.NoError(t, err)
	require.NotNil(t, cfg.MCP)
	assert.Empty(t, cfg.MCP)
}

func TestEnsureDir_CreatesNested(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "a", "b", "c")
	require.NoError(t, EnsureDir(nested))

	info, err := os.Stat(nested)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}
