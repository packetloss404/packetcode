package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/doctor"
)

type doctorReport = doctor.Report
type doctorProviderSummary = doctor.ProviderSummary
type doctorCheck = doctor.Check

const (
	doctorOK   = doctor.OK
	doctorWarn = doctor.Warn
	doctorFail = doctor.Fail
	doctorSkip = doctor.Skip
)

func TestDoctorJSONOutputNoConfig(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q, stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	if report.SchemaVersion != 1 {
		t.Fatalf("schema_version = %d, want 1", report.SchemaVersion)
	}
	if report.Status != doctorWarn {
		t.Fatalf("status = %q, want warn", report.Status)
	}
	if report.EffectiveHome != filepath.Join(os.Getenv("USERPROFILE"), ".packetcode") {
		t.Fatalf("effective_home = %q", report.EffectiveHome)
	}
	if report.HomeSource != "default" {
		t.Fatalf("home_source = %q, want default", report.HomeSource)
	}
	if report.ProviderSummary != (doctorProviderSummary{}) {
		t.Fatalf("provider_summary = %+v, want empty", report.ProviderSummary)
	}
	assertDoctorCheck(t, report, "config.file", doctorWarn)
	assertDoctorCheck(t, report, "providers.none", doctorWarn)
	assertDoctorCheck(t, report, "mcp.none", doctorOK)
}

func TestDoctorReportsEffectiveHomeAndProviderSummary(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	override := filepath.Join(t.TempDir(), "packetcode-data")
	t.Setenv(config.HomeEnv, override)
	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "qwen3"
	cfg.Providers["ollama"] = config.ProviderConfig{
		Host:         "http://localhost:11434",
		DefaultModel: "qwen3",
	}
	cfg.Providers["openai"] = config.ProviderConfig{
		DefaultModel: "gpt-4.1",
	}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q, stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	if report.EffectiveHome != override || report.HomeSource != "environment" {
		t.Fatalf("home = %q (%s), want %q (environment)", report.EffectiveHome, report.HomeSource, override)
	}
	want := doctorProviderSummary{Configured: 2, Ready: 1, Warning: 1}
	if report.ProviderSummary != want {
		t.Fatalf("provider_summary = %+v, want %+v", report.ProviderSummary, want)
	}
}

func TestDoctorReportsDisabledOptionalIntegrationsWithoutProbing(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	disabled := false
	cfg := config.Default()
	cfg.PacketComputers.Enabled = &disabled
	cfg.Sugar.Enabled = &disabled
	cfg.ACP.Enabled = &disabled
	// The parent Sugar gate must win even if stale configuration asks for the
	// subordinate shadow runtime.
	// Genuinely off, matching this test's name. Conduit no longer inherits
	// Sugar's state, so leaving it true here would exercise an ENABLED gate
	// and assert it was skipped -- see the independence test below.
	cfg.Conduit.ShadowEnabled = false
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json", "--check", "integrations"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q, stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	packetComputers := assertDoctorCheck(t, report, "integrations.packet_computers", doctorSkip)
	if !strings.Contains(packetComputers.Detail, "registry") || !strings.Contains(packetComputers.Detail, "SSH") {
		t.Fatalf("Packet Computers disabled detail = %q", packetComputers.Detail)
	}
	sugar := assertDoctorCheck(t, report, "integrations.sugar", doctorSkip)
	if !strings.Contains(sugar.Detail, "login") || !strings.Contains(sugar.Detail, "Conduit") {
		t.Fatalf("Sugar disabled detail = %q", sugar.Detail)
	}
	acp := assertDoctorCheck(t, report, "integrations.acp", doctorSkip)
	if !strings.Contains(acp.Detail, "before protocol") || !strings.Contains(acp.Detail, "MCP") {
		t.Fatalf("ACP disabled detail = %q", acp.Detail)
	}
	shadow := assertDoctorCheck(t, report, "integrations.conduit_shadow", doctorSkip)
	if !strings.Contains(shadow.Detail, "no Conduit shadow runtime calls") {
		t.Fatalf("Conduit disabled detail = %q", shadow.Detail)
	}
}

