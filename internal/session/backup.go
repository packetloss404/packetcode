package session

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// BackupManager snapshots files before destructive tools modify them and
// restores them on /undo. Backups are scoped per session — when a session
// is deleted, its entire backup tree goes with it.
//
// The undo stack is in-memory and reset when the manager is constructed.
// That's fine for the MVP: undo only exists within a single packetcode
// session. Persisting the stack across restarts is post-MVP work.
type BackupManager struct {
	base     string // ~/.packetcode/backups
	root     string // ~/.packetcode/backups/<session-id>
	mu       sync.Mutex
	stack    []entry
	maxBytes int64
	epoch    uint64
	reads    map[string]fileVersion
	aliases  map[string]string
	work     worktreeHistory
}

type entry struct {
	batch             *shadowBatch
	writtenSize       int64
	nativeDepth, blob int
	deleted           bool
	before, after     [sha256.Size]byte
	recorded          bool
	writtenMode       os.FileMode
	timestamp         int64
	size              int64
	original          string      // absolute path of original file
	parent            os.FileInfo // directory identity, including through a symlink alias
	parentPath        string      // canonical location when the edit was made
	backupPath        string      // absolute path of .bak under root
	preExisted        bool        // false → file was created (undo = delete)
	mode              os.FileMode
}

// openParent captures the directory identity from a handle, not a pathname.
// Missing parent directories are first observed after the write is staged.
// Don't retain a descriptor for every undo entry.
func (e *entry) openParent() (*os.Root, error) {
	path, err := filepath.EvalSymlinks(filepath.Dir(e.original))
	if err != nil {
		return nil, err
	}
	// A moved directory can still have the same file ID if its old path
	// was replaced by a link to its new location.
	if e.parentPath != "" && path != e.parentPath {
		return nil, fmt.Errorf("parent directory changed for %s", filepath.Base(e.original))
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat(".")
	if err != nil || (e.parent != nil && !os.SameFile(e.parent, info)) {
		_ = dir.Close()
		return nil, fmt.Errorf("parent directory changed for %s", filepath.Base(e.original))
	}
	e.parent, e.parentPath = info, path
	return dir, nil
}

// NewBackupManager constructs a manager rooted at <backupsDir>/<sessionID>.
// The directory is created on first Backup call, not here, to avoid
// littering the filesystem with empty session dirs.
func NewBackupManager(backupsDir, sessionID string) *BackupManager {
	base := cleanBackupBase(backupsDir)
	root, err := backupRoot(base, sessionID)
	if err != nil {
		root = ""
	}
	return &BackupManager{
		base:     base,
		root:     root,
		maxBytes: DefaultBackupMaxBytes,
	}
}

// SwitchSession retargets this manager at another session's backup tree
// and clears the in-memory undo stack. Tools hold this manager by pointer,
// so rebinding in place keeps their backup wiring coherent after a session
// resume.
func (b *BackupManager) SwitchSession(sessionID string) error {
	root, err := backupRoot(b.base, sessionID)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.root = root
	b.reads = nil
	b.aliases = nil
	b.work = worktreeHistory{}
	b.epoch++
	b.stack = nil
	return nil
}

// Backup snapshots filePath into the session's backup tree. If the file
// does not exist (i.e. about to be created for the first time), we still
// push an entry so /undo can delete the new file.
func (b *BackupManager) Backup(filePath string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	abs, err := filepath.Abs(filePath)
	if err != nil {
		return fmt.Errorf("backup: resolve path: %w", err)
	}
	if b.root == "" {
		return fmt.Errorf("backup: invalid session id")
	}

	if err := os.MkdirAll(b.root, 0o700); err != nil {
		return fmt.Errorf("backup: create dir: %w", err)
	}

	if info, err := os.Lstat(b.root); err != nil || !info.IsDir() {
		return fmt.Errorf("backup: invalid session backup directory")
	}

	pending := entry{timestamp: time.Now().UnixNano(), original: abs}
	dir, err := pending.openParent()
	if os.IsNotExist(err) {
		b.stack = append(b.stack, pending)
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup: open parent: %w", err)
	}
	defer dir.Close()
	name := filepath.Base(abs)
	original, err := dir.Lstat(name)
	if os.IsNotExist(err) {
		b.stack = append(b.stack, pending)
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup: stat original: %w", err)
	}
	if !original.Mode().IsRegular() {
		return fmt.Errorf("backup: %s is not a regular file", filepath.Base(abs))
	}
	src, err := dir.Open(name)
	if err != nil {
		return fmt.Errorf("backup: open original: %w", err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return fmt.Errorf("backup: stat original: %w", err)
	}
	if !os.SameFile(original, info) {
		return staleWrite(abs)
	}

	root, err := os.OpenRoot(b.root)
	if err != nil {
		return fmt.Errorf("backup: open session directory: %w", err)
	}
	defer root.Close()
	lock, err := lockBackupBudget(root)
	if err != nil {
		return fmt.Errorf("backup: lock session budget: %w", err)
	}
	defer lock.Close()
	if err := checkBackupBudget(root, info.Size(), b.maxBytes); err != nil {
		return err
	}
	backupName := fmt.Sprintf("%d-%s.bak", pending.timestamp, rand.Text())
	dst, err := root.OpenFile(backupName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("backup: create snapshot: %w", err)
	}
	hashBefore := sha256.New()
	// Copy only the reserved bytes, even if an editor grows the file.
	if _, err := io.CopyN(io.MultiWriter(dst, hashBefore), src, info.Size()); err != nil {
		_ = dst.Close()
		_ = root.Remove(backupName)
		return fmt.Errorf("backup: copy: %w", err)
	}
	if err := dst.Close(); err != nil {
		_ = root.Remove(backupName)
		return fmt.Errorf("backup: close snapshot: %w", err)
	}
	if after, err := src.Stat(); err != nil || after.Size() != info.Size() {
		_ = root.Remove(backupName)
		return staleWrite(abs)
	}

	pending.backupPath = filepath.Join(b.root, backupName)
	pending.preExisted = true
	pending.before = [sha256.Size]byte(hashBefore.Sum(nil))
	pending.size = info.Size()
	pending.mode = info.Mode().Perm()
	b.stack = append(b.stack, pending)
	return nil
}

// RollbackBackup removes the most recent backup for filePath. Tools call this
// after a failed mutation so failed writes do not become undoable operations.
func (b *BackupManager) RollbackBackup(filePath string) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	abs, err := filepath.Abs(filePath)
	if err != nil {
		return fmt.Errorf("backup rollback: resolve path: %w", err)
	}
	if len(b.stack) == 0 {
		return nil
	}
	last := b.stack[len(b.stack)-1]
	if last.original != abs {
		return nil
	}
	b.stack = b.stack[:len(b.stack)-1]
	if last.backupPath != "" {
		_ = os.Remove(last.backupPath)
	}
	return nil
}

// Undo restores the most recent backup, removing it from the stack.
// Returns the path that was restored (or deleted, in the create-then-undo
// case). Returns ("", nil) when the stack is empty.
func (b *BackupManager) Undo() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.stack) == 0 {
		return "", nil
	}
	last := b.stack[len(b.stack)-1]
	if last.parent == nil {
		return "", fmt.Errorf("undo: unverified parent directory for %s", filepath.Base(last.original))
	}
	dir, err := last.openParent()
	if err != nil {
		return "", fmt.Errorf("undo: %w", err)
	}
	defer dir.Close()
	if last.recorded {
		if err := checkAfterWrite(dir, last); err != nil {
			return "", err
		}
	}
	if !last.preExisted {
		// Restoring "no file existed" means deleting the now-existing file.
		if err := dir.Remove(filepath.Base(last.original)); err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("undo: remove created file: %w", err)
		}
	} else {
		if err := restoreBackup(dir, last); err != nil {
			return "", err
		}
		_ = os.Remove(last.backupPath)
	}
	delete(b.reads, versionKey(last.original))
	b.epoch++
	b.stack = b.stack[:len(b.stack)-1]
	return last.original, nil
}

