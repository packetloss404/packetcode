package jobs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/hooks"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/tools"
)

const spawnModelValidationTimeout = 5 * time.Second

// Config bundles the dependencies a Manager needs. Most are shared with
// the main App (Registry, Tools, MainSessions, CostTracker, Approver) so
// background jobs see the same provider/tool surface and feed cost
// totals into the same Tracker.
type Config struct {
	// OutputFilter is an immutable snapshot. It never changes a live tool's inputs.
	OutputFilter *redact.Filter

	// Registry is the main provider registry. Each job gets a
	// derived single-provider registry built from the resolved
	// (provider, model) pair so hot-switching the main session does
	// not retroactively affect a running job.
	Registry *provider.Registry

	// Tools is the main tool registry. The Manager clones it per job
	// (see buildJobToolRegistry); the source instances are never
	// mutated.
	Tools *tools.Registry

	// MainSessions provides the parent session id used to derive the
	// sub-session id (mainID + "-job-" + shortID). Optional: nil-safe,
	// falls back to "main".
	MainSessions *session.Manager

	// SessionsDir / BackupsDir / JobsDir are the per-tree state dirs.
	// Each job creates its own session.Manager rooted at SessionsDir.
	SessionsDir    string
	BackupsDir     string
	BackupMaxBytes int64
	JobsDir        string
	WorktreesDir   string

	// CostTracker is shared with the main App; jobs key into it under
	// their own sub-session ids so totals naturally aggregate.
	CostTracker *cost.Tracker

	// PricingFor looks up (input/M, output/M) for a (provider, model)
	// pair. Used when applying per-stream usage updates to the
	// per-job session record.
	PricingFor cost.PricingFunc
	// CacheRatesFor looks up the cache read/write multipliers for a
	// (provider, model). Optional; the provider package defaults apply.
	CacheRatesFor cost.CacheRateFunc

	// SystemPromptFor builds the per-job system prompt given the
	// parent's depth. Returning "" yields no system prompt.
	SystemPromptFor func(parentDepth int) string

	// Caps. Zero values fall back to spec defaults.
	MaxConcurrent        int // default 4
	MaxDepth             int // default 2
	MaxTotal             int // default 32
	AutoCompactThreshold int
	TokenBudget          int // input+output tokens per job; zero disables
	SugarCache           agent.SugarCacheConfig
	ConduitShadow        agent.ConduitShadowConfig

	// DefaultProvider/Model override the main registry's Active() when
	// the SpawnRequest doesn't specify its own. Either-or-both may be
	// empty.
	DefaultProvider string
	DefaultModel    string

	// Approver is the main session's Approver. The per-job adapter
	// (jobApprover) gates destructive tools through it.
	Approver agent.Approver
	// PermissionPolicy is shared with the foreground agent so background
	// jobs obey the same allow/ask/deny profile and rules.
	PermissionPolicy *permissions.Policy

	// Hooks is shared with the foreground agent so background jobs obey
	// the same lifecycle hook configuration.
	Hooks *hooks.Runner

	// Root is the project root (typically the working directory). Used
	// to instantiate per-job tool clones so they target the right
	// codebase.
	Root string

	// DefaultWorkspace binds top-level jobs that do not name a computer.
	// Its zero value preserves the historical local Root behavior.
	DefaultWorkspace Workspace
	// ResolveWorkspace maps explicit computer selectors and persisted stable
	// ids without performing network I/O.
	ResolveWorkspace WorkspaceResolver
	// LoopDetection is passed to every background agent. A sub-agent is the
	// case that most needs it -- nobody is watching a background job burn
	// iterations on a call that keeps returning the same thing.
	LoopDetection agent.LoopDetectionConfig

	// OpenBackend returns a fresh independently-owned backend lease for one remote
	// worker. Local jobs do not call it.
	OpenBackend BackendOpener

	// OnUpdate fires asynchronously on every state transition. The
	// Manager invokes it from a separate goroutine so a slow
	// subscriber can't block the worker.
	OnUpdate func(Snapshot)

	// SpawnTool is the optional factory used to plug a spawn_agent
	// tool into each per-job tool registry without
	// creating an import cycle (jobs ↔ tools). Returning nil omits
	// the tool. The factory is called only for jobs whose depth is
	// strictly less than MaxDepth-1, since deeper spawns would breach
	// the recursion cap.
	SpawnTool func(parentJobID string, parentDepth int, parentAllowWrite bool) tools.Tool

	// CollectTool is the optional factory used to plug a
	// collect_agent_results tool into each per-job tool registry. Unlike
	// SpawnTool it is not depth-gated: even leaf jobs may collect
	// results from children they spawned earlier.
	CollectTool func(parentJobID string, parentDepth int) tools.Tool
}

// SpawnRequest is the input to Manager.Spawn. ParentJobID/ParentDepth
// describe the spawning context; AllowWrite opts the new job into
// destructive tools (write_file/patch_file/execute_command).
type SpawnRequest struct {
	ReviewProvider provider.Provider // confirmed provider instance for pinned, tool-free repository reviews
	Workflow       *WorkflowGroup    // only for direct workflow jobs, descendants inherit from the parent
	Summarized     bool              // a workflow will report successful results together
	RequireUsage   bool              // aggregate workflow budget requires receipts even without a job budget
	Prompt         string
	ParentJobID    string
	ParentDepth    int
	Provider       string
	Model          string
	SystemPrompt   string
	AllowWrite     bool
	Computer       string // optional registered computer name/id selector
	// ExpectedWorkspace constrains a workflow spawn. It can only veto the
	// resolved target, never supply a backend, path or permission policy.
	ExpectedWorkspace *Workspace

	// VerifyWorktreeOf names an earlier job whose isolated worktree becomes
	// this job's root, so a read-only verifier can inspect the candidate
	// change instead of the project tree the work agent never touched.
	//
	// It is a job id and not a path on purpose: the Manager answers it from
	// the worktrees it created itself, so no caller can nominate a root. It
	// is refused alongside AllowWrite. Workflow requests require a recorded
	// worktree belonging to a completed direct writer of the same run.
	VerifyWorktreeOf string
}

// SpawnError discriminates programmatic Spawn failures so the caller
// (slash command handler, spawn_agent tool) can render the right
// message. Code is one of:
//   - "limit_reached"     — MaxTotal lifetime cap hit
//   - "depth_exceeded"    — request would exceed MaxDepth
//   - "unknown_provider"  — provider slug not registered
//   - "unknown_model"     — model id not exposed by provider
//   - "no_provider"       — neither request nor defaults nor Active()
//     yields a (provider, model) pair
//   - "manager_closed"    — Spawn called after Shutdown
//   - "workspace_unavailable" — target could not be resolved
//   - "workspace_identity_mismatch" — target changed since it was bound
type SpawnError struct {
	Code   string
	Reason string
}

func (e *SpawnError) Error() string {
	if e.Reason == "" {
		return e.Code
	}
	return e.Code + ": " + e.Reason
}

// Result is the post-completion summary the spawn_agent tool surfaces
// back to its parent and that DrainResults yields to the App for inline
// notification.
type Result struct {
	UsageUnconfirmed  bool
	JobID             string
	Provider          string
	Model             string
	Summary           string
	Error             string
	Reason            string
	State             State
	AbandonCause      AbandonCause
	Status            ResultStatus
	DurationMS        int64
	InputTokens       int
	OutputTokens      int
	CostUSD           float64
	CostUnpriced      bool
	ParentJobID       string
	Prompt            string
	Depth             int
	SessionID         string
	ComputerID        string
	ComputerName      string
	WorkingDir        string
	WorkspaceIdentity string
	Artifacts         []Artifact
	WorktreePath      string
	WorktreeBranch    string
	WorktreeBase      string
}