// Conduit shadow reports its own state. It used to be forced to "skip"
// whenever Sugar was off, which described the configuration inaccurately: the
// user had asked for shadow, and only the live provider decides whether it
// acts.
func TestDoctorReportsConduitShadowIndependentlyOfSugar(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	disabled := false
	cfg.Sugar.Enabled = &disabled
	cfg.Conduit.ShadowEnabled = true
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	if code := runDoctorCommand([]string{"--json", "--check", "integrations"}, &stdout, &stderr); code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q", code, stderr.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v", err)
	}
	assertDoctorCheck(t, report, "integrations.sugar", doctorSkip)
	assertDoctorCheck(t, report, "integrations.conduit_shadow", doctorOK)
}

func TestDoctorReportsCompatibilityDefaultsAndConduitOptIn(t *testing.T) {
	r := doctorReport{}
	cfg := config.Default()
	doctor.AddIntegrationChecks(&r, cfg)
	assertDoctorCheck(t, r, "integrations.packet_computers", doctorOK)
	assertDoctorCheck(t, r, "integrations.sugar", doctorSkip)
	assertDoctorCheck(t, r, "integrations.acp", doctorOK)
	assertDoctorCheck(t, r, "integrations.conduit_shadow", doctorSkip)

	r = doctorReport{}
	enabled := true
	cfg.Sugar.Enabled = &enabled
	cfg.Conduit.ShadowEnabled = true
	doctor.AddIntegrationChecks(&r, cfg)
	assertDoctorCheck(t, r, "integrations.conduit_shadow", doctorOK)
}

func TestDoctorRejectsDisabledBuiltInSugarDefault(t *testing.T) {
	cfg := config.Default()
	disabled := false
	cfg.Sugar.Enabled = &disabled
	cfg.Default.Provider = "sugar"
	cfg.Default.Model = "sugar/conduit"
	cfg.Providers["sugar"] = config.ProviderConfig{APIKey: "stale", DefaultModel: "sugar/conduit"}

	report := doctorReport{}
	doctorBuilder().AddDefaultProviderChecks(&report, cfg)
	check := assertDoctorCheck(t, report, "config.default_provider", doctorFail)
	if !strings.Contains(check.Message, "disabled") {
		t.Fatalf("disabled default diagnostic = %#v", check)
	}
}

func TestDoctorAcceptsBuiltInSugarLoginBaseURLAndSkipsPreservedDisabledRecord(t *testing.T) {
	base := config.Default()
	base.Providers["sugar"] = config.ProviderConfig{
		APIKey: "token", DefaultModel: "sugar/conduit", BaseURL: "https://sugar.example/api/v1",
	}
	base.Default.Provider = "sugar"
	base.Default.Model = "sugar/conduit"

	report := doctorReport{}
	doctorBuilder().AddProviderChecks(&report, base)
	for _, check := range report.Checks {
		if check.ID == "providers.sugar.custom_fields" {
			t.Fatalf("normal built-in Sugar base_url was rejected: %#v", check)
		}
	}

	disabled := false
	base.Sugar.Enabled = &disabled
	report = doctorReport{}
	doctorBuilder().AddProviderChecks(&report, base)
	for _, check := range report.Checks {
		if strings.HasPrefix(check.ID, "providers.sugar") {
			t.Fatalf("preserved disabled built-in Sugar record should be inactive, got %#v", check)
		}
	}
}

func TestDoctorReportsExistingSugarAutoStateAsActive(t *testing.T) {
	r := doctorReport{}
	cfg := config.Default()
	cfg.Providers["sugar"] = config.ProviderConfig{APIKey: "existing", DefaultModel: "sugar/conduit"}
	doctor.AddIntegrationChecks(&r, cfg)
	check := assertDoctorCheck(t, r, "integrations.sugar", doctorOK)
	if check.Message != "Sugar active" || !strings.Contains(check.Detail, "existing Sugar configuration") {
		t.Fatalf("Sugar automatic state = %+v", check)
	}
}

