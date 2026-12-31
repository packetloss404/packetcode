package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/provider"
)

// Checkpoint is valid only while the live native edit stack is intact.
type Checkpoint struct {
	owner  *BackupManager
	epoch  uint64
	depth  int
	shadow int
	totals coverageTotals
}

func (b *BackupManager) Checkpoint() Checkpoint {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.checkpoint()
}

func (b *BackupManager) checkpoint() Checkpoint {
	return Checkpoint{b, b.epoch, len(b.stack), b.work.offset + len(b.work.batches), b.work.totals}
}

// RecordWrite records the intended post-image, never a later read of a file
// that might already have been changed by an editor or another agent.
func (b *BackupManager) RecordWrite(path string, data []byte) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.stack) == 0 {
		return
	}
	e := &b.stack[len(b.stack)-1]
	if e.original != abs {
		return
	}
	dir, err := e.openParent()
	if err != nil {
		// A failed post-write inspection must not enable an unchecked undo.
		e.parent = nil
		return
	}
	defer dir.Close()
	st, err := dir.Lstat(filepath.Base(abs))
	if err != nil || !st.Mode().IsRegular() {
		e.parent = nil
		return
	}
	e.after = sha256.Sum256(data)
	e.writtenSize = int64(len(data))
	if b.reads == nil {
		b.reads = make(map[string]fileVersion)
	}
	b.reads[versionKey(abs)] = stamp(st, e.after)
	e.writtenMode = st.Mode().Perm()
	e.recorded = true
}

func (p Checkpoint) valid() bool {
	return p.owner != nil && p.epoch == p.owner.epoch && p.depth <= len(p.owner.stack) && p.shadow >= p.owner.work.offset && p.shadow <= p.owner.work.offset+len(p.owner.work.batches)
}

// Paths lists the affected local edits for the confirmation screen.
func (p Checkpoint) Paths() []string {
	if p.owner == nil {
		return nil
	}
	b := p.owner
	b.mu.Lock()
	defer b.mu.Unlock()
	return p.paths()
}