// Verify the saved bytes before replacing the user's file. A failed
// restore keeps the checkpoint valid and the snapshot on the undo stack.
func restoreBackup(dir *os.Root, last entry) error {
	st, err := os.Lstat(last.backupPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() != last.size {
		return fmt.Errorf("undo: invalid snapshot for %s", filepath.Base(last.original))
	}
	src, err := os.Open(last.backupPath)
	if err != nil {
		return fmt.Errorf("undo: open backup: %w", err)
	}
	defer src.Close()
	if info, err := src.Stat(); err != nil || !os.SameFile(st, info) {
		return fmt.Errorf("undo: snapshot changed while opening")
	}
	tmpName := ".undo." + rand.Text() + ".tmp"
	dst, err := dir.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("undo: create temp: %w", err)
	}
	defer func() { _ = dir.Remove(tmpName) }()
	if last.mode != 0 {
		if err := dst.Chmod(last.mode); err != nil {
			_ = dst.Close()
			return fmt.Errorf("undo: chmod temp: %w", err)
		}
	}
	digest := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(dst, digest), src, last.size); err != nil {
		_ = dst.Close()
		return fmt.Errorf("undo: copy back: %w", err)
	}
	if err := dst.Close(); err != nil {
		return err
	}
	if [sha256.Size]byte(digest.Sum(nil)) != last.before {
		return fmt.Errorf("undo: invalid snapshot for %s", filepath.Base(last.original))
	}
	if err := dir.Rename(tmpName, filepath.Base(last.original)); err != nil {
		return fmt.Errorf("undo: restore original: %w", err)
	}
	return nil
}