func TestDoctorPlainOutputDoesNotLeakSecrets(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "gpt-4.1"
	cfg.Providers["openai"] = config.ProviderConfig{APIKey: "sk-secret-value", DefaultModel: "gpt-4.1"}
	cfg.Providers["ollama"] = config.ProviderConfig{Host: "http://user:host-secret@localhost:11434?token=query-secret", DefaultModel: "gpt-4.1"}
	cfg.MCP["secret"] = config.MCPServerConfig{
		Command: doctorTempExecutable(t),
		Args:    []string{"--token", "arg-secret-token", "--api-key=arg-secret-key"},
		Env:     map[string]string{"API_TOKEN": "top-secret-token"},
	}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand(nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q, stdout=%s", code, stderr.String(), stdout.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Packetcode Doctor") {
		t.Fatalf("plain output missing header:\n%s", out)
	}
	for _, secret := range []string{"sk-secret-value", "top-secret-token", "arg-secret-token", "arg-secret-key", "host-secret", "query-secret"} {
		if strings.Contains(out, secret) {
			t.Fatalf("doctor leaked secret %q:\n%s", secret, out)
		}
	}
	for _, want := range []string{"--token [REDACTED]", "--api-key=[REDACTED]", "user:%5BREDACTED%5D@localhost", "token=%5BREDACTED%5D"} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor output missing redaction marker %q:\n%s", want, out)
		}
	}
}

func TestDoctorProtectsMalformedURLsAndInlineCredentials(t *testing.T) {
	defer isolateDoctorEnv(t)()
	cfg := config.Default()
	cfg.Default.Provider, cfg.Default.Model = "example", "fake-model"
	cfg.Providers["example"] = config.ProviderConfig{
		Type: "openai_compatible", APIKeyRequired: new(false),
		BaseURL: "https://user:private-password@example.invalid:bad/v1?token=private-query",
	}
	cfg.Providers["ollama"] = config.ProviderConfig{Host: "http://user:private-host@localhost:bad"}
	cfg.MCP["fixture"] = config.MCPServerConfig{
		Command: doctorTempExecutable(t),
		Args: []string{"--header", "Authorization: Bearer private-header",
			"--url=https://private-user:private-url@example.invalid/api?token=private-token", "--verbose"},
	}
	requireSaveConfig(t, cfg)
	for _, args := range [][]string{nil, {"--json"}} {
		var out, stderr bytes.Buffer
		if code := runDoctorCommand(args, &out, &stderr); code != 1 {
			t.Fatalf("invalid URL exit = %d, want 1", code)
		}
		if strings.Contains(out.String()+stderr.String(), "private-") {
			t.Fatal("doctor exposed credential material")
		}
		for _, want := range []string{"base_url is invalid", "--header [REDACTED] [REDACTED] --verbose"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("missing diagnostic %q", want)
			}
		}
	}
}

func TestDoctorDispatchSubcommand(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	var stdout, stderr bytes.Buffer
	code, ok := dispatchSubcommand([]string{"doctor", "--json", "--check", "version"}, &stdout, &stderr)
	if !ok {
		t.Fatal("doctor subcommand was not dispatched")
	}
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	if !strings.Contains(stdout.String(), `"id": "version.binary"`) {
		t.Fatalf("doctor dispatch did not run doctor command:\n%s", stdout.String())
	}

	if _, ok := dispatchSubcommand([]string{"unknown"}, &stdout, &stderr); ok {
		t.Fatal("unknown subcommand should not dispatch")
	}
}

