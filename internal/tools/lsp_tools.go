package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"

	"github.com/packetcode/packetcode/internal/redact"
)

const lspDiagnosticsSchema = `{
  "type": "object",
  "properties": {
    "path": {"type":"string","description":"Project-relative path of a single source file."},
    "max_results": {"type":"integer","description":"Default 50, maximum 200."}
  },
  "required": ["path"]
}`

const lspNavigationSchema = `{
  "type": "object",
  "properties": {
    "path": {"type":"string","description":"Project-relative path of a single source file."},
    "action": {"type":"string","enum":["definition","references","symbols"]},
    "line": {"type":"integer","description":"1-based source line for definition and references."},
    "column": {"type":"integer","description":"1-based UTF-16 column for definition and references."},
    "max_results": {"type":"integer","description":"Default 50, maximum 200."}
  },
  "required": ["path","action"]
}`

type languageQuery struct {
	Path       string `json:"path"`
	Action     string `json:"action"`
	Line       int    `json:"line"`
	Column     int    `json:"column"`
	MaxResults int    `json:"max_results"`
}

type languageServer struct {
	language protocol.LanguageKind
	name     string
	args     []string
}

// Fixed commands only. In particular, do not auto-install servers, run
// project scripts or accept arguments from the tool call.
var languageServers = map[string]languageServer{
	".go":  {"go", "gopls", nil},
	".py":  {"python", "pyright-langserver", []string{"--stdio"}},
	".pyi": {"python", "pyright-langserver", []string{"--stdio"}},
	".ts":  {"typescript", "typescript-language-server", []string{"--stdio"}},
	".tsx": {"typescriptreact", "typescript-language-server", []string{"--stdio"}},
	".js":  {"javascript", "typescript-language-server", []string{"--stdio"}},
	".jsx": {"javascriptreact", "typescript-language-server", []string{"--stdio"}},
	".rs":  {"rust", "rust-analyzer", nil},
	".c":   {"c", "clangd", nil},
	".h":   {"c", "clangd", nil},
	".hpp": {"cpp", "clangd", nil},
	".cpp": {"cpp", "clangd", nil},
	".cc":  {"cpp", "clangd", nil},
	".cxx": {"cpp", "clangd", nil},
}

// RegisterLanguageTools only belongs on a local foreground registry.
// A server can load project configuration or invoke build tools, so both
// tools require subprocess approval, including for a read-only request.
func RegisterLanguageTools(reg *Registry, root string, auto bool, filter *redact.Filter) {
	reg.Register(&LanguageTool{root: root, filter: filter, auto: auto})
	reg.Register(&LanguageTool{root: root, filter: filter, navigation: true})
}

type LanguageTool struct {
	root             string
	auto, navigation bool
	filter           *redact.Filter
}

func (t *LanguageTool) Name() string {
	if t.navigation {
		return "lsp_navigation"
	}
	return "lsp_diagnostics"
}
func (t *LanguageTool) RequiresApproval() bool { return true }
func (t *LanguageTool) Automatic(path string) bool {
	_, ok := languageServers[strings.ToLower(filepath.Ext(path))]
	return t.auto && !t.navigation && ok && filepath.IsLocal(path) && !IsSecretFilePath(path)
}
func (t *LanguageTool) Schema() json.RawMessage {
	if t.navigation {
		return json.RawMessage(lspNavigationSchema)
	}
	return json.RawMessage(lspDiagnosticsSchema)
}
func (t *LanguageTool) Description() string {
	if t.navigation {
		return "Launch an installed language server for semantic definition, references or document symbols in a local project. Use list_symbols, find_definition or find_references for quick local results."
	}
	return "Launch an installed language server for type and other diagnostics on a single local Go, Python, TypeScript, JavaScript, C/C++ or Rust file. Use get_diagnostics for fast Go syntax checks."
}

