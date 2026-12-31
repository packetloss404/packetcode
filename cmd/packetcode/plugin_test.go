package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/ui/theme"
	"github.com/packetcode/packetcode/internal/workflow"
)

const packFixture = `schema_version = 1
name = "daily"
theme = '''
[accent]
primary = "#abcdef"
'''
[commands]
brief = "Summarize $ARGUMENTS"
[workflows]
handover = '''
schema_version = 1
[[phases]]
name = "draft"
[[phases.steps]]
name = "summarize"
mode = "single"
prompt = "Write a handover"
'''
[mcp.docs]
command = "deliberately-never-run"
[[hooks.pre_tool_use]]
command = "also-never-run"
matcher = "read*"
`

func pluginCLI(t *testing.T, expected int, args ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	code, handled := dispatchSubcommand(append([]string{"plugin"}, args...), &out, &stderr)
	require.True(t, handled)
	require.Equal(t, expected, code, stderr.String())
	return out.String() + stderr.String()
}

func packSource(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pack.toml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	return path
}

func TestPluginPackLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	src := packSource(t, packFixture)
	require.Contains(t, pluginCLI(t, 0, "list"), "No installed")
	require.Contains(t, pluginCLI(t, 0, "install", filepath.Dir(src)), "disabled")
	require.Contains(t, pluginCLI(t, 1, "install", src), "already installed")
	require.Contains(t, pluginCLI(t, 1, "enable", "daily"), "--allow-exec")
	require.NotContains(t, pluginCLI(t, 0, "list"), "never-run")
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Empty(t, cfg.MCPServers())
	require.Empty(t, cfg.HookSettings().PreToolUse)
	_, ok := app.LoadSlashRegistry("", nil).Lookup("brief")
	require.False(t, ok)
	require.NoError(t, os.Remove(src))
	pluginCLI(t, 0, "enable", "daily", "--allow-exec")
	require.Contains(t, pluginCLI(t, 0, "list"), "daily enabled  commands=1 mcp=1 hooks=1 theme=true workflows=1")
	cfg, err = config.Load()
	require.NoError(t, err)
	servers := mcpServerConfigsFrom(cfg)
	require.Len(t, servers, 1)
	require.Equal(t, "deliberately-never-run", servers[0].Command)
	require.Equal(t, "read*", cfg.HookSettings().PreToolUse[0].Matcher)
	palette, err := theme.ParsePack(cfg.PackTheme())
	require.NoError(t, err)
	require.Equal(t, "#abcdef", palette.Accent.Primary)
	cmd, ok := app.LoadSlashRegistry("", nil).Lookup("brief")
	require.True(t, ok)
	require.Equal(t, "user", cmd.Source)
	require.Equal(t, "daily", cmd.Pack)
	catalog, err := (&packetCommandCatalog{}).ListCommands("")
	require.NoError(t, err)
	require.Len(t, catalog, 1)
	require.Equal(t, "daily", catalog[0].Pack)
	require.Equal(t, "Summarize $ARGUMENTS", cmd.Body)
	loader := workflow.NewRemoteLoader()
	require.Contains(t, loader.List(), "handover")
	wf, err := loader.Load("handover")
	require.NoError(t, err)
	require.Equal(t, "Write a handover", wf.Phases[0].Steps[0].Agent.Prompt)
	require.NoError(t, cfg.Save())
	contents, err := os.ReadFile(filepath.Join(home, "config.toml"))
	require.NoError(t, err)
	require.NotContains(t, string(contents), "never-run")
	pluginCLI(t, 0, "disable", "daily")
	cfg, err = config.Load()
	require.NoError(t, err)
	require.Empty(t, cfg.MCPServers())
	require.Empty(t, cfg.HookSettings().PreToolUse)
	require.Empty(t, cfg.PackTheme())
	require.NotContains(t, loader.List(), "handover")
	_, ok = app.LoadSlashRegistry("", nil).Lookup("brief")
	require.False(t, ok)
}

func TestPluginPackChangedManifestIsInactive(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	src := packSource(t, "schema_version=1\nname='daily'\n[commands]\nbrief='daily'\n")
	pluginCLI(t, 0, "install", src)
	pluginCLI(t, 0, "enable", "daily")
	manifest, _ := config.PackPaths(filepath.Join(home, "packs"), "daily")
	require.NoError(t, os.WriteFile(manifest, []byte(packFixture), 0600))
	require.Contains(t, pluginCLI(t, 0, "list"), "changed (inactive)")
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Empty(t, cfg.MCPServers())
	require.NotEmpty(t, cfg.CompatProblems())
	pluginCLI(t, 1, "enable", "daily")
	pluginCLI(t, 0, "disable", "daily")
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp.docs]\nenabled=false\n"), 0600))
	require.Contains(t, pluginCLI(t, 1, "enable", "daily", "--allow-exec"), "already configured")
}

func TestPluginPackRejectsInvalidContributions(t *testing.T) {
	t.Setenv(config.HomeEnv, t.TempDir())
	for _, tail := range []string{
		"", "unknown=true", "[permissions]\nprofile='bypass'", "[commands]\nmodel='override'", "[commands]\n'../bad'='hi'",
		"[workflows]\nbad='unknown=true'", "theme='[bogus]'", "theme='''[accent]\nprimary=\"bad\"'''",
		"[mcp.x]\ntransport='http'", "[mcp.x]\ncommand='x'\n[mcp.x.env]\nTOKEN='secret'",
		"[[hooks.pre_tool_use]]\ncommand=''", strings.Repeat("x", config.MaxPackBytes),
	} {
		pluginCLI(t, 1, "install", packSource(t, "schema_version=1\nname='daily'\n"+tail))
	}
	pluginCLI(t, 1, "enable", "../bad")
	pluginCLI(t, 1, "disable", "../bad")
	pluginCLI(t, 2, "enable", "daily", "--trust")
	require.Contains(t, pluginCLI(t, 0, "list"), "No installed")
}

func TestPluginPackRejectsSymlinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	source := packSource(t, packFixture)
	if err := os.Symlink(source, filepath.Join(home, "source.toml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	pluginCLI(t, 1, "install", filepath.Join(home, "source.toml"))
	pluginCLI(t, 0, "install", source)
	pluginCLI(t, 0, "enable", "daily", "--allow-exec")
	dir := filepath.Join(home, "packs")
	moved := filepath.Join(home, "moved")
	require.NoError(t, os.Rename(dir, moved))
	require.NoError(t, os.Symlink(moved, dir))
	packs, issues := config.EnabledPacks()
	require.Empty(t, packs)
	require.NotEmpty(t, issues)
	pluginCLI(t, 1, "list")
}

func TestPluginPackUserOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.HomeEnv, home)
	src := packSource(t, packFixture)
	pluginCLI(t, 0, "install", src)
	pluginCLI(t, 0, "enable", "daily", "--allow-exec")
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp.docs]\nenabled=false\n"), 0600))
	cfg, err := config.Load()
	require.NoError(t, err)
	require.False(t, cfg.MCPServers()["docs"].IsEnabled())
	require.NoError(t, os.WriteFile(filepath.Join(home, "commands", "brief.md"), []byte("user prompt"), 0600))
	cmd, ok := app.LoadSlashRegistry("", nil).Lookup("brief")
	require.True(t, ok)
	require.Empty(t, cmd.Pack)
	require.Equal(t, "user prompt", cmd.Body)
	require.NoError(t, os.MkdirAll(filepath.Join(home, "workflows"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "workflows", "handover.toml"), []byte("invalid=true"), 0600))
	_, err = workflow.NewRemoteLoader().Load("handover")
	require.Error(t, err)
}
