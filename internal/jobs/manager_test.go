package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/config"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/redact"
	"github.com/packetcode/packetcode/internal/testwait"
	"github.com/packetcode/packetcode/internal/tools"
)

func TestAgentViewKeepsReasoningOutOfActivity(t *testing.T) {
	const detail = "synthetic reasoning"
	p := &scriptedProvider{turns: [][]provider.StreamEvent{{
		{Type: provider.EventReasoningDelta, TextDelta: detail},
		{Type: provider.EventReasoningDelta, TextDelta: " continued"},
		{Type: provider.EventTextDelta, TextDelta: "No findings."},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 2, OutputTokens: 3}},
	}}}
	updates := make(chan Snapshot, 16)
	mgr, _ := newTestManager(t, p, func(c *Config) { c.OnUpdate = func(s Snapshot) { updates <- s } })
	job, err := mgr.Spawn(SpawnRequest{Prompt: "review"})
	require.Nil(t, err)
	result, ok := mgr.WaitForJob(job.ID, testwait.Timeout(5*time.Second))
	require.True(t, ok)
	require.Equal(t, "No findings.", result.Summary)
	// The first reasoning update follows queued and started. Callbacks can
	// arrive in any order, so check that specific snapshot by sequence.
	deadline := time.After(testwait.Timeout(2 * time.Second))
	for {
		select {
		case snap := <-updates:
			require.NotContains(t, snap.LastMessage, detail)
			if snap.Seq == job.Seq+2 {
				require.Equal(t, "working", snap.LastActivity)
				return
			}
		case <-deadline:
			t.Fatal("missing reasoning activity update")
		}
	}
}

// Test 1 — happy-path lifecycle: Queued → Running → Completed.
func TestManager_SpawnAndComplete(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}

	var (
		mu          sync.Mutex
		transitions []State
	)
	collect := func(s Snapshot) {
		mu.Lock()
		transitions = append(transitions, s.State)
		mu.Unlock()
	}
	mgr, _ := newTestManager(t, prov, func(c *Config) { c.OnUpdate = collect })

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "say hi"})
	require.Nil(t, perr)
	require.Equal(t, StateQueued, snap.State)

	waitFor(t, 2*time.Second, "job to complete", func() bool {
		got, ok := mgr.Get(snap.ID)
		return ok && got.State == StateCompleted
	})

	// Subscribers fire async — give them a beat to drain.
	waitFor(t, time.Second, "completed transition to fan out", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return containsState(transitions, StateCompleted)
	})

	mu.Lock()
	defer mu.Unlock()
	assert.Contains(t, transitions, StateQueued)
	assert.Contains(t, transitions, StateRunning)
	assert.Contains(t, transitions, StateCompleted)
}

func containsState(states []State, want State) bool {
	for _, state := range states {
		if state == want {
			return true
		}
	}
	return false
}

// Test 2 — at most MaxConcurrent jobs are in StateRunning at once.
func TestManager_ConcurrencyLimit(t *testing.T) {
	prov := &scriptedProvider{holdOpen: true}

	var (
		mu   sync.Mutex
		peak int
	)

	mgr, _ := newTestManager(t, prov, func(c *Config) { c.MaxConcurrent = 2 })

	const N = 6
	ids := make([]string, 0, N)
	for i := 0; i < N; i++ {
		s, perr := mgr.Spawn(SpawnRequest{Prompt: "hold"})
		require.Nil(t, perr)
		ids = append(ids, s.ID)
	}

	// Sample running counts for a short window — none should exceed 2.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		running := 0
		for _, id := range ids {
			snap, _ := mgr.Get(id)
			if snap.State == StateRunning {
				running++
			}
		}
		mu.Lock()
		if running > peak {
			peak = running
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}

	// Cancel everything to release the workers.
	mgr.CancelAll()
	waitFor(t, 2*time.Second, "all jobs to terminate", func() bool {
		for _, id := range ids {
			snap, _ := mgr.Get(id)
			if !snap.State.IsTerminal() {
				return false
			}
		}
		return true
	})

	mu.Lock()
	defer mu.Unlock()
	assert.LessOrEqual(t, peak, 2, "MaxConcurrent must cap simultaneously-running jobs")
	assert.GreaterOrEqual(t, peak, 1, "at least one job should reach Running")
}

// Test 3 — at MaxDepth-1, the per-job tool registry must NOT include
// spawn_agent (verified by checking the SpawnTool factory is not
// invoked when depth == MaxDepth-1).
func TestManager_DepthLimit(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}

	var spawnFactoryCalled int32
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.MaxDepth = 2
		c.SpawnTool = func(parentJobID string, parentDepth int, parentAllowWrite bool) tools.Tool {
			atomic.AddInt32(&spawnFactoryCalled, 1)
			return &noopTool{name: "spawn_agent"}
		}
	})

	// ParentDepth = MaxDepth-1 = 1 → resulting depth = 2 == MaxDepth → rejected.
	_, perr := mgr.Spawn(SpawnRequest{Prompt: "x", ParentJobID: "deadbeef", ParentDepth: 1})
	require.NotNil(t, perr)
	assert.Equal(t, "depth_exceeded", perr.Code)
	assert.Equal(t, int32(0), atomic.LoadInt32(&spawnFactoryCalled),
		"SpawnTool factory must not be invoked for depth-rejected jobs")

	// A job at depth 0 is fine; SpawnTool factory should be skipped because
	// 0 < MaxDepth-1 (=1) only when MaxDepth > 1; with MaxDepth=2 that is
	// 0 < 1 → factory IS called. Run a job at depth 0 to prove that path.
	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
	require.Nil(t, perr)
	waitFor(t, 2*time.Second, "spawn factory invoked for depth-0 job", func() bool {
		return atomic.LoadInt32(&spawnFactoryCalled) >= 1
	})
	waitFor(t, 2*time.Second, "depth-0 job completes", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateCompleted
	})
}

