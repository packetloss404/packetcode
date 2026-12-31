// Package doctor implements PacketCode diagnostics. Only the standalone
// CLI should run host probes or publish the detailed report.
package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/jobs"
	"github.com/packetcode/packetcode/internal/mcp"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/sandbox"
)

type Report struct {
	SchemaVersion   int             `json:"schema_version"`
	Status          string          `json:"status"`
	Version         string          `json:"version"`
	Commit          string          `json:"commit"`
	Platform        string          `json:"platform"`
	CWD             string          `json:"cwd"`
	EffectiveHome   string          `json:"effective_home,omitempty"`
	HomeSource      string          `json:"home_source,omitempty"`
	ProviderSummary ProviderSummary `json:"provider_summary"`
	Checks          []Check         `json:"checks"`
}

type ProviderSummary struct {
	Configured int `json:"configured"`
	Ready      int `json:"ready"`
	Warning    int `json:"warning"`
	Failed     int `json:"failed"`
}

type Check struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
	Fix     string `json:"fix,omitempty"`
	Docs    string `json:"docs,omitempty"`
}

const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
	Skip = "skip"
)

// Builder uses the same configuration and provider decisions as the host.
// The CLI supplies these at composition time. The model tool receives only
// a fixed, sanitized projection of checks on already-loaded configuration.
type Builder struct {
	ConfigProblems          func(*config.Config) []string
	OfflineProviderProblems func(*config.Config) []string
	DefaultModel            func(*config.Config, string) string
	ModelOverrides          func(string, []config.ProviderModelConfig) ([]provider.ModelOverride, []string)
	UsesCustomProvider      func(*config.Config, string) bool
	CodexAuthPath           func(*config.Config) string
	OllamaHost              func(*config.Config) string
	HTTPServer              func(string, config.MCPServerConfig) mcp.ServerConfig
	MCPTimeoutSec           int
	configOnly              bool
}

func Filter(report Report, filters []string) (Report, error) {
	if len(filters) == 0 {
		return report, nil
	}
	seenFilters := map[string]bool{}
	for _, filter := range filters {
		seenFilters[filter] = false
	}
	out := report
	out.Checks = nil
	seenChecks := map[string]bool{}
	for _, check := range report.Checks {
		for filter := range seenFilters {
			if matchesFilter(check, filter) {
				seenFilters[filter] = true
				if !seenChecks[check.ID] {
					out.Checks = append(out.Checks, check)
					seenChecks[check.ID] = true
				}
			}
		}
	}
	for filter, ok := range seenFilters {
		if !ok {
			return Report{}, fmt.Errorf("unknown doctor check %q", filter)
		}
	}
	out.Status = overallStatus(out.Checks)
	out.ProviderSummary = summarizeProviders(out.Checks)
	return out, nil
}

func matchesFilter(check Check, filter string) bool {
	return check.Section == filter || check.ID == filter || strings.HasPrefix(check.ID, filter+".")
}