// Cleanup removes the entire backup directory for this session.
func (b *BackupManager) Cleanup() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stack = nil
	b.work = worktreeHistory{}
	b.reads = nil
	b.aliases = nil
	b.epoch++
	if b.root == "" {
		return fmt.Errorf("backup cleanup: invalid session id")
	}
	if err := os.RemoveAll(b.root); err != nil {
		return fmt.Errorf("backup cleanup: %w", err)
	}
	return nil
}

// CleanupSession removes the backup directory for sessionID, regardless of
// which session this manager is currently pointed at.
func (b *BackupManager) CleanupSession(sessionID string) error {
	root, err := backupRoot(b.base, sessionID)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == root {
		b.epoch++
		b.reads = nil
		b.aliases = nil
		b.work = worktreeHistory{}
		b.stack = nil
	}
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("backup cleanup: %w", err)
	}
	return nil
}

// Depth returns the current number of undo-able operations.
func (b *BackupManager) Depth() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.stack)
}

func cleanBackupBase(backupsDir string) string {
	base, err := filepath.Abs(backupsDir)
	if err != nil {
		return filepath.Clean(backupsDir)
	}
	return filepath.Clean(base)
}

func backupRoot(base, sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	root := filepath.Join(base, sessionID)
	if !pathWithinDir(base, root) {
		return "", fmt.Errorf("invalid session id")
	}
	return root, nil
}

func pathWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel))
}

// DefaultBackupMaxAge is how long a session backup tree is kept when the
// operator has not configured a retention window.
const DefaultBackupMaxAge = 14 * 24 * time.Hour

// PruneBackups removes session backup trees under backupsDir that have not
// been written to for maxAge, and reports how many trees it removed. A
// maxAge of zero or less prunes nothing.
//
// A backup exists only to serve /undo, and the undo stack lives in memory and
// is reset whenever a BackupManager is constructed (see the type comment).
// A tree left by a run that has already exited is therefore unreachable by any
// future undo: it is disk cost with no recovery value. Age is the whole of the
// policy because nothing else reads these files.
//
// keepSessionID is never removed whatever its age. It is the tree the caller
// is about to write into, and a resumed session can easily be older than the
// window.
//
// Pruning is best effort and silent. A tree that cannot be read or removed is
// left in place, because failing to reclaim disk is not a reason to fail a
// startup. Only names that pass the session-id check are joined onto the base,
// so a candidate path can never escape the backups directory.
func PruneBackups(backupsDir, keepSessionID string, maxAge time.Duration) int {
	if maxAge <= 0 {
		return 0
	}
	base := cleanBackupBase(backupsDir)
	listing, err := os.ReadDir(base)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, item := range listing {
		if !item.IsDir() || item.Name() == keepSessionID {
			continue
		}
		root, err := backupRoot(base, item.Name())
		if err != nil {
			continue
		}
		newest, ok := newestModTime(root)
		if !ok || !newest.Before(cutoff) {
			continue
		}
		if os.RemoveAll(root) == nil {
			removed++
		}
	}
	return removed
}

// newestModTime reports the most recent modification time anywhere under dir,
// including dir itself.
//
// Taking the maximum over the whole tree is what makes the age check honest:
// backups are written into a mirror of the original source tree, so a write
// several levels down does not necessarily touch the session directory's own
// mtime. A tree that cannot be walked reports no time, which keeps it.
func newestModTime(dir string) (time.Time, bool) {
	var newest time.Time
	found := false
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if mod := info.ModTime(); mod.After(newest) {
			newest = mod
		}
		found = true
		return nil
	})
	if err != nil {
		return time.Time{}, false
	}
	return newest, found
}