func (t *LanguageTool) Execute(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
	var p languageQuery
	if err := json.Unmarshal(raw, &p); err != nil {
		return ToolResult{}, fmt.Errorf("%s: %w", t.Name(), err)
	}
	if !t.navigation {
		p.Action = "diagnostics"
	} else {
		switch p.Action {
		case "symbols":
		case "definition", "references":
			if p.Line < 1 || p.Column < 1 || p.Line > maxCodeIntelFileBytes+1 || p.Column > maxCodeIntelFileBytes+1 {
				return ToolResult{IsError: true, Content: "lsp_navigation requires a positive 1-based line and UTF-16 column"}, nil
			}
		default:
			return ToolResult{IsError: true, Content: "lsp_navigation supports definition, references or symbols"}, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return ToolResult{}, err
	}
	root, err := filepath.Abs(t.root)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil || !filepath.IsLocal(p.Path) || IsSecretFilePath(p.Path) {
		return ToolResult{IsError: true, Content: "LSP requires a project-relative source file"}, nil
	}
	path, err := resolveExistingInRoot(root, p.Path)
	if err != nil || IsSecretFilePath(path) {
		return ToolResult{IsError: true, Content: "LSP requires an existing project source file"}, nil
	}
	spec, ok := languageServers[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return unavailableLanguageResult(), nil
	}
	source, err := languageSource(root, path)
	if err != nil {
		return ToolResult{IsError: true, Content: "LSP requires a regular UTF-8 source file up to 1 MiB"}, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := spec.command(queryCtx, root)
	if cmd == nil {
		return unavailableLanguageResult(), nil
	}
	doc := protocol.TextDocumentItem{URI: protocol.URIFromPath(path), LanguageID: spec.language, Version: 1, Text: source}
	result, err := runLanguageQuery(queryCtx, cmd, doc, p)
	if ctx.Err() != nil {
		return ToolResult{}, ctx.Err()
	}
	if err != nil {
		return unavailableLanguageResult(), nil
	}
	return t.render(root, path, spec, p, result), nil
}

// Never report a clean bill of health if the server was absent, crashed,
// timed out or returned a malformed response.
func unavailableLanguageResult() ToolResult {
	return ToolResult{Content: "Language server unavailable or no usable report received. Try local code-intelligence tools.", Metadata: map[string]any{"engine": "lsp", "available": false}}
}

func languageSource(root, path string) (string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	info, err := dir.Stat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCodeIntelFileBytes {
		return "", os.ErrInvalid
	}
	f, err := dir.Open(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCodeIntelFileBytes+1))
	if err != nil || len(data) > maxCodeIntelFileBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", os.ErrInvalid
	}
	return string(data), nil
}

func (s languageServer) command(ctx context.Context, root string) *exec.Cmd {
	return localToolCommand(ctx, root, s.name, s.args...)
}

// Search only absolute, non-workspace PATH entries. Check the executable
// separately because a symlink in a trusted directory can point into the
// workspace. Keep relative and project entries out of child PATH as well.
func localToolCommand(ctx context.Context, root, name string, args ...string) *exec.Cmd {
	var search []string
	var binary string
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) || pathWithinRoot(root, dir) {
			continue
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || pathWithinRoot(root, real) {
			continue
		}
		search = append(search, dir)
		if binary != "" {
			continue
		}
		candidate, err := exec.LookPath(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil || pathWithinRoot(root, resolved) {
			continue
		}
		info, err := os.Stat(resolved)
		if err == nil && info.Mode().IsRegular() {
			binary = candidate
		}
	}
	if binary == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + strings.Join(search, string(os.PathListSeparator)), "GOPROXY=off", "GOTOOLCHAIN=local", "GOTELEMETRY=off", "GIT_TERMINAL_PROMPT=0", "CARGO_NET_OFFLINE=true", "NoDefaultCurrentDirectoryInExePath=1"}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT", "LANG", "LC_ALL", "TMP", "TEMP", "TMPDIR", "XDG_CACHE_HOME", "GOROOT", "GOPATH", "GOMODCACHE", "GOCACHE", "CARGO_HOME", "RUSTUP_HOME"} {
		if v := os.Getenv(key); v != "" {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	return cmd
}