// Build runs all CLI checks, including write probes and subprocesses.
func (b Builder) Build(version, commit string) Report {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	r := Report{
		SchemaVersion: 1,
		Status:        OK,
		Version:       version,
		Commit:        commit,
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		CWD:           cwd,
	}

	r.add("version.binary", "version", OK, "packetcode "+version+" ("+commit+")", "go "+runtime.Version(), "", "")

	home, homeErr := config.HomeDir()
	if homeErr != nil {
		r.add("config.home", "config", Fail, "cannot resolve packetcode home", homeErr.Error(), "", "docs/configuration.md")
	} else {
		r.EffectiveHome = home
		r.HomeSource = config.HomeSource()
		status, detail := writableDirStatus(home)
		r.add("config.home", "config", status, "packetcode home is writable", detail, "Fix filesystem permissions for "+home, "docs/configuration.md")
	}

	cfgPath, cfgPathErr := config.ConfigPath()
	var cfg *config.Config
	if cfgPathErr != nil {
		r.add("config.file", "config", Fail, "cannot resolve config path", cfgPathErr.Error(), "", "docs/configuration.md")
		cfg = config.Default()
	} else {
		loaded, loadErr := config.LoadFrom(cfgPath)
		switch {
		case loadErr != nil:
			r.add("config.file", "config", Fail, "config file is not readable TOML", cfgPath+": "+loadErr.Error(), "Fix or move "+cfgPath, "docs/configuration.md")
			cfg = config.Default()
		case fileExists(cfgPath):
			r.add("config.file", "config", OK, "config file loaded", cfgPath, "", "docs/configuration.md")
			cfg = loaded
		default:
			r.add("config.file", "config", Warn, "config file not found", cfgPath+" will be created by first-run setup", "Run packetcode to start setup", "docs/getting-started.md")
			cfg = loaded
		}
	}

	AddConfigCompatCheck(&r, cfg)
	addConfigValidationCheck(&r, b.ConfigProblems(cfg))
	b.AddProviderChecks(&r, cfg)
	addStateDirCheck(&r, "state.sessions", "sessions dir", config.SessionsDir)
	addStateDirCheck(&r, "state.backups", "backups dir", config.BackupsDir)
	addStateDirCheck(&r, "state.jobs", "jobs dir", config.JobsDir)
	addJobRecordCheck(&r, config.JobsDir)
	addStateDirCheck(&r, "state.worktrees", "worktrees dir", config.WorktreesDir)
	addStateDirCheck(&r, "state.commands", "commands dir", config.UserCommandsDir)
	addPathCheck(&r, "state.cost_tally", "cost tally path", config.CostTallyPath)
	addPathCheck(&r, "state.theme", "theme path", config.ThemePath)
	addGitChecks(&r, cwd)
	addExecutableChecks(&r, cfg)
	b.AddMCPChecks(&r, cfg, cwd)
	AddPermissionChecks(&r, cfg)
	AddSandboxCheck(&r, cfg, cwd)
	addAutomationChecks(&r, cfg)
	AddIntegrationChecks(&r, cfg)
	r.Status = overallStatus(r.Checks)
	r.ProviderSummary = summarizeProviders(r.Checks)
	return r
}

func AddIntegrationChecks(r *Report, cfg *config.Config) {
	if cfg == nil {
		r.add("integrations.config", "integrations", Fail, "feature gate config unavailable", "", "Fix config.toml", "docs/configuration.md")
		return
	}
	if cfg.PacketComputers.IsEnabled() {
		r.add("integrations.packet_computers", "integrations", OK, "Packet Computers enabled", "remote placement is available only when explicitly selected", "", "docs/feature-packet-computers.md")
	} else {
		r.add("integrations.packet_computers", "integrations", Skip, "Packet Computers disabled", "computer registry, SSH, and remote placement stay inactive", "", "docs/feature-packet-computers.md")
	}
	if cfg.SugarIsEnabled() {
		detail := "active from existing Sugar configuration or an explicit enable"
		r.add("integrations.sugar", "integrations", OK, "Sugar active", detail, "", "docs/sugar-provider.md")
	} else {
		message := "Sugar auto-inactive"
		detail := "fresh non-Sugar installs do no login, provider, cache metadata, or Conduit work"
		if cfg.SugarExplicitlyDisabled() {
			message = "Sugar disabled"
			detail = "explicitly disabled; login, provider registration, cache metadata, and Conduit runtime stay inactive"
		}
		r.add("integrations.sugar", "integrations", Skip, message, detail, "", "docs/sugar-provider.md")
	}
	if cfg.ACP.IsEnabled() {
		r.add("integrations.acp", "integrations", OK, "ACP enabled", "the local stdio server starts only when packetcode acp is invoked", "", "docs/configuration.md")
	} else {
		r.add("integrations.acp", "integrations", Skip, "ACP disabled", "packetcode acp exits before protocol, session, provider, or MCP initialization", "", "docs/configuration.md")
	}
	if cfg.ConduitIsEnabled() {
		r.add("integrations.conduit_shadow", "integrations", OK, "Conduit shadow enabled", "decision-only runtime calls apply to selected sugar/conduit turns", "", "docs/cache-affinity.md")
	} else {
		detail := "no Conduit shadow runtime calls are made"
		if cfg.SugarExplicitlyDisabled() {
			detail += "; Sugar is disabled"
		} else if !cfg.SugarIsEnabled() {
			detail += "; Sugar is auto-inactive"
		}
		r.add("integrations.conduit_shadow", "integrations", Skip, "Conduit shadow disabled", detail, "", "docs/cache-affinity.md")
	}
}

