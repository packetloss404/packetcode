package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/packetcode/packetcode/internal/redact"
)

const (
	maxCheckpointPaths = 10000
	maxCheckpointBytes = 32 << 20
	maxShadowBytes     = 128 << 20
	maxShadowCount     = 32
)

type checkpointKey struct{}
type captureScope struct {
	backups *BackupManager
	dir     string
	filter  *redact.Filter
	active  *commandCapture
}

type commandCapture struct {
	coverageTotals
	skipped    map[string]exclusion
	data       [][]byte
	size       int
	edits      []entry
	incomplete bool
}

type shadowBatch struct {
	dir        string
	edits      []entry
	size       int
	incomplete bool
}

type worktreeHistory struct {
	totals     coverageTotals
	generation int
	marks      map[int]Checkpoint
	offset     int
	batches    []*shadowBatch
	size       int
}

// WithFileCheckpoints limits tracking to a foreground local agent. Job tools
// and other sessions own separate registries and never enter this scope.
func WithFileCheckpoints(ctx context.Context, backups *BackupManager, dir string, filter *redact.Filter) context.Context {
	if backups == nil || dir == "" {
		return ctx
	}
	return context.WithValue(ctx, checkpointKey{}, &captureScope{backups: backups, dir: dir, filter: filter})
}

