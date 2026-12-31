package session

import (
	"errors"
	"os"

	"github.com/packetcode/packetcode/internal/filelock"
)

// Health compares this window's revision to a fresh read. It does not
// resume the other writer's session, publish changes or expose messages.
type Health struct {
	ID                                 string
	Busy, Changed, Missing, Unreadable bool
	LocalUsage, SavedUsage             TokenUsage
	LocalCost, SavedCost               CostInfo
}

func (m *Manager) Health() Health {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cur := m.current
	if cur == nil {
		return Health{}
	}
	h := Health{ID: cur.ID, LocalUsage: cur.TokenUsage, LocalCost: cur.Cost}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		h.Missing = errors.Is(err, os.ErrNotExist)
		h.Unreadable = !h.Missing
		return h
	}
	defer root.Close()
	// A held sidecar is evidence of activity now. An open but idle window
	// does not hold the lock and must not be reported as an active writer.
	lock, err := filelock.Sidecar(root, ".session."+cur.ID+".lock", 0, tryExclusive)
	if err != nil {
		h.Busy = errors.Is(err, filelock.ErrBusy)
		h.Unreadable = !h.Busy
		return h
	}
	defer lock.Close()
	saved, err := m.read(cur.ID, false)
	if err != nil {
		h.Missing = errors.Is(err, os.ErrNotExist)
		h.Unreadable = !h.Missing
		return h
	}
	h.Changed = cur.revision != saved.revision
	h.SavedUsage, h.SavedCost = saved.TokenUsage, saved.Cost
	return h
}