func (r *Report) add(id, section, status, message, detail, fix, docs string) {
	if status == OK {
		fix = ""
	}
	r.Checks = append(r.Checks, Check{
		ID:      id,
		Section: section,
		Status:  status,
		Message: message,
		Detail:  detail,
		Fix:     fix,
		Docs:    docs,
	})
}

func overallStatus(checks []Check) string {
	status := OK
	for _, c := range checks {
		status = combineStatus(status, c.Status)
	}
	return status
}

func combineStatus(current, next string) string {
	if current == Fail || next == Fail {
		return Fail
	}
	if current == Warn || next == Warn {
		return Warn
	}
	return OK
}

// AddConfigCompatCheck reports settings this build did not understand.
//
// Here as well as at startup, because doctor is the command people run when
// something is not working and the TUI banner has already scrolled away -- and
// "the option I set does nothing" is exactly the complaint that brings someone
// here. Wiring this into run() alone would leave doctor confidently reporting
// the config file as fine while a setting in it was being ignored.
func AddConfigCompatCheck(r *Report, cfg *config.Config) {
	problems := cfg.CompatProblems()
	if len(problems) == 0 {
		r.add("config.compatibility", "config", OK,
			"every config setting is understood by this build", "", "", "docs/compatibility.md")
		return
	}
	r.add("config.compatibility", "config", Warn,
		fmt.Sprintf("%d config setting(s) ignored by this build", len(problems)),
		strings.Join(problems, "; "),
		"Upgrade packetcode, or remove the setting", "docs/compatibility.md")
}

// addConfigValidationCheck is the same list the TUI, run, and acp print at
// startup, so doctor and the running program cannot disagree about which
// settings are inert. Warn, not fail: every item here is one the program
// starts in spite of.
func addConfigValidationCheck(r *Report, problems []string) {
	if len(problems) == 0 {
		r.add("config.validation", "config", OK,
			"config settings validate", "", "", "docs/configuration.md")
		return
	}
	r.add("config.validation", "config", Warn,
		fmt.Sprintf("%d config setting(s) will fail or do nothing", len(problems)),
		strings.Join(problems, "; "),
		"Correct the named settings in "+doctorConfigPath()+" or set the named environment variables", "docs/configuration.md")
}

func addStateDirCheck(r *Report, id, message string, fn func() (string, error)) {
	dir, err := fn()
	if err != nil {
		r.add(id, "state", Fail, message+" unavailable", err.Error(), "", "docs/configuration.md")
		return
	}
	status, detail := writableDirStatus(dir)
	r.add(id, "state", status, message+" writable", detail, "Fix filesystem permissions for "+dir, "docs/configuration.md")
}

// unreadableJobRecordListLimit bounds how many unreadable records the
// doctor detail names individually, matching the startup warning. A jobs
// dir full of records this build cannot decode must not bury the rest of
// the report.
const unreadableJobRecordListLimit = 3

// addJobRecordCheck reports job records this build cannot decode. It reads
// the jobs dir without writing to it — doctor diagnoses, it never
// reconciles — so a record named here is still on disk and still readable
// by a build that understands it.
func addJobRecordCheck(r *Report, fn func() (string, error)) {
	dir, err := fn()
	if err != nil {
		r.add("state.jobs.records", "state", Fail, "job records unavailable", err.Error(), "", "docs/configuration.md")
		return
	}
	readable, unreadable, err := jobs.InspectRecords(dir)
	if err != nil {
		r.add("state.jobs.records", "state", Fail, "job records unreadable", err.Error(), "Fix filesystem permissions for "+dir, "docs/feature-background-agents.md")
		return
	}
	if len(unreadable) == 0 {
		r.add("state.jobs.records", "state", OK, "job records readable", fmt.Sprintf("%d record(s) in %s", readable, dir), "", "docs/feature-background-agents.md")
		return
	}
	r.add(
		"state.jobs.records",
		"state",
		Warn,
		fmt.Sprintf("%d job record(s) not loaded by this build", len(unreadable)),
		unreadableJobRecordDetail(readable, unreadable),
		"Upgrade packetcode, or move the listed files out of "+dir,
		"docs/feature-background-agents.md",
	)
}

