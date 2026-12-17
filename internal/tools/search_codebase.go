package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/packetcode/packetcode/internal/computers"
)

const searchCodebaseSchema = `{
  "type": "object",
  "properties": {
    "pattern":     { "type": "string", "description": "Regular expression to search for." },
    "file_glob":   { "type": "string", "description": "Optional glob filter (e.g. '*.go', '**/*.ts'). Passed to ripgrep --glob." },
    "max_results": { "type": "integer", "description": "Maximum matching lines (default 50, hard cap 500 or 4 MiB of match text). Truncation is reported." }
  },
  "required": ["pattern"]
}`

const (
	defaultSearchMax = 50
	maxSearchMax     = 500
	maxSearchBytes   = 4 << 20
)

// Stop only after finding the first omitted match. At exactly the count
// limit there is no evidence the result is incomplete. Also bound bytes:
// hundreds of matching lines from minified files can otherwise cost 500 MiB.
type searchResults struct {
	lines     []string
	limit     int
	bytes     int
	truncated bool
}

func (r *searchResults) add(line string) bool {
	if len(r.lines) >= r.limit || len(line)+1 > maxSearchBytes-r.bytes {
		r.truncated = true
		return false
	}
	r.lines = append(r.lines, line)
	r.bytes += len(line) + 1
	return true
}

// Lines ignores the phantom empty string after a final newline, which
// would otherwise report spurious truncation for patterns matching "".
func (r *searchResults) scan(ctx context.Context, re *regexp.Regexp, rel string, data []byte) bool {
	number := 0
	for line := range strings.Lines(string(data)) {
		if ctx.Err() != nil {
			return false
		}
		number++
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if re.MatchString(line) && !r.add(fmt.Sprintf("%s:%d:%s", rel, number, line)) {
			return false
		}
	}
	return true
}

func (r *searchResults) result(pattern, engine string) ToolResult {
	var b strings.Builder
	switch {
	case r.truncated:
		fmt.Fprintf(&b, "Showing %d match(es) for /%s/. ", len(r.lines), pattern)
		switch {
		case len(r.lines) < r.limit:
			fmt.Fprint(&b, "Search output truncated at the 4 MiB byte limit. Narrow the pattern or file_glob.")
		case r.limit == maxSearchMax:
			fmt.Fprintf(&b, "Search output truncated at the hard cap of %d matches. Narrow the pattern or file_glob.", r.limit)
		default:
			fmt.Fprintf(&b, "Search output truncated. Narrow the pattern or file_glob, or raise max_results up to %d.", maxSearchMax)
		}
		b.WriteString("\n\n")
	case len(r.lines) == 0:
		fmt.Fprintf(&b, "No matches for /%s/.", pattern)
	default:
		fmt.Fprintf(&b, "Found %d match(es) for /%s/:\n\n", len(r.lines), pattern)
	}
	for _, line := range r.lines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return ToolResult{Content: b.String(), Metadata: map[string]any{
		"match_count": len(r.lines), "limit": r.limit, "byte_limit": maxSearchBytes,
		"engine": engine, "truncated": r.truncated,
	}}
}

type SearchCodebaseTool struct {
	Root    string
	Backend computers.RuntimeBackend
	// backendErr records a backend that failed to construct. A nil Backend is
	// the ordinary local mode, so unlike the other tools this cannot be
	// inferred from Backend alone and has to be tracked explicitly.
	backendErr error
	// rgPath caches the ripgrep binary lookup. Empty until first use.
	rgPath string
	rgOnce sync.Once
}

func NewSearchCodebaseTool(root string) *SearchCodebaseTool {
	return &SearchCodebaseTool{Root: root}
}

func NewSearchCodebaseToolWithBackend(backend computers.RuntimeBackend) *SearchCodebaseTool {
	if backend == nil {
		// Root would stay empty and the local walker resolves "" to the
		// process working directory, so a nil backend would quietly search
		// outside any project root instead of failing.
		return &SearchCodebaseTool{backendErr: fmt.Errorf("runtime backend is nil")}
	}
	return &SearchCodebaseTool{Root: backend.Root(), Backend: backend}
}