// Test 4 — MaxTotal lifetime cap returns SpawnError{limit_reached}.
func TestManager_LifetimeLimit(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		// 3 turns so first three jobs each get a turn (each job calls
		// ChatCompletion once).
		scriptedHello()[0],
		scriptedHello()[0],
		scriptedHello()[0],
	}}
	mgr, _ := newTestManager(t, prov, func(c *Config) { c.MaxTotal = 3 })

	for i := 0; i < 3; i++ {
		_, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
		require.Nil(t, perr, "spawn %d", i)
	}
	_, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
	require.NotNil(t, perr)
	assert.Equal(t, "limit_reached", perr.Code)
}

func TestManager_SpawnRejectsUnknownModelFromCache(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}
	mgr, _ := newTestManager(t, prov)
	mgr.cfg.Registry.SetCachedModels("scripted", []provider.Model{{ID: "scripted-model"}})

	_, perr := mgr.Spawn(SpawnRequest{Prompt: "x", Model: "made-up-model"})
	require.NotNil(t, perr)
	assert.Equal(t, "unknown_model", perr.Code)
	assert.Empty(t, mgr.List(), "invalid model must not enqueue a job")
	assert.Equal(t, int32(0), atomic.LoadInt32(&prov.listCalls), "cache hit should not call ListModels")
}

func TestManager_SpawnValidatesAndCachesUncachedModel(t *testing.T) {
	prov := &scriptedProvider{
		turns: [][]provider.StreamEvent{
			scriptedHello()[0],
			scriptedHello()[0],
		},
		models: []provider.Model{{ID: "custom-model"}},
	}
	mgr, _ := newTestManager(t, prov)

	first, perr := mgr.Spawn(SpawnRequest{Prompt: "x", Model: "custom-model"})
	require.Nil(t, perr)
	assert.Equal(t, "custom-model", first.Model)
	assert.Equal(t, int32(1), atomic.LoadInt32(&prov.listCalls))

	second, perr := mgr.Spawn(SpawnRequest{Prompt: "x", Model: "custom-model"})
	require.Nil(t, perr)
	assert.Equal(t, "custom-model", second.Model)
	assert.Equal(t, int32(1), atomic.LoadInt32(&prov.listCalls), "second spawn should use cached models")
}

func TestManager_SpawnRejectsWhenModelCatalogFails(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello(), listErr: errors.New("catalog down for test-credential")}
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.OutputFilter = redact.New("test-credential")
	})

	_, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
	require.NotNil(t, perr)
	assert.Equal(t, "unknown_model", perr.Code)
	assert.Contains(t, perr.Reason, "catalog down")
	assert.NotContains(t, perr.Reason, "test-credential")
	assert.Empty(t, mgr.List(), "unvalidated model must not enqueue a job")
}

// Test 5 — Cancel transitions a holdOpen job to StateCancelled.
func TestManager_Cancel(t *testing.T) {
	prov := &scriptedProvider{holdOpen: true}
	mgr, _ := newTestManager(t, prov)

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "loop forever"})
	require.Nil(t, perr)

	// Wait for it to enter Running so Cancel exercises the running-job
	// path, not the queued path.
	waitFor(t, time.Second, "job to be running", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateRunning
	})

	require.True(t, mgr.Cancel(snap.ID))

	waitFor(t, 2*time.Second, "job to reach Cancelled", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateCancelled
	})
}

// Test 6 — CancelAll cancels every active job, returns the count.
func TestManager_CancelAll(t *testing.T) {
	prov := &scriptedProvider{holdOpen: true}
	mgr, _ := newTestManager(t, prov, func(c *Config) { c.MaxConcurrent = 5 })

	const N = 5
	ids := make([]string, 0, N)
	for i := 0; i < N; i++ {
		s, perr := mgr.Spawn(SpawnRequest{Prompt: "hold"})
		require.Nil(t, perr)
		ids = append(ids, s.ID)
	}
	// More than one snapshot can report a pending cancellation while
	// workers drain. A fixed N-slot queue can drop another job's only event.
	var seenCancelling sync.Map
	mgr.Subscribe(func(s Snapshot) {
		if s.LastActivity == "cancelling" {
			seenCancelling.Store(s.ID, true)
		}
	})

	count := mgr.CancelAll()
	assert.Equal(t, N, count)
	waitFor(t, time.Second, "cancelling snapshot for each job", func() bool {
		for _, id := range ids {
			if _, ok := seenCancelling.Load(id); !ok {
				return false
			}
		}
		return true
	})

	waitFor(t, 2*time.Second, "all jobs cancelled", func() bool {
		for _, id := range ids {
			snap, _ := mgr.Get(id)
			if snap.State != StateCancelled {
				return false
			}
		}
		return true
	})
}

