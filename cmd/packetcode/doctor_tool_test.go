package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
)

func TestDoctorToolRedactsLoadedSettingsAndNeverProbes(t *testing.T) {
	defer isolateDoctorEnv(t)()
	const secret = "private-sentinel"
	for _, slug := range provider.DisplayOrder() {
		t.Setenv(config.DefaultProviderAPIKeyEnvName(slug), "")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	home := filepath.Join(t.TempDir(), secret)
	t.Setenv(config.HomeEnv, home)
	t.Setenv("PRIVATE_API_KEY", secret)
	cfg := config.Default()
	cfg.Default = config.DefaultConfig{Provider: secret, Model: secret}
	cfg.Providers = map[string]config.ProviderConfig{
		secret:   {Type: "openai_compatible", APIKeyEnv: "PRIVATE_API_KEY", BaseURL: srv.URL + "/" + secret},
		"openai": {APIKey: secret},
	}
	cfg.MCP = map[string]config.MCPServerConfig{
		secret:   {Command: secret, Args: []string{secret}, EnvFrom: []string{"UNSET_" + secret}},
		"unsafe": {HTTP: map[string]any{"url": srv.URL + "/" + secret}},
	}
	cfg.StatusLine.Command = secret
	cfg.Hooks.PreToolUse = []config.HookConfig{{Command: secret}}
	cfg.Permissions.Rules = []config.PermissionRule{{Tool: secret, Action: "deny", Reason: secret}}
	before, err := json.Marshal(cfg)
	require.NoError(t, err)
	b := doctorBuilder()
	b.CodexAuthPath = func(*config.Config) string { t.Fatal("unexpected login file probe"); return "" }
	b.ConfigProblems = func(*config.Config) []string { t.Fatal("unexpected account catalog probe"); return nil }
	tool := b.NewTool(cfg)
	result, err := tool.Execute(t.Context(), json.RawMessage("{}"))
	require.NoError(t, err)
	require.False(t, result.IsError)
	summary := result.Metadata["summary"].(string)
	require.Contains(t, summary, "fail mcp.config")
	require.Contains(t, summary, "warn config.validation")
	for _, v := range []string{secret, srv.URL, "PRIVATE_API_KEY", "UNSET_", home} {
		require.NotContains(t, result.Content+summary+tool.Description()+string(tool.Schema()), v)
	}
	var report doctorReport
	require.NoError(t, json.Unmarshal([]byte(result.Content), &report))
	require.Equal(t, 1, report.SchemaVersion)
	require.Equal(t, doctorFail, report.Status)
	require.Equal(t, 2, report.ProviderSummary.Ready)
	assertDoctorCheck(t, report, "config.validation", doctorWarn)
	assertDoctorCheck(t, report, "config.default_provider", doctorOK)
	assertDoctorCheck(t, report, "mcp.config", doctorFail)
	assertDoctorCheck(t, report, "permissions.profile", doctorOK)
	require.Contains(t, result.Content, "startup_configuration")
	require.Zero(t, calls.Load())
	require.NoDirExists(t, home)
	after, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.JSONEq(t, string(before), string(after))
}

func TestDoctorToolSharesOfflineProviderWarnings(t *testing.T) {
	defer isolateDoctorEnv(t)()
	b := doctorBuilder()
	b.ConfigProblems = func(*config.Config) []string { t.Fatal("unexpected CLI validation"); return nil }
	b.CodexAuthPath = func(*config.Config) string { t.Fatal("unexpected login file probe"); return "" }
	for _, tc := range []struct {
		slug     string
		settings config.ProviderConfig
		want     string
	}{
		{"anthropic", config.ProviderConfig{MaxTokens: -1}, doctorWarn},
		{"subq", config.ProviderConfig{ReasoningEffort: "unsupported-effort"}, doctorWarn},
		{"subq", config.ProviderConfig{ReasoningEffort: "high"}, doctorOK},
		{"codex", config.ProviderConfig{ReasoningEffort: "requires-account-catalog"}, doctorOK},
	} {
		cfg := config.Default()
		cfg.Default.Provider, cfg.Default.Model = "ollama", "fixture-model"
		cfg.Providers[tc.slug] = tc.settings
		before, err := json.Marshal(cfg)
		require.NoError(t, err)
		result, err := b.NewTool(cfg).Execute(t.Context(), json.RawMessage(`{"check":"config"}`))
		require.NoError(t, err)
		require.False(t, result.IsError)
		var report doctorReport
		require.NoError(t, json.Unmarshal([]byte(result.Content), &report))
		assertDoctorCheck(t, report, "config.validation", tc.want)
		require.NotContains(t, result.Content, "unsupported-effort")
		after, err := json.Marshal(cfg)
		require.NoError(t, err)
		require.JSONEq(t, string(before), string(after))
	}
}

func TestDoctorToolForegroundRuntimeAndPolicy(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg, opts := testRuntimeConfig(t)
	rt, err := buildPacketRuntime(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, rt.Close()) })
	tool, ok := rt.Tools.Get("doctor")
	require.True(t, ok)
	require.False(t, tool.RequiresApproval())
	require.True(t, json.Valid(tool.Schema()))
	req := permissions.Request{ToolName: tool.Name()}
	readOnly := permissions.Must(config.PermissionConfig{Profile: "read_only"})
	require.Equal(t, permissions.DecisionAllow, readOnly.Decide(req).Decision)
	require.Equal(t, permissions.DecisionDeny, readOnly.WithRule("doctor", permissions.DecisionDeny).Decide(req).Decision)
	require.Equal(t, "doctor", progressToolName(tool.Name()))

	// Slashes can change settings after boot. The tool must retain neither
	// a mutable config reference nor a path that can be used to reload it.
	path, err := config.ConfigPath()
	require.NoError(t, err)
	const sentinel = "on-disk-configuration-must-remain-unchanged"
	require.NoError(t, os.WriteFile(path, []byte(sentinel), 0o600))
	cfg.Default.Provider = "unknown-after-boot"
	output, err := tool.Execute(t.Context(), json.RawMessage(`{"check":"config"}`))
	require.NoError(t, err)
	require.False(t, output.IsError)
	require.NotContains(t, output.Content, "provider_summary")
	var report doctorReport
	require.NoError(t, json.Unmarshal([]byte(output.Content), &report))
	assertDoctorCheck(t, report, "config.default_provider", doctorOK)
	for _, c := range report.Checks {
		require.Equal(t, "config", c.Section)
	}
	result, err := tool.Execute(t.Context(), json.RawMessage(`{"fix":true}`))
	require.NoError(t, err)
	require.True(t, result.IsError)
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, sentinel, string(body))
	require.Equal(t, "unknown-after-boot", cfg.Default.Provider)
}