func (*SearchCodebaseTool) Name() string            { return "search_codebase" }
func (*SearchCodebaseTool) RequiresApproval() bool  { return false }
func (*SearchCodebaseTool) Schema() json.RawMessage { return json.RawMessage(searchCodebaseSchema) }
func (t *SearchCodebaseTool) Description() string {
	if t.Backend != nil && t.Backend.Kind() == computers.KindSSH {
		return "Regex-search the remote codebase through the root-confined filesystem backend. Results are formatted as path:line:match."
	}
	return "Regex-search the codebase. Uses ripgrep when available (much faster) and a Go fallback otherwise. Results are formatted as path:line:match."
}

type searchParams struct {
	Pattern    string `json:"pattern"`
	FileGlob   string `json:"file_glob,omitempty"`
	MaxResults int    `json:"max_results,omitempty"`
}

func (t *SearchCodebaseTool) Execute(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
	var p searchParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return ToolResult{}, fmt.Errorf("search_codebase: parse params: %w", err)
	}
	if strings.TrimSpace(p.Pattern) == "" {
		return ToolResult{Content: "search_codebase: pattern is empty", IsError: true}, nil
	}
	if t.backendErr != nil {
		return ToolResult{Content: fmt.Sprintf("search_codebase: %s", t.backendErr), IsError: true}, nil
	}
	limit := p.MaxResults
	if limit <= 0 {
		limit = defaultSearchMax
	}
	if limit > maxSearchMax {
		limit = maxSearchMax
	}
	if t.Backend != nil {
		return t.searchWithBackend(ctx, p.Pattern, p.FileGlob, limit)
	}

	if rg := t.ripgrepPath(); rg != "" {
		out, err := t.searchWithRipgrep(ctx, rg, p.Pattern, p.FileGlob, limit)
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return ToolResult{}, ctx.Err()
		}
		// Fall through to Go-native fallback on rg failure.
	}
	return t.searchWithGo(ctx, p.Pattern, p.FileGlob, limit)
}

func (t *SearchCodebaseTool) searchWithBackend(ctx context.Context, pattern, glob string, limit int) (ToolResult, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ToolResult{Content: fmt.Sprintf("search_codebase: invalid regex: %s", err), IsError: true}, nil
	}
	results := searchResults{limit: limit}
	var walk func(string) error
	walk = func(dir string) error {
		if ctx.Err() != nil || results.truncated {
			return ctx.Err()
		}
		entries, err := t.Backend.ReadDir(ctx, dir)
		if err != nil {
			return nil // match the local fallback: unreadable paths are skipped
		}
		for _, entry := range entries {
			if ctx.Err() != nil || results.truncated {
				return ctx.Err()
			}
			rel := path.Join(dir, entry.Name)
			rel = strings.TrimPrefix(rel, "./")
			if entry.IsDir {
				if shouldSkipDir(entry.Name) {
					continue
				}
				if err := walk(rel); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					return err
				}
				continue
			}
			if !entry.Mode.IsRegular() || entry.Size > 1024*1024 {
				continue
			}
			if IsSecretFilePath(entry.Name) {
				continue
			}
			if glob != "" {
				matched, matchErr := matchSearchGlob(glob, rel, entry.Name)
				if matchErr != nil || !matched {
					continue
				}
			}
			data, readErr := t.Backend.ReadFile(ctx, rel)
			if readErr != nil {
				continue
			}
			if !results.scan(ctx, re, rel, data) {
				return ctx.Err()
			}
		}
		return nil
	}
	if err := walk("."); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return ToolResult{Content: fmt.Sprintf("search_codebase: %s", err), IsError: true}, nil
	}
	if ctx.Err() != nil {
		return ToolResult{}, ctx.Err()
	}
	return results.result(pattern, "remote-filesystem"), nil
}

func (t *SearchCodebaseTool) ripgrepPath() string {
	t.rgOnce.Do(func() {
		if path, err := exec.LookPath("rg"); err == nil {
			t.rgPath = path
		}
	})
	return t.rgPath
}

