package jobs

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pcgit "github.com/packetcode/packetcode/internal/git"
	"github.com/packetcode/packetcode/internal/tools"
)

type managedTrees struct {
	root, key, dir, metadata string
}

// Use the same canonical repository key used by createWorktree. Refuse to
// operate from a subdirectory because a transfer can affect the entire tree.
func managedRoot(ctx context.Context, root, dir string) (managedTrees, error) {
	var trees managedTrees
	top, _, err := gitOutput(ctx, "git", root, "rev-parse", "--show-toplevel")
	if err != nil {
		return trees, errors.New("cannot find the project repository")
	}
	a, err := os.Stat(top)
	b, e := os.Stat(root)
	if err != nil || e != nil || !os.SameFile(a, b) {
		return trees, errors.New("open PacketCode at the repository root to manage worktrees")
	}
	key := repoWorktreeKey(top)
	for _, path := range []string{dir, filepath.Join(dir, "metadata"), filepath.Join(dir, "metadata", key), filepath.Join(dir, key)} {
		if err := validateExistingDir(path, "worktree directory"); err != nil {
			return trees, err
		}
	}
	return managedTrees{root: top, key: key, dir: filepath.Join(dir, key), metadata: filepath.Join(dir, "metadata", key)}, nil
}

func (t managedTrees) resolve(id string) (pcgit.Worktree, error) {
	var out pcgit.Worktree
	raw := strings.TrimPrefix(id, "fork-")
	if _, err := hex.DecodeString(raw); len(raw) != 8 || err != nil {
		return out, errors.New("use the full ID shown by /worktree")
	}
	path := filepath.Join(t.dir, id)
	if err := validateExistingDir(path, "managed checkout"); err != nil {
		return out, err
	}
	metadata := filepath.Join(t.metadata, id+".json")
	fi, err := os.Lstat(metadata)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 32768 {
		return out, errors.New("missing or invalid worktree metadata")
	}
	data, err := os.ReadFile(metadata)
	if err != nil {
		return out, err
	}
	var record worktreeSentinel
	if json.Unmarshal(data, &record) != nil || record.JobID != id || record.RepoKey != t.key || record.RepoRoot != t.root ||
		filepath.Clean(record.Path) != path || record.Branch != "packetcode-job-"+id {
		return out, errors.New("worktree does not match its registration")
	}
	if _, err := hex.DecodeString(record.Base); err != nil || (len(record.Base) != 40 && len(record.Base) != 64) {
		return out, errors.New("invalid worktree base")
	}
	return pcgit.Worktree{Root: t.root, Path: path, Branch: record.Branch, Base: record.Base}, nil
}

// ManagedWorktrees lists only checkouts registered under this repository's
// private metadata directory. A manual git worktree add is never a candidate.
func ManagedWorktrees(ctx context.Context, root, dir string) ([]string, error) {
	trees, err := managedRoot(ctx, root, dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(trees.metadata)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			continue
		}
		if _, err := trees.resolve(id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// ManageWorktree revalidates the job, private registration and both Git
// checkouts on every invocation. An empty fingerprint always means preview.
func (m *Manager) ManageWorktree(ctx context.Context, root, dir, id, action, fingerprint string) (pcgit.Transfer, error) {
	var empty pcgit.Transfer
	trees, err := managedRoot(ctx, root, dir)
	if err != nil {
		return empty, err
	}
	tree, err := trees.resolve(id)
	if err != nil {
		return empty, err
	}
	if !strings.HasPrefix(id, "fork-") {
		if m == nil {
			return empty, errors.New("job state unavailable")
		}
		job, ok := m.Get(id)
		if !ok || !job.State.IsTerminal() || job.ComputerID != "" || !job.AllowWrite || job.WorktreePath != tree.Path || job.WorktreeBranch != tree.Branch || job.WorktreeBase != tree.Base {
			return empty, errors.New("need a finished local write job matching this checkout")
		}
	}
	plan, err := tree.Transfer(ctx, action, fingerprint, tools.IsSecretFilePath)
	if err == nil && action == "cleanup" && fingerprint != "" {
		if err := os.Remove(filepath.Join(trees.metadata, id+".json")); err != nil {
			return plan, fmt.Errorf("checkout removed, could not remove its registration: %w", err)
		}
	}
	return plan, err
}
