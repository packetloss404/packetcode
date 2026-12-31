package jobs

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// MaxResubmitPromptBytes bounds the saved input a recovered job may be
// resubmitted from. Oversize prompts are refused rather than truncated:
// a silently shortened prompt would produce a different run than the one
// the user believes they are re-running.
const MaxResubmitPromptBytes = 32 << 10

// Resubmit starts a NEW background job from a recovered job's saved input.
//
// It deliberately does not resume anything. The previous process is gone,
// its agent loop cannot be continued, and pretending otherwise would be a
// lie the rest of the job record cannot support. Instead:
//
//   - the recovered job keeps the terminal state reconciliation gave it
//     (Abandoned for work that had begun, Cancelled for work that provably
//     never ran), its "previous app exit" reason, and all of its evidence
//     (artifacts, transcript, worktree references, token and cost totals);
//   - a brand-new job is spawned from the saved prompt/provider/model;
//   - the two records are linked in both directions (ResubmittedAs on the
//     old job, ResubmitOf on the new one) so the lineage stays inspectable.
//
// Only jobs marked Recovered are eligible, and only once — a second call
// returns "already_resubmitted" pointing at the existing successor.
func (m *Manager) Resubmit(id string) (Snapshot, *SpawnError) {
	m.mu.Lock()
	old, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{Code: "unknown_job", Reason: fmt.Sprintf("no job %q", id)}
	}
	if !old.Recovered {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{
			Code:   "not_recovered",
			Reason: fmt.Sprintf("job %s was not abandoned by a previous app exit", id),
		}
	}
	if old.pinnedReview {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{Code: "pinned_review", Reason: "create a fresh /repo-review plan to recheck this source"}
	}
	if old.requiresWorktree {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{Code: "verify_root_denied", Reason: "this job needs a previous workflow's live worktree"}
	}
	if old.ResubmittedAs != "" {
		successor := old.ResubmittedAs
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{
			Code:   "already_resubmitted",
			Reason: fmt.Sprintf("job %s was already resubmitted as %s", id, successor),
		}
	}
	if !old.State.IsTerminal() {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{
			Code:   "not_terminal",
			Reason: fmt.Sprintf("job %s is still %s", id, old.State),
		}
	}
	if m.resubmitting[id] {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{Code: "resubmit_in_progress", Reason: fmt.Sprintf("job %s is already being resubmitted; wait for that request to finish", id)}
	}
	if m.resubmitting == nil {
		m.resubmitting = make(map[string]bool)
	}
	m.resubmitting[id] = true
	defer func() {
		m.mu.Lock()
		delete(m.resubmitting, id)
		m.mu.Unlock()
	}()

	req := SpawnRequest{
		Prompt:      old.Prompt,
		Provider:    old.Provider,
		Model:       old.Model,
		AllowWrite:  old.AllowWrite,
		ParentJobID: old.ParentJobID,
	}
	originalWorkspace := workspaceOfJob(old, m.cfg.Root)
	savedWorkingDir := old.WorkingDir
	if old.ComputerID != "" {
		// Resolve by stable id, not display name. The resolver must compare the
		// current endpoint/root identity before a new run is allowed.
		req.Computer = old.ComputerID
	}
	// Spawn derives depth as ParentDepth+1 for parented jobs, so step back
	// one to land the successor at the same depth as the original.
	if req.ParentJobID != "" && old.Depth > 0 {
		req.ParentDepth = old.Depth - 1
	} else {
		req.ParentDepth = old.Depth
	}
	m.mu.Unlock()

	if originalWorkspace.ComputerID != "" {
		resolved, workspaceErr := m.resolveWorkspaceSelector(originalWorkspace.ComputerID)
		if workspaceErr != nil {
			return Snapshot{}, workspaceErr
		}
		if !sameWorkspace(resolved, originalWorkspace) {
			return Snapshot{}, &SpawnError{
				Code: "workspace_identity_mismatch",
				Reason: fmt.Sprintf(
					"job %s was bound to %s; the current registry resolves that id to %s",
					id, workspaceLabel(originalWorkspace), workspaceLabel(resolved),
				),
			}
		}
	} else {
		current, workspaceErr := m.resolveSpawnWorkspace(SpawnRequest{})
		if workspaceErr != nil {
			return Snapshot{}, workspaceErr
		}
		if current.ComputerID != "" {
			return Snapshot{}, &SpawnError{
				Code: "workspace_unbound",
				Reason: fmt.Sprintf(
					"job %s was local or has no Packet Computer binding; it cannot be resubmitted into %s",
					id, workspaceLabel(current),
				),
			}
		}
		// Jobs created after workspace binding shipped carry a local root.
		// Preserve it exactly; only legacy records with no root retain the
		// historical current-local-root behavior.
		if savedWorkingDir != "" && current.WorkingDir != savedWorkingDir {
			return Snapshot{}, &SpawnError{
				Code: "workspace_identity_mismatch",
				Reason: fmt.Sprintf(
					"job %s was bound to local root %s, not %s",
					id, savedWorkingDir, current.WorkingDir,
				),
			}
		}
	}

	if req.Prompt == "" {
		return Snapshot{}, &SpawnError{
			Code:   "empty_prompt",
			Reason: fmt.Sprintf("job %s has no saved prompt to resubmit", id),
		}
	}
	if len(req.Prompt) > MaxResubmitPromptBytes {
		return Snapshot{}, &SpawnError{
			Code: "prompt_too_large",
			Reason: fmt.Sprintf(
				"job %s saved prompt is %d bytes (limit %d); start it again manually rather than resubmitting a truncated prompt",
				id, len(req.Prompt), MaxResubmitPromptBytes,
			),
		}
	}

	return m.spawn(req, id)
}

