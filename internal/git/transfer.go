package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Worktree identifies one managed checkout. The job layer verifies ownership
// against its private metadata. This layer verifies Git's live view of it.
type Worktree struct {
	Root, Path, Branch, Base string
}

type Transfer struct {
	Fingerprint                string
	Target, Head, Branch, Path string
	Files                      []string
}

func (r repo) value(ctx context.Context, args ...string) (string, error) {
	b, err := r.read(ctx, 32768, args...)
	return strings.TrimSuffix(string(b), "\n"), err
}

func sameDirectory(a, b string) bool {
	x, err := os.Stat(a)
	y, other := os.Stat(b)
	return err == nil && other == nil && x.IsDir() && y.IsDir() && os.SameFile(x, y)
}

func (w Worktree) open(ctx context.Context) (repo, repo, error) {
	var dst, src repo
	// Inherited Git overrides can silently redirect the index or checkout.
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY"} {
		if os.Getenv(key) != "" {
			return dst, src, fmt.Errorf("unset %s before managing worktrees", key)
		}
	}
	dst, err := openRepo(ctx, w.Root)
	if err != nil {
		return dst, src, err
	}
	if !sameDirectory(dst.root, w.Root) {
		return dst, src, errors.New("run /worktree from the project repository root")
	}
	src, err = openRepo(ctx, w.Path)
	if err != nil || !sameDirectory(src.root, w.Path) || sameDirectory(src.root, dst.root) {
		return dst, src, errors.New("managed checkout missing or moved")
	}
	rootGit, err := dst.value(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	sourceGit, e := src.value(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || e != nil || !sameDirectory(rootGit, sourceGit) {
		return dst, src, errors.New("worktree belongs to another repository")
	}
	branch, err := src.value(ctx, "symbolic-ref", "-q", "HEAD")
	if err != nil || branch != "refs/heads/"+w.Branch {
		return dst, src, errors.New("worktree branch changed")
	}
	// A copied or redirected .git file must not let cleanup target a different checkout.
	admin, err := src.value(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil || !sameDirectory(filepath.Dir(admin), filepath.Join(rootGit, "worktrees")) {
		return dst, src, errors.New("missing Git worktree registration")
	}
	location, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil {
		return dst, src, errors.New("cannot verify worktree back-reference")
	}
	back := strings.TrimRight(string(location), "\r\n")
	if !filepath.IsAbs(back) {
		back = filepath.Join(admin, back)
	}
	if filepath.Base(back) != ".git" || !sameDirectory(filepath.Dir(back), w.Path) {
		return dst, src, errors.New("worktree registration changed")
	}
	return dst, src, nil
}

func (r repo) requireClean(ctx context.Context, ignored bool) error {
	// Status deliberately omits assume-unchanged and sparse paths. A
	// clean status alone is insufficient evidence for a safe removal.
	tracked, err := r.read(ctx, 16<<20, "ls-files", "-v", "-z")
	if err != nil {
		return fmt.Errorf("cannot verify index flags: %w", err)
	}
	for row := range bytes.SplitSeq(tracked, []byte{0}) {
		if len(row) > 0 && row[0] != 'H' {
			return errors.New("unsupported index flags, check for sparse or assume-unchanged paths")
		}
	}
	args := []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none"}
	if ignored {
		args = append(args, "--ignored")
	}
	changes, err := r.read(ctx, maxList, args...)
	if err != nil {
		return fmt.Errorf("cannot check checkout state: %w", err)
	}
	if len(changes) > 0 {
		return errors.New("checkout has local changes or extra files")
	}
	return nil
}

const maxTransfer = 16 << 20

// Build a single patch covering committed, staged, unstaged and new files.
// Intent-to-add entries exist only in a temporary index. A real staging area
// may contain a different selection and must survive even a failed preview.
func (src repo) patchFrom(ctx context.Context, base, head string) ([]byte, error) {
	unresolved, err := src.read(ctx, maxList, "ls-files", "--unmerged", "-z")
	if err != nil || len(unresolved) > 0 {
		return nil, errors.New("resolve conflicts in the worktree first")
	}
	tmp, err := os.MkdirTemp("", "packetcode-transfer-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	src.index = filepath.Join(tmp, "index")
	if _, err = src.read(ctx, maxList, "read-tree", head); err != nil {
		return nil, errors.New("cannot prepare private Git index")
	}
	if _, err = src.read(ctx, maxList, "add", "--intent-to-add", "--", "."); err != nil {
		return nil, errors.New("cannot inspect new files")
	}
	return src.transferDiff(ctx, base)
}

func (src repo) transferDiff(ctx context.Context, revisions ...string) ([]byte, error) {
	args := []string{"diff", "--no-color", "--no-renames", "--binary", "--full-index", "--no-textconv", "--no-ext-diff", "--ignore-submodules=none", "--src-prefix=a/", "--dst-prefix=b/"}
	args = append(args, revisions...)
	patch, err := src.read(ctx, maxTransfer, append(args, "--")...)
	if err != nil {
		return nil, fmt.Errorf("cannot prepare worktree patch: %w", err)
	}
	return patch, nil
}

func (dst repo) inspectPatch(ctx context.Context, patch []byte, protected func(string) bool) ([]string, error) {
	if len(patch) == 0 {
		return nil, errors.New("no changes to transfer")
	}
	// Reject symlink and submodule transitions, including mode-only changes.
	for line := range bytes.Lines(patch) {
		if !bytes.HasPrefix(line, []byte("index ")) && !bytes.Contains(line, []byte("mode ")) {
			continue
		}
		if bytes.HasPrefix(line, []byte("index ")) || bytes.HasPrefix(line, []byte("new ")) || bytes.HasPrefix(line, []byte("deleted ")) || bytes.HasPrefix(line, []byte("old ")) {
			if bytes.HasSuffix(line, []byte(" 120000\n")) || bytes.HasSuffix(line, []byte(" 160000\n")) {
				return nil, errors.New("review symlinks or submodules with Git")
			}
		}
	}
	stats, err := dst.run(ctx, patch, maxList, "apply", "--numstat", "-z", "-")
	if err != nil {
		return nil, errors.New("cannot inspect patch paths")
	}
	var files []string
	for row := range bytes.SplitSeq(stats, []byte{0}) {
		if len(row) == 0 {
			continue
		}
		fields := strings.SplitN(string(row), "\t", 3)
		if len(fields) != 3 || !filepath.IsLocal(fields[2]) || strings.IndexFunc(fields[2], unicode.IsControl) >= 0 || protected(fields[2]) {
			return nil, errors.New("protected or unsupported path in patch, inspect it manually")
		}
		files = append(files, fields[2])
	}
	if len(files) == 0 || len(files) > 100 {
		return nil, errors.New("expected 1–100 changed paths, inspect this transfer with Git")
	}
	return files, nil
}

// Transfer re-derives the preview for each confirmation. No force reset,
// branch deletion, stash, three-way merge or automatic conflict resolution.
func (w Worktree) Transfer(ctx context.Context, action, expected string, protected func(string) bool) (Transfer, error) {
	var plan Transfer
	dst, src, err := w.open(ctx)
	if err != nil {
		return plan, err
	}
	head, err := src.value(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return plan, errors.New("missing worktree commit")
	}
	target, err := dst.value(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return plan, errors.New("missing project commit")
	}
	ref, err := dst.value(ctx, "symbolic-ref", "-q", "HEAD")
	if err != nil && action == "merge" {
		return plan, errors.New("switch to the destination branch first")
	}
	plan = Transfer{Head: head, Target: target, Branch: w.Branch, Path: w.Path}
	var patch []byte
	switch action {
	case "cleanup":
		if err := src.requireClean(ctx, true); err != nil {
			return plan, fmt.Errorf("cleanup refused (including ignored files): %w", err)
		}
	case "apply", "merge":
		if err := dst.requireClean(ctx, false); err != nil {
			return plan, fmt.Errorf("clean the destination first: %w", err)
		}
		for _, rev := range []string{head, target} {
			if _, err := dst.value(ctx, "merge-base", "--is-ancestor", w.Base, rev); err != nil {
				return plan, errors.New("worktree base no longer matches both histories")
			}
		}
		if action == "merge" {
			if err := src.requireClean(ctx, false); err != nil {
				return plan, errors.New("commit worktree changes first or use apply")
			}
			if _, err := dst.value(ctx, "merge-base", "--is-ancestor", target, head); err != nil {
				return plan, errors.New("branches diverged, only fast-forward merges are supported")
			}
			patch, err = src.transferDiff(ctx, target, head)
		} else {
			patch, err = src.patchFrom(ctx, w.Base, head)
		}
		if err != nil {
			return plan, err
		}
		plan.Files, err = dst.inspectPatch(ctx, patch, protected)
		if err != nil {
			return plan, err
		}
		if _, err := dst.run(ctx, patch, maxList, "apply", "--check", "--whitespace=nowarn", "-"); err != nil {
			return plan, errors.New("patch conflicts with the destination, resolve manually")
		}
	default:
		return plan, errors.New("unknown worktree action")
	}
	plan.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %q %q %x", w, action, ref, head, target, plan.Files, sha256.Sum256(patch))))
	if expected == "" {
		return plan, nil
	}
	if expected != plan.Fingerprint {
		return plan, errors.New("worktree or destination changed, preview again")
	}
	switch action {
	case "apply":
		_, err = dst.run(ctx, patch, maxList, "apply", "--whitespace=nowarn", "-")
	case "merge":
		_, err = dst.read(ctx, maxList, "merge", "--ff-only", "--no-autostash", "--no-edit", "--no-overwrite-ignore", head)
	case "cleanup":
		_, err = dst.read(ctx, maxList, "worktree", "remove", "--", w.Path)
	}
	if err != nil {
		return plan, fmt.Errorf("git could not finish %s, inspect both checkouts before retrying: %w", action, err)
	}
	return plan, nil
}
