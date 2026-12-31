package jobs

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/packetcode/packetcode/internal/tools"
)

// AsToolsSpawner exposes this Manager through the narrow tools.JobSpawner
// contract. The returned adapter translates between the tools-local
// mirror types and the jobs package's native types so the spawn_agent
// tool can remain in internal/tools without creating an import cycle.
func (m *Manager) AsToolsSpawner() tools.JobSpawner {
	return &spawnerAdapter{m: m}
}

// spawnerAdapter implements tools.JobSpawner by delegating to a Manager
// and mapping its native types onto the tools mirror structs.
type spawnerAdapter struct {
	m *Manager
}

func (a *spawnerAdapter) Spawn(req tools.JobSpawnRequest) (tools.JobSpawnResult, *tools.JobSpawnError) {
	snap, err := a.m.Spawn(SpawnRequest{
		Prompt:       req.Prompt,
		ParentJobID:  req.ParentJobID,
		ParentDepth:  req.ParentDepth,
		Provider:     req.Provider,
		Model:        req.Model,
		Computer:     req.Computer,
		SystemPrompt: req.SystemPrompt,
		AllowWrite:   req.AllowWrite,
	})
	if err != nil {
		return tools.JobSpawnResult{}, &tools.JobSpawnError{Code: err.Code, Reason: err.Reason}
	}
	return tools.JobSpawnResult{
		ID:             snap.ID,
		Provider:       snap.Provider,
		Model:          snap.Model,
		Prompt:         snap.Prompt,
		Depth:          snap.Depth,
		ComputerID:     snap.ComputerID,
		ComputerName:   snap.ComputerName,
		WorkingDir:     snap.WorkingDir,
		WorktreePath:   snap.WorktreePath,
		WorktreeBranch: snap.WorktreeBranch,
	}, nil
}

func (a *spawnerAdapter) Cancel(id string) bool {
	return a.m.Cancel(id)
}

func (a *spawnerAdapter) WaitForJob(id string, timeout time.Duration) (tools.JobWaitResult, bool) {
	res, ok := a.m.WaitForJob(id, timeout)
	if !ok {
		return tools.JobWaitResult{}, false
	}
	return toToolWaitResult(res), true
}

func toToolWaitResult(res Result) tools.JobWaitResult {
	return tools.JobWaitResult{
		JobID:          res.JobID,
		ParentJobID:    res.ParentJobID,
		Provider:       res.Provider,
		Model:          res.Model,
		Prompt:         res.Prompt,
		Summary:        res.Summary,
		Error:          res.Error,
		Reason:         res.Reason,
		State:          res.State.String(),
		AbandonCause:   string(res.AbandonCause),
		Depth:          res.Depth,
		ComputerID:     res.ComputerID,
		ComputerName:   res.ComputerName,
		WorkingDir:     res.WorkingDir,
		DurationMS:     res.DurationMS,
		InputTokens:    res.InputTokens,
		OutputTokens:   res.OutputTokens,
		CostUSD:        res.CostUSD,
		CostUnpriced:   res.CostUnpriced,
		Artifacts:      toToolArtifacts(res.Artifacts),
		WorktreePath:   res.WorktreePath,
		WorktreeBranch: res.WorktreeBranch,
		WorktreeBase:   res.WorktreeBase,
	}
}

func (a *spawnerAdapter) CollectResults(ctx context.Context, req tools.JobCollectRequest) (tools.JobCollection, error) {
	ids := compactCollectIDs(req.JobIDs)
	if len(ids) == 0 {
		ids = a.collectScopedIDs(req.ParentJobID, req.Scope)
	}
	ids = a.authorizedCollectIDs(req.ParentJobID, req.Scope, ids)
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}

	// Jobs run concurrently. One shared deadline lets us observe all of
	// them in request order without starting a waiter for each child.
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ready := ids[:0]
	for _, id := range ids {
		if a.m.waitForTerminal(waitCtx, id) {
			ready = append(ready, id)
		}
		if err := ctx.Err(); err != nil {
			return tools.JobCollection{}, err
		}
	}

	// Reserve only after waiting. A slow sibling must not tie up any
	// finished result or consume it on behalf of a cancelled parent.
	var batch tools.JobCollection
	var claims resultClaims
	for _, id := range ready {
		res, claim, err := a.m.reserveResult(id)
		if err != nil && !errors.Is(err, errLeaseBusy) {
			claims.release()
			return tools.JobCollection{}, err
		}
		if claim != nil {
			claim.collector = req.ParentJobID
			if claim.collector == "" {
				claim.collector = "foreground"
			}
			claims = append(claims, claim)
			batch.Results = append(batch.Results, toToolWaitResult(res))
		}
		if err := ctx.Err(); err != nil {
			claims.release()
			return tools.JobCollection{}, err
		}
	}
	if len(claims) > 0 {
		batch.Finish = claims.finish
	}
	return batch, nil
}