// Manager owns the lifecycle of every background job. Construction is
// per-app-instance — there is no global state.
type Manager struct {
	cfg Config

	mu           sync.RWMutex
	jobs         map[string]*Job
	resubmitting map[string]bool // guarded by mu; prevents duplicate manual recovery runs
	cancel       map[string]context.CancelFunc
	results      []Result
	subscribers  []func(Snapshot)
	liveSessions map[string]*session.Manager
	pathLocks    pathLockMap

	providerDefaults map[string]string
	// worktreeRoots records the root of every worktree this Manager created,
	// keyed by the job it was created for. It is the only source a verifier
	// root is resolved from — see resolveVerifyRoot.
	worktreeRoots map[string]worktreeBinding
	// verifyRoots holds the resolved read-only root a spawned job will run
	// in, keyed by that job's id. Job itself is the persisted record and a
	// verifier root is deliberately per-process: a job is never resumed, so
	// there is nothing for a reloaded root to mean.
	verifyRoots    map[string]worktreeBinding
	persistMu      sync.Mutex
	persistSeq     map[string]int64
	persistLeases  map[string]*jobLease
	persistPending map[string]persistedJob
	persistTimers  map[string]*time.Timer
	persistDelay   time.Duration
	failedWrites   sync.Map // id -> failed sequence, mutated under persistMu and read without blocking on disk
	closed         bool
	totalSpawned   int
	seq            int64

	// sem bounds concurrent runJob workers to MaxConcurrent.
	sem chan struct{}

	// baseCtx is the parent context for every per-job ctx. Cancelling
	// it (via Shutdown) propagates to every running job.
	baseCtx    context.Context
	cancelBase context.CancelFunc

	// wg tracks live worker goroutines so Shutdown can wait.
	wg sync.WaitGroup

	// terminal signals that a specific job has reached a terminal
	// state. WaitForJob blocks on this. Keyed by job id; a goroutine
	// closes the channel on terminal transition.
	terminalCh map[string]chan struct{}

	// unreadable records job files that could not be loaded at startup.
	// Written once during construction and read-only thereafter.
	unreadable []UnreadableRecord
}

// NewManager constructs a Manager with sane fallbacks for unset Config
// fields. It also runs orphan recovery against cfg.JobsDir so that any
// jobs left in non-terminal states by a previous app exit are rewritten
// as terminal and surfaced via List(): a running job becomes Abandoned
// (its outcome was never witnessed) and a queued job becomes Cancelled
// (it provably never ran). The recovered count is returned alongside any
// error encountered while reading existing job files.
func NewManager(cfg Config) (*Manager, int, error) {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 4
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = 2
	}
	if cfg.MaxTotal <= 0 {
		cfg.MaxTotal = 32
	}
	baseCtx, cancelBase := context.WithCancel(context.Background())
	m := &Manager{
		cfg:            cfg,
		jobs:           map[string]*Job{},
		cancel:         map[string]context.CancelFunc{},
		liveSessions:   map[string]*session.Manager{},
		pathLocks:      pathLockMap{},
		worktreeRoots:  map[string]worktreeBinding{},
		verifyRoots:    map[string]worktreeBinding{},
		persistSeq:     map[string]int64{},
		persistLeases:  map[string]*jobLease{},
		persistPending: map[string]persistedJob{},
		persistTimers:  map[string]*time.Timer{},
		persistDelay:   100 * time.Millisecond,
		sem:            make(chan struct{}, cfg.MaxConcurrent),
		baseCtx:        baseCtx,
		cancelBase:     cancelBase,
		terminalCh:     map[string]chan struct{}{},
	}
	if cfg.OnUpdate != nil {
		m.subscribers = append(m.subscribers, cfg.OnUpdate)
	}
	loaded, recoveredJobs, unreadable, err := loadPersistedJobs(cfg.JobsDir, cfg.Root)
	m.unreadable = unreadable
	if err != nil {
		// Non-fatal: caller may continue with an empty job list.
		return m, 0, err
	}
	for _, j := range loaded {
		m.jobs[j.ID] = j
		m.persistSeq[j.ID] = j.Seq
		if j.Seq > m.seq {
			m.seq = j.Seq
		}
		if j.State.IsTerminal() {
			status := normalizeResultStatus(j.ResultStatus)
			if status == ResultStatusPending || status == ResultStatusSeen {
				m.results = append(m.results, resultFromJob(j))
			}
		}
	}
	sort.SliceStable(m.results, func(i, j int) bool {
		left := jobResultSortTime(m.jobs[m.results[i].JobID])
		right := jobResultSortTime(m.jobs[m.results[j].JobID])
		return left.Before(right)
	})
	return m, len(recoveredJobs), nil
}

// UnreadableRecords returns the job files that could not be loaded at
// startup. Callers surface these so a job that was dropped is reported as
// dropped rather than disappearing from the list without explanation.
func (m *Manager) UnreadableRecords() []UnreadableRecord {
	if len(m.unreadable) == 0 {
		return nil
	}
	out := make([]UnreadableRecord, len(m.unreadable))
	copy(out, m.unreadable)
	return out
}

// Subscribe registers an additional snapshot callback. Used by the App
// to attach UI fan-out after the Manager is constructed (e.g. to plumb
// into tea.Program.Send). Callbacks run in their own goroutine.
func (m *Manager) Subscribe(fn func(Snapshot)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.subscribers = append(m.subscribers, fn)
	m.mu.Unlock()
}

// SetSpawnToolFactory installs (or replaces) the SpawnTool factory
// after Manager construction. This closes the chicken-and-egg between
// "the factory needs *Manager" and "the config is passed by value into
// NewManager". Safe to call before any jobs have been spawned; calling
// it concurrently with running workers is safe but may affect
// subsequent job boots only.
func (m *Manager) SetSpawnToolFactory(fn func(parentJobID string, parentDepth int, parentAllowWrite bool) tools.Tool) {
	m.mu.Lock()
	m.cfg.SpawnTool = fn
	m.mu.Unlock()
}

// SetCollectToolFactory installs (or replaces) the CollectTool factory
// after Manager construction. Safe to call before any jobs have been
// spawned; subsequent job boots see the latest factory.
func (m *Manager) SetCollectToolFactory(fn func(parentJobID string, parentDepth int) tools.Tool) {
	m.mu.Lock()
	m.cfg.CollectTool = fn
	m.mu.Unlock()
}

// SetApprover installs (or replaces) the per-job parent Approver after
// Manager construction. The App uses this when it constructs its
// uiApprover internally; main.go wires that approver back into the
// Manager after app.New returns. As with SetSpawnToolFactory, the new
// value takes effect on subsequent job boots.
func (m *Manager) SetApprover(a agent.Approver) {
	m.mu.Lock()
	m.cfg.Approver = a
	m.mu.Unlock()
}

// SetPermissionPolicy installs the effective foreground permission
// policy for subsequently spawned jobs. Running jobs keep the immutable
// policy snapshot they were started with.
func (m *Manager) SetPermissionPolicy(policy *permissions.Policy) {
	m.mu.Lock()
	m.cfg.PermissionPolicy = policy
	m.mu.Unlock()
}

