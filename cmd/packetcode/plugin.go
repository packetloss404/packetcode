package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/packetcode/packetcode/internal/app"
	"github.com/packetcode/packetcode/internal/atomicfile"
	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/filelock"
	"github.com/packetcode/packetcode/internal/ui/theme"
	"github.com/packetcode/packetcode/internal/workflow"
)

const pluginUsage = `usage: packetcode plugin install <local pack.toml>
       packetcode plugin list
       packetcode plugin enable <name> [--allow-exec]
       packetcode plugin disable <name>

Installation is inactive. Review the installed file before enabling.
Only use --allow-exec if you trust the local server and shell hook commands.
Restart PacketCode after changing packs.`

func runPluginCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && slices.Contains([]string{"help", "--help", "-h"}, args[0]) {
		fmt.Fprintln(stdout, pluginUsage)
		return 0
	}
	valid := len(args) == 1 && args[0] == "list" || len(args) == 2 && slices.Contains([]string{"install", "enable", "disable"}, args[0]) ||
		len(args) == 3 && args[0] == "enable" && args[2] == "--allow-exec"
	if !valid {
		fmt.Fprintln(stderr, pluginUsage)
		return 2
	}
	if err := managePack(args, stdout); err != nil {
		fmt.Fprintln(stderr, "packetcode plugin:", err)
		return 1
	}
	return 0
}

func managePack(args []string, out io.Writer) error {
	home, err := config.ResolveHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "packs")
	if args[0] == "list" {
		return listPacks(dir, out)
	}
	if err := config.EnsureDir(dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("expected a local packs directory")
	}
	lock, err := filelock.Acquire(filepath.Join(dir, "registry"), filelock.SaveWait)
	if err != nil {
		return err
	}
	defer lock.Close()
	if args[0] == "install" {
		source := args[1]
		if st, err := os.Lstat(source); err == nil && st.IsDir() {
			source = filepath.Join(source, "pack.toml")
		}
		p, data, err := checkedPack(source)
		if err != nil {
			return err
		}
		manifest, marker := config.PackPaths(dir, p.Name)
		for _, path := range []string{manifest, marker} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return errors.New("pack already installed or destination unavailable")
			}
		}
		if err := atomicfile.Write(manifest, data, 0600, ".pack-*.tmp"); err != nil {
			return err
		}
		fmt.Fprintf(out, "Installed %s (disabled). Review %q before enabling.\n", p.Name, manifest)
		if p.Executable() {
			fmt.Fprintln(out, "Contains MCP servers or hooks. Enabling requires --allow-exec.")
		}
		return nil
	}
	name := args[1]
	if !config.ValidPackName(name) {
		return errors.New("invalid pack name")
	}
	manifest, marker := config.PackPaths(dir, name)
	if args[0] == "disable" {
		if err := os.Remove(marker); err != nil {
			return fmt.Errorf("disable %s: %w", name, err)
		}
		fmt.Fprintf(out, "Disabled %s. Restart PacketCode.\n", name)
		return nil
	}
	p, data, err := checkedPack(manifest)
	if err != nil {
		return err
	}
	if p.Name != name {
		return errors.New("pack name does not match its file")
	}
	if p.Executable() && len(args) != 3 {
		return errors.New("review this pack before enabling with --allow-exec. Its MCP servers or hooks can execute local commands")
	}
	if err := packConflicts(p, home); err != nil {
		return err
	}
	if err := atomicfile.Write(marker, []byte(p.Activation(data)), 0600, ".activation-*.tmp"); err != nil {
		return err
	}
	fmt.Fprintf(out, "Enabled %s. Restart PacketCode.\n", name)
	return nil
}

// Validate the same bytes at install and enable, without starting a provider,
// applying the palette or running the configured commands.
func checkedPack(path string) (config.Pack, []byte, error) {
	data, err := config.ReadPackFile(path, config.MaxPackBytes)
	if err != nil {
		return config.Pack{}, nil, err
	}
	p, err := config.ParsePack(data)
	if err != nil {
		return config.Pack{}, nil, err
	}
	for name, body := range p.Commands {
		if _, err := app.ParsePackCommand(p.Name, name, body); err != nil {
			return config.Pack{}, nil, err
		}
	}
	for name, body := range p.Workflows {
		if _, err := workflow.ParsePackWorkflow(name, body); err != nil {
			return config.Pack{}, nil, fmt.Errorf("invalid or reserved workflow %q", name)
		}
	}
	if p.Theme != "" {
		if _, err := theme.ParsePack(p.Theme); err != nil {
			return config.Pack{}, nil, err
		}
	}
	return p, data, nil
}

func packConflicts(p config.Pack, home string) error {
	active, _ := config.EnabledPacks()
	if len(active) >= config.MaxActivePacks {
		return errors.New("at most 32 packs can be enabled")
	}
	for _, other := range active {
		if other.Name == p.Name {
			return fmt.Errorf("pack %s is already enabled", p.Name)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return errors.New("cannot check pack conflicts until configuration loads")
	}
	servers := cfg.MCPServers()
	for name := range p.MCP {
		if _, ok := servers[name]; ok {
			return fmt.Errorf("MCP server %q already configured", name)
		}
	}
	if p.Theme != "" {
		if _, err := os.Lstat(filepath.Join(home, "theme.toml")); !os.IsNotExist(err) || cfg.PackTheme() != "" {
			return errors.New("a theme is already configured")
		}
	}
	if len(p.Commands) > 0 {
		commands := app.LoadSlashRegistry("", nil)
		for name := range p.Commands {
			if _, ok := commands.Lookup(name); ok {
				return fmt.Errorf("command %q already configured", name)
			}
		}
	}
	if len(p.Workflows) > 0 {
		known := workflow.NewRemoteLoader().List()
		for name := range p.Workflows {
			if slices.Contains(known, name) {
				return fmt.Errorf("workflow %q already configured", name)
			}
		}
	}
	return nil
}

func listPacks(dir string, out io.Writer) error {
	entries, err := config.PackFiles(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	found := false
	for _, f := range entries {
		name, ok := config.PackFileName(f.Name(), ".toml")
		if !ok {
			continue
		}
		found = true
		manifest, marker := config.PackPaths(dir, name)
		p, data, err := checkedPack(manifest)
		if err != nil || name != p.Name {
			fmt.Fprintf(out, "%s invalid (inactive)\n", name)
			continue
		}
		state := "disabled"
		if grant, err := config.ReadPackFile(marker, 128); err == nil && string(grant) == p.Activation(data) {
			state = "enabled"
		} else if !os.IsNotExist(err) {
			state = "changed (inactive)"
		}
		fmt.Fprintf(out, "%s %s  commands=%d mcp=%d hooks=%d theme=%t workflows=%d\n", name, state, len(p.Commands), len(p.MCP), p.HookCount(), p.Theme != "", len(p.Workflows))
	}
	if !found {
		fmt.Fprintln(out, "No installed extension packs.")
	}
	return nil
}