// Test 7 — Shutdown cancels in-flight jobs and persists Cancelled
// state to <jobsDir>/<id>.json.
func TestManager_Shutdown_Persists(t *testing.T) {
	prov := &scriptedProvider{holdOpen: true}
	jobsDir := t.TempDir()
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.JobsDir = jobsDir
		c.MaxConcurrent = 2
	})

	const N = 2
	ids := make([]string, 0, N)
	for i := 0; i < N; i++ {
		s, perr := mgr.Spawn(SpawnRequest{Prompt: "hold"})
		require.Nil(t, perr)
		ids = append(ids, s.ID)
	}

	// Wait for both to be Running so Shutdown actually cancels them
	// (rather than racing with worker startup).
	waitFor(t, time.Second, "both jobs running", func() bool {
		running := 0
		for _, id := range ids {
			snap, _ := mgr.Get(id)
			if snap.State == StateRunning {
				running++
			}
		}
		return running == N
	})

	require.NoError(t, mgr.Shutdown(testwait.Timeout(2*time.Second)))

	for _, id := range ids {
		snap, ok := mgr.Get(id)
		require.True(t, ok)
		assert.Equal(t, StateAbandoned, snap.State,
			"an app exit under a running job leaves its outcome unknown")
		assert.Equal(t, AbandonCauseAppExit, snap.AbandonCause)
		// File on disk exists.
		path := filepath.Join(jobsDir, id+".json")
		_, err := os.Stat(path)
		require.NoError(t, err, "persisted job file should exist for %s", id)
	}
	// A fresh Manager pointed at the same dir should NOT find anything
	// to resurrect, because Abandoned is terminal.
	_, recovered, err := NewManager(Config{JobsDir: jobsDir})
	require.NoError(t, err)
	assert.Equal(t, 0, recovered, "Cancelled jobs are terminal — nothing to resurrect")
}

// Test 8 — Orphan recovery rewrites pre-existing Running/Queued files.
func TestManager_OrphanRecovery(t *testing.T) {
	jobsDir := t.TempDir()
	// Hand-write a job file in StateRunning to simulate a crash.
	orphan := &Job{
		ID:        "orphan01",
		SessionID: "main-job-orphan01",
		Prompt:    "stale",
		Provider:  "scripted",
		Model:     "scripted-model",
		State:     StateRunning,
		CreatedAt: time.Now().UTC(),
	}
	require.NoError(t, saveSnapshot(jobsDir, orphan))

	mgr, recovered, err := NewManager(Config{JobsDir: jobsDir})
	require.NoError(t, err)
	require.Equal(t, 1, recovered)

	got, ok := mgr.Get("orphan01")
	require.True(t, ok)
	assert.Equal(t, StateAbandoned, got.State,
		"a job left running by a previous exit has an unknown outcome")
	assert.Equal(t, AbandonCauseAppExit, got.AbandonCause)
	// Read the file directly to confirm Reason was persisted.
	resurrectedJobs, err := loadOrphaned(jobsDir)
	require.NoError(t, err)
	assert.Empty(t, resurrectedJobs, "second Load finds nothing — already terminal")
}

// Test 9 — DrainResults yields one entry per completed job, then empty.
func TestManager_DrainResults(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		scriptedHello()[0],
		scriptedHello()[0],
		scriptedHello()[0],
	}}
	mgr, _ := newTestManager(t, prov)

	const N = 3
	for i := 0; i < N; i++ {
		_, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
		require.Nil(t, perr)
	}
	waitFor(t, 2*time.Second, "all jobs completed", func() bool {
		for _, snap := range mgr.List() {
			if snap.State != StateCompleted {
				return false
			}
		}
		return len(mgr.List()) == N
	})

	results := mgr.DrainResults(10)
	assert.Len(t, results, N)
	for _, result := range results {
		assert.Equal(t, ResultStatusInjected, result.Status)
	}
	assert.Empty(t, mgr.DrainResults(10))
}

func TestManager_ResultLifecycleControls(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		scriptedHello()[0],
		scriptedHello()[0],
		scriptedHello()[0],
	}}
	mgr, _ := newTestManager(t, prov, func(c *Config) { c.MaxConcurrent = 1 })

	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		snap, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
		require.Nil(t, perr)
		ids = append(ids, snap.ID)
	}
	waitFor(t, 2*time.Second, "all jobs completed", func() bool {
		for _, id := range ids {
			snap, _ := mgr.Get(id)
			if snap.State != StateCompleted {
				return false
			}
		}
		return true
	})

	pending := mgr.PendingResults(0)
	require.Len(t, pending, 3)
	for _, result := range pending {
		assert.Equal(t, ResultStatusPending, result.Status)
	}

	seen, ok := mgr.MarkResultSeen(ids[0])
	require.True(t, ok)
	assert.Equal(t, ResultStatusSeen, seen.Status)
	snap, ok := mgr.Get(ids[0])
	require.True(t, ok)
	assert.Equal(t, ResultStatusSeen, snap.ResultStatus)
	firstSeenSeq := snap.Seq
	seen, ok = mgr.MarkResultSeen(ids[0])
	require.True(t, ok)
	assert.Equal(t, ResultStatusSeen, seen.Status)
	snap, ok = mgr.Get(ids[0])
	require.True(t, ok)
	assert.Equal(t, firstSeenSeq, snap.Seq, "re-marking seen must not fan out a fresh snapshot")
	assertResultStatus(t, mgr.PendingResults(0), ids[0], ResultStatusSeen)

	ignored, ok := mgr.MarkResultIgnored(ids[0])
	require.True(t, ok)
	assert.Equal(t, ResultStatusIgnored, ignored.Status)
	assertNoResult(t, mgr.PendingResults(0), ids[0])

	injected, ok := mgr.MarkResultInjected(ids[1])
	require.True(t, ok)
	assert.Equal(t, ResultStatusInjected, injected.Status)
	assertNoResult(t, mgr.PendingResults(0), ids[1])

	legacy := mgr.DrainResults(0)
	require.Len(t, legacy, 1)
	assert.Equal(t, ids[2], legacy[0].JobID)
	assert.Equal(t, ResultStatusInjected, legacy[0].Status)
	assert.Empty(t, mgr.PendingResults(0))
}