// RemainingJobs reports the unused lifetime allowance. Spawn still enforces
// the cap if another caller starts work after a workflow checks it.
func (m *Manager) RemainingJobs() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return max(0, m.cfg.MaxTotal-m.totalSpawned)
}

// ActiveCount returns the number of jobs in StateQueued or StateRunning.
func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, j := range m.jobs {
		if j.State == StateQueued || j.State == StateRunning {
			n++
		}
	}
	return n
}

// RecordsSaved reports whether all job records are ready for a restart.
// A job becomes terminal before its final write. Its lease stays held until
// that write succeeds. Failed writes to older records also remain pending.
func (m *Manager) RecordsSaved() bool {
	if !m.persistMu.TryLock() {
		return false
	}
	defer m.persistMu.Unlock()
	return len(m.persistLeases) == 0 && len(m.persistPending) == 0
}

// Get returns a snapshot of the named job. ok=false when id is unknown.
func (m *Manager) Get(id string) (Snapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	if !ok {
		return Snapshot{}, false
	}
	return m.withPersistence(snapshotOf(j)), true
}

func (m *Manager) withPersistence(s Snapshot) Snapshot {
	_, s.Unsaved = m.failedWrites.Load(s.ID)
	return s
}

// List returns snapshots of every known job sorted newest-first.
func (m *Manager) List() []Snapshot {
	m.mu.RLock()
	out := make([]Snapshot, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, m.withPersistence(snapshotOf(j)))
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if out[i].Seq != out[j].Seq {
			return out[i].Seq > out[j].Seq
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// Transcript returns the message history captured for a job. For jobs
// with an open sub-session it reads directly from that live session. If
// the worker has already exited, it reloads the persisted job session
// before falling back to the terminal in-memory snapshot.
func (m *Manager) Transcript(id string) ([]provider.Message, bool) {
	m.mu.RLock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.RUnlock()
		return nil, false
	}
	sessionID := j.SessionID
	liveSession := m.liveSessions[id]
	fallback := cloneTranscriptMessages(j.Transcript)
	sessionsDir := m.cfg.SessionsDir
	m.mu.RUnlock()

	if liveSession != nil {
		return snapshotTranscript(liveSession), true
	}
	if transcript, ok := loadSessionTranscript(sessionsDir, sessionID); ok {
		return transcript, true
	}
	return fallback, true
}

func (m *Manager) attachLiveSession(id string, sm *session.Manager) {
	if sm == nil {
		return
	}
	m.mu.Lock()
	if j := m.jobs[id]; j != nil && !j.State.IsTerminal() {
		m.liveSessions[id] = sm
	}
	m.mu.Unlock()
}

func (m *Manager) detachLiveSession(id string) {
	m.mu.Lock()
	delete(m.liveSessions, id)
	m.mu.Unlock()
}

func loadSessionTranscript(sessionsDir, sessionID string) ([]provider.Message, bool) {
	if sessionsDir == "" || sessionID == "" {
		return nil, false
	}
	// A viewer can observe the initial file before the worker attaches.
	// Never race the owning manager by writing a migration from a read.
	s, err := session.NewManager(sessionsDir).ReadSnapshot(sessionID)
	if err != nil {
		return nil, false
	}
	return s.Messages, true
}

func cloneTranscriptMessages(messages []provider.Message) []provider.Message {
	if messages == nil {
		return nil
	}
	out := make([]provider.Message, len(messages))
	copy(out, messages)
	for i := range out {
		if messages[i].ToolCalls != nil {
			out[i].ToolCalls = append([]provider.ToolCall(nil), messages[i].ToolCalls...)
		}
	}
	return out
}

// Cancel signals a single job. Returns false if the id is unknown or
// the job is already terminal.
//
// The cancel request is recorded and durably written *before* the context is
// cancelled. That ordering is the whole point: a context carries no cause, so
// a user cancel and a dead transport both arrive at the worker as an
// identical context.Canceled. Without this record on disk first, a stop that
// races the write would be reported as a confirmed cancellation nobody made.
func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok || j.State.IsTerminal() {
		m.mu.Unlock()
		return false
	}
	j.CancelRequest = CancelRequestUser
	m.stampSnapshotLocked(j, time.Now().UTC(), "cancelling", "cancellation requested", false, false)
	snap := snapshotOf(j)
	subs := snapshotCallbacks(m.subscribers)
	pending := toPersisted(j)
	cancel, ok := m.cancel[id]
	m.mu.Unlock()
	if !ok || cancel == nil {
		return false
	}
	// Best effort: a failed write costs us the discriminator and the job
	// degrades to abandoned, which is the safe direction to fail in.
	_ = m.savePersistedSnapshotImmediate(pending)
	m.fanOut(snap, subs)
	cancel()
	return true
}

// CancelAll cancels every running or queued job. Returns the number of
// cancel signals sent. Each Job has its cancel func registered at
// Spawn time (not after sem acquire), so this count includes queued
// jobs whose workers haven't yet started.
func (m *Manager) CancelAll() int {
	return m.cancelAllWithRequest(CancelRequestUser, "cancellation requested")
}

// cancelAllWithRequest records why every active job is being stopped, then
// cancels them. Shutdown passes CancelRequestShutdown so an app exit is not
// reported as a deliberate per-job cancellation: the two are different
// claims, and only one of them is something the user actually did.
func (m *Manager) cancelAllWithRequest(req CancelRequest, message string) int {
	m.mu.Lock()
	now := time.Now().UTC()
	cancellers := make([]context.CancelFunc, 0, len(m.cancel))
	snaps := make([]Snapshot, 0, len(m.cancel))
	pending := make([]persistedJob, 0, len(m.cancel))
	for id, j := range m.jobs {
		if j.State.IsTerminal() {
			continue
		}
		if c, ok := m.cancel[id]; ok {
			j.CancelRequest = req
			m.stampSnapshotLocked(j, now, "cancelling", message, false, false)
			cancellers = append(cancellers, c)
			snaps = append(snaps, snapshotOf(j))
			pending = append(pending, toPersisted(j))
		}
	}
	subs := snapshotCallbacks(m.subscribers)
	m.mu.Unlock()
	for _, p := range pending {
		_ = m.savePersistedSnapshotImmediate(p)
	}
	for _, snap := range snaps {
		m.fanOut(snap, subs)
	}
	for _, c := range cancellers {
		c()
	}
	return len(cancellers)
}

// Shutdown cancels every active job and waits up to timeout for the
// workers to exit. Returns an error if any worker is still running when
// the timeout elapses or a job record could not be persisted. The manager
// remains closed, but later calls still wait for workers and retry writes.
func (m *Manager) Shutdown(timeout time.Duration) error {
	m.mu.Lock()
	wasClosed := m.closed
	m.closed = true
	m.mu.Unlock()

	if !wasClosed {
		m.cancelAllWithRequest(CancelRequestShutdown, "app shutdown")
		m.cancelBase()
	}

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return m.flushAllPendingSnapshots()
	case <-time.After(timeout):
		shutdownErr := fmt.Errorf("jobs.Shutdown: %d workers still running after %s", m.activeWorkerCount(), timeout)
		if flushErr := m.flushAllPendingSnapshots(); flushErr != nil {
			return errors.Join(shutdownErr, flushErr)
		}
		return shutdownErr
	}
}

func (m *Manager) activeWorkerCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, j := range m.jobs {
		if !j.State.IsTerminal() {
			n++
		}
	}
	return n
}