// unreadableJobRecordDetail renders one doctor detail line: what still
// loads, then the offending files with their reasons. The files were not
// lost, only not loaded, and the path is the actionable part.
func unreadableJobRecordDetail(readable int, unreadable []jobs.UnreadableRecord) string {
	parts := make([]string, 0, unreadableJobRecordListLimit+3)
	parts = append(parts, "files left in place", fmt.Sprintf("%d readable", readable))
	shown := unreadable
	if len(shown) > unreadableJobRecordListLimit {
		shown = shown[:unreadableJobRecordListLimit]
	}
	for _, rec := range shown {
		parts = append(parts, rec.Path+": "+rec.Reason)
	}
	if rest := len(unreadable) - len(shown); rest > 0 {
		parts = append(parts, fmt.Sprintf("... and %d more not listed", rest))
	}
	return strings.Join(parts, "; ")
}

func addPathCheck(r *Report, id, message string, fn func() (string, error)) {
	path, err := fn()
	if err != nil {
		r.add(id, "state", Fail, message+" unavailable", err.Error(), "", "docs/configuration.md")
		return
	}
	dir := filepath.Dir(path)
	status, detail := writableDirStatus(dir)
	r.add(id, "state", status, message+" parent writable", detail, "Fix filesystem permissions for "+dir, "docs/configuration.md")
}

func writableDirStatus(dir string) (string, string) {
	f, err := os.CreateTemp(dir, ".packetcode-doctor-*")
	if err != nil {
		return Fail, dir + ": " + err.Error()
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return Fail, dir + ": " + err.Error()
	}
	if err := os.Remove(name); err != nil {
		return Fail, dir + ": " + err.Error()
	}
	return OK, dir
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func addGitChecks(r *Report, cwd string) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		r.add("project.git", "project", Warn, "git executable not found", "repo metadata and branch display will be unavailable", "Install git and ensure it is on PATH", "")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rootOut, err := exec.CommandContext(ctx, gitPath, "-C", cwd, "rev-parse", "--show-toplevel").CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(rootOut))
		if detail == "" {
			detail = err.Error()
		}
		if strings.Contains(strings.ToLower(detail), "dubious ownership") {
			safeDir := gitDubiousOwnershipPath(detail)
			if safeDir == "" {
				safeDir = filepath.ToSlash(cwd)
			}
			r.add("project.git.safe_directory", "project", Fail, "git rejects this repository as dubious ownership", detail, "Run: git config --global --add safe.directory "+shellQuote(safeDir), "")
			return
		}
		r.add("project.git", "project", Warn, "not inside a usable git repository", detail, "", "")
		return
	}
	root := strings.TrimSpace(string(rootOut))
	branch := gitOutput(gitPath, root, "branch", "--show-current")
	if branch == "" {
		branch = "detached"
	}
	dirty := gitOutput(gitPath, root, "status", "--short")
	if strings.HasPrefix(dirty, "error:") {
		r.add("project.git.status", "project", Warn, "git status failed", dirty, "", "")
		return
	}
	detail := root + " (" + branch + ")"
	if dirty != "" {
		r.add("project.git.dirty", "project", Warn, "git repository has uncommitted changes", detail, "Commit or stash unrelated work before large changes", "")
		return
	}
	r.add("project.git", "project", OK, "git repository detected", detail, "", "")
}

func gitOutput(gitPath, root string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	full := append([]string{"-C", root}, args...)
	out, err := exec.CommandContext(ctx, gitPath, full...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "error: " + msg
	}
	return strings.TrimSpace(string(out))
}

func gitDubiousOwnershipPath(detail string) string {
	const marker = "detected dubious ownership in repository at '"
	idx := strings.Index(detail, marker)
	if idx < 0 {
		return ""
	}
	rest := detail[idx+len(marker):]
	end := strings.Index(rest, "'")
	if end < 0 {
		return ""
	}
	return filepath.ToSlash(rest[:end])
}