// BeginFileCheckpoint is called before each user message, including steering.
// Do not scan the project for a question or pure native-tool turn.
func (m *Manager) BeginFileCheckpoint(ctx context.Context) func() {
	scope, _ := ctx.Value(checkpointKey{}).(*captureScope)
	if scope == nil || m == nil {
		return func() {}
	}
	cur := m.Current()
	if cur == nil || cur.ComputerID != "" {
		return func() {}
	}
	b := scope.backups
	b.mu.Lock()
	if b.root == "" || filepath.Base(b.root) != cur.ID {
		b.mu.Unlock()
		return func() {}
	}
	if b.work.marks == nil || b.work.generation != cur.Cache.CompactionGeneration {
		b.work.marks = map[int]Checkpoint{}
		b.work.generation = cur.Cache.CompactionGeneration
	}
	index := len(cur.Messages)
	point := b.checkpoint()
	b.work.marks[index] = point
	b.mu.Unlock()
	capture := &commandCapture{}
	scope.active = capture
	return func() {
		scope.active = nil
		if len(capture.edits) == 0 && !capture.incomplete && len(capture.skipped) == 0 {
			return
		}
		batch := &shadowBatch{edits: capture.edits, incomplete: capture.incomplete}
		if len(capture.edits) > 0 {
			// A cancelled command can still have modified the worktree.
			timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if err := batch.store(timeout, filepath.Join(b.base, cur.ID), capture.data); err != nil {
				for _, e := range batch.edits {
					name, _ := filepath.Rel(scope.dir, e.original)
					capture.exclude(name, storagePath)
				}
				batch.edits = nil
				batch.incomplete = true
			}
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if !point.valid() || filepath.Base(b.root) != cur.ID {
			return
		}
		for i := range batch.edits {
			batch.edits[i].batch = batch
		}
		b.work.totals.add(capture.coverageTotals)
		if len(batch.edits) > 0 || batch.incomplete {
			b.work.append(batch)
		}
	}
}

// TurnCheckpoint includes turns injected at safe boundaries by /steer.
func (b *BackupManager) TurnCheckpoint(id string, generation, index int) (Checkpoint, bool) {
	if b == nil {
		return Checkpoint{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.work.marks[index]
	return p, ok && b.work.generation == generation && filepath.Base(b.root) == id && p.valid()
}

func (w *worktreeHistory) append(batch *shadowBatch) {
	w.batches = append(w.batches, batch)
	w.size += batch.size
	for len(w.batches) > maxShadowCount || w.size > maxShadowBytes {
		old := w.batches[0]
		w.batches[0] = nil
		w.batches = w.batches[1:]
		w.offset++
		w.size -= old.size
		if old.dir != "" {
			_ = os.RemoveAll(old.dir)
		}
	}
}

// BeginShellCheckpoint brackets only approved synchronous shell calls.
// Changes while waiting for an approval or a model response are excluded.
func BeginShellCheckpoint(ctx context.Context) func() {
	scope, _ := ctx.Value(checkpointKey{}).(*captureScope)
	if scope == nil || scope.active == nil {
		return func() {}
	}
	turn := scope.active
	before, err := scope.scan(ctx)
	turn.scanResult(before, err)
	if err != nil {
		return func() {}
	}
	depth := scope.backups.Depth()
	return func() {
		after, err := scope.scan(context.WithoutCancel(ctx))
		turn.scanResult(after, err)
		if err != nil || depth != scope.backups.Depth() {
			turn.incomplete = true
			return
		}
		// Never classify a rename from an excluded or now-hidden source
		// as a fresh file that can be deleted without its original.
		ambiguousAdds := false
		for name, old := range before {
			newImage, ok := after[name]
			if !ok && (old.exclude != included || !missingRegular(scope.dir, name)) {
				turn.incomplete = true
				turn.exclude(name, ambiguousPath)
				ambiguousAdds = true
				continue
			}
			if old.digest == newImage.digest && old.mode == newImage.mode {
				continue
			}
			tracked := len(turn.edits)
			scope.record(turn, depth, name, old, newImage)
			if !ok && tracked == len(turn.edits) {
				ambiguousAdds = true
			}
		}
		for name, afterImage := range after {
			if _, ok := before[name]; ok {
				continue
			}
			if ambiguousAdds || before.excluded(name) {
				turn.exclude(name, ambiguousPath)
				continue
			}
			scope.record(turn, depth, name, fileImage{}, afterImage)
		}
	}
}

func (s *captureScope) record(turn *commandCapture, depth int, name string, old, after fileImage) {
	switch {
	case old.exclude != included || after.exclude != included:
		// Both scans already counted the skipped paths.
		turn.incomplete = true
		return
	case turn.size+len(old.data) > maxCheckpointBytes || len(turn.edits) >= maxCheckpointPaths:
		turn.exclude(name, budgetPath)
		turn.incomplete = true
		return
	case s.private(name, old.data) || s.private(name, after.data):
		turn.exclude(name, privatePath)
		turn.incomplete = true
		return
	}
	next := entry{original: filepath.Join(s.dir, name), recorded: true, nativeDepth: depth, preExisted: old.exists, deleted: !after.exists,
		before: old.digest, mode: old.mode, after: after.digest, writtenMode: after.mode, blob: len(turn.data)}
	if old.exists {
		turn.data = append(turn.data, old.data)
		turn.size += len(old.data)
	}
	turn.edits = append(turn.edits, next)
}

// edits reconstructs the original order of native and shell changes without
// adding shell changes to the single-edit /undo stack.
func (p Checkpoint) edits() []entry {
	b := p.owner
	if !p.valid() {
		return nil
	}
	cursor := p.depth
	var result []entry
	for _, batch := range b.work.batches[p.shadow-b.work.offset:] {
		for _, e := range batch.edits {
			if e.nativeDepth < cursor || e.nativeDepth > len(b.stack) {
				return nil
			}
			result = append(result, b.stack[cursor:e.nativeDepth]...)
			cursor = e.nativeDepth
			result = append(result, e)
		}
	}
	return append(result, b.stack[cursor:]...)
}

// Coverage is presented before confirmation, including when a Git scan failed.
func (p Checkpoint) Coverage() (shell, incomplete bool) {
	report := p.Report()
	return report.Shell, report.Incomplete

}

func missingRegular(dir, name string) bool {
	_, err := os.Lstat(filepath.Join(dir, name))
	return errors.Is(err, os.ErrNotExist)
}