// PendingResults returns up to n undecided terminal results oldest-first
// without consuming them. Passing n <= 0 returns every pending/seen
// result. Ignored and injected results are final and are not returned.
func (m *Manager) PendingResults(n int) []Result {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return copyResults(m.results, n)
}

// MarkResultSeen records that a terminal result has been surfaced to
// the user but has not been injected into Agent View. Seen results stay
// available for a later explicit ignore/inject decision.
func (m *Manager) MarkResultSeen(id string) (Result, bool) {
	return m.markResultStatus(id, ResultStatusSeen)
}

// MarkResultIgnored finalises a terminal result without injecting it
// into Agent View.
func (m *Manager) MarkResultIgnored(id string) (Result, bool) {
	return m.markResultStatus(id, ResultStatusIgnored)
}

// MarkResultInjected finalises a terminal result as injected into Agent
// View and returns the Result payload the caller should add to the
// foreground session.
func (m *Manager) MarkResultInjected(id string) (Result, bool) {
	return m.markResultStatus(id, ResultStatusInjected)
}

// InjectResult reserves the result before calling consume. A failed consumer
// leaves it available for an explicit retry.
func (m *Manager) InjectResult(id string, consume func(Result) error) (Result, bool, error) {
	if consume == nil {
		return Result{}, false, fmt.Errorf("nil result consumer")
	}
	res, claim, err := m.reserveResult(id)
	if claim == nil {
		return res, false, err
	}
	defer claim.release()
	if err := consume(res); err != nil {
		return res, false, err
	}
	return res, true, claim.commit(ResultStatusInjected)
}

// A claim gives injection and collection the same exclusive right to
// deliver a result. No manager mutex is held while the session saves it.
type resultClaim struct {
	collector string
	m         *Manager
	job       *Job
	lease     *jobLease
}

func (m *Manager) reserveResult(id string) (Result, *resultClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[id]
	if j == nil || !j.State.IsTerminal() || j.delivering {
		return Result{}, nil, nil
	}
	if resultStatusFinal(j.ResultStatus) {
		return resultFromJob(j), nil, nil
	}
	lease, err := m.claimResultLocked(j)
	res := resultFromJob(j)
	if err != nil || resultStatusFinal(j.ResultStatus) {
		return res, nil, err
	}
	j.delivering = true
	return res, &resultClaim{m: m, job: j, lease: lease}, nil
}

func (c *resultClaim) release() {
	c.lease.release()
	c.m.mu.Lock()
	c.job.delivering = false
	c.m.mu.Unlock()
}

func (c *resultClaim) commit(status ResultStatus) error {
	m, j := c.m, c.job
	m.mu.Lock()
	j.ResultStatus = status
	j.deliveredTo = c.collector
	m.stampSnapshotLocked(j, time.Now().UTC(), "result "+status.String(), "", false, false)
	m.removeQueuedResultLocked(j.ID)
	subs := snapshotCallbacks(m.subscribers)
	snap := snapshotOf(j)
	persisted := toPersisted(j)
	m.mu.Unlock()

	m.persistMu.Lock()
	if c.lease != nil {
		// On storage failure, keep the lease with the pending snapshot
		// until a successful retry. The session already contains the result.
		m.persistLeases[j.ID] = c.lease
		c.lease = nil
	}
	err := m.savePersistedSnapshotLocked(persisted)
	m.persistMu.Unlock()
	m.fanOut(snap, subs)
	return err
}

// Caller holds m.mu. Check durable finality before making a side effect.
func (m *Manager) claimResultLocked(j *Job) (*jobLease, error) {
	if m.cfg.JobsDir == "" {
		return nil, nil
	}
	// A newly finished job can be visible just before its owner writes the
	// terminal snapshot. Finish that transition before taking a result lease.
	m.persistMu.Lock()
	if m.persistLeases[j.ID] != nil {
		if err := m.savePersistedSnapshotLocked(toPersisted(j)); err != nil {
			m.persistMu.Unlock()
			return nil, err
		}
	}
	m.persistMu.Unlock()
	latest, lease, err := lockTerminal(m.cfg.JobsDir, j.ID, j.ownerLease, j.Recovered)
	if err != nil {
		return nil, err
	}
	j.ResubmittedAs = latest.ResubmittedAs
	j.Seq = max(j.Seq, latest.Seq)
	if status := parseResultStatus(latest.ResultStatus); resultStatusFinal(status) {
		j.ResultStatus = status
		m.removeQueuedResultLocked(j.ID)
		lease.release()
		return nil, nil
	}
	return lease, nil
}

// Result returns the current terminal result payload without changing
// its lifecycle status. Finalized results are not returned for another
// user decision.
func (m *Manager) Result(id string) (Result, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	if !ok || !j.State.IsTerminal() {
		return Result{}, false
	}
	current := normalizeResultStatus(j.ResultStatus)
	if resultStatusFinal(current) {
		return Result{}, false
	}
	return resultFromJob(j), true
}

func (m *Manager) markResultStatus(id string, status ResultStatus) (Result, bool) {
	status = normalizeResultStatus(status)
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok || !j.State.IsTerminal() || j.delivering {
		m.mu.Unlock()
		return Result{}, false
	}
	current := normalizeResultStatus(j.ResultStatus)
	if current == status {
		res := resultFromJob(j)
		m.mu.Unlock()
		return res, true
	}
	if resultStatusFinal(current) {
		res := resultFromJob(j)
		m.mu.Unlock()
		return res, false
	}
	j.ResultStatus = status
	m.stampSnapshotLocked(j, time.Now().UTC(), "result "+status.String(), "", false, false)
	res := resultFromJob(j)
	if resultStatusFinal(status) {
		m.removeQueuedResultLocked(id)
	} else {
		m.upsertQueuedResultLocked(res)
	}
	subs := snapshotCallbacks(m.subscribers)
	snap := snapshotOf(j)
	persisted := toPersisted(j)
	m.mu.Unlock()

	_ = m.savePersistedSnapshot(persisted)
	m.fanOut(snap, subs)
	return res, true
}

// DrainResults removes up to n undecided entries from the internal
// results queue and returns them oldest-first. This is the legacy drain
// path retained for migration compatibility; new Agent View flows should
// prefer PendingResults plus MarkResultSeen/MarkResultIgnored/
// MarkResultInjected so injection is an explicit decision. Drained
// results are marked injected.
func (m *Manager) DrainResults(n int) []Result {
	m.mu.Lock()
	if len(m.results) == 0 {
		m.mu.Unlock()
		return nil
	}
	if n <= 0 || n > len(m.results) {
		n = len(m.results)
	}
	out := make([]Result, 0, n)
	toSave := make([]persistedJob, 0, n)
	var snaps []Snapshot
	subs := snapshotCallbacks(m.subscribers)
	kept := m.results[:0]
	for _, r := range m.results[:n] {
		if j := m.jobs[r.JobID]; j != nil && j.State.IsTerminal() {
			if j.delivering {
				kept = append(kept, r)
				continue
			}
			j.ResultStatus = ResultStatusInjected
			m.stampSnapshotLocked(j, time.Now().UTC(), "result injected", "", false, false)
			out = append(out, resultFromJob(j))
			toSave = append(toSave, toPersisted(j))
			snaps = append(snaps, snapshotOf(j))
		} else {
			r.Status = ResultStatusInjected
			out = append(out, r)
		}
	}
	m.results = append(kept, m.results[n:]...)
	m.mu.Unlock()

	for _, p := range toSave {
		_ = m.savePersistedSnapshot(p)
	}
	for _, snap := range snaps {
		m.fanOut(snap, subs)
	}
	return out
}

