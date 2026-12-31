package tools

import (
	"context"
	"time"
)

type workerWaitKey struct{}

// WithJobWait lets a background worker lend its execution slot to queued
// jobs during synchronous waits. Foreground tools do not own a slot.
func WithJobWait(ctx context.Context, yield func() func()) context.Context {
	return context.WithValue(ctx, workerWaitKey{}, yield)
}

func yieldForJobWait(ctx context.Context) func() {
	if yield, ok := ctx.Value(workerWaitKey{}).(func() func()); ok {
		return yield()
	}
	return func() {}
}

// JobSpawner is the narrow contract the spawn_agent tool needs. It lives
// in internal/tools (not internal/jobs) to avoid an import cycle: the
// jobs package already imports tools (to build per-job registries), so
// tools cannot import jobs back.
//
// *jobs.Manager satisfies this interface via a tiny adapter (see
// internal/jobs/spawner_adapter.go). Tests that want to drive the tool
// in isolation provide their own fake implementation.
//
// All types referenced by JobSpawner are mirror structs defined below.
// Their fields mirror the native jobs.* types one-for-one so the
// adapter translation is mechanical.
type JobSpawner interface {
	// Spawn enqueues a new background job. On success returns a
	// JobSpawnResult describing the queued state (notably Result.ID).
	// On failure returns a non-nil *JobSpawnError.
	Spawn(req JobSpawnRequest) (JobSpawnResult, *JobSpawnError)

	// WaitForJob blocks until the named job reaches a terminal state
	// or timeout elapses. ok=false when the job is unknown or the
	// timeout fires first.
	WaitForJob(id string, timeout time.Duration) (JobWaitResult, bool)

	// Cancel signals the named job to terminate. Returns true if a
	// cancellation was dispatched, false if the job is unknown or
	// already in a terminal state. Used by spawn_agent (wait=true) to
	// cascade parent-context cancellation down to the sub-agent so a
	// cancelled wait doesn't leave an orphan worker running.
	Cancel(id string) bool

	// CollectResults waits for explicit jobs or, when no job ids are
	// supplied, jobs in the caller's allowed scope. Background callers
	// may collect their descendants; foreground callers may collect any
	// explicit job id or top-level jobs by default.
	// The caller must finish any returned collection after delivery.
	CollectResults(ctx context.Context, req JobCollectRequest) (JobCollection, error)
}

// JobSpawnRequest mirrors jobs.SpawnRequest.
type JobSpawnRequest struct {
	Prompt       string
	ParentJobID  string
	ParentDepth  int
	Provider     string
	Model        string
	Computer     string
	SystemPrompt string
	AllowWrite   bool
}

// JobCollection reserves only the results included in this reply.
// Call Finish once with true after delivery, or false to release them.
// An empty collection has no Finish callback.
type JobCollection struct {
	Results []JobWaitResult
	Finish  func(delivered bool) error
}

type JobCollectRequest struct {
	ParentJobID string
	ParentDepth int
	JobIDs      []string
	Scope       string
	Timeout     time.Duration
}

// JobSpawnResult mirrors jobs.Snapshot (the success return of Spawn).
// Only the fields the spawn_agent tool actually consumes are mirrored;
// callers that need more can extend this struct alongside the adapter.
type JobSpawnResult struct {
	ID             string
	Provider       string
	Model          string
	Prompt         string
	Depth          int
	ComputerID     string
	ComputerName   string
	WorkingDir     string
	WorktreePath   string
	WorktreeBranch string
}

type JobArtifact struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Title      string         `json:"title"`
	Summary    string         `json:"summary,omitempty"`
	Path       string         `json:"path,omitempty"`
	SourceTool string         `json:"source_tool,omitempty"`
	IsError    bool           `json:"is_error,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
	SizeBytes  int            `json:"size_bytes,omitempty"`
	Preview    string         `json:"preview,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

// JobSpawnError mirrors jobs.SpawnError.
type JobSpawnError struct {
	Code   string
	Reason string
}

func (e *JobSpawnError) Error() string {
	if e == nil {
		return ""
	}
	if e.Reason == "" {
		return e.Code
	}
	return e.Code + ": " + e.Reason
}

// JobWaitResult mirrors jobs.Result. State is carried as a string label
// (e.g. "completed", "failed", "cancelled") so the tools package doesn't
// have to re-declare the State enum.
type JobWaitResult struct {
	JobID       string
	ParentJobID string
	Provider    string
	Model       string
	Prompt      string
	Summary     string
	Error       string
	Reason      string
	State       string
	// AbandonCause explains an "abandoned" state: app-exit or transport-lost.
	// Empty for every other state. The model needs the cause, not just the
	// verdict — "the app closed under it" and "the connection died and the
	// remote process may still be running" call for different next steps.
	AbandonCause   string
	Depth          int
	ComputerID     string
	ComputerName   string
	WorkingDir     string
	DurationMS     int64
	InputTokens    int
	OutputTokens   int
	CostUSD        float64
	CostUnpriced   bool
	Artifacts      []JobArtifact
	WorktreePath   string
	WorktreeBranch string
	WorktreeBase   string
}