func (t *SearchCodebaseTool) searchWithRipgrep(ctx context.Context, rg, pattern, glob string, limit int) (ToolResult, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	args := []string{"--no-heading", "--with-filename", "--line-number", "--color=never", "--max-filesize", "1M"}
	for dir := range skippedDirs {
		args = append(args, "--glob", "!"+dir+"/**")
		args = append(args, "--glob", "!**/"+dir+"/**")
	}
	if glob != "" {
		args = append(args, "--glob", glob)
	}
	// After the caller's glob, because ripgrep gives precedence to later globs:
	// a file_glob of ".env" must not re-include the one file every engine here
	// refuses. This over-excludes .env.example from ripgrep search only; the
	// Go and backend engines apply the exact rule.
	args = append(args, "--glob", "!.env", "--glob", "!.env.*")
	args = append(args, "--", pattern, t.Root)

	cmd := exec.CommandContext(runCtx, rg, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ToolResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return ToolResult{}, err
	}

	results := searchResults{limit: limit}
	rootAbs, _ := filepath.Abs(t.Root)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 2<<20) // include path and line number
	for scanner.Scan() {
		line := strings.TrimPrefix(scanner.Text(), rootAbs+string(filepath.Separator))
		line = strings.TrimPrefix(line, rootAbs+"/")
		if !results.add(line) {
			cancel()
			break
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil {
		cancel() // don't wait for a process blocked on the unread pipe
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ToolResult{}, ctx.Err()
	}
	if scanErr != nil {
		return ToolResult{}, scanErr
	}
	if waitErr != nil && !results.truncated {
		// ripgrep exits 1 when no matches; treat that as an empty result,
		// not an error.
		if exitErr, ok := waitErr.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return results.result(pattern, "ripgrep"), nil
		}
		return ToolResult{}, waitErr
	}
	return results.result(pattern, "ripgrep"), nil
}

// searchWithGo is the no-dependency fallback. Slower than ripgrep but
// works on systems without it. Uses skipDir to avoid common large dirs.
func (t *SearchCodebaseTool) searchWithGo(ctx context.Context, pattern, glob string, limit int) (ToolResult, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return ToolResult{Content: fmt.Sprintf("search_codebase: invalid regex: %s", err), IsError: true}, nil
	}

	results := searchResults{limit: limit}
	root, err := os.OpenRoot(t.Root)
	if err != nil {
		return ToolResult{Content: fmt.Sprintf("search_codebase: %s", err), IsError: true}, nil
	}
	defer root.Close()

	walkErr := fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries silently
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel := filepath.FromSlash(path)
		if glob != "" {
			match, matchErr := matchSearchGlob(glob, rel, d.Name())
			if matchErr != nil || !match {
				return nil
			}
		}
		// A symlink's target may be outside the root; the ripgrep and
		// backend engines already refuse them, this one did not.
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if IsSecretFilePath(d.Name()) {
			return nil
		}
		data, readErr := computers.ReadLocalFile(root, rel, 1<<20)
		if readErr != nil {
			return nil
		}
		if !results.scan(ctx, re, rel, data) {
			return fs.SkipAll
		}
		return nil
	})
	if ctx.Err() != nil {
		return ToolResult{}, ctx.Err()
	}
	if walkErr != nil && walkErr != filepath.SkipAll {
		return ToolResult{Content: fmt.Sprintf("search_codebase: %s", walkErr), IsError: true}, nil
	}
	return results.result(pattern, "go-fallback"), nil
}

// skippedDirs are conventional names that almost always contain bulk junk
// rather than source code. Saves the fallback walker from grinding through
// node_modules and friends.
var skippedDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	"node_modules": true,
	"vendor":       true,
	"__pycache__":  true,
	".venv":        true,
	"dist":         true,
	"build":        true,
	"target":       true, // Rust
	".idea":        true,
	".vscode":      true,
}

func shouldSkipDir(name string) bool { return skippedDirs[name] }

func matchSearchGlob(glob, rel, base string) (bool, error) {
	rel = filepath.ToSlash(rel)
	if ok, err := path.Match(glob, rel); err != nil || ok {
		return ok, err
	}
	if strings.HasPrefix(glob, "**/") {
		if ok, err := path.Match(strings.TrimPrefix(glob, "**/"), base); err != nil || ok {
			return ok, err
		}
	}
	return path.Match(glob, base)
}