// WaitForJob blocks until the named job reaches a terminal state or
// timeout elapses. Returns ok=false if the id is unknown or the timeout
// fires before the job completes. The returned Result is consumed from
// the pending results queue so a waited child is not delivered again by
// DrainResults or Agent View injection.
func (m *Manager) WaitForJob(id string, timeout time.Duration) (Result, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return m.WaitForJobContext(ctx, id)
}

// WaitForJobContext waits until a job is terminal or ctx is cancelled.
func (m *Manager) WaitForJobContext(ctx context.Context, id string) (Result, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !m.waitForTerminal(ctx, id) {
		return Result{}, false
	}
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return Result{}, false
	}
	out := m.consumeResultLocked(j, ResultStatusConsumed)
	persisted := toPersisted(j)
	snap := snapshotOf(j)
	subs := snapshotCallbacks(m.subscribers)
	m.mu.Unlock()
	_ = m.savePersistedSnapshot(persisted)
	m.fanOut(snap, subs)
	return out, true
}

// waitForTerminal only observes completion. Even after a shared batch
// deadline, jobs that are already terminal can still be collected.
func (m *Manager) waitForTerminal(ctx context.Context, id string) bool {
	m.mu.RLock()
	j := m.jobs[id]
	if j == nil || j.State.IsTerminal() {
		m.mu.RUnlock()
		return j != nil
	}
	ch := m.terminalCh[id]
	m.mu.RUnlock()
	// Spawn registers the channel before publishing the job. Recovered
	// jobs are already terminal and were handled above.
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	}
}

// consumeResultLocked returns j's terminal Result and removes the first
// queued result for that job, if markTerminal has already enqueued it.
// Caller must hold m.mu for writing.
func (m *Manager) consumeResultLocked(j *Job, status ResultStatus) Result {
	if j.delivering {
		return resultFromJob(j)
	}
	j.ResultStatus = normalizeResultStatus(status)
	m.stampSnapshotLocked(j, time.Now().UTC(), "result "+j.ResultStatus.String(), "", false, false)
	for i, r := range m.results {
		if r.JobID == j.ID {
			copy(m.results[i:], m.results[i+1:])
			m.results = m.results[:len(m.results)-1]
			return resultFromJob(j)
		}
	}
	return resultFromJob(j)
}

func resultStatusFinal(status ResultStatus) bool {
	switch normalizeResultStatus(status) {
	case ResultStatusIgnored, ResultStatusInjected, ResultStatusConsumed:
		return true
	default:
		return false
	}
}

func copyResults(src []Result, n int) []Result {
	if len(src) == 0 {
		return nil
	}
	if n <= 0 || n > len(src) {
		n = len(src)
	}
	out := make([]Result, n)
	copy(out, src[:n])
	return out
}

func jobResultSortTime(j *Job) time.Time {
	if j == nil {
		return time.Time{}
	}
	if !j.FinishedAt.IsZero() {
		return j.FinishedAt
	}
	if !j.UpdatedAt.IsZero() {
		return j.UpdatedAt
	}
	if !j.CreatedAt.IsZero() {
		return j.CreatedAt
	}
	return time.Time{}
}

func (m *Manager) removeQueuedResultLocked(id string) {
	for i, r := range m.results {
		if r.JobID == id {
			copy(m.results[i:], m.results[i+1:])
			m.results = m.results[:len(m.results)-1]
			return
		}
	}
}

func (m *Manager) upsertQueuedResultLocked(res Result) {
	for i, r := range m.results {
		if r.JobID == res.JobID {
			m.results[i] = res
			return
		}
	}
	m.results = append(m.results, res)
}

// resultFromJob projects a Job into the Result tuple. Caller should
// have read-locked the manager (or otherwise know the Job is terminal).
func resultFromJob(j *Job) Result {
	dur := int64(0)
	if !j.StartedAt.IsZero() && !j.FinishedAt.IsZero() {
		dur = j.FinishedAt.Sub(j.StartedAt).Milliseconds()
	}
	return Result{
		JobID:             j.ID,
		Provider:          j.Provider,
		Model:             j.Model,
		Summary:           j.Summary,
		Error:             j.Error,
		Reason:            j.Reason,
		State:             j.State,
		AbandonCause:      snapshotAbandonCause(j),
		Status:            normalizeResultStatus(j.ResultStatus),
		DurationMS:        dur,
		UsageUnconfirmed:  j.UsageUnconfirmed,
		InputTokens:       j.InputTokens,
		OutputTokens:      j.OutputTokens,
		CostUSD:           j.CostUSD,
		CostUnpriced:      j.CostUnpriced,
		ParentJobID:       j.ParentJobID,
		Prompt:            j.Prompt,
		Depth:             j.Depth,
		SessionID:         j.SessionID,
		ComputerID:        j.ComputerID,
		ComputerName:      j.ComputerName,
		WorkingDir:        j.WorkingDir,
		WorkspaceIdentity: j.WorkspaceIdentity,
		Artifacts:         cloneArtifacts(j.Artifacts),
		WorktreePath:      j.WorktreePath,
		WorktreeBranch:    j.WorktreeBranch,
		WorktreeBase:      j.WorktreeBase,
	}
}

// Spawn enqueues a new job and starts its worker goroutine. The
// returned Snapshot reflects the StateQueued transition. Callers
// receive a *SpawnError (not a generic error) so they can switch on
// Code without string parsing.
func (m *Manager) Spawn(req SpawnRequest) (Snapshot, *SpawnError) {
	return m.spawn(req, "")
}

