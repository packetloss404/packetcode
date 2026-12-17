package session

import (
	"fmt"
	"path/filepath"
	"strings"
)

// match compares persisted canonical roots without probing unrelated paths
// from the history directory. SSH roots are paths on the other host.
func (ws Workspace) match(s Summary) bool {
	if ws.ComputerID != s.ComputerID || s.WorkingDir == "" {
		return false
	}
	if ws.ComputerID != "" {
		return ws.WorkingDir == s.WorkingDir && ws.WorkspaceIdentity != "" && ws.WorkspaceIdentity == s.WorkspaceIdentity
	}
	rel, err := filepath.Rel(ws.WorkingDir, s.WorkingDir)
	return err == nil && rel == "." && (s.WorkspaceIdentity == "" || s.WorkspaceIdentity == forkWorkspace)
}

func (s Summary) legacy() bool {
	return s.WorkingDir == "" && s.ComputerID == "" && s.WorkspaceIdentity == ""
}

// IsJobID recognizes <parent>-job-<id>. The editable display name does not
// establish whether a transcript belongs to a background worker.
func IsJobID(id string) bool { return strings.Contains(id, "-job-") }

// LoadChat keeps the worker as the sole writer of its transcript. Reject
// job IDs before LoadChecked can even persist a migration.
func (m *Manager) LoadChat(id string, ws Workspace, check func(*Session) error) (*Session, error) {
	if IsJobID(id) {
		return nil, fmt.Errorf("job histories cannot be resumed directly. Inspect /jobs or use /fork %s in the original workspace to copy a snapshot", id)
	}
	return m.LoadChecked(id, func(next *Session) error {
		if err := ValidateWorkspace(next, ws.ComputerID, ws.WorkingDir, ws.WorkspaceIdentity); err != nil {
			return err
		}
		if check != nil {
			return check(next)
		}
		return nil
	})
}

// ListWorkspace keeps legacy local history behind a separate explicit choice.
// Job transcripts remain available through /sessions and direct ID lookup.
func (m *Manager) ListWorkspace(ws Workspace, legacy bool) ([]Summary, []string, error) {
	if ws.ComputerID == "" {
		root, err := CanonicalLocalRoot(ws.WorkingDir)
		if err != nil {
			return nil, nil, err
		}
		ws.WorkingDir = root
	}
	all, problems, err := m.ListWithProblems()
	if err != nil {
		return nil, problems, err
	}
	filtered := all[:0]
	for _, s := range all {
		if IsJobID(s.ID) {
			continue
		}
		if legacy && ws.ComputerID == "" && s.legacy() || !legacy && ws.match(s) {
			filtered = append(filtered, s)
		}
	}
	return filtered, problems, nil
}

// Continue loads the most recently updated nonempty chat from this workspace.
// Recheck the file at activation since a different process can update it.
func (m *Manager) Continue(ws Workspace) (*Session, error) {
	history, _, err := m.ListWorkspace(ws, false)
	if err != nil {
		return nil, err
	}
	for _, s := range history {
		if s.MessageCount == 0 || s.Provider == "" || s.Model == "" {
			continue
		}
		return m.LoadChat(s.ID, ws, func(next *Session) error {
			if len(next.Messages) == 0 || next.WorkingDir != s.WorkingDir || next.ComputerID != s.ComputerID ||
				next.WorkspaceIdentity != s.WorkspaceIdentity || next.Provider != s.Provider || next.Model != s.Model {
				return fmt.Errorf("session %s changed, run --continue again", s.ID)
			}
			return nil
		})
	}
	return nil, fmt.Errorf("no nonempty chats saved in this workspace. Start a new chat or choose --resume ID")
}