func TestDoctorConfigParseErrorIsActionable(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	dir, err := config.HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[default\nprovider = "), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor exit = %d, want 1; stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	check := assertDoctorCheck(t, report, "config.file", doctorFail)
	if !strings.Contains(check.Detail, "config.toml") || check.Fix == "" {
		t.Fatalf("parse error is not actionable: %+v", check)
	}
}

func TestDoctorMissingDefaultProviderKeyFails(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "openai"
	cfg.Default.Model = "gpt-4.1"
	cfg.Providers["openai"] = config.ProviderConfig{DefaultModel: "gpt-4.1"}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor exit = %d, want 1; stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	check := assertDoctorCheck(t, report, "config.default_provider", doctorFail)
	if !strings.Contains(check.Fix, "PACKETCODE_OPENAI_API_KEY") {
		t.Fatalf("missing key fix not useful: %+v", check)
	}
}

func TestDoctorOllamaNeedsNoAPIKey(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "qwen2.5-coder:14b"
	cfg.Providers["ollama"] = config.ProviderConfig{DefaultModel: "qwen2.5-coder:14b"}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	assertDoctorCheck(t, report, "config.default_provider", doctorOK)
	assertDoctorCheck(t, report, "providers.ollama", doctorOK)
}

func TestDoctorOllamaWithoutDefaultExplainsInteractiveLookup(t *testing.T) {
	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	report := doctorReport{}
	doctorBuilder().AddDefaultProviderChecks(&report, cfg)
	check := assertDoctorCheck(t, report, "config.default_model", doctorWarn)
	if !strings.Contains(check.Fix, "--model") {
		t.Fatal("headless model advice missing")
	}
}

func TestDoctorOptionalCustomCredentialReportsActualSource(t *testing.T) {
	cfg := config.Default()
	const name = "PACKETCODE_OPTIONAL_DEMO_KEY"
	cfg.Providers["demo"] = config.ProviderConfig{Type: "openai_compatible", APIKeyEnv: name, APIKeyRequired: new(false)}
	t.Setenv(name, "synthetic")
	if source, ok := doctorBuilder().ProviderCredentialSource(cfg, "demo"); !ok || source != "env:"+name {
		t.Fatal("optional key source was not reported")
	}
	t.Setenv(name, "")
	if source, ok := doctorBuilder().ProviderCredentialSource(cfg, "demo"); !ok || source != "keyless" {
		t.Fatal("provider should now be keyless")
	}
}

func TestDoctorCustomProviderAccepted(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "localai"
	cfg.Default.Model = "local-model"
	keyless := false
	cfg.Providers["localai"] = config.ProviderConfig{
		Type:           "openai_compatible",
		BaseURL:        "http://localhost:8080/v1",
		DefaultModel:   "local-model",
		APIKeyRequired: &keyless,
	}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	assertDoctorCheck(t, report, "config.default_provider", doctorOK)
	check := assertDoctorCheck(t, report, "providers.localai", doctorOK)
	if !strings.Contains(check.Detail, "keyless") || !strings.Contains(check.Detail, "http://localhost:8080/v1") {
		t.Fatalf("custom provider detail not useful: %+v", check)
	}
}

func TestDoctorAcceptsCustomSugarOnlyWhenBuiltinIsExplicitlyDisabled(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	disabled := false
	keyless := false
	cfg := config.Default()
	cfg.Sugar.Enabled = &disabled
	cfg.Default.Provider = "sugar"
	cfg.Default.Model = "custom-model"
	cfg.Providers["sugar"] = config.ProviderConfig{
		Type: "openai_compatible", BaseURL: "http://localhost:8080/v1",
		DefaultModel: "custom-model", APIKeyRequired: &keyless,
	}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	assertDoctorCheck(t, report, "config.default_provider", doctorOK)
	check := assertDoctorCheck(t, report, "providers.sugar", doctorOK)
	if !strings.Contains(check.Message, "custom provider") || !strings.Contains(check.Detail, "keyless") {
		t.Fatalf("custom Sugar check = %+v", check)
	}
	for _, check := range report.Checks {
		if check.ID == "providers.sugar.custom_fields" {
			t.Fatalf("custom Sugar incorrectly treated as built-in: %+v", check)
		}
	}
}

func TestDoctorCustomProviderInvalidBaseURLFails(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "localai"
	cfg.Default.Model = "local-model"
	cfg.Providers["localai"] = config.ProviderConfig{
		Type:         "openai_compatible",
		BaseURL:      "localhost:8080/v1",
		DefaultModel: "local-model",
	}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor exit = %d, want 1; stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	assertDoctorCheck(t, report, "config.default_provider", doctorFail)
}

func TestDoctorBuiltInProviderRejectsCustomFields(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	keyless := false
	cfg := config.Default()
	cfg.Default.Provider = "openai"
	cfg.Default.Model = "gpt-4.1"
	cfg.Providers["openai"] = config.ProviderConfig{
		APIKey:         "sk-test",
		DefaultModel:   "gpt-4.1",
		Type:           "openai_compatible",
		BaseURL:        "http://localhost:8080/v1",
		APIKeyRequired: &keyless,
	}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor exit = %d, want 1; stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	check := assertDoctorCheck(t, report, "providers.openai.custom_fields", doctorFail)
	if !strings.Contains(check.Detail, "type") || !strings.Contains(check.Detail, "base_url") || !strings.Contains(check.Detail, "api_key_required") {
		t.Fatalf("custom field detail not useful: %+v", check)
	}
}

func TestDoctorMCPStaticChecks(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cmdPath := doctorTempExecutable(t)
	disabled := false
	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "model"
	cfg.MCP["ok"] = config.MCPServerConfig{Command: cmdPath, Env: map[string]string{"TOKEN": "secret"}, EnvFrom: []string{"GITHUB_TOKEN"}}
	cfg.MCP["disabled"] = config.MCPServerConfig{Command: "missing-disabled-command", Enabled: &disabled}
	cfg.MCP["missing"] = config.MCPServerConfig{Command: "missing-packetcode-doctor-command"}
	cfg.MCP["bad.name"] = config.MCPServerConfig{Command: cmdPath}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor exit = %d, want 1; stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	ok := assertDoctorCheck(t, report, "mcp.ok", doctorOK)
	if strings.Contains(ok.Detail, "secret") || !strings.Contains(ok.Detail, "auth:env:TOKEN") || !strings.Contains(ok.Detail, "from:GITHUB_TOKEN") {
		t.Fatalf("MCP auth summary leaked or omitted env key: %+v", ok)
	}
	assertDoctorCheck(t, report, "mcp.disabled", doctorSkip)
	assertDoctorCheck(t, report, "mcp.missing.command", doctorFail)
	assertDoctorCheck(t, report, "mcp.bad.name.name", doctorFail)
}

func TestDoctorMCPEnvFromMissingWarnsWithoutLeaking(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cmdPath := doctorTempExecutable(t)
	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "model"
	cfg.MCP["github"] = config.MCPServerConfig{Command: cmdPath, EnvFrom: []string{"MISSING_PACKETCODE_DOCTOR_ENV_FROM"}}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json", "--check", "mcp"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	warn := assertDoctorCheck(t, report, "mcp.github.env_from", doctorWarn)
	if !strings.Contains(warn.Detail, "MISSING_PACKETCODE_DOCTOR_ENV_FROM") {
		t.Fatalf("missing env_from detail not useful: %+v", warn)
	}
	ok := assertDoctorCheck(t, report, "mcp.github", doctorOK)
	if !strings.Contains(ok.Detail, "from:MISSING_PACKETCODE_DOCTOR_ENV_FROM:missing") {
		t.Fatalf("MCP detail should mark missing env_from: %+v", ok)
	}
}

func TestDoctorDistinguishesInteractiveDefault(t *testing.T) {
	var report doctorReport
	doctor.AddPermissionChecks(&report, config.Default())
	detail := assertDoctorCheck(t, report, "permissions.profile", doctorOK).Detail
	if !strings.Contains(detail, "local TUI profile: auto") || !strings.Contains(detail, "run, ACP and SSH profile: ask") {
		t.Fatalf("unexpected permission defaults: %s", detail)
	}
}

func TestConflictingInteractivePermissionsFailBeforeSetup(t *testing.T) {
	err := run("", "", "", false, true, "ask", "", terminalOptions{inPlace: true})
	if err == nil || !strings.Contains(err.Error(), "--trust or --permission-mode") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDoctorPermissionPolicyChecks(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "model"
	cfg.Permissions.Profile = "edit"
	cfg.Permissions.Rules = []config.PermissionRule{{Tool: "execute_command", Action: "deny"}}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json", "--check", "permissions"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	check := assertDoctorCheck(t, report, "permissions.profile", doctorOK)
	if !strings.Contains(check.Detail, "profile: accept_edits") || !strings.Contains(check.Detail, "rule: execute_command -> deny") {
		t.Fatalf("permission detail missing policy summary: %+v", check)
	}
}

func TestDoctorPermissionPolicyInvalidConfigFails(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	cfg := config.Default()
	cfg.Default.Provider = "ollama"
	cfg.Default.Model = "model"
	cfg.Permissions.Profile = "nope"
	cfg.Permissions.Rules = []config.PermissionRule{{Tool: "write_file", Action: "maybe"}}
	requireSaveConfig(t, cfg)

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--json", "--check", "permissions"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("doctor exit = %d, want 1; stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	check := assertDoctorCheck(t, report, "permissions.config", doctorFail)
	if !strings.Contains(check.Detail, "unknown permission") {
		t.Fatalf("permission failure not actionable: %+v", check)
	}
}

func TestDoctorCheckFilterLimitsSections(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--check", "config", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit = %d, stderr=%q stdout=%s", code, stderr.String(), stdout.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, stdout.String())
	}
	if len(report.Checks) == 0 {
		t.Fatal("expected filtered checks")
	}
	for _, check := range report.Checks {
		if check.Section != "config" {
			t.Fatalf("filtered report included non-config check: %+v", check)
		}
	}
}