// The local reservation covers model validation. Take the cross-process lock
// only at commit time, then recheck the original record under that lock.
// Caller holds m.mu.
func (m *Manager) claimResubmitLocked(id string, selected Workspace) (persistedJob, *jobLease, *SpawnError) {
	if id == "" {
		return persistedJob{}, nil, nil
	}
	old := m.jobs[id]
	// An SSH registration can change after preflight. Compare the actual
	// spawn target, including inherited parent placement, before committing.
	// Only unbound legacy local jobs inherit the current local directory.
	expected := workspaceOfJob(old, m.cfg.Root)
	if old.ComputerID == "" && old.WorkingDir == "" {
		expected.WorkingDir = selected.WorkingDir
	}
	if !sameWorkspace(expected, selected) {
		return persistedJob{}, nil, &SpawnError{Code: "workspace_identity_mismatch", Reason: fmt.Sprintf("job %s workspace changed during resubmission", id)}
	}
	if m.cfg.JobsDir == "" {
		return persistedJob{}, nil, nil
	}
	p, lease, err := lockTerminal(m.cfg.JobsDir, id, old.ownerLease, true)
	if errors.Is(err, errLeaseBusy) {
		return persistedJob{}, nil, &SpawnError{Code: "resubmit_in_progress", Reason: "another instance is updating this job"}
	}
	if err != nil {
		return persistedJob{}, nil, &SpawnError{Code: "persistence_failed", Reason: err.Error()}
	}
	if p.ResubmittedAs != "" {
		lease.release()
		old.ResubmittedAs = p.ResubmittedAs
		return persistedJob{}, nil, &SpawnError{Code: "already_resubmitted", Reason: fmt.Sprintf("job %s was already resubmitted as %s", id, p.ResubmittedAs)}
	}
	if p.Prompt != old.Prompt || p.Provider != old.Provider || p.Model != old.Model || p.AllowWrite != old.AllowWrite ||
		p.WorkingDir != old.WorkingDir || p.WorkspaceIdentity != old.WorkspaceIdentity || p.ComputerID != old.ComputerID {
		lease.release()
		return persistedJob{}, nil, &SpawnError{Code: "persistence_failed", Reason: "saved job changed during resubmission"}
	}
	return p, lease, nil
}

// Both links must be durable before the worker can start. A crash between
// these writes leaves a draft which reconcileJob refuses to resubmit.
func (m *Manager) persistNewJobLocked(j *Job, previous persistedJob) error {
	if err := saveSnapshot(m.cfg.JobsDir, j); err != nil {
		return err
	}
	if j.ResubmitOf != "" {
		previous.ResubmittedAs = j.ID
		previous.UpdatedAt = time.Now().UTC()
		if err := savePersistedSnapshot(m.cfg.JobsDir, previous); err != nil {
			return err
		}
		old := m.jobs[j.ResubmitOf]
		old.ResubmittedAs = j.ID
		old.UpdatedAt = previous.UpdatedAt
	}
	return nil
}

func lockTerminal(dir, id, token string, recovered bool) (persistedJob, *jobLease, error) {
	lease, err := acquireJobLease(dir, id, token, false)
	if err != nil {
		return persistedJob{}, nil, err
	}
	p, state, bad := decodeRecordFile(filepath.Join(dir, id+".json"))
	if bad != nil || p.ID != id || p.OwnerLease != token || p.Recovered != recovered || !state.IsTerminal() {
		lease.release()
		return persistedJob{}, nil, errors.New("cannot verify terminal job")
	}
	return p, lease, nil
}

// An old terminal snapshot (e.g. marking a result seen in a second terminal)
// must never erase a successor committed by another instance.
func saveJobUpdate(dir string, p persistedJob, owned bool) error {
	if dir != "" && !owned && (p.Recovered || p.OwnerLease != "") && parseState(p.State).IsTerminal() {
		latest, lease, err := lockTerminal(dir, p.ID, p.OwnerLease, p.Recovered)
		if err != nil {
			return err
		}
		defer lease.release()
		p.ResubmittedAs = latest.ResubmittedAs
		if resultStatusFinal(parseResultStatus(latest.ResultStatus)) {
			p.ResultStatus = latest.ResultStatus
		}
	}
	return savePersistedSnapshot(dir, p)
}

// RecoveredResubmittable lists recovered jobs that have not yet been
// resubmitted, newest first by creation time. Used by the /jobs surface to
// point the user at work the previous process abandoned.
func (m *Manager) RecoveredResubmittable() []Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Snapshot
	for _, j := range m.jobs {
		if j.Recovered && !j.pinnedReview && !j.requiresWorktree && j.ResubmittedAs == "" && j.Prompt != "" && len(j.Prompt) <= MaxResubmitPromptBytes {
			out = append(out, snapshotOf(j))
		}
	}
	sortSnapshotsByCreatedDesc(out)
	return out
}

func sortSnapshotsByCreatedDesc(s []Snapshot) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j].CreatedAt.After(s[j-1].CreatedAt); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
