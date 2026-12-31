package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Pack is a single, self-contained, user-installed manifest. Keeping all
// contributions inline binds activation to exactly the bytes reviewed.
// No project directory, include path or executable runs during discovery.
type Pack struct {
	SchemaVersion int                        `toml:"schema_version"`
	Name          string                     `toml:"name"`
	Commands      map[string]string          `toml:"commands"`
	Workflows     map[string]string          `toml:"workflows"`
	Theme         string                     `toml:"theme"`
	MCP           map[string]MCPServerConfig `toml:"mcp"`
	Hooks         HooksConfig                `toml:"hooks"`
}

const MaxPackBytes = 512 << 10
const MaxActivePacks = 32

var packName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

func ValidPackName(name string) bool { return packName.MatchString(name) }

func (p Pack) HookCount() int {
	return len(p.Hooks.UserPromptSubmit) + len(p.Hooks.PreToolUse) + len(p.Hooks.PostToolUse)
}

func (p Pack) Executable() bool { return p.HookCount()+len(p.MCP) > 0 }

// Activation includes the execution decision, so a later schema extension
// cannot silently turn a data-only grant into permission to start a child.
func (p Pack) Activation(data []byte) string {
	return fmt.Sprintf("v1 exec=%t sha256=%x\n", p.Executable(), sha256.Sum256(data))
}

// ReadPackFile refuses symlinks, devices, pipes and oversized manifests.
func ReadPackFile(path string, limit int) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, errors.New("expected bounded regular pack file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, errors.New("unable to read bounded pack file")
	}
	return data, nil
}

func ParsePack(data []byte) (Pack, error) {
	var p Pack
	if len(data) > MaxPackBytes {
		return Pack{}, errors.New("pack exceeds 512 KiB")
	}
	md, err := toml.Decode(string(data), &p)
	if err != nil || len(md.Undecoded()) != 0 {
		return Pack{}, errors.New("invalid pack TOML or unsupported field")
	}
	if p.SchemaVersion != 1 || !ValidPackName(p.Name) {
		return Pack{}, errors.New("expected schema_version = 1 and a lowercase pack name")
	}
	count := len(p.Commands) + len(p.Workflows) + len(p.MCP) + p.HookCount()
	if p.Theme != "" {
		count++
	}
	if count == 0 || count > 64 {
		return Pack{}, errors.New("a pack must have 1 to 64 entries")
	}
	for _, items := range []map[string]string{p.Commands, p.Workflows} {
		for name, body := range items {
			if !ValidPackName(name) || strings.TrimSpace(body) == "" {
				return Pack{}, errors.New("invalid command or workflow name or empty body")
			}
		}
	}
	for name, s := range p.MCP {
		if !ValidPackName(name) || s.HasRemoteConfig() || len(s.Env) > 0 || strings.TrimSpace(s.Command) == "" || s.TimeoutSec < 0 || s.TimeoutSec > 300 {
			return Pack{}, errors.New("packs require named stdio MCP servers without inline environment values and with timeout_sec in 0..300")
		}
	}
	for _, group := range [][]HookConfig{p.Hooks.UserPromptSubmit, p.Hooks.PreToolUse, p.Hooks.PostToolUse} {
		for _, h := range group {
			if strings.TrimSpace(h.Command) == "" || h.TimeoutSec < 0 || h.TimeoutSec > 300 {
				return Pack{}, errors.New("hooks require a command and timeout_sec in 0..300")
			}
		}
	}
	return p, nil
}

// PackPaths prefixes filenames so even Windows device names are safe.
// The caller checks ValidPackName before resolving a user-supplied name.
func PackPaths(dir, name string) (string, string) {
	stem := filepath.Join(dir, "pack-"+name)
	return stem + ".toml", stem + ".enabled"
}

func PackFileName(file, suffix string) (string, bool) {
	name := strings.TrimSuffix(strings.TrimPrefix(file, "pack-"), suffix)
	return name, ValidPackName(name) && file == "pack-"+name+suffix
}

// PackFiles refuses a symlinked packs directory even during read-only discovery.
func PackFiles(dir string) ([]os.DirEntry, error) {
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !st.IsDir() {
		return nil, errors.New("expected a local packs directory")
	}
	return os.ReadDir(dir)
}

// EnabledPacks reads only user-level activations. An edited manifest is inert
// until reviewed and enabled again. A broken pack never disables other packs.
func EnabledPacks() ([]Pack, []string) {
	home, err := ResolveHomeDir()
	if err != nil {
		return nil, []string{err.Error()}
	}
	dir := filepath.Join(home, "packs")
	files, err := PackFiles(dir)
	if err != nil {
		return nil, []string{"cannot read extension packs"}
	}
	var packs []Pack
	var issues []string
	for _, entry := range files {
		name, ok := PackFileName(entry.Name(), ".enabled")
		if !ok {
			continue
		}
		if len(packs) >= MaxActivePacks {
			return packs, append(issues, "too many enabled extension packs")
		}
		manifest, marker := PackPaths(dir, name)
		grant, grantErr := ReadPackFile(marker, 128)
		data, readErr := ReadPackFile(manifest, MaxPackBytes)
		p, parseErr := ParsePack(data)
		if grantErr != nil || readErr != nil || parseErr != nil || p.Name != name || p.Activation(data) != string(grant) {
			issues = append(issues, "pack "+name+" changed or invalid, skipped. Review before enabling again")
			continue
		}
		packs = append(packs, p)
	}
	return packs, issues
}

// MCPServers and HookSettings keep pack contributions out of saved config.
// Native settings, including disabled servers, always own their names.
func (c *Config) MCPServers() map[string]MCPServerConfig {
	if c == nil {
		return nil
	}
	if len(c.packs) == 0 {
		return c.MCP
	}
	out := make(map[string]MCPServerConfig)
	for _, p := range c.packs {
		maps.Copy(out, p.MCP)
	}
	maps.Copy(out, c.MCP)
	return out
}

func (c *Config) HookSettings() HooksConfig {
	h := c.Hooks
	if len(c.packs) == 0 {
		return h
	}
	h.UserPromptSubmit = slices.Clone(h.UserPromptSubmit)
	h.PreToolUse = slices.Clone(h.PreToolUse)
	h.PostToolUse = slices.Clone(h.PostToolUse)
	for _, p := range c.packs {
		h.UserPromptSubmit = append(h.UserPromptSubmit, p.Hooks.UserPromptSubmit...)
		h.PreToolUse = append(h.PreToolUse, p.Hooks.PreToolUse...)
		h.PostToolUse = append(h.PostToolUse, p.Hooks.PostToolUse...)
	}
	return h
}

func (c *Config) PackTheme() string {
	for _, p := range c.packs {
		if p.Theme != "" {
			return p.Theme
		}
	}
	return ""
}
