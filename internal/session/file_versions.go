package session

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type fileVersion struct {
	exists         bool
	modified, size int64
	mode           os.FileMode
	digest         [sha256.Size]byte
}

func versionKey(path string) string {
	path = filepath.Clean(path)
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		path = filepath.Join(dir, filepath.Base(path))
	}
	return logicalKey(path)
}

func logicalKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func stamp(info os.FileInfo, hash [sha256.Size]byte) fileVersion {
	return fileVersion{true, info.ModTime().UnixNano(), info.Size(), info.Mode().Perm(), hash}
}

// RecordRead tracks the whole file even when the model requested one slice.
// The digest comes from the bytes actually served, never from a second read.
func (b *BackupManager) RecordRead(path, logical string, data []byte) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reads == nil {
		b.reads = make(map[string]fileVersion)
	}
	key := versionKey(path)
	if b.aliases == nil {
		b.aliases = map[string]string{}
	}
	b.aliases[logicalKey(logical)] = key
	if data == nil {
		b.reads[key] = fileVersion{}
		return
	}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		b.reads[key] = stamp(info, sha256.Sum256(data))
	} else {
		// The read raced with removal. Keep an impossible version.
		b.reads[key] = fileVersion{exists: true, size: -1}
	}
}

func staleWrite(path string) error {
	return fmt.Errorf("%s changed since read, re-read first with read_file", filepath.Base(path))
}

// CheckWrite runs after staging the new bytes, immediately before the local
// atomic rename. Verify both the model's last read and the backup taken for
// this edit. A patch additionally depends on the exact bytes it matched.
func (b *BackupManager) CheckWrite(path, logical string, original []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.stack) == 0 || b.stack[len(b.stack)-1].original != path {
		return staleWrite(path)
	}
	e := &b.stack[len(b.stack)-1]
	dir, err := e.openParent()
	if err != nil {
		return staleWrite(path)
	}
	defer dir.Close()
	version, err := diskVersion(dir, filepath.Base(path), e.size)
	if err != nil {
		return err
	}
	if version.exists != e.preExisted || version.digest != e.before || version.mode != e.mode || (original != nil && version.digest != sha256.Sum256(original)) {
		return staleWrite(path)
	}
	key := versionKey(path)
	if old, ok := b.aliases[logicalKey(logical)]; ok && old != key {
		return staleWrite(path)
	}
	if seen, ok := b.reads[key]; ok && seen != version {
		return staleWrite(path)
	}
	return nil
}

func diskVersion(dir *os.Root, path string, size int64) (fileVersion, error) {
	var version fileVersion
	st, err := dir.Lstat(path)
	if err == nil {
		if !st.Mode().IsRegular() || st.Size() != size {
			return fileVersion{}, staleWrite(path)
		}
		f, err := dir.Open(path)
		if err != nil {
			return fileVersion{}, staleWrite(path)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !os.SameFile(info, st) {
			return fileVersion{}, staleWrite(path)
		}
		h := sha256.New()
		if _, err = io.Copy(h, io.LimitReader(f, st.Size()+1)); err != nil {
			return fileVersion{}, staleWrite(path)
		}
		version = stamp(info, [sha256.Size]byte(h.Sum(nil)))
	} else if !os.IsNotExist(err) {
		return fileVersion{}, staleWrite(path)
	}

	return version, nil
}

func checkAfterWrite(dir *os.Root, e entry) error {
	version, err := diskVersion(dir, filepath.Base(e.original), e.writtenSize)
	if err != nil || !version.exists || version.digest != e.after || version.mode != e.writtenMode {
		return fmt.Errorf("undo: %s changed outside PacketCode", filepath.Base(e.original))
	}
	return nil
}
