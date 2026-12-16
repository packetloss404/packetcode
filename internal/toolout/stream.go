package toolout

import (
	"os"
	"path/filepath"
	"unicode/utf8"
)

// InlineLimit bounds the transcript and working set of a single command.
// Beyond that, stream to the existing spill store and keep both ends.
const InlineLimit = 256 << 10

// Window retains the most recent bytes in a fixed-size circular buffer.
// The caller serializes access between a live producer and readers.
type Window struct {
	data  []byte
	total int64
}

func (w *Window) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.data == nil {
		w.data = make([]byte, InlineLimit)
	}
	n := len(p)
	w.total += int64(n)
	if n > len(w.data) {
		p = p[n-len(w.data):]
	}
	start := int((w.total - int64(len(p))) % int64(len(w.data)))
	first := copy(w.data[start:], p)
	copy(w.data, p[first:])
	return n, nil
}

// Page uses absolute byte offsets even after rollover. Negative offset means tail.
func (w *Window) Page(offset int64, limit int) Page {
	if limit <= 0 {
		limit = DefaultPageBytes
	}
	limit = min(limit, MaxPageBytes)
	if offset < 0 {
		offset = w.total - int64(limit)
	}
	offset = min(w.total, max(0, offset, w.total-InlineLimit))
	n := int(min(w.total-offset, int64(max(utf8.UTFMax, limit))))
	if n == 0 {
		return Page{Offset: offset, Next: offset, Total: w.total, EOF: true}
	}
	start := int(offset % int64(len(w.data)))
	buf := make([]byte, n)
	copied := copy(buf, w.data[start:])
	copy(buf[copied:], w.data)
	for len(buf) > 0 && !utf8.RuneStart(buf[0]) {
		buf = buf[1:]
		offset++
	}
	if len(buf) > limit {
		_, first := utf8.DecodeRune(buf)
		buf = buf[:max(first, limit)]
	}
	if offset+int64(len(buf)) < w.total {
		buf = trimPartialRune(buf)
	}
	next := offset + int64(len(buf))
	return Page{Text: string(buf), Offset: offset, Next: next, Total: w.total, EOF: next == w.total}
}

// Stream accepts already-filtered bytes from one producer. Only Finish
// publishes a handle, so a partial or failed spill can never be paged.
type Stream struct {
	store      *Store
	tool       string
	buf        []byte
	tail       Window
	file       *os.File
	handle     string
	reserved   int64
	generation uint64
}

func (s *Store) NewStream(tool string) *Stream {
	w := &Stream{store: s, tool: tool}
	if s != nil {
		s.mu.Lock()
		w.generation = s.generation
		s.mu.Unlock()
	}
	return w
}

// Write always accepts the entire chunk. A failed spill should never
// interrupt a command or prevent the final diagnostic reaching the tail.
func (w *Stream) Write(p []byte) (int, error) {
	if w.tail.total == 0 {
		if len(w.buf)+len(p) <= InlineLimit {
			w.buf = append(w.buf, p...)
			return len(p), nil
		}
		_, _ = w.tail.Write(w.buf)
		if w.store != nil {
			w.begin()
			w.spill(w.buf)
		}
		// Keep the original prefix for the final excerpt.
	}
	if len(w.buf) < DefaultExcerptLimit {
		w.buf = append(w.buf, p[:min(len(p), DefaultExcerptLimit-len(w.buf))]...)
	}
	_, _ = w.tail.Write(p)
	w.spill(p)
	return len(p), nil
}

func (w *Stream) begin() {
	handle, err := newHandle()
	if err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(w.store.dir, handle+spillFileExt), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		w.handle, w.file = handle, f
	}
}

func (w *Stream) spill(p []byte) {
	if w.file == nil || len(p) == 0 {
		return
	}
	s := w.store
	n := int64(len(p))
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && w.generation == s.generation && w.reserved+n <= s.opts.Budget {
		s.evictLocked(n)
		if s.used+n <= s.opts.Budget {
			if _, err := w.file.Write(p); err == nil {
				s.used += n
				w.reserved += n
				return
			}
		}
	}
	_ = w.file.Close()
	w.discardLocked()
}

func (w *Stream) discardLocked() {
	_ = os.Remove(w.file.Name())
	if !w.store.closed {
		w.store.used -= w.reserved
	}
	w.file = nil
	w.handle = ""
}

func (w *Stream) Finish() (text string, shortened bool) {
	if w.tail.total == 0 {
		return string(w.buf), false
	}
	s := w.store
	if w.file != nil {
		s.mu.Lock()
		if err := w.file.Close(); err != nil || s.closed || w.generation != s.generation {
			w.discardLocked()
		} else {
			s.entries[w.handle] = &entry{path: w.file.Name(), size: w.reserved, tool: w.tool}
			s.order = append(s.order, w.handle)
			w.file = nil
		}
		s.mu.Unlock()
	}
	kept := max(2, min(s.limit(), DefaultExcerptLimit)-markerReserve)
	prefix := string(w.buf)
	head := alignHeadEnd(prefix, kept*2/3)
	last := w.tail.Page(-1, kept-head)
	total := int(last.Total)
	tail := len(last.Text)
	return prefix[:head] + marker(total, head, tail, head, total-tail, total-head-tail, w.handle) + last.Text, true
}

// Reset invalidates existing handles when the TUI changes conversations.
// An in-flight writer is discarded rather than published into the next chat.
func (s *Store) Reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.evictLocked(s.opts.Budget)
}