type resultClaims []*resultClaim

func (claims resultClaims) release() {
	for _, claim := range claims {
		claim.release()
	}
}

func (claims resultClaims) finish(delivered bool) error {
	defer claims.release()
	if !delivered {
		return nil
	}
	// All reports are already in the session. A failed status write for
	// one child must not prevent acknowledging the rest.
	var errs []error
	for _, claim := range claims {
		if err := claim.commit(ResultStatusConsumed); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (a *spawnerAdapter) collectScopedIDs(parentID, scope string) []string {
	a.m.mu.RLock()
	defer a.m.mu.RUnlock()
	ids := []string{}
	for id, j := range a.m.jobs {
		if parentID == "" {
			if j.ParentJobID == "" {
				ids = append(ids, id)
			}
			continue
		}
		if scope == "descendants" {
			if a.isDescendantLocked(id, parentID) {
				ids = append(ids, id)
			}
			continue
		}
		if j.ParentJobID == parentID {
			ids = append(ids, id)
		}
	}
	sort.SliceStable(ids, func(i, j int) bool {
		left := jobResultSortTime(a.m.jobs[ids[i]])
		right := jobResultSortTime(a.m.jobs[ids[j]])
		return left.Before(right)
	})
	return ids
}

func (a *spawnerAdapter) authorizedCollectIDs(parentID, scope string, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if a.canCollect(parentID, scope, id) {
			out = append(out, id)
		}
	}
	return out
}

func (a *spawnerAdapter) canCollect(parentID, scope, id string) bool {
	if parentID == "" {
		return true
	}
	a.m.mu.RLock()
	defer a.m.mu.RUnlock()
	if scope == "descendants" {
		return a.isDescendantLocked(id, parentID)
	}
	j := a.m.jobs[id]
	return j != nil && j.ParentJobID == parentID
}

func (a *spawnerAdapter) isDescendantLocked(id, parentID string) bool {
	// Bounded by the number of jobs. Spawn only ever mints fresh ids, so a
	// cycle cannot form in memory -- but these records are read back from
	// ~/.packetcode/jobs/, which is exactly the input the persistence layer
	// treats as potentially hostile. A cyclic ParentJobID chain here would
	// spin forever while holding the manager's read lock, hanging every
	// caller rather than failing one.
	seen := make(map[string]struct{}, len(a.m.jobs))
	for {
		if _, loop := seen[id]; loop {
			return false
		}
		seen[id] = struct{}{}
		j := a.m.jobs[id]
		if j == nil || j.ParentJobID == "" {
			return false
		}
		if j.ParentJobID == parentID {
			return true
		}
		id = j.ParentJobID
	}
}

func compactCollectIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func toToolArtifacts(in []Artifact) []tools.JobArtifact {
	if len(in) == 0 {
		return nil
	}
	out := make([]tools.JobArtifact, len(in))
	for i, a := range in {
		out[i] = tools.JobArtifact{
			ID:         a.ID,
			Kind:       a.Kind,
			Title:      a.Title,
			Summary:    a.Summary,
			Path:       a.Path,
			SourceTool: a.SourceTool,
			IsError:    a.IsError,
			Truncated:  a.Truncated,
			SizeBytes:  a.SizeBytes,
			Preview:    a.Preview,
			Metadata:   cloneMetadata(a.Metadata),
		}
	}
	return out
}