func (p Checkpoint) paths() []string {
	if !p.valid() {
		return nil
	}
	var names []string
	for _, e := range p.edits() {
		if !e.recorded {
			return nil
		}
		names = append(names, e.original)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Rewind starts a new session just before a user message. The original keeps
// all usage, history and provider cache lineage. Recheck the preview under
// lock so a delayed selection cannot truncate an unrelated conversation.
func (m *Manager) Rewind(id string, version time.Time, index int, root string, files *Checkpoint) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.current
	if cur == nil || cur.ID != id || !cur.UpdatedAt.Equal(version) || index < 0 || index >= len(cur.Messages) || cur.Messages[index].Role != provider.RoleUser {
		return nil, errors.New("checkpoint changed, open /rewind again")
	}
	now := time.Now().UTC()
	next := &Session{FormatVersion: currentFormatVersion, ID: uuid.NewString(), Name: "Rewind · " + cur.Name, ForkedFrom: cur.ForkedFrom,
		CreatedAt: now, UpdatedAt: now, Provider: cur.Provider, Model: cur.Model,
		ComputerID: cur.ComputerID, WorkingDir: cur.WorkingDir, WorkspaceIdentity: cur.WorkspaceIdentity,
		Messages: cloneMessages(cur.Messages[:index]), MCPPolicy: cur.MCPPolicy.clone()}
	if next.ComputerID == "" && root != "" {
		if err := ValidateWorkspace(next, "", root); err != nil {
			return nil, err
		}
		dir, err := CanonicalLocalRoot(root)
		if err != nil {
			return nil, err
		}
		next.WorkingDir = dir
	}
	// Validate the source before touching workspace files. Keep its revision
	// stable until the new chat is saved or the restore has rolled back.
	lock, err := m.lockRevision(cur)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	save := func() error { return writeSessionFile(m.dir, next) }
	if files != nil {
		if cur.ComputerID != "" || files.owner == nil || root == "" {
			return nil, errors.New("file rewind requires a live local checkpoint")
		}
		if err := files.restore(id, root, save); err != nil {
			return nil, err
		}
	} else if err := save(); err != nil {
		return nil, err
	}
	m.current = next
	return cloneSession(next), nil
}

type restoreFile struct {
	name                      string
	before, after             []byte
	originalMode, writtenMode os.FileMode
	created, deleted          bool
}

func readImage(root *os.Root, name string, limit int64) ([]byte, os.FileMode, error) {
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, 0, errors.New("missing or non-regular file")
	}
	if st.Size() > limit {
		return nil, 0, errCheckpointBudget
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !os.SameFile(st, info) {
		return nil, 0, errors.New("file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, 0, errors.New("failed reading file within rewind limit")
	}
	return data, st.Mode().Perm(), nil
}

// Verify the entire chain before changing anything. Adjacent images must
// match even if a formatter intervened between two writes to the same path.
func (p Checkpoint) restore(id, dir string, save func() error) error {
	b := p.owner
	b.mu.Lock()
	defer b.mu.Unlock()
	entries := p.edits()
	if !p.valid() || filepath.Base(b.root) != id || len(entries) == 0 {
		return errors.New("file checkpoints are no longer available")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	backups, err := os.OpenRoot(b.root)
	if err != nil {
		return err
	}
	defer backups.Close()
	left := int64(maxCheckpointBytes)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var batch *shadowBatch
	var blobs [][]byte
	var plan []*restoreFile
	seen := map[string]*restoreFile{}
	for _, e := range slices.Backward(entries) {
		name, err := filepath.Rel(dir, e.original)
		if err != nil || !filepath.IsLocal(name) || !e.recorded || checkParents(root, name) != nil {
			return errors.New("edit is outside the local checkpoint")
		}
		if e.batch == nil {
			parent, err := root.Stat(filepath.Dir(name))
			if err != nil || e.parent == nil || !os.SameFile(parent, e.parent) {
				return fmt.Errorf("cannot restore %s: parent directory changed", name)
			}
		}
		item := seen[name]
		if item == nil {
			item = &restoreFile{name: name, deleted: e.deleted, created: e.deleted}
			if e.deleted {
				if _, err := root.Lstat(name); !os.IsNotExist(err) {
					return fmt.Errorf("cannot restore %s: path recreated", name)
				}
			} else {
				data, mode, err := readImage(root, name, left)
				if err != nil {
					return fmt.Errorf("cannot restore %s: %w", name, err)
				}
				left -= int64(len(data))
				item.after, item.before = data, data
				item.writtenMode, item.originalMode = mode, mode
			}
			seen[name] = item
			plan = append(plan, item)
		}
		if item.created != e.deleted || !item.created && (sha256.Sum256(item.before) != e.after || item.originalMode != e.writtenMode) {
			return fmt.Errorf("%s was changed outside PacketCode, refusing to overwrite it", name)
		}
		item.created = !e.preExisted
		item.originalMode = e.mode
		item.before = nil
		if e.preExisted {
			var data []byte
			if e.batch != nil {
				if batch != e.batch {
					batch = e.batch
					blobs, err = batch.load(ctx, left)
					if err != nil {
						return fmt.Errorf("cannot read checkpoint for %s: %w", name, err)
					}
				}
				if e.blob >= len(blobs) {
					return errors.New("incomplete Git checkpoint")
				}
				data = blobs[e.blob]
			} else {
				data, _, err = readImage(backups, filepath.Base(e.backupPath), left)
			}
			if err != nil || int64(len(data)) > left || sha256.Sum256(data) != e.before {
				return fmt.Errorf("invalid backup for %s", name)
			}
			item.before = data
			left -= int64(len(data))
		}
	}
	var applied []*restoreFile
	for _, item := range plan {
		if err = item.apply(root, false); err != nil {
			break
		}
		applied = append(applied, item)
	}
	if err == nil {
		err = save()
	}
	if err != nil {
		for _, item := range slices.Backward(applied) {
			if rollback := item.apply(root, true); rollback != nil {
				err = errors.Join(err, fmt.Errorf("rollback failed for %s: %w", item.name, rollback))
			}
		}
		return err
	}
	b.epoch++
	// Only a committed rewind consumes these native snapshots. A failed
	// save or restore must retain all of them for the next attempt.
	for _, e := range b.stack[p.depth:] {
		if e.backupPath != "" {
			_ = backups.Remove(filepath.Base(e.backupPath))
		}
	}
	b.stack = b.stack[:p.depth]
	return nil
}

func (item *restoreFile) apply(root *os.Root, rollback bool) error {
	data, mode, expected, expectedMode := item.before, item.originalMode, item.after, item.writtenMode
	if rollback {
		data, mode, expected, expectedMode = expected, expectedMode, data, mode
	}
	if err := checkParents(root, item.name); err != nil {
		return err
	}
	absent := item.deleted
	remove := item.created
	if rollback {
		absent, remove = remove, absent
	}
	if absent {
		if _, err := root.Lstat(item.name); !os.IsNotExist(err) {
			return errors.New("path recreated during rewind")
		}
	} else {
		current, perm, err := readImage(root, item.name, int64(len(expected)))
		if err != nil || !bytes.Equal(current, expected) || perm != expectedMode {
			return fmt.Errorf("%s changed during rewind", item.name)
		}
	}
	if remove {
		if absent {
			return nil
		}
		return root.Remove(item.name)
	}
	if absent {
		if err := root.MkdirAll(filepath.Dir(item.name), 0755); err != nil {
			return err
		}
	}
	tmp := filepath.Join(filepath.Dir(item.name), ".rewind-"+uuid.NewString())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if absent {
		// Hard-linking commits the restoration only if no editor raced us.
		return root.Link(tmp, item.name)
	}
	return root.Rename(tmp, item.name)
}

// os.Root fences the workspace. Reject even in-root directory symlinks
// because they can redirect a formerly valid path to another file.
func checkParents(root *os.Root, name string) error {
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		st, err := root.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !st.IsDir() {
			return fmt.Errorf("invalid checkpoint directory %s", dir)
		}
	}
	return nil
}
