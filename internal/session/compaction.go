package session

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"time"

	"github.com/packetcode/packetcode/internal/provider"
)

// Store one copy in the same atomic write as the compacted transcript. Only
// messages are recoverable. Charges, permissions and tool state never rewind.
type diskSession struct {
	*Session
	Recovery *compactionBackup `json:"compaction_backup,omitempty"`
}

type compactionBackup struct {
	Prefix  int               `json:"prefix"`
	Digest  [sha256.Size]byte `json:"digest"`
	History []byte            `json:"history_gzip"`
}

const (
	maxRecoveryBytes   = 64 << 20
	maxCompressedBytes = 16 << 20
)

func (s *Session) HasCompactionBackup() bool {
	return s != nil && s.recovery != nil
}

// Include the compacted prefix, so later turns survive a restore while
// edited, unrelated or stale snapshots cannot silently overwrite history.
func (s *Session) prefixDigest(n int) ([sha256.Size]byte, error) {
	// Tool projections can be added on load when the configured byte limit
	// drops. Compare only the original transcript, including full results.
	original := append([]provider.Message(nil), s.Messages[:n]...)
	for i := range original {
		if original[i].Role == provider.RoleTool {
			original[i].ModelContent = ""
		}
	}
	data, err := json.Marshal(struct {
		ID         string
		Generation int
		Messages   []provider.Message
	}{s.ID, s.Cache.CompactionGeneration, original})
	return sha256.Sum256(data), err
}

// PreparedCompaction captures the exact history being summarized. Check
// recovery limits before incurring the cost of any summary request.
type PreparedCompaction struct {
	id         string
	before     []provider.Message
	compressed []byte
}

func PrepareCompaction(id string, before []provider.Message) (*PreparedCompaction, error) {
	total := 0
	for _, msg := range before {
		total += len(msg.Content) + len(msg.ModelContent) + len(msg.Reasoning)
		if total > maxRecoveryBytes {
			return nil, errors.New("history exceeds 64 MiB recovery limit")
		}
	}
	raw, err := json.Marshal(before)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxRecoveryBytes {
		return nil, errors.New("history exceeds 64 MiB recovery limit")
	}
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(raw); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > maxCompressedBytes {
		return nil, errors.New("compressed history exceeds 16 MiB recovery limit")
	}
	return &PreparedCompaction{id: id, before: cloneMessages(before), compressed: buf.Bytes()}, nil
}

// CommitCompaction preserves job results injected after the summary started.
// A change to the summarized prefix itself invalidates the whole operation.
func (m *Manager) CommitCompaction(plan *PreparedCompaction, messages []provider.Message) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.current
	if plan == nil || cur == nil || plan.id != cur.ID || len(plan.before) > len(cur.Messages) ||
		!reflect.DeepEqual(plan.before, cur.Messages[:len(plan.before)]) {
		return nil, errors.New("session changed while summarizing history")
	}
	next := *cur
	next.Messages = append(cloneMessages(messages), cur.Messages[len(plan.before):]...)
	ensureModelProjections(next.Messages, m.modelToolResultLimit)
	next.Cache.CompactionGeneration++
	next.UpdatedAt = time.Now().UTC()
	n := len(messages)
	sum, err := next.prefixDigest(n)
	if err != nil {
		return nil, err
	}
	next.recovery = &compactionBackup{Prefix: n, Digest: sum, History: plan.compressed}
	if err := writeSessionFile(m.dir, &next); err != nil {
		return nil, err
	}
	m.current = &next
	return cloneSession(&next), nil
}

// RestoreCompaction replaces only the compacted prefix of this chat. The
// estimator must be a local calculation independent of the manager.
func (m *Manager) RestoreCompaction(id string, estimate func([]provider.Message) int) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.current
	if cur == nil || cur.ID != id || cur.recovery == nil {
		return nil, errors.New("no compaction backup for this session")
	}
	b := cur.recovery
	if b.Prefix < 1 || b.Prefix > len(cur.Messages) || len(b.History) > maxCompressedBytes {
		return nil, errors.New("invalid compaction backup")
	}
	sum, err := cur.prefixDigest(b.Prefix)
	if err != nil || sum != b.Digest {
		return nil, errors.New("compacted history changed, refusing to overwrite it")
	}
	r, err := gzip.NewReader(bytes.NewReader(b.History))
	if err != nil {
		return nil, errors.New("invalid compaction backup")
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxRecoveryBytes+1))
	var before []provider.Message
	if err != nil || len(raw) > maxRecoveryBytes || json.Unmarshal(raw, &before) != nil {
		return nil, errors.New("damaged or oversized compaction backup")
	}
	next := *cur
	next.Messages = append(before, cur.Messages[b.Prefix:]...)
	ensureModelProjections(next.Messages, m.modelToolResultLimit)
	next.recovery = nil
	next.Cache.CompactionGeneration++
	next.UpdatedAt = time.Now().UTC()
	u := &next.TokenUsage
	u.ContextTokens = estimate(next.Messages)
	u.ContextEstimated = u.ContextTokens > 0
	u.ContextCacheCreation, u.ContextCacheRead = 0, 0
	if err := writeSessionFile(m.dir, &next); err != nil {
		return nil, err
	}
	m.current = &next
	return cloneSession(&next), nil
}