func (m *Manager) spawn(req SpawnRequest, resubmitOf string) (Snapshot, *SpawnError) {
	depth := req.ParentDepth
	if req.ParentJobID != "" {
		// When spawned by another job, depth is parent + 1.
		depth = req.ParentDepth + 1
	}

	m.mu.Lock()
	if perr := m.checkSpawnAllowedLocked(depth); perr != nil {
		m.mu.Unlock()
		return Snapshot{}, perr
	}
	m.mu.Unlock()

	workspace, perr := m.resolveSpawnWorkspace(req)
	if perr != nil {
		return Snapshot{}, perr
	}

	verifyRoot, hasVerifyRoot, perr := m.resolveVerifyRoot(req, workspace)
	if perr != nil {
		return Snapshot{}, perr
	}

	binding, perr := m.resolveProviderModel(req)
	if perr != nil {
		return Snapshot{}, perr
	}

	m.mu.Lock()
	if perr := m.checkSpawnAllowedLocked(depth); perr != nil {
		m.mu.Unlock()
		return Snapshot{}, perr
	}

	group, perr := m.workflowForSpawnLocked(req)
	if perr != nil {
		m.mu.Unlock()
		return Snapshot{}, perr
	}
	if group != nil && group.tokenBudget > 0 {
		req.RequireUsage = true
	}

	previous, claim, perr := m.claimResubmitLocked(resubmitOf, workspace)
	if perr != nil {
		m.mu.Unlock()
		return Snapshot{}, perr
	}
	defer claim.release()
	id, token, lease, err := m.reserveIDLocked()
	if err != nil {
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{Code: "persistence_failed", Reason: err.Error()}
	}

	mainID := "main"
	if m.cfg.MainSessions != nil {
		if cur := m.cfg.MainSessions.Current(); cur != nil {
			mainID = cur.ID
		}
	}
	subID := mainID + "-job-" + id

	now := time.Now().UTC()
	job := &Job{
		ID:                id,
		ownerLease:        token,
		ResubmitOf:        resubmitOf,
		requiresWorktree:  hasVerifyRoot,
		pinnedReview:      req.ReviewProvider != nil,
		SessionID:         subID,
		ParentJobID:       req.ParentJobID,
		summarized:        req.Summarized,
		Prompt:            req.Prompt,
		Provider:          binding.provider,
		Model:             binding.model,
		boundProvider:     binding.snapshot,
		modelNotices:      binding.notices,
		State:             StateQueued,
		CreatedAt:         now,
		UpdatedAt:         now,
		Depth:             depth,
		AllowWrite:        req.AllowWrite,
		ComputerID:        workspace.ComputerID,
		ComputerName:      workspace.ComputerName,
		WorkingDir:        workspace.WorkingDir,
		WorkspaceIdentity: workspace.Identity,
		OwnerRoot:         m.cfg.Root,
		ComputerPolicy:    workspace.Policy,
		// Allocated here, while the Job is still private to this critical
		// section, so the field is never reassigned once the worker starts.
		todos: tools.NewTodoStore(),
	}
	m.stampSnapshotLocked(job, now, "queued", req.Prompt, false, false)
	// Do not start work that cannot be recovered. Keep the job private until
	// its initial record is durable, while the manager lock excludes shutdown.
	if err := m.persistNewJobLocked(job, previous); err != nil {
		lease.release()
		m.mu.Unlock()
		return Snapshot{}, &SpawnError{Code: "persistence_failed", Reason: err.Error()}
	}
	if lease != nil {
		m.persistMu.Lock()
		m.persistLeases[id] = lease
		m.persistSeq[id] = job.Seq
		m.persistMu.Unlock()
	}
	// Allocate the per-job ctx and cancel func eagerly so /cancel works
	// while the job is still in StateQueued (i.e. before its worker has
	// acquired the semaphore).
	jobCtx, cancel := context.WithCancel(m.baseCtx)
	m.jobs[id] = job
	if group != nil {
		job.workflow = group
		group.addLocked(job)
	}
	if hasVerifyRoot {
		m.verifyRoots[id] = verifyRoot
	}
	m.cancel[id] = cancel
	m.totalSpawned++
	m.terminalCh[id] = make(chan struct{})
	snap := snapshotOf(job)
	subscribers := snapshotCallbacks(m.subscribers)
	// Counted while the lock that guards m.closed is still held. Shutdown
	// sets closed under the same lock and then calls wg.Wait, so ordering
	// Add before Unlock is what guarantees Wait sees this worker; an Add
	// after Shutdown's Wait returned would start a worker under a dead base
	// context that nothing waits for or flushes.
	m.wg.Add(1)
	m.mu.Unlock()

	m.fanOut(snap, subscribers)

	go m.runJob(job, req, jobCtx)

	return snap, nil
}

func (m *Manager) checkSpawnAllowedLocked(depth int) *SpawnError {
	if m.closed {
		return &SpawnError{Code: "manager_closed"}
	}
	if m.totalSpawned >= m.cfg.MaxTotal {
		return &SpawnError{
			Code:   "limit_reached",
			Reason: fmt.Sprintf("max %d background jobs per app run", m.cfg.MaxTotal),
		}
	}
	if depth >= m.cfg.MaxDepth {
		return &SpawnError{
			Code:   "depth_exceeded",
			Reason: fmt.Sprintf("max background depth is %d", m.cfg.MaxDepth),
		}
	}
	return nil
}

// buildJobProviderRegistry constructs a fresh single-provider Registry
// containing only the (provider, model) pair the job is bound to. This
// matches the spec's isolation philosophy: a hot-switch in the main
// session does not retroactively switch a running job's model.
func (m *Manager) buildJobProviderRegistry(j *Job) (*provider.Registry, error) {
	if m.cfg.Registry == nil {
		return nil, fmt.Errorf("no provider registry configured")
	}
	prov, ok := m.cfg.Registry.Get(j.Provider)
	if j.boundProvider != nil {
		prov, ok = j.boundProvider, true
	}
	if !ok {
		return nil, fmt.Errorf("provider %q not registered", j.Provider)
	}
	sub := provider.NewRegistry()
	sub.Register(prov)
	if err := sub.SetActive(j.Provider, j.Model); err != nil {
		return nil, err
	}
	return sub, nil
}

type modelBinding struct {
	provider, model string
	notices         []string
	snapshot        provider.Provider
}

// SetProviderDefaultModel records the model to use when a job names a
// different provider. Keep a snapshot so workers never read mutable UI config.
func (m *Manager) SetProviderDefaultModel(slug, model string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.providerDefaults == nil {
		m.providerDefaults = make(map[string]string)
	}
	m.providerDefaults[slug] = model
}

// Bind the provider first, then consider only models belonging to it.
// A matching ID on two endpoints does not make their defaults interchangeable.
func (m *Manager) resolveProviderModel(req SpawnRequest) (modelBinding, *SpawnError) {
	reg := m.cfg.Registry
	var activeSlug, activeModel string
	if reg != nil {
		if active, id := reg.Active(); active != nil {
			activeSlug, activeModel = active.Slug(), id
		}
	}
	defaultSlug := cmp.Or(m.cfg.DefaultProvider, activeSlug)
	provSlug := cmp.Or(req.Provider, defaultSlug)
	modelID := req.Model
	if modelID == "" && provSlug == defaultSlug {
		modelID = m.cfg.DefaultModel
	}
	if modelID == "" && provSlug == activeSlug {
		modelID = activeModel
	}
	if provSlug == "" || (reg == nil && modelID == "") {
		return modelBinding{}, &SpawnError{Code: "no_provider", Reason: "no default (provider, model) pair available"}
	}
	binding := modelBinding{provider: provSlug}
	if req.ReviewProvider != nil && (reg == nil || req.AllowWrite) {
		return modelBinding{}, &SpawnError{Code: "review_destination", Reason: "pinned review requires a read-only job on the confirmed provider"}
	}
	if reg != nil {
		prov, ok := reg.Get(provSlug)
		if !ok {
			return modelBinding{}, &SpawnError{Code: "unknown_provider", Reason: provSlug}
		}
		if req.ReviewProvider != nil {
			if req.ReviewProvider != prov {
				return modelBinding{}, &SpawnError{Code: "review_destination", Reason: "review provider changed. Make a fresh /repo-review plan"}
			}
			// Even a provider without ForJob must not be resolved again at dequeue.
			binding.snapshot = prov
		}
		if modelID == "" {
			m.mu.RLock()
			modelID = m.providerDefaults[provSlug]
			m.mu.RUnlock()
			if d, ok := prov.(provider.LocalModelCatalog); ok && modelID == "" {
				modelID = d.DefaultModelID()
			}
		}
		if modelID == "" {
			return modelBinding{}, &SpawnError{Code: "unknown_model", Reason: fmt.Sprintf("no saved model for %s, specify --model or select one in /model", provSlug)}
		}
		if perr := validateSpawnModel(m.baseCtx, reg, prov, modelID); perr != nil {
			perr.Reason = m.cfg.OutputFilter.Text(perr.Reason)
			return modelBinding{}, perr
		}
		// Capture the job's notices before a foreground model or effort change.
		if n, ok := prov.(provider.ModelNoticer); ok {
			binding.notices = slices.Clone(n.ModelNotices(modelID))
		}
		// Freeze the validated provider before entering the commit lock.
		if snapshot, ok := prov.(interface{ ForJob() provider.Provider }); ok {
			binding.snapshot = snapshot.ForJob()
		}
	}
	binding.model = modelID
	return binding, nil
}

