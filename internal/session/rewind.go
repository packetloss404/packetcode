package session

import (
	"bytes"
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
	owner *BackupManager
	epoch uint64
	depth int
}

func (b *BackupManager) Checkpoint() Checkpoint {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Checkpoint{b, b.epoch, len(b.stack)}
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
	st, err := os.Lstat(abs)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	e.after = sha256.Sum256(data)
	e.writtenMode = st.Mode().Perm()
	e.recorded = true
}

func (p Checkpoint) valid() bool {
	return p.owner != nil && p.epoch == p.owner.epoch && p.depth <= len(p.owner.stack)
}

// Paths lists the affected native edits for the confirmation screen.
func (p Checkpoint) Paths() []string {
	if p.owner == nil {
		return nil
	}
	b := p.owner
	b.mu.Lock()
	defer b.mu.Unlock()
	if !p.valid() {
		return nil
	}
	var names []string
	for _, e := range b.stack[p.depth:] {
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
		Messages: cloneMessages(cur.Messages[:index])}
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
	created                   bool
}

func readImage(root *os.Root, name string, limit int64) ([]byte, os.FileMode, error) {
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return nil, 0, errors.New("missing or non-regular file")
	}
	if st.Size() > limit {
		return nil, 0, errors.New("file rewind exceeds 32 MiB limit")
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
	if !p.valid() || filepath.Base(b.root) != id || len(b.stack) == p.depth {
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
	left := int64(32 << 20)
	var plan []*restoreFile
	seen := map[string]*restoreFile{}
	for i := len(b.stack) - 1; i >= p.depth; i-- {
		e := b.stack[i]
		name, err := filepath.Rel(dir, e.original)
		if err != nil || !filepath.IsLocal(name) || !e.recorded {
			return errors.New("edit is outside the local checkpoint")
		}
		item := seen[name]
		if item == nil {
			data, mode, err := readImage(root, name, left)
			if err != nil {
				return fmt.Errorf("cannot restore %s: %w", name, err)
			}
			left -= int64(len(data))
			item = &restoreFile{name: name, after: data, before: data, writtenMode: mode, originalMode: mode}
			seen[name] = item
			plan = append(plan, item)
		}
		if item.created || sha256.Sum256(item.before) != e.after || item.originalMode != e.writtenMode {
			return fmt.Errorf("%s was changed outside PacketCode, refusing to overwrite it", name)
		}
		item.created = !e.preExisted
		item.originalMode = e.mode
		item.before = nil
		if e.preExisted {
			data, _, err := readImage(backups, filepath.Base(e.backupPath), left)
			if err != nil || sha256.Sum256(data) != e.before {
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
	b.stack = b.stack[:p.depth]
	return nil
}

func (item *restoreFile) apply(root *os.Root, rollback bool) error {
	data, mode, expected, expectedMode := item.before, item.originalMode, item.after, item.writtenMode
	if rollback {
		data, mode, expected, expectedMode = expected, expectedMode, data, mode
	}
	if rollback && item.created {
		if _, err := root.Lstat(item.name); !os.IsNotExist(err) {
			return errors.New("path recreated during rollback")
		}
	} else {
		current, perm, err := readImage(root, item.name, int64(len(expected)))
		if err != nil || !bytes.Equal(current, expected) || perm != expectedMode {
			return fmt.Errorf("%s changed during rewind", item.name)
		}
	}
	if item.created && !rollback {
		return root.Remove(item.name)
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
	return root.Rename(tmp, item.name)
}
