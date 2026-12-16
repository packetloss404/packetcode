package agent

import "sync"

// Steering belongs to a single foreground run. Closing and checking for
// last-second corrections are atomic, so a completed turn can't accept text.
type Steering struct {
	mu      sync.Mutex
	pending []string
	closed  bool
}

// Submit reports whether the run still accepts corrections.
func (s *Steering) Submit(text string) bool {
	if s == nil || text == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.pending = append(s.pending, text)
	return true
}

func (s *Steering) take(finishing bool) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	batch := s.pending
	s.pending = nil
	s.closed = finishing && len(batch) == 0
	return batch
}

func (s *Steering) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.pending = nil
}
