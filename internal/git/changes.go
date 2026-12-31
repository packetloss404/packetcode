package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	Tracked   = "tracked"
	Staged    = "staged"
	Unstaged  = "unstaged"
	Untracked = "untracked"
	maxPatch  = 256 << 10
	maxList   = 2 << 20
)

// Change describes one side of the index. A partially staged path occurs twice.
type Change struct {
	Root, Group, Path, Stats string
	ProjectPath              string // empty outside the dispatch directory
}

type repo struct {
	root    string
	options []string
	index   string // optional private index for worktree previews
}

// read never shells out through a pager, external diff driver or textconv.
// Bound output even for a single very large path and kill on overflow.
func (r repo) read(ctx context.Context, limit int, args ...string) ([]byte, error) {
	return r.run(ctx, nil, limit, args...)
}

func (r repo) run(ctx context.Context, input []byte, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append(r.options, args...)...)
	cmd.Dir = r.root
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	if r.index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+r.index)
	}
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(out, int64(limit)+1))
	if err != nil || len(data) > limit {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("git output exceeds %d KiB, narrow the selection or inspect it locally", limit>>10)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, waitErr
}

func openRepo(ctx context.Context, dir string) (repo, error) {
	r := repo{root: dir, options: []string{"--no-pager", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "submodule.recurse=false", "-c", "diff.relative=false", "-c", "core.quotePath=false"}}
	root, err := r.read(ctx, 32768, "rev-parse", "--show-toplevel")
	if err != nil {
		return r, errors.New("cannot open a local Git worktree")
	}
	r.root = strings.TrimSuffix(string(root), "\n")
	// Even a read-only worktree diff can invoke a configured clean filter.
	keys, err := r.read(ctx, 64<<10, "config", "--null", "--name-only", "--get-regexp", `^filter\..*\.(clean|smudge|process)$`)
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return r, errors.New("cannot check Git filters")
	}
	for _, key := range strings.Split(string(keys), "\x00") {
		if key == "" {
			continue
		}
		if strings.ContainsAny(key, "=\r\n") {
			return r, errors.New("unsupported Git filter name")
		}
		r.options = append(r.options, "-c", key+"=", "-c", key[:strings.LastIndexByte(key, '.')]+".required=false")
	}
	return r, nil
}

func diffArgs(group string) []string {
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=dirty"}
	if group == Staged {
		args = append(args, "--cached")
	}
	return args
}

// Changes lists the entire worktree, even when invoked from a subdirectory.
func Changes(ctx context.Context, dir, scope string) ([]Change, error) {
	r, err := openRepo(ctx, dir)
	if err != nil {
		return nil, err
	}
	// Let Git normalize symlinks, Windows short paths and the current
	// repository prefix. Lexical comparisons with the Go cwd can disagree.
	subdir, err := (repo{root: dir, options: r.options}).read(ctx, 32768, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(string(subdir), "\n")
	var changes []Change
	for _, group := range []string{Staged, Unstaged, Untracked} {
		if (scope == Tracked && group == Untracked) || (scope != "" && scope != Tracked && scope != group) {
			continue
		}
		args := append(diffArgs(group), "--numstat", "-z", "--")
		if group == Untracked {
			args = []string{"ls-files", "--others", "--exclude-standard", "-z", "--"}
		}
		data, err := r.read(ctx, maxList, args...)
		if err != nil {
			return nil, fmt.Errorf("cannot list %s changes: %w", group, err)
		}
		for len(data) > 0 {
			row, rest, ok := bytes.Cut(data, []byte{0})
			if !ok {
				return nil, errors.New("incomplete Git file list")
			}
			data = rest
			c := Change{Root: r.root, Group: group, Stats: "new", Path: string(row)}
			if group != Untracked {
				fields := strings.SplitN(c.Path, "\t", 3)
				if len(fields) != 3 {
					return nil, errors.New("invalid Git change statistics")
				}
				c.Path = fields[2]
				c.Stats = "+" + fields[0] + " −" + fields[1]
				if fields[0] == "-" {
					c.Stats = "binary"
				}
			}
			if !filepath.IsLocal(c.Path) {
				return nil, errors.New("unsupported Git path")
			}
			if rel, ok := strings.CutPrefix(c.Path, prefix); ok && filepath.IsLocal(rel) {
				c.ProjectPath = rel
			}
			changes = append(changes, c)
			if len(changes) > 10000 {
				return nil, errors.New("over 10000 changes, narrow the selection")
			}
		}
	}
	return changes, nil
}

// Patch refreshes only the selected side and treats the name as a literal path.
func (c Change) Patch(ctx context.Context) (string, error) {
	if !filepath.IsLocal(c.Path) {
		return "", errors.New("invalid Git path")
	}
	r, err := openRepo(ctx, c.Root)
	if err != nil || r.root != c.Root {
		return "", errors.New("worktree no longer available")
	}
	if c.Group == Untracked {
		return c.previewNew(ctx, r)
	}
	data, err := r.read(ctx, maxPatch, append(diffArgs(c.Group), "--patch", "--", c.Path)...)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("change no longer present. Refresh the list")
	}
	return string(data), nil
}

func (c Change) previewNew(ctx context.Context, r repo) (string, error) {
	listed, err := r.read(ctx, 32768, "ls-files", "--others", "--exclude-standard", "-z", "--", c.Path)
	if err != nil || string(listed) != c.Path+"\x00" {
		return "", errors.New("path is no longer untracked")
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	st, err := root.Lstat(c.Path)
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("only regular files can be previewed")
	}
	f, err := root.Open(c.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return "", errors.New("file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPatch+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxPatch {
		return "", errors.New("file exceeds 256 KiB preview limit")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "Binary file", nil
	}
	if len(data) == 0 {
		return "Empty file", nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	return fmt.Sprintf("@@ -0,0 +1,%d @@\n+", len(lines)) + strings.Join(lines, "\n+"), nil
}