func TestDoctorCheckFilterRejectsUnknown(t *testing.T) {
	restore := isolateDoctorEnv(t)
	defer restore()

	var stdout, stderr bytes.Buffer
	code := runDoctorCommand([]string{"--check", "network"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("doctor exit = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), `unknown doctor check "network"`) {
		t.Fatalf("stderr missing unknown check error: %s", stderr.String())
	}
}

func TestDoctorJobRecordChecks(t *testing.T) {
	readable := `{"format_version":1,"id":"job_ok","state":"completed"}`
	future := `{"format_version":99,"id":"job_future","state":"completed"}`
	unknownState := `{"format_version":1,"id":"job_weird","state":"teleported"}`

	cases := []struct {
		name       string
		files      map[string]string
		wantStatus string
		wantDetail []string
		denyDetail []string
	}{
		{
			name:       "empty jobs dir is ok",
			wantStatus: doctorOK,
			wantDetail: []string{"0 record(s) in "},
		},
		{
			name: "readable records are counted and non-records ignored",
			files: map[string]string{
				"job_a.json":        readable,
				"job_b.json":        readable,
				"notes.txt":         "not a job record",
				".job.tmp.json.tmp": readable,
				".job.x.json":       readable,
			},
			wantStatus: doctorOK,
			wantDetail: []string{"2 record(s) in "},
		},
		{
			name: "record from a newer build warns without hiding the readable ones",
			files: map[string]string{
				"job_a.json":      readable,
				"job_future.json": future,
			},
			wantStatus: doctorWarn,
			wantDetail: []string{
				"1 job record(s) not loaded by this build",
				"files left in place",
				"1 readable",
				"job_future.json",
				// The wording is the compatibility contract's, shared by every
				// format -- see internal/compat.TooNew. Asserted here because
				// this message is the policy's entire user-facing surface.
				"job format version 99 is newer than this build supports (1)",
				"Upgrade packetcode, or move the file aside",
			},
			denyDetail: []string{"more not listed"},
		},
		{
			name: "unrecognised state is reported as unreadable",
			files: map[string]string{
				"job_weird.json": unknownState,
			},
			wantStatus: doctorWarn,
			wantDetail: []string{
				"1 job record(s) not loaded by this build",
				"job_weird.json",
				`unrecognised job state "teleported"`,
			},
		},
		{
			name: "listing is bounded and the remainder is counted",
			files: map[string]string{
				"job_1.json": future,
				"job_2.json": future,
				"job_3.json": future,
				"job_4.json": future,
				"job_5.json": future,
				"job_6.json": "{not json at all",
			},
			wantStatus: doctorWarn,
			wantDetail: []string{
				"6 job record(s) not loaded by this build",
				"0 readable",
				"... and 3 more not listed",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restore := isolateDoctorEnv(t)
			defer restore()

			jobsDir, err := config.JobsDir()
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(jobsDir, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			var stdout, stderr bytes.Buffer
			code := runDoctorCommand([]string{"--json", "--check", "state.jobs.records"}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("doctor exit = %d, stderr=%q", code, stderr.String())
			}
			var report doctorReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatalf("doctor json: %v\n%s", err, stdout.String())
			}
			check := assertDoctorCheck(t, report, "state.jobs.records", tc.wantStatus)
			for _, want := range tc.wantDetail {
				if !strings.Contains(check.Message+" "+check.Detail, want) {
					t.Fatalf("check missing %q; message=%q detail=%q", want, check.Message, check.Detail)
				}
			}
			for _, deny := range tc.denyDetail {
				if strings.Contains(check.Detail, deny) {
					t.Fatalf("check unexpectedly contains %q; detail=%q", deny, check.Detail)
				}
			}
			if tc.wantStatus == doctorWarn && check.Fix == "" {
				t.Fatalf("warning check has no fix hint: %+v", check)
			}

			// Doctor diagnoses; it must not reconcile. Every file it read is
			// still on disk, byte-identical.
			for name, body := range tc.files {
				got, err := os.ReadFile(filepath.Join(jobsDir, name))
				if err != nil {
					t.Fatalf("doctor removed %s: %v", name, err)
				}
				if string(got) != body {
					t.Fatalf("doctor rewrote %s:\n got %s\nwant %s", name, got, body)
				}
			}
		})
	}
}

func isolateDoctorEnv(t *testing.T) func() {
	t.Helper()
	home := t.TempDir()
	work := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(config.HomeEnv, "")
	t.Setenv("PACKETCODE_OPENAI_API_KEY", "")
	t.Setenv("PACKETCODE_ANTHROPIC_API_KEY", "")
	t.Setenv("PACKETCODE_GEMINI_API_KEY", "")
	t.Setenv("PACKETCODE_MINIMAX_API_KEY", "")
	t.Setenv("PACKETCODE_OPENROUTER_API_KEY", "")
	t.Setenv("PACKETCODE_OLLAMA_HOST", "")
	// Vendor env vars matter as much as the PACKETCODE_ ones, and are easier
	// to miss because they are not ours. Both of these OUTRANK config rather
	// than merely supplementing it: ollamaHost checks OLLAMA_HOST before
	// cfg.Providers, and codexauth.DefaultPath prefers CODEX_HOME over
	// ~/.codex. A developer with either set in their shell would therefore
	// silently override the config a test plants, and the test would assert
	// against their machine instead of its own fixture. Setting HOME to a
	// temp dir does not help, because neither value is derived from HOME.
	t.Setenv("OLLAMA_HOST", "")
	t.Setenv("CODEX_HOME", "")
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Chdir(oldwd); err != nil {
			t.Fatal(err)
		}
	}
}

func requireSaveConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	path, err := config.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SaveTo(path); err != nil {
		t.Fatal(err)
	}
}

func assertDoctorCheck(t *testing.T, report doctorReport, id, status string) doctorCheck {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id {
			if check.Status != status {
				t.Fatalf("%s status = %q, want %q; check=%+v", id, check.Status, status, check)
			}
			return check
		}
	}
	t.Fatalf("missing doctor check %q in %#v", id, report.Checks)
	return doctorCheck{}
}

func doctorTempExecutable(t *testing.T) string {
	t.Helper()
	name := "doctor-exec"
	content := "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		name = "doctor-exec.bat"
		content = "@echo off\r\nexit /b 0\r\n"
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