func validateSpawnModel(ctx context.Context, reg *provider.Registry, prov provider.Provider, modelID string) *SpawnError {
	models, ok := reg.CachedModels(prov.Slug())
	if !ok {
		listCtx, cancel := context.WithTimeout(ctx, spawnModelValidationTimeout)
		fetched, err := reg.RefreshModels(listCtx, prov.Slug())
		cancel()
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				return &SpawnError{Code: "manager_closed"}
			}
			return &SpawnError{
				Code:   "unknown_model",
				Reason: fmt.Sprintf("could not validate %s/%s: %v", prov.Slug(), modelID, err),
			}
		}
		models = fetched
	}
	for _, m := range models {
		if m.ID == modelID {
			return nil
		}
	}
	// A provider can still serve a model hidden from the picker.
	if r, ok := prov.(provider.ModelRecognizer); ok && r.RecognizesModel(modelID) {
		return nil
	}
	return &SpawnError{
		Code:   "unknown_model",
		Reason: fmt.Sprintf("%q is not exposed by provider %q", modelID, prov.Slug()),
	}
}

func trimActivityMessage(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 160 {
		return s
	}
	rs := []rune(s)
	if len(rs) <= 160 {
		return s
	}
	return string(rs[:157]) + "..."
}

// fanOut dispatches snap to every subscriber from a separate goroutine
// per subscriber so a slow callback can't block other subscribers or
// the worker. Callers must invoke fanOut with the manager lock NOT held.
func (m *Manager) fanOut(snap Snapshot, subs []func(Snapshot)) {
	snap = m.withPersistence(snap)
	for _, fn := range subs {
		fn := fn
		go func() {
			defer func() {
				_ = recover() // an exploding subscriber must not kill us
			}()
			fn(snap)
		}()
	}
}

// stampSnapshotLocked advances the job's externally visible snapshot
// metadata. Caller must hold m.mu for writing.
func (m *Manager) stampSnapshotLocked(j *Job, at time.Time, activity, message string, needsInput, needsApproval bool) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	if !j.UpdatedAt.IsZero() && !at.After(j.UpdatedAt) {
		at = j.UpdatedAt.Add(time.Nanosecond)
	}
	if j.CreatedAt.IsZero() {
		j.CreatedAt = at
	}
	j.UpdatedAt = at
	// A late chunk, worktree update or approval must not hide an outstanding
	// cancellation while the worker is draining.
	if !j.State.IsTerminal() && normalizeCancelRequest(j.CancelRequest) != CancelRequestNone {
		if activity != "cancelling" {
			activity, message = "cancelling", ""
		}
		needsInput, needsApproval = false, false
	}
	if activity != "" {
		j.LastActivity = activity
	}
	if message != "" {
		j.LastMessage = trimActivityMessage(message)
	}
	j.NeedsInput = needsInput
	j.NeedsApproval = needsApproval
	if m.seq < j.Seq {
		m.seq = j.Seq
	}
	m.seq++
	j.Seq = m.seq
}

// markTerminal flips the job's state to a terminal value, persists,
// signals the terminalCh, and fans out the final snapshot. It must be
// called while NOT holding m.mu.
func (m *Manager) markTerminal(j *Job, newState State, summary, errMsg, reason string, finalUsageInput, finalUsageOutput int, finalCost float64, transcript []provider.Message, artifacts []Artifact) {
	m.markTerminalCause(j, newState, "", summary, errMsg, reason, finalUsageInput, finalUsageOutput, finalCost, transcript, artifacts)
}

// markTerminalCause is markTerminal plus the abandonment cause. The cause is
// written under the same lock as the state so a reader can never observe
// StateAbandoned without the reason it is abandoned.
func (m *Manager) markTerminalCause(j *Job, newState State, cause AbandonCause, summary, errMsg, reason string, finalUsageInput, finalUsageOutput int, finalCost float64, transcript []provider.Message, artifacts []Artifact) {
	summary = m.cfg.OutputFilter.Text(summary)
	errMsg = m.cfg.OutputFilter.Text(errMsg)
	reason = m.cfg.OutputFilter.Text(reason)
	m.mu.Lock()
	if j.State.IsTerminal() {
		m.mu.Unlock()
		return
	}
	j.State = newState
	if j.workflow != nil {
		j.workflow.finishLocked()
	}
	if j.LastActivity == "cancelling" {
		j.LastMessage = ""
	}
	if newState == StateAbandoned {
		j.AbandonCause = normalizeAbandonCause(cause)
	}
	activity := newState.String()
	if newState == StateCompleted {
		activity = "ready for review"
	}
	if summary != "" {
		j.Summary = summary
		j.LastMessage = summary
	}
	if errMsg != "" {
		j.Error = errMsg
		j.LastMessage = errMsg
	}
	if reason != "" {
		j.Reason = reason
		if j.LastMessage == "" {
			j.LastMessage = reason
		}
	}
	if finalUsageInput > j.InputTokens {
		j.InputTokens = finalUsageInput
	}
	if finalUsageOutput > j.OutputTokens {
		j.OutputTokens = finalUsageOutput
	}
	if finalCost > j.CostUSD {
		j.CostUSD = finalCost
	}
	if len(transcript) > 0 {
		j.Transcript = transcript
	}
	if len(artifacts) > 0 {
		j.Artifacts = cloneArtifacts(artifacts)
	}
	now := time.Now().UTC()
	j.FinishedAt = now
	m.stampSnapshotLocked(j, now, activity, j.LastMessage, false, false)
	delete(m.cancel, j.ID)
	res := resultFromJob(j)
	m.results = append(m.results, res)
	subs := snapshotCallbacks(m.subscribers)
	ch := m.terminalCh[j.ID]
	snap := snapshotOf(j)
	persisted := toPersisted(j)
	m.mu.Unlock()

	_ = m.savePersistedSnapshotImmediate(persisted)

	if ch != nil {
		// Best-effort close (channel may have been closed by a racing
		// caller during shutdown). Recover protects against re-close.
		func() {
			defer func() { _ = recover() }()
			close(ch)
		}()
	}
	m.fanOut(snap, subs)
}

// markRunning flips the job from Queued to Running and fans out.
func (m *Manager) markRunning(j *Job) error {
	m.mu.Lock()
	if j.State.IsTerminal() {
		m.mu.Unlock()
		return errors.New("job is already terminal")
	}
	j.State = StateRunning
	now := time.Now().UTC()
	j.StartedAt = now
	m.stampSnapshotLocked(j, now, "working", "started", false, false)
	subs := snapshotCallbacks(m.subscribers)
	snap := snapshotOf(j)
	persisted := toPersisted(j)
	m.mu.Unlock()
	if err := m.savePersistedSnapshotImmediate(persisted); err != nil {
		return err
	}
	m.fanOut(snap, subs)
	return nil
}

