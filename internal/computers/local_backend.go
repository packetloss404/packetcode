package computers

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/packetcode/packetcode/internal/procrun"
	"github.com/packetcode/packetcode/internal/sandbox"
)

// LocalBackend preserves PacketCode's existing project-root confinement while
// satisfying the same contract as an SSH computer.
type LocalBackend struct {
	root         string
	realRoot     string
	rootInfo     os.FileInfo
	shellProfile sandbox.Profile
}

// WithShellProfile returns a private backend for an execution tool. Other
// users of the local filesystem backend cannot change the shell profile.
func (b *LocalBackend) WithShellProfile(p sandbox.Profile) *LocalBackend {
	clone := *b
	clone.shellProfile = p
	return &clone
}

func NewLocalBackend(root string) (*LocalBackend, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("local backend: resolve root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("local backend: resolve root symlinks: %w", err)
	}
	// Stat through a handle. On Windows an ordinary path-based Stat may
	// defer obtaining the file ID until the first SameFile comparison.
	dir, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, fmt.Errorf("local backend: open root: %w", err)
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil {
		return nil, fmt.Errorf("local backend: inspect root: %w", err)
	}
	// Preserve the caller's lexical spelling (notably Windows short paths)
	// for backups and user-facing results. Individual resolutions still use
	// EvalSymlinks before trusting a path.
	return &LocalBackend{root: filepath.Clean(abs), realRoot: filepath.Clean(resolved), rootInfo: info}, nil
}

func (b *LocalBackend) ComputerID() string { return "local" }
func (b *LocalBackend) Kind() Kind         { return KindLocal }
func (b *LocalBackend) Root() string       { return b.root }
func (b *LocalBackend) Close() error       { return nil }

func (b *LocalBackend) Resolve(ctx context.Context, name string, forWrite bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p, err := b.resolve(name, forWrite)
	if err != nil {
		return "", err
	}
	if forWrite {
		return p.logical, nil
	}
	return p.real, nil
}

func (b *LocalBackend) resolveExisting(name string) (string, error) {
	p, err := b.resolve(name, false)
	return p.real, err
}

type localPath struct {
	logical string // user spelling, retained for backups and stale-write tracking
	real    string // canonical name for opening relative to realRoot
}

// Resolve each existing component before descending. Checking just the
// final target misses an outside parent that links back into the project.
// Lstat distinguishes a missing write target from a dangling link.
func (b *LocalBackend) resolve(name string, forWrite bool) (localPath, error) {
	if strings.TrimSpace(name) == "" {
		return localPath{}, fmt.Errorf("path is empty")
	}
	candidate := filepath.Clean(name)
	if !filepath.IsAbs(candidate) {
		if !filepath.IsLocal(candidate) {
			return localPath{}, fmt.Errorf("path outside project root: %s", name)
		}
		candidate = filepath.Join(b.root, candidate)
	}
	rel, err := filepath.Rel(b.root, candidate)
	if err != nil || !filepath.IsLocal(rel) {
		return localPath{}, fmt.Errorf("path outside project root: %s", name)
	}
	if st, err := os.Stat(b.root); err != nil || !os.SameFile(b.rootInfo, st) {
		return localPath{}, fmt.Errorf("project root changed")
	}
	real := b.realRoot
	for {
		part, rest, more := strings.Cut(rel, string(filepath.Separator))
		next := filepath.Join(real, part)
		info, err := os.Lstat(next)
		if err != nil {
			if forWrite && os.IsNotExist(err) {
				return localPath{candidate, filepath.Join(real, rel)}, nil
			}
			return localPath{}, err
		}
		link := info.Mode()&os.ModeSymlink != 0
		// EvalSymlinks also expands Windows short names. Keep checking the
		// canonical leaf so aliases cannot bypass secret filename filters.
		if link || (!more && runtime.GOOS == "windows") {
			next, err = filepath.EvalSymlinks(next)
			if err != nil {
				return localPath{}, err
			}
			if !LocalPathWithin(b.realRoot, next) {
				return localPath{}, fmt.Errorf("path %q resolves outside project root", name)
			}
			if link && !more && forWrite {
				return localPath{}, fmt.Errorf("cannot replace a symlink")
			}
			info, err = os.Stat(next)
			if err != nil {
				return localPath{}, err
			}
		}
		if !more {
			if !info.Mode().IsRegular() && (forWrite || !info.IsDir()) {
				return localPath{}, fmt.Errorf("local path requires a regular file")
			}
			return localPath{candidate, next}, nil
		}
		if !info.IsDir() {
			return localPath{}, fmt.Errorf("parent is not a directory: %s", next)
		}
		real, rel = next, rest
	}
}

// LocalPathWithin is lexical only. Use LocalBackend.Resolve before trusting
// a workspace path that may contain symlinks.
func LocalPathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && filepath.IsLocal(rel)
}

// OpenRoot pins the workspace directory for a complete scan or operation.
func (b *LocalBackend) OpenRoot() (*os.Root, error) {
	dir, err := os.OpenRoot(b.realRoot)
	if err != nil {
		return nil, err
	}
	if st, err := dir.Stat("."); err != nil || !os.SameFile(b.rootInfo, st) {
		_ = dir.Close()
		return nil, fmt.Errorf("project root changed")
	}
	return dir, nil
}