func TestSpawnerAdapter_CollectResultsScopesToChildrenAndDescendants(t *testing.T) {
	mgr, recovered, err := NewManager(Config{JobsDir: t.TempDir()})
	require.NoError(t, err)
	require.Equal(t, 0, recovered)

	now := time.Now().UTC()
	mgr.mu.Lock()
	mgr.jobs["parent1"] = &Job{ID: "parent1", SessionID: "main-job-parent1", Provider: "p", Model: "m", State: StateCompleted, CreatedAt: now}
	mgr.jobs["child1"] = &Job{
		ID:          "child1",
		SessionID:   "main-job-child1",
		ParentJobID: "parent1",
		Provider:    "p",
		Model:       "m",
		State:       StateCompleted,
		CreatedAt:   now,
		Summary:     "child done",
		Artifacts:   []Artifact{{ID: "A1", Kind: "test", Summary: "go test ./... [exit 0]"}},
	}
	mgr.jobs["grand1"] = &Job{
		ID:          "grand1",
		SessionID:   "main-job-grand1",
		ParentJobID: "child1",
		Provider:    "p",
		Model:       "m",
		State:       StateCompleted,
		CreatedAt:   now,
		Summary:     "grandchild done",
	}
	mgr.jobs["other1"] = &Job{
		ID:          "other1",
		SessionID:   "main-job-other1",
		ParentJobID: "other-parent",
		Provider:    "p",
		Model:       "m",
		State:       StateCompleted,
		CreatedAt:   now,
		Summary:     "other done",
	}
	mgr.mu.Unlock()
	for _, j := range mgr.jobs {
		require.NoError(t, saveSnapshot(mgr.cfg.JobsDir, j))
	}

	group := mgr.NewWorkflowGroup(t.Context(), 3, 0)
	group.members = []*Job{mgr.jobs["child1"], mgr.jobs["grand1"]}
	spawner := mgr.AsToolsSpawner()
	children, err := spawner.CollectResults(t.Context(), tools.JobCollectRequest{
		ParentJobID: "parent1",
		Scope:       "children",
		Timeout:     time.Second,
	})
	require.NoError(t, err)
	require.Len(t, children.Results, 1)
	assert.Equal(t, "child1", children.Results[0].JobID)
	assert.Equal(t, "completed", children.Results[0].State)
	require.Len(t, children.Results[0].Artifacts, 1)
	assert.Equal(t, "test", children.Results[0].Artifacts[0].Kind)
	// Preparing a reply preserves the result for retry if delivery fails.
	require.NoError(t, children.Finish(false))
	assert.Empty(t, group.Receipts()[0].DeliveredTo)
	_, available := mgr.Result("child1")
	require.True(t, available)

	hidden, err := spawner.CollectResults(t.Context(), tools.JobCollectRequest{
		ParentJobID: "parent1", Scope: "children", JobIDs: []string{"grand1"},
	})
	require.NoError(t, err)
	require.Empty(t, hidden)

	descendants, err := spawner.CollectResults(t.Context(), tools.JobCollectRequest{
		ParentJobID: "parent1",
		Scope:       "descendants",
		Timeout:     time.Second,
	})
	require.NoError(t, err)
	require.Len(t, descendants.Results, 2)
	got := map[string]bool{}
	for _, res := range descendants.Results {
		got[res.JobID] = true
	}
	assert.True(t, got["child1"])
	assert.True(t, got["grand1"])
	assert.False(t, got["other1"])
	require.NoError(t, descendants.Finish(true))
	for _, receipt := range group.Receipts() {
		assert.Equal(t, "parent1", receipt.DeliveredTo)
	}
	for _, id := range []string{"child1", "grand1"} {
		snap, ok := mgr.Get(id)
		require.True(t, ok)
		assert.Equal(t, ResultStatusConsumed, snap.ResultStatus)
	}

	explicit, err := spawner.CollectResults(t.Context(), tools.JobCollectRequest{
		ParentJobID: "parent1",
		JobIDs:      []string{"other1"},
		Scope:       "descendants",
		Timeout:     time.Second,
	})
	require.NoError(t, err)
	assert.Empty(t, explicit)

	// Foreground collection defaults to top-level jobs. Explicit IDs
	// can also name jobs outside that scope.
	top, err := spawner.CollectResults(t.Context(), tools.JobCollectRequest{})
	require.NoError(t, err)
	require.Len(t, top.Results, 1)
	require.Equal(t, "parent1", top.Results[0].JobID)
	require.NoError(t, top.Finish(true))
	named, err := spawner.CollectResults(t.Context(), tools.JobCollectRequest{JobIDs: []string{"other1"}})
	require.NoError(t, err)
	require.Len(t, named.Results, 1)
	require.Equal(t, "other1", named.Results[0].JobID)
	require.NoError(t, named.Finish(true))
}

func TestManager_ResultStatusPersistenceRaceFree(t *testing.T) {
	turns := make([][]provider.StreamEvent, 16)
	for i := range turns {
		turns[i] = []provider.StreamEvent{
			{Type: provider.EventTextDelta, TextDelta: "done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		}
	}
	prov := &scriptedProvider{turns: turns}
	mgr, _ := newTestManager(t, prov, func(c *Config) { c.MaxConcurrent = 4 })

	ids := make([]string, 0, len(turns))
	for range turns {
		snap, perr := mgr.Spawn(SpawnRequest{Prompt: "x"})
		require.Nil(t, perr)
		ids = append(ids, snap.ID)
	}
	waitFor(t, 3*time.Second, "all jobs completed", func() bool {
		for _, id := range ids {
			snap, ok := mgr.Get(id)
			if !ok || snap.State != StateCompleted {
				return false
			}
		}
		return true
	})

	var wg sync.WaitGroup
	for _, id := range ids {
		id := id
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				switch i {
				case 0:
					_, _ = mgr.MarkResultSeen(id)
				case 1:
					_, _ = mgr.MarkResultIgnored(id)
				default:
					_, _ = mgr.MarkResultInjected(id)
				}
			}(i)
		}
	}
	wg.Wait()

	for _, id := range ids {
		snap, ok := mgr.Get(id)
		require.True(t, ok)
		assert.True(t, snap.State.IsTerminal())
		persisted, ok := readPersistedJob(filepath.Join(mgr.cfg.JobsDir, id+".json"))
		require.True(t, ok)
		assert.Equal(t, snap.Seq, persisted.Seq)
		assert.Equal(t, snap.State.String(), persisted.State)
		assert.Equal(t, snap.ResultStatus.String(), persisted.ResultStatus)
	}
}

func TestTranscriptViewerLeavesSessionFileUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.json")
	raw := []byte(`{"id":"legacy","messages":[{"role":"user","content":"original"}]}`)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	messages, ok := loadSessionTranscript(dir, "legacy")
	require.True(t, ok)
	require.Len(t, messages, 1)
	require.Equal(t, "original", messages[0].Content)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, raw, after)
}

func TestManager_TranscriptReadsLiveSubSessionWhileRunning(t *testing.T) {
	prov := &scriptedProvider{holdOpen: true}
	mgr, _ := newTestManager(t, prov)

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "inspect auth flow"})
	require.Nil(t, perr)

	var transcript []provider.Message
	waitFor(t, 60*time.Second, "running job transcript to include prompt", func() bool {
		current, exists := mgr.Get(snap.ID)
		require.True(t, exists)
		require.False(t, current.State.IsTerminal(), "worker stopped before prompt: %s", current.Error)
		var ok bool
		transcript, ok = mgr.Transcript(snap.ID)
		return ok && len(transcript) > 0 && transcript[0].Role == provider.RoleUser
	})

	require.NotEmpty(t, transcript)
	assert.Equal(t, provider.RoleUser, transcript[0].Role)
	assert.Contains(t, transcript[0].Content, "inspect auth flow")

	require.True(t, mgr.Cancel(snap.ID))
}

func TestManager_TranscriptFallsBackToPersistedJobSession(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}
	mgr, _ := newTestManager(t, prov)

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "say hi"})
	require.Nil(t, perr)
	waitFor(t, 2*time.Second, "job to complete", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateCompleted
	})

	mgr.mu.Lock()
	mgr.jobs[snap.ID].Transcript = nil
	mgr.mu.Unlock()

	transcript, ok := mgr.Transcript(snap.ID)
	require.True(t, ok)
	require.Len(t, transcript, 2)
	assert.Equal(t, provider.RoleUser, transcript[0].Role)
	assert.Equal(t, "say hi", transcript[0].Content)
	assert.Equal(t, provider.RoleAssistant, transcript[1].Role)
	assert.Equal(t, "hello", transcript[1].Content)
}

func TestManager_ReadOnlyJobCanSpawnReadOnlyChild(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "spawn1", Name: "spawn_agent"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"prompt":"child scout","wait":true}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "child done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "parent done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
	}}
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.MaxDepth = 2
	})
	mgr.SetSpawnToolFactory(func(parentJobID string, parentDepth int, parentAllowWrite bool) tools.Tool {
		return tools.NewBackgroundSpawnAgentTool(mgr.AsToolsSpawner(), parentJobID, parentDepth, parentAllowWrite)
	})

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "parent", AllowWrite: false})
	require.Nil(t, perr)
	waitFor(t, 3*time.Second, "parent and child complete", func() bool {
		if len(mgr.List()) != 2 {
			return false
		}
		for _, got := range mgr.List() {
			if got.State != StateCompleted {
				return false
			}
		}
		parent, _ := mgr.Get(snap.ID)
		return parent.Summary == "parent done"
	})

	results := mgr.DrainResults(0)
	require.Len(t, results, 1, "wait=true child result should be consumed by the parent job")
	assert.Equal(t, snap.ID, results[0].JobID)
}

func assertResultStatus(t *testing.T, results []Result, id string, status ResultStatus) {
	t.Helper()
	for _, result := range results {
		if result.JobID == id {
			assert.Equal(t, status, result.Status)
			return
		}
	}
	t.Fatalf("result %s not found in %#v", id, results)
}

func assertNoResult(t *testing.T, results []Result, id string) {
	t.Helper()
	for _, result := range results {
		if result.JobID == id {
			t.Fatalf("result %s unexpectedly present in %#v", id, results)
		}
	}
}