func (m *Manager) updateActivity(j *Job, activity, message string, needsInput, needsApproval bool) {
	// Only the first 160 runes are visible. Bound the scan as the response
	// grows, and never publish a partial key to a subscriber or job record.
	preview := liveText(m.cfg.OutputFilter, message[:min(len(message), 160*4)], false)
	m.mu.Lock()
	if j.State.IsTerminal() {
		m.mu.Unlock()
		return
	}
	if activity == activityResponding {
		// Once clipped, further deltas in this reply cannot change either
		// view. Avoid queueing identical snapshots for every token.
		if len(j.live.current) > maxLiveBytes && j.LastActivity == activity {
			m.mu.Unlock()
			return
		}
		j.live.setReply(message)
	}
	m.stampSnapshotLocked(j, time.Now().UTC(), activity, preview, needsInput, needsApproval)
	subs := snapshotCallbacks(m.subscribers)
	snap := snapshotOf(j)
	persisted := toPersisted(j)
	m.mu.Unlock()
	_ = m.savePersistedSnapshot(persisted)
	m.fanOut(snap, subs)
}

func (m *Manager) savePersistedSnapshot(p persistedJob) error {
	if parseState(p.State).IsTerminal() {
		return m.saveTerminalSnapshot(p)
	}
	m.persistMu.Lock()
	if current, ok := m.persistPending[p.ID]; !ok || p.Seq >= current.Seq {
		m.persistPending[p.ID] = p
	}
	if _, ok := m.persistTimers[p.ID]; !ok {
		delay := m.persistDelay
		m.persistTimers[p.ID] = time.AfterFunc(delay, func() { m.flushPendingSnapshot(p.ID) })
	}
	m.persistMu.Unlock()
	return nil
}

func (m *Manager) saveTerminalSnapshot(p persistedJob) error {
	return m.savePersistedSnapshotImmediate(p)
}

// savePersistedSnapshotImmediate cancels a pending coalesced write and stores
// the newest snapshot synchronously. It is used for queued/running/terminal
// lifecycle transitions, which recovery must observe promptly.
func (m *Manager) savePersistedSnapshotImmediate(p persistedJob) error {
	m.persistMu.Lock()
	if timer := m.persistTimers[p.ID]; timer != nil {
		timer.Stop()
	}
	if pending, ok := m.persistPending[p.ID]; ok && pending.Seq > p.Seq {
		p = pending
	}
	delete(m.persistTimers, p.ID)
	err := m.savePersistedSnapshotLocked(p)
	m.persistMu.Unlock()
	return err
}

// flushAllPendingSnapshots stops every debounce timer and durably writes the
// latest queued snapshot for each job. Shutdown calls this after workers exit
// so no progress update is stranded in a timer goroutine.
func (m *Manager) flushAllPendingSnapshots() error {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()

	ids := make([]string, 0, len(m.persistPending))
	for id := range m.persistPending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, timer := range m.persistTimers {
		if timer != nil {
			timer.Stop()
		}
	}
	m.persistTimers = map[string]*time.Timer{}

	var firstErr error
	for _, id := range ids {
		p := m.persistPending[id]
		if err := m.savePersistedSnapshotLocked(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) flushPendingSnapshot(id string) {
	m.persistMu.Lock()
	p, ok := m.persistPending[id]
	delete(m.persistTimers, id)
	if ok {
		_ = m.savePersistedSnapshotLocked(p)
	}
	m.persistMu.Unlock()
}

func (m *Manager) failedSequence(id string) (int64, bool) {
	value, _ := m.failedWrites.Load(id)
	seq, ok := value.(int64)
	return seq, ok
}

func (m *Manager) savePersistedSnapshotLocked(p persistedJob) error {
	if p.Seq > 0 && p.Seq < m.persistSeq[p.ID] {
		if pending, ok := m.persistPending[p.ID]; ok && pending.Seq <= m.persistSeq[p.ID] {
			delete(m.persistPending, p.ID)
		}
		return nil
	}
	if err := saveJobUpdate(m.cfg.JobsDir, p, m.persistLeases[p.ID] != nil); err != nil {
		// Retain the newest failed write for the next update or shutdown to
		// retry. A failed write must not advance the durable sequence or be
		// forgotten before Shutdown can report the outstanding failure.
		if pending, ok := m.persistPending[p.ID]; !ok || p.Seq >= pending.Seq {
			m.persistPending[p.ID] = p
		}
		if prev, loaded := m.failedSequence(p.ID); !loaded || prev <= p.Seq {
			m.failedWrites.Store(p.ID, p.Seq)
			if !loaded {
				go m.notifySaveStatus(p.ID)
			}
		}
		return fmt.Errorf("persist job %s: %w", p.ID, err)
	}
	if seq, failed := m.failedSequence(p.ID); failed && p.Seq >= seq {
		m.failedWrites.Delete(p.ID)
		go m.notifySaveStatus(p.ID)
	}
	if p.Seq > m.persistSeq[p.ID] {
		m.persistSeq[p.ID] = p.Seq
	}
	if parseState(p.State).IsTerminal() {
		m.persistLeases[p.ID].release()
		delete(m.persistLeases, p.ID)
	}
	if pending, ok := m.persistPending[p.ID]; ok && pending.Seq <= p.Seq {
		delete(m.persistPending, p.ID)
	}
	return nil
}

// acquirePathLock returns (creating if needed) the mutex guarding the
// given absolute path. Used by pathLockTool to serialise concurrent
// writes from sibling jobs targeting the same file.
func (m *Manager) acquirePathLock(abs string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	mu, ok := m.pathLocks[abs]
	if !ok {
		mu = &sync.Mutex{}
		m.pathLocks[abs] = mu
	}
	return mu
}

// snapshotCallbacks returns a defensive copy of the subscriber slice
// the caller can iterate without holding the manager lock. Reads of
// nil yield nil safely.
func snapshotCallbacks(src []func(Snapshot)) []func(Snapshot) {
	if len(src) == 0 {
		return nil
	}
	out := make([]func(Snapshot), len(src))
	copy(out, src)
	return out
}

// newShortID returns an 8-char hex id derived from a fresh UUID. Short
// enough for the /jobs table; long enough that collisions in a single
// app run are vanishingly unlikely (we still loop on collision in
// Spawn for paranoia).
func newShortID() string {
	id := uuid.NewString()
	// UUID is 36 chars with dashes; first 8 hex chars are uniformly
	// random and don't include any dashes.
	out := make([]byte, 0, 8)
	for i := 0; i < len(id) && len(out) < 8; i++ {
		c := id[i]
		if c == '-' {
			continue
		}
		out = append(out, c)
	}
	return string(out)
}

// A timer can fail or recover between ordinary job events. Refresh Agent View
// without minting a new job sequence or repeating terminal announcements.
// Never acquire mu while holding persistMu (result claims lock in that order).
func (m *Manager) notifySaveStatus(id string) {
	m.mu.RLock()
	j := m.jobs[id]
	if j == nil {
		m.mu.RUnlock()
		return
	}
	s := snapshotOf(j)
	subs := snapshotCallbacks(m.subscribers)
	m.mu.RUnlock()
	m.fanOut(s, subs)
}

// RetryUnsaved only retries local record writes. It never starts a worker
// or delivers a result. A newer queued snapshot supersedes a failed one.
func (m *Manager) RetryUnsaved() (saved, failed int) {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	for id, p := range m.persistPending {
		if _, ok := m.failedWrites.Load(id); !ok {
			continue
		}
		if err := m.savePersistedSnapshotLocked(p); err != nil {
			failed++
		} else {
			saved++
		}
	}
	return saved, failed
}
