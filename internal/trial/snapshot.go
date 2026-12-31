// Package trial compares named Go tests on two local, immutable Git trees.
package trial

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/procrun"
)

const maxTree = 64 << 20
const maxFiles = 16384

var (
	oidPattern    = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
	revPattern    = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./~^-]{0,159}$`)
	modulePattern = regexp.MustCompile(`(?m)^module[ \t]+([a-zA-Z0-9._/-]+)[ \t]*(?://[^\n]*)?\r?$`)
	errTree       = errors.New("unsupported Git tree or snapshot limit exceeded")
	errChanged    = errors.New("checkout contents changed")
)

type entry struct {
	Path, Mode, OID string
	Size            int
}

type snapshot struct {
	Commit string
	Files  []entry
}

func systemEnv() []string {
	var out []string
	for _, name := range []string{"PATH", "SystemRoot", "WINDIR", "PATHEXT", "ComSpec"} {
		if value, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+value)
		}
	}
	return out
}

// Only read objects. In particular, do not apply replace refs, smudge
// filters, export substitutions, checkout hooks or partial clone fetches.
func git(ctx context.Context, root, input string, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--no-pager", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = root
	cmd.Env = append(systemEnv(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(input)
	buf := procrun.NewBoundedBuffer(limit)
	cmd.Stdout = buf
	procrun.ConfigureTreeCancel(cmd)
	if err := cmd.Run(); err != nil || ctx.Err() != nil || buf.Truncated() {
		return nil, errors.New("cannot read bounded local Git objects")
	}
	return buf.Bytes(), nil
}

func regularPath(name string) bool {
	if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\r\n") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func readSnapshot(ctx context.Context, root, revision string) (snapshot, error) {
	var s snapshot
	if !revPattern.MatchString(revision) {
		return s, errors.New("expected a local commit, branch or tag")
	}
	raw, err := git(ctx, root, "", 128, "rev-parse", "--verify", "--end-of-options", revision+"^{commit}")
	s.Commit = strings.TrimSpace(string(raw))
	if err != nil || !oidPattern.MatchString(s.Commit) {
		return s, errors.New("cannot resolve a local commit")
	}
	raw, err = git(ctx, root, "", 4<<20, "ls-tree", "--full-tree", "-rlz", s.Commit)
	if err != nil {
		return s, err
	}
	budget := maxTree
	for len(raw) > 0 {
		var record []byte
		var ok bool
		record, raw, ok = bytes.Cut(raw, []byte{0})
		header, name, _ := strings.Cut(string(record), "\t")
		fields := strings.Fields(header)
		if !ok || len(fields) != 4 || len(s.Files) >= maxFiles || !regularPath(name) || fields[1] != "blob" ||
			(fields[0] != "100644" && fields[0] != "100755") || !oidPattern.MatchString(fields[2]) {
			return s, errTree
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 || size > budget {
			return s, errTree
		}
		budget -= size
		s.Files = append(s.Files, entry{name, fields[0], fields[2], size})
	}
	return s, nil
}

func (s snapshot) inputs(ctx context.Context, root, pkg string, fixtures []string) (string, []entry, error) {
	var module string
	var inputs []entry
	dir := strings.TrimPrefix(pkg, "./")
	wanted := map[string]bool{}
	for _, name := range fixtures {
		if !regularPath(name) {
			return "", nil, errors.New("declare repository-relative fixture files")
		}
		wanted[name] = true
	}
	tests := 0
	for _, e := range s.Files {
		if e.Path == "go.mod" {
			data, err := git(ctx, root, "", 1<<20, "cat-file", "blob", e.OID)
			m := modulePattern.FindSubmatch(data)
			if err != nil || m == nil {
				return "", nil, errors.New("need a root Go module")
			}
			module = string(m[1])
		} else if path.Base(e.Path) == "go.mod" && strings.HasPrefix(dir+"/", path.Dir(e.Path)+"/") {
			return "", nil, errors.New("nested modules are unsupported")
		}
		isTest := path.Dir(e.Path) == dir && strings.HasSuffix(e.Path, "_test.go")
		if isTest {
			tests++
		}
		if isTest || wanted[e.Path] {
			inputs = append(inputs, e)
			delete(wanted, e.Path)
		}
	}
	if module == "" || tests == 0 || len(wanted) > 0 {
		return "", nil, errors.New("missing root module, test files or declared fixture")
	}
	return path.Join(module, dir), inputs, nil
}

// Materialize a detached checkout directly from canonical blobs. There is
// no .git link to the user's worktree and no repository-written cleanup ID.
func (s snapshot) checkout(ctx context.Context, root, dest string) ([32]byte, error) {
	var empty [32]byte
	var ids strings.Builder
	for _, e := range s.Files {
		fmt.Fprintln(&ids, e.OID)
	}
	raw, err := git(ctx, root, ids.String(), maxTree+(2<<20), "cat-file", "--batch")
	if err != nil {
		return empty, err
	}
	target, err := os.OpenRoot(dest)
	if err != nil {
		return empty, errTree
	}
	defer target.Close()
	for _, e := range s.Files {
		header, rest, ok := bytes.Cut(raw, []byte{'\n'})
		if ctx.Err() != nil || !ok || string(header) != fmt.Sprintf("%s blob %d", e.OID, e.Size) || len(rest) <= e.Size || rest[e.Size] != '\n' {
			return empty, errTree
		}
		name := filepath.FromSlash(e.Path)
		if err := target.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return empty, errTree
		}
		mode := fs.FileMode(0600)
		if e.Mode == "100755" {
			mode = 0700
		}
		f, err := target.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return empty, errTree
		}
		_, err = f.Write(rest[:e.Size])
		if f.Close() != nil || err != nil {
			return empty, errTree
		}
		raw = rest[e.Size+1:]
	}
	if len(raw) != 0 {
		return empty, errTree
	}
	return treeDigest(ctx, dest)
}

// Check all tracked contents and additions around hooks and test execution.
// A changed test, introduced helper or redirected fixture invalidates the run.
func treeDigest(ctx context.Context, dir string) ([32]byte, error) {
	var sum [32]byte
	root, err := os.OpenRoot(dir)
	if err != nil {
		return sum, errChanged
	}
	defer root.Close()
	h := sha256.New()
	budget := int64(maxTree)
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil || count > maxFiles*2 {
			return errChanged
		}
		count++
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > budget {
			return errChanged
		}
		budget -= info.Size()
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return errChanged
		}
		defer f.Close()
		fmt.Fprintf(h, "%q %d %d\n", name, info.Mode(), info.Size())
		if n, err := io.Copy(h, io.LimitReader(f, info.Size()+1)); err != nil || n != info.Size() {
			return errChanged
		}
		return nil
	})
	if err != nil {
		return sum, errChanged
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}