// Test 10 — backup isolation: a job's write_file should land in the
// per-job backup tree, not the parent's.
func TestManager_Isolation_Backups(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "c1", Name: "write_file"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"path":"hello.txt","content":"hi"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "wrote it"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
	}}

	root := initTestGitRepo(t)
	worktreesDir := t.TempDir()
	backupsRoot := t.TempDir()

	parentTools := tools.NewRegistry()
	parentTools.Register(tools.NewWriteFileTool(root, nil))

	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.Tools = parentTools
		c.Root = root
		c.WorktreesDir = worktreesDir
		c.BackupsDir = backupsRoot
	})

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "write hello.txt", AllowWrite: true})
	require.Nil(t, perr)
	waitFor(t, 3*time.Second, "job completes", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateCompleted
	})

	// The backup dir for the job's sub-session id should exist...
	got, _ := mgr.Get(snap.ID)
	require.NotEmpty(t, got.WorktreePath)
	assert.NotEqual(t, root, got.WorktreePath)
	assert.Contains(t, got.WorktreePath, worktreesDir)
	assert.NotEmpty(t, got.WorktreeBranch)
	assert.NotEmpty(t, got.WorktreeBase)
	assert.NoFileExists(t, filepath.Join(root, "hello.txt"))
	assert.FileExists(t, filepath.Join(got.WorktreePath, "hello.txt"))
	subBackup := filepath.Join(backupsRoot, "main-job-"+got.ID)
	_ = subBackup
	// ... and we've not perturbed the parent BackupManager (we never
	// constructed one; this test asserts the indirection: the parent's
	// stack remains zero because writes went through the per-job backups
	// keyed by SessionID. We verify by ensuring a directory exists for
	// the sub session id — proving Backup() was called against it.
	// The exact dir layout is BackupsDir/<sessionID>; we only check the
	// directory under our backupsRoot is non-empty.
	entries, err := readDirOrEmpty(backupsRoot)
	require.NoError(t, err)
	require.NotEmpty(t, entries, "per-job backup dir created")
	for _, e := range entries {
		// The directory name must include "-job-" — proving it's the
		// per-job sub-session, not a global parent directory.
		assert.Contains(t, e.Name(), "-job-")
	}
}

func TestManager_Worktree_ReadOnlyJobDoesNotCreateWorktree(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}
	root := initTestGitRepo(t)
	worktreesDir := t.TempDir()
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.Root = root
		c.WorktreesDir = worktreesDir
		c.Tools = makeMainRegistry(t, root)
	})

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "read only"})
	require.Nil(t, perr)
	waitFor(t, 2*time.Second, "read-only job completes", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateCompleted
	})
	got, _ := mgr.Get(snap.ID)
	assert.Empty(t, got.WorktreePath)
	assert.Empty(t, got.WorktreeBranch)
	assert.Empty(t, got.WorktreeBase)
	entries, err := os.ReadDir(worktreesDir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestManager_Worktree_WriteJobFailsOutsideGitRepo(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}
	root := t.TempDir()
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.Root = root
		c.WorktreesDir = t.TempDir()
		c.Tools = makeMainRegistry(t, root)
	})

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "write", AllowWrite: true})
	require.Nil(t, perr)
	waitFor(t, 2*time.Second, "write job fails without git worktree", func() bool {
		got, _ := mgr.Get(snap.ID)
		return got.State == StateFailed && strings.Contains(got.Error, "worktree")
	})
}

// Test 11 — pathLockTool serialises concurrent writes targeting the
// same absolute path. Asserts the inner Execute calls do not overlap.
func TestManager_PathLock_Serialises(t *testing.T) {
	prov := &scriptedProvider{turns: scriptedHello()}
	mgr, _ := newTestManager(t, prov, func(c *Config) { c.Root = t.TempDir() })

	var (
		mu     sync.Mutex
		active int
		peak   int
	)
	bodied := &noopTool{name: "write_file", approval: false, executor: func(ctx context.Context, _ json.RawMessage) (tools.ToolResult, error) {
		mu.Lock()
		active++
		if active > peak {
			peak = active
		}
		mu.Unlock()
		// Hold long enough for sibling goroutines to attempt entry.
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return tools.ToolResult{Content: "ok"}, nil
	}}
	wrapped := &pathLockTool{inner: bodied, m: mgr, root: mgr.cfg.Root, paramKey: "path"}

	const N = 4
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = wrapped.Execute(context.Background(), json.RawMessage(`{"path":"shared.txt"}`))
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, peak, "path lock must serialise — at most one active execute at a time")
	assert.Equal(t, int32(N), atomic.LoadInt32(&bodied.executed))
}

// Test 12 — cost aggregation: two completed jobs both contribute to
// cost.Tracker.TotalCost via their sub-session ids.
func TestManager_CostAggregation(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{
			{Type: provider.EventTextDelta, TextDelta: "a"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1_000_000, OutputTokens: 0}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "b"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 0, OutputTokens: 1_000_000}},
		},
	}}

	mgr, tr := newTestManager(t, prov)

	for i := 0; i < 2; i++ {
		_, perr := mgr.Spawn(SpawnRequest{Prompt: "go"})
		require.Nil(t, perr)
	}
	waitFor(t, 3*time.Second, "both jobs done", func() bool {
		count := 0
		for _, snap := range mgr.List() {
			if snap.State == StateCompleted {
				count++
			}
		}
		return count == 2
	})

	// $1/M in × 1M + $5/M out × 1M = $6 across both jobs.
	assert.InDelta(t, 6.0, tr.TotalCost(), 1e-6)
}

func TestManager_SnapshotMetadataMonotonicAcrossLifecycle(t *testing.T) {
	prov := &scriptedProvider{holdOpen: true}
	mgr, _ := newTestManager(t, prov)

	queued, perr := mgr.Spawn(SpawnRequest{Prompt: "watch me"})
	require.Nil(t, perr)
	require.Positive(t, queued.Seq)
	assert.Equal(t, "queued", queued.LastActivity)
	assert.Equal(t, "watch me", queued.LastMessage)
	assert.False(t, queued.UpdatedAt.Before(queued.CreatedAt))
	assert.False(t, queued.NeedsInput)
	assert.False(t, queued.NeedsApproval)

	var running Snapshot
	waitFor(t, time.Second, "job snapshot to advance while running", func() bool {
		got, ok := mgr.Get(queued.ID)
		if !ok || got.State != StateRunning || got.Seq <= queued.Seq {
			return false
		}
		running = got
		return got.UpdatedAt.After(queued.UpdatedAt)
	})

	require.True(t, mgr.Cancel(queued.ID))
	var cancelled Snapshot
	waitFor(t, 2*time.Second, "job snapshot to advance on cancellation", func() bool {
		got, ok := mgr.Get(queued.ID)
		if !ok || got.State != StateCancelled || got.Seq <= running.Seq {
			return false
		}
		cancelled = got
		return got.UpdatedAt.After(running.UpdatedAt)
	})
	assert.Equal(t, "cancelled", cancelled.LastActivity)
	assert.False(t, cancelled.NeedsInput)
	assert.False(t, cancelled.NeedsApproval)
}

