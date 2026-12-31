package tools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/config"
)

const (
	maxMapPaths     = 20000
	maxMapListBytes = 2 << 20
	maxMapFileBytes = 256 << 10
)

var errMapExcludes = errors.New("cannot verify workspace exclusions with Git")

// Git can report an unreadable or symlinked ignore file as a warning and
// still exit zero. Fail closed without storing or forwarding stderr.
type mapGitWarnings struct{}

func (mapGitWarnings) Write([]byte) (int, error) { return 0, errMapExcludes }

func mapSafePath(name string) bool {
	if !fs.ValidPath(name) || !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, "\\:") ||
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		if strings.HasPrefix(part, ".") || shouldSkipDir(part) || IsSecretFilePath(part) ||
			strings.HasPrefix(part, "id_rsa") || strings.HasPrefix(part, "id_ed25519") {
			return false
		}
		switch part {
		case "bin", "obj", "out", "coverage", "venv", "third_party", "credentials", "secrets", "private_keys":
			return false
		}
	}
	return true
}

// Check the path again at open time. A Git listing is a hint, never authority
// to read through a symlink, junction, socket or device.
func readMapFile(root *os.Root, name string, remaining *int) ([]byte, bool) {
	name = filepath.FromSlash(name)
	for p := filepath.Dir(name); p != "."; p = filepath.Dir(p) {
		if st, err := root.Lstat(p); err != nil || !st.IsDir() {
			return nil, false
		}
	}
	st, err := root.Lstat(name)
	limit := min(*remaining, maxMapFileBytes)
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return nil, false
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	*remaining -= len(data)
	return data, err == nil && len(data) <= limit && utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

func mapSourceNames(ctx context.Context, root *os.Root, dir string) ([]string, error) {
	worktree := false
	for p := dir; ; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(p, ".git")); !os.IsNotExist(err) {
			worktree = true
			break
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	var names []string
	var err error
	if worktree {
		names, err = gitMapNames(ctx, dir, true)
	} else {
		names, err = walkMapNames(ctx, root)
		if errors.Is(err, errMapExcludes) {
			names, err = gitMapNames(ctx, dir, false)
		}
	}
	if err != nil {
		return nil, err
	}
	// The application home can be a visible directory in the workspace.
	home, err := config.ResolveHomeDir()
	if err != nil {
		return nil, errors.New("cannot resolve PacketCode data directory")
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	// Starting a chat inside a state directory must not turn saved jobs
	// or chats into project sources. Managed checkouts are real projects.
	if computers.LocalPathWithin(home, dir) {
		trees := filepath.Join(home, "worktrees")
		if dir == trees || !computers.LocalPathWithin(trees, dir) {
			return nil, errors.New("cannot scan PacketCode state directories")
		}
	}
	if computers.LocalPathWithin(dir, home) {
		filtered := names[:0]
		for _, name := range names {
			if !computers.LocalPathWithin(home, filepath.Join(dir, name)) {
				filtered = append(filtered, name)
			}
		}
		names = filtered
	}
	return names, nil
}

// Git's own ignore engine handles negation, nested .gitignore files, linked
// worktrees and global excludes. An empty index applies exclusions even to a
// previously tracked file. Never fall back to an unfiltered walk on error.
func gitMapNames(ctx context.Context, dir string, worktree bool) ([]string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	tmp, err := os.MkdirTemp("", ".packetcode-map-*")
	if err != nil {
		return nil, errMapExcludes
	}
	defer os.RemoveAll(tmp)
	args := []string{"--no-pager", "--no-optional-locks", "-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "submodule.recurse=false"}
	if !worktree {
		// A source archive can retain .gitignore without the .git directory.
		// Provide empty metadata privately, without running git init, using
		// templates, or creating anything in the user's workspace.
		if os.Mkdir(filepath.Join(tmp, "objects"), 0700) != nil ||
			os.Mkdir(filepath.Join(tmp, "refs"), 0700) != nil ||
			os.WriteFile(filepath.Join(tmp, "HEAD"), []byte("ref: refs/heads/main\n"), 0600) != nil {
			return nil, errMapExcludes
		}
		args = append(args, "--git-dir="+tmp, "--work-tree="+dir)
	}
	args = append(args, "ls-files", "-z", "--others", "--exclude-standard", "--exclude=.*/")
	for name := range skippedDirs {
		args = append(args, "--exclude="+name+"/")
	}
	cmd := localToolCommand(ctx, dir, "git", args...)
	if cmd == nil {
		return nil, errMapExcludes
	}
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	cmd.Stderr = mapGitWarnings{}
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errMapExcludes
	}
	data, err := io.ReadAll(io.LimitReader(out, maxMapListBytes+1))
	if err != nil || len(data) > maxMapListBytes {
		cancel()
	}
	waitErr := cmd.Wait()
	if len(data) > maxMapListBytes || bytes.Count(data, []byte{0}) > maxMapPaths {
		return nil, errors.New("workspace too large for repository map")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if waitErr != nil || err != nil {
		return nil, errMapExcludes
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), nil
}

// Plain source trees don't require Git. Stop as soon as an ignore file
// requires Git's matching rules. Nested repositories belong to other roots.
func walkMapNames(ctx context.Context, root *os.Root) ([]string, error) {
	var names []string
	remaining := maxMapPaths
	var visit func(string) error
	visit = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := root.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
			return nil
		}
		if _, err := root.Lstat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
			return errMapExcludes
		}
		f, err := root.Open(dir)
		if err != nil {
			return nil
		}
		entries, err := f.ReadDir(remaining + 1)
		_ = f.Close()
		if err != nil && err != io.EOF {
			return errors.New("cannot list local workspace")
		}
		remaining -= len(entries)
		if remaining < 0 {
			return errors.New("workspace too large for repository map")
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := filepath.Join(dir, entry.Name())
			if !mapSafePath(filepath.ToSlash(name)) {
				continue
			}
			if entry.IsDir() {
				if err := visit(name); err != nil {
					return err
				}
			} else if entry.Type().IsRegular() {
				names = append(names, filepath.ToSlash(name))
			}
		}
		return nil
	}
	err := visit(".")
	return names, err
}