func (b *LocalBackend) ReadFile(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := b.resolveExisting(name)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(b.realRoot, resolved)
	if err != nil {
		return nil, err
	}
	root, err := b.OpenRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := ReadLocalFile(root, rel, maxReadFileBytes)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}

// ReadLocalFile reads a root-relative regular file. Workspace scans pass a
// smaller limit than read_file and reuse the root for the entire walk.
func ReadLocalFile(root *os.Root, name string, limit int64) ([]byte, error) {
	if limit < 0 || limit > maxReadFileBytes {
		return nil, fmt.Errorf("invalid local read limit")
	}
	// Inspect before opening: opening a FIFO can block before a context can
	// be checked. Inspect the opened handle again for replacement/growth.
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if err := checkLocalReadFile(info, limit); err != nil {
		return nil, err
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("local file changed during open")
	}
	if err := checkLocalReadFile(opened, limit); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("local file exceeds %d-byte read limit", limit)
	}
	return data, nil
}

func checkLocalReadFile(info os.FileInfo, limit int64) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("local read requires a regular file")
	}
	if info.Size() > limit {
		return fmt.Errorf("local file exceeds %d-byte read limit", limit)
	}
	return nil
}

func (b *LocalBackend) WriteFile(ctx context.Context, name string, data []byte) error {
	return b.WriteFileChecked(ctx, name, data, nil)
}

// WriteFileChecked verifies the old image at the last possible point before
// replacement. Other backends keep their own write and approval semantics.
func (b *LocalBackend) WriteFileChecked(ctx context.Context, name string, data []byte, check func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := b.resolve(name, true)
	if err != nil {
		return err
	}
	root, err := b.OpenRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	parent, err := filepath.Rel(root.Name(), filepath.Dir(p.real))
	if err != nil {
		return err
	}
	if err := root.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	leaf := filepath.Base(p.real)
	mode := os.FileMode(0644)
	if info, statErr := dir.Lstat(leaf); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("local write requires a regular file")
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	tmpName := ".write." + rand.Text() + ".tmp"
	tmp, err := dir.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	defer func() { _ = dir.Remove(tmpName) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	// Keep the commit and cleanup on the pinned directory, even if an
	// ancestor was changed while writing or during a stale-write check.
	latest, err := b.resolve(name, true)
	if err != nil {
		return err
	}
	parentInfo, err := dir.Stat(".")
	if err != nil {
		return err
	}
	current, err := root.Stat(parent)
	if err != nil || !os.SameFile(parentInfo, current) || latest.real != p.real {
		return fmt.Errorf("write target changed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := dir.Rename(tmpName, leaf); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

func (b *LocalBackend) ReadDir(ctx context.Context, name string) ([]FileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := b.resolveExisting(name)
	if err != nil {
		return nil, err
	}
	root, err := b.OpenRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(root.Name(), resolved)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(rel)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(rel))
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(entries))
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		out = append(out, FileEntry{Name: entry.Name(), Size: info.Size(), Mode: info.Mode(), IsDir: entry.IsDir()})
	}
	return out, nil
}

func (b *LocalBackend) Execute(ctx context.Context, command, cwd string, output io.Writer) (ExecResult, error) {
	if strings.TrimSpace(cwd) == "" {
		cwd = "."
	}
	resolved, err := b.resolveExisting(cwd)
	if err != nil {
		return ExecResult{}, err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.Dir = resolved
	if err := b.shellProfile.Wrap(cmd, b.realRoot); err != nil {
		return ExecResult{}, fmt.Errorf("shell sandbox: %w", err)
	}
	defer sandbox.Release(cmd)
	teardown := procrun.ConfigureTreeCancelRecorder(cmd)
	// After ConfigureTreeCancelRecorder, which replaces SysProcAttr: os/exec
	// re-quotes the /C argument for cmd.exe, which then passes the escaped
	// quotes through literally, so `echo "hi"` printed \"hi\" and the
	// PowerShell form the tool description recommends ran nothing at all.
	applyShellCommandLine(cmd, command)
	shell, runErr := startShell(cmd, nil, output)
	if runErr == nil {
		runErr = shell.Wait()
	}
	if runErr == nil {
		return ExecResult{ExitCode: 0}, nil
	}
	// The cancellation check must come FIRST. Killing the tree makes the child
	// exit non-zero, so cmd.Run reports an *exec.ExitError even though the
	// command did not choose that status -- testing for ExitError first would
	// return a meaningless exit code and, worse, discard the teardown evidence
	// entirely.
	if ctx.Err() != nil {
		// Report what the teardown managed, not merely that one was asked
		// for: the caller has to tell a user whether the command stopped.
		res := ExecResult{ExitCode: -1}
		if outcome, ran := teardown(); ran {
			res.Teardown = &outcome
		}
		return res, nil
	}
	if exitErr, ok := runErr.(*exec.ExitError); ok {
		return ExecResult{ExitCode: exitErr.ExitCode()}, nil
	}
	return ExecResult{}, runErr
}