func shellQuote(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\r\n'\"") {
		return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
	}
	return s
}

func addExecutableChecks(r *Report, cfg *config.Config) {
	addExecutableCheck(r, "tools.shell", shellExecutableName(), Fail, "execute_command shell")
	addExecutableCheck(r, "tools.rg", "rg", Warn, "ripgrep search accelerator")
	if runtime.GOOS == "windows" {
		addExecutableCheck(r, "tools.taskkill", "taskkill", Warn, "Windows process-tree fallback")
		if cfg != nil && (cfg.StatusLine.IsEnabled() || hooksConfigured(cfg)) {
			addExecutableCheck(r, "tools.powershell", "powershell", Fail, "hooks/statusline shell")
		}
	}
}

func addExecutableCheck(r *Report, id, name, missingStatus, label string) {
	path, err := exec.LookPath(name)
	if err != nil {
		r.add(id, "tools", missingStatus, label+" not found", name+" is not on PATH", "Install "+name+" or adjust PATH", "")
		return
	}
	r.add(id, "tools", OK, label+" available", path, "", "")
}

func shellExecutableName() string {
	if runtime.GOOS == "windows" {
		return "cmd"
	}
	return "sh"
}

func addAutomationChecks(r *Report, cfg *config.Config) {
	if cfg == nil {
		return
	}
	if cfg.Behavior.TrustMode {
		r.add("approvals.trust_mode", "approvals", Warn, "trust mode enabled", "write tools and shell commands auto-approve", "Set [behavior].trust_mode = false unless intentional", "docs/getting-started.md")
	} else {
		r.add("approvals.trust_mode", "approvals", OK, "trust mode disabled", "approvals follow the selected permission profile", "", "docs/getting-started.md")
	}
	if cfg.StatusLine.IsEnabled() {
		r.add("automation.statusline", "automation", OK, "statusline configured", "command present, not executed by doctor", "", "docs/hooks-and-statusline.md")
	}
	if hooksConfigured(cfg) {
		r.add("automation.hooks", "automation", OK, "hooks configured", "commands present, not executed by doctor", "", "docs/hooks-and-statusline.md")
	}
}

func AddSandboxCheck(r *Report, cfg *config.Config, root string) {
	const doc = "docs/security.md#local-shell-sandbox"
	p, err := sandbox.Parse(cfg.Sandbox.Profile)
	if err == nil && !p.Enabled() {
		r.add("permissions.sandbox", "permissions", Skip, "local shell sandbox off", "commands run as your user", "", doc)
		return
	}
	if err == nil {
		err = p.Probe(context.Background(), root)
	}
	if err != nil {
		r.add("permissions.sandbox", "permissions", Fail, "local shell sandbox unavailable", err.Error(), "Check [sandbox].profile and the host requirements", doc)
		return
	}
	r.add("permissions.sandbox", "permissions", OK, "local shell sandbox verified", string(p)+" · isolated network · excludes native tools, hooks, MCP and SSH", "", doc)
}

func AddPermissionChecks(r *Report, cfg *config.Config) {
	if cfg == nil {
		return
	}
	policy, err := permissions.ForTUI(cfg, false, "")
	if err != nil {
		r.add("permissions.config", "permissions", Fail, "permission policy config invalid", err.Error(), "Use profile ask, accept_edits, auto, read_only, or bypass and actions ask, allow, or deny", "docs/configuration.md")
		return
	}
	detail := "local TUI " + strings.Join(policy.SummaryLines(), "; ")
	if !cfg.HasPermissionSettings() && !cfg.Behavior.TrustMode {
		detail += "; run, ACP and SSH profile: ask"
	}
	r.add("permissions.profile", "permissions", OK, "permission policy loaded", detail, "", "docs/configuration.md")
}

func hooksConfigured(cfg *config.Config) bool {
	h := cfg.HookSettings()
	return len(h.UserPromptSubmit)+len(h.PreToolUse)+len(h.PostToolUse) > 0
}