func TestManager_AutoToolsNeverMarkJobBlocked(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{{
		{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "c1", Name: "read_file"}},
		{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"path":"README.md"}`}},
		{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
		{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 1, ID: "c2", Name: "execute_command"}},
		{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 1, ArgumentsDelta: `{"command":"echo done"}`}},
		{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 1}},
		{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
	}, scriptedHello()[0]}}
	parent := &fakeApprover{}
	updates := make(chan Snapshot, 32)
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.Root = initTestGitRepo(t)
		c.WorktreesDir = t.TempDir()
		c.Tools = makeMainRegistry(t, c.Root)
		c.Approver = parent
		c.PermissionPolicy = permissions.DefaultPolicy().WithProfile(permissions.ProfileAuto)
		c.OnUpdate = func(s Snapshot) { updates <- s }
	})
	job, issue := mgr.Spawn(SpawnRequest{Prompt: "read then run", AllowWrite: true})
	require.Nil(t, issue)
	done := waitTerminal(t, mgr, job.ID, StateCompleted)
	require.Empty(t, parent.snapshotCalls())

	// Subscribers run asynchronously. Check every update for this single
	// job, including any transient blocked state before tool completion.
	var proposed []string
	deadline := time.After(testwait.Timeout(2 * time.Second))
	for seq := job.Seq; seq <= done.Seq; seq++ {
		select {
		case snap := <-updates:
			require.False(t, snap.Blocked(), "%s: %s", snap.LastActivity, snap.LastMessage)
			if snap.LastActivity == "tool proposed" {
				proposed = append(proposed, snap.LastMessage)
			}
		case <-deadline:
			t.Fatal("missing job activity update")
		}
	}
	require.ElementsMatch(t, []string{"read_file", "execute_command"}, proposed)
}

func TestManager_SnapshotMarksPendingApproval(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "c1", Name: "execute_command"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"command":"echo done"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
	}}
	parent := &blockingApprover{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	root := initTestGitRepo(t)
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.Root = root
		c.WorktreesDir = t.TempDir()
		c.Tools = makeMainRegistry(t, root)
		c.Approver = parent
	})

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "use command", AllowWrite: true})
	require.Nil(t, perr)

	waitFor(t, 2*time.Second, "approval request to block", func() bool {
		select {
		case <-parent.started:
			return true
		default:
			return false
		}
	})
	var pending Snapshot
	waitFor(t, time.Second, "snapshot to show pending approval", func() bool {
		got, ok := mgr.Get(snap.ID)
		if !ok {
			return false
		}
		pending = got
		return !got.NeedsInput && got.NeedsApproval && got.LastActivity == "needs approval"
	})
	assert.Greater(t, pending.Seq, snap.Seq)

	close(parent.release)
	waitFor(t, 2*time.Second, "job completes after approval", func() bool {
		got, ok := mgr.Get(snap.ID)
		return ok && got.State == StateCompleted && !got.NeedsInput && !got.NeedsApproval
	})
}

func TestManager_SetPermissionPolicyAppliesToFutureJobs(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "c1", Name: "execute_command"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"command":"echo done"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
	}}
	parent := &blockingApprover{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	root := initTestGitRepo(t)
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.Root = root
		c.WorktreesDir = t.TempDir()
		c.Tools = makeMainRegistry(t, root)
		c.Approver = parent
		c.PermissionPolicy = permissions.Must(config.PermissionConfig{Profile: "bypass"})
	})
	mgr.SetPermissionPolicy(permissions.DefaultPolicy())

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "use command", AllowWrite: true})
	require.Nil(t, perr)

	waitFor(t, 2*time.Second, "future job to use updated ask policy", func() bool {
		select {
		case <-parent.started:
			return true
		default:
			return false
		}
	})
	close(parent.release)
	waitFor(t, 2*time.Second, "job completes after updated-policy approval", func() bool {
		got, ok := mgr.Get(snap.ID)
		return ok && got.State == StateCompleted
	})
}

func TestManager_ReadOnlyJobPreservesExplicitSpawnDeny(t *testing.T) {
	prov := &scriptedProvider{turns: [][]provider.StreamEvent{
		{
			{Type: provider.EventToolCallStart, ToolCall: &provider.ToolCallDelta{Index: 0, ID: "spawn1", Name: "spawn_agent"}},
			{Type: provider.EventToolCallDelta, ToolCall: &provider.ToolCallDelta{Index: 0, ArgumentsDelta: `{"prompt":"child"}`}},
			{Type: provider.EventToolCallEnd, ToolCall: &provider.ToolCallDelta{Index: 0}},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
		{
			{Type: provider.EventTextDelta, TextDelta: "done"},
			{Type: provider.EventDone, Usage: &provider.Usage{InputTokens: 1, OutputTokens: 1}},
		},
	}}
	var executed int32
	spawnTool := &noopTool{name: "spawn_agent", approval: true, executor: func(ctx context.Context, raw json.RawMessage) (tools.ToolResult, error) {
		atomic.AddInt32(&executed, 1)
		return tools.ToolResult{Content: "spawned"}, nil
	}}
	mgr, _ := newTestManager(t, prov, func(c *Config) {
		c.PermissionPolicy = permissions.DefaultPolicy().WithRule("spawn_agent", permissions.DecisionDeny)
		c.SpawnTool = func(string, int, bool) tools.Tool {
			return spawnTool
		}
	})

	snap, perr := mgr.Spawn(SpawnRequest{Prompt: "try spawn"})
	require.Nil(t, perr)
	waitFor(t, 2*time.Second, "job completes after policy-denied spawn", func() bool {
		got, ok := mgr.Get(snap.ID)
		return ok && got.State == StateCompleted
	})
	assert.Equal(t, int32(0), atomic.LoadInt32(&executed))
}

func TestManager_ListOrdersByUpdatedAtThenSeq(t *testing.T) {
	now := time.Now().UTC()
	mgr := &Manager{
		jobs: map[string]*Job{
			"newer-created": {
				ID:        "newer-created",
				State:     StateQueued,
				CreatedAt: now.Add(-time.Minute),
				UpdatedAt: now.Add(-30 * time.Second),
				Seq:       2,
			},
			"recent-activity": {
				ID:        "recent-activity",
				State:     StateRunning,
				CreatedAt: now.Add(-2 * time.Minute),
				UpdatedAt: now.Add(-10 * time.Second),
				Seq:       1,
			},
			"same-time-higher-seq": {
				ID:        "same-time-higher-seq",
				State:     StateRunning,
				CreatedAt: now.Add(-3 * time.Minute),
				UpdatedAt: now.Add(-10 * time.Second),
				Seq:       3,
			},
		},
	}

	got := mgr.List()
	require.Len(t, got, 3)
	assert.Equal(t, "same-time-higher-seq", got[0].ID)
	assert.Equal(t, "recent-activity", got[1].ID)
	assert.Equal(t, "newer-created", got[2].ID)
}

// Test 15 — Snapshot is a value-copy projection: mutating the
// underlying Job's transcript after building the Snapshot does not
// affect the snapshot.
func TestSnapshotMatchesJob(t *testing.T) {
	j := &Job{
		ID:             "abc12345",
		SessionID:      "main-job-abc12345",
		ParentJobID:    "parent01",
		Prompt:         "do",
		Provider:       "scripted",
		Model:          "model",
		State:          StateRunning,
		CreatedAt:      time.Now().UTC(),
		StartedAt:      time.Now().UTC(),
		Summary:        "s",
		Error:          "",
		InputTokens:    10,
		OutputTokens:   20,
		CostUSD:        1.5,
		Depth:          1,
		WorktreePath:   "D:/tmp/packetcode-worktrees/abc12345",
		WorktreeBranch: "packetcode-job-abc12345",
		WorktreeBase:   "0123456789abcdef",
		WorktreeNote:   "ready",
	}
	snap := snapshotOf(j)
	assert.Equal(t, j.ID, snap.ID)
	assert.Equal(t, j.SessionID, "main-job-"+snap.ID)
	assert.Equal(t, j.Prompt, snap.Prompt)
	assert.Equal(t, j.Provider, snap.Provider)
	assert.Equal(t, j.Model, snap.Model)
	assert.Equal(t, j.State, snap.State)
	assert.Equal(t, j.InputTokens, snap.Tokens.Input)
	assert.Equal(t, j.OutputTokens, snap.Tokens.Output)
	assert.InDelta(t, j.CostUSD, snap.CostUSD, 1e-9)
	assert.Equal(t, j.Depth, snap.Depth)
	assert.Equal(t, j.WorktreePath, snap.WorktreePath)
	assert.Equal(t, j.WorktreeBranch, snap.WorktreeBranch)
	assert.Equal(t, j.WorktreeBase, snap.WorktreeBase)
	assert.Equal(t, j.WorktreeNote, snap.WorktreeNote)

	// Mutating the source after snapshotting must not affect the snap.
	j.State = StateCompleted
	j.Summary = "different"
	assert.NotEqual(t, j.State, snap.State)
	assert.NotEqual(t, j.Summary, snap.Summary)
}

// readDirOrEmpty returns the entries of dir, or nil if the directory
// does not exist. Used by the backup-isolation test as a thin wrapper
// over os.ReadDir.
func readDirOrEmpty(dir string) ([]os.DirEntry, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return es, nil
}

type alternateProvider struct{ *scriptedProvider }

func (*alternateProvider) Slug() string { return "other" }

func TestSpawnDoesNotMixProviderDefaults(t *testing.T) {
	mgr, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) {
		c.DefaultProvider = "other"
		c.DefaultModel = "other-model"
	})
	mgr.cfg.Registry.Register(&alternateProvider{&scriptedProvider{models: []provider.Model{{ID: "other-model"}, {ID: "scripted-model"}}}})
	b, err := mgr.resolveProviderModel(SpawnRequest{Provider: "scripted"})
	require.Nil(t, err)
	require.Equal(t, "scripted-model", b.model)
	b, err = mgr.resolveProviderModel(SpawnRequest{})
	require.Nil(t, err)
	require.Equal(t, "other-model", b.model)
	b, err = mgr.resolveProviderModel(SpawnRequest{Provider: "other", Model: "scripted-model"})
	require.Nil(t, err)
	require.Equal(t, "scripted-model", b.model)
}

func TestSpawnNeedsModelWhenProviderHasNoDefault(t *testing.T) {
	mgr, _ := newTestManager(t, &scriptedProvider{})
	mgr.cfg.Registry.Register(&alternateProvider{&scriptedProvider{}})
	_, err := mgr.resolveProviderModel(SpawnRequest{Provider: "other"})
	require.NotNil(t, err)
	require.Equal(t, "unknown_model", err.Code)
	require.Contains(t, err.Reason, "--model")
}
