package jobs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/testwait"
)

func TestLiveJobsArePrivateAcrossManagersAtSameRoot(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	sameProject := func(cfg *Config) {
		cfg.Root, cfg.JobsDir, cfg.MaxConcurrent = root, dir, 1
	}
	p := &scriptedProvider{holdOpen: true}
	first, _ := newTestManager(t, p, sameProject)
	running, perr := first.Spawn(SpawnRequest{Prompt: "hold"})
	require.Nil(t, perr)
	waitFor(t, 2*time.Second, "first worker entered provider", func() bool { return len(p.snapshotRequests()) == 1 })
	queued, perr := first.Spawn(SpawnRequest{Prompt: "queued"})
	require.Nil(t, perr)

	second, _ := newTestManager(t, &scriptedProvider{turns: scriptedHello()}, sameProject)
	require.Empty(t, second.UnreadableRecords())
	require.Empty(t, second.List())
	require.Empty(t, second.RecoveredResubmittable())
	for id, state := range map[string]string{running.ID: "running", queued.ID: "queued"} {
		_, perr := second.Resubmit(id)
		require.NotNil(t, perr)
		require.Equal(t, "unknown_job", perr.Code)
		record, ok := readPersistedJob(filepath.Join(dir, id+".json"))
		require.True(t, ok)
		require.NotEmpty(t, record.OwnerLease)
		require.Equal(t, state, record.State)
		require.False(t, record.Recovered)
	}
	_, perr = second.Spawn(SpawnRequest{Prompt: "other terminal"})
	require.Nil(t, perr)
	require.NoError(t, second.Shutdown(testwait.Timeout(2*time.Second)))
	require.Equal(t, 2, first.ActiveCount())
	require.NoError(t, first.Shutdown(testwait.Timeout(2*time.Second)))
	require.Empty(t, first.persistLeases)
}

func TestJobLeaseProcessExit(t *testing.T) {
	const helperDir = "PACKETCODE_TEST_JOB_LEASE_DIR"
	if dir := os.Getenv(helperDir); dir != "" {
		var held []*jobLease
		for _, state := range []State{StateRunning, StateQueued} {
			token := uuid.NewString()
			id := state.String()
			lease, err := acquireJobLease(dir, id, token, true)
			require.NoError(t, err)
			held = append(held, lease)
			require.NoError(t, saveSnapshot(dir, &Job{ID: id, State: state, ownerLease: token, OwnerRoot: dir, Prompt: "recover"}))
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600))
		_, _ = os.Stdin.Read(make([]byte, 1))
		runtime.KeepAlive(held)
		return // Intentionally exit without closing handles or writing terminal state.
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), testwait.Timeout(15*time.Second))
	defer cancel()
	bin, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestJobLeaseProcessExit$")
	cmd.Env = append(os.Environ(), helperDir+"="+dir)
	cmd.Stderr, cmd.Stdout = os.Stderr, os.Stdout
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	waitFor(t, 5*time.Second, "child holds leases", func() bool {
		_, err := os.Stat(filepath.Join(dir, "ready"))
		return err == nil
	})
	loaded, recovered, unreadable, err := loadPersistedJobs(dir, dir)
	require.NoError(t, err)
	require.Empty(t, unreadable)
	require.Empty(t, loaded)
	require.Empty(t, recovered)
	require.NoError(t, stdin.Close())
	require.NoError(t, cmd.Wait())

	m, n, err := NewManager(Config{JobsDir: dir, Root: dir})
	require.NoError(t, err)
	require.Empty(t, m.UnreadableRecords())
	require.Equal(t, 2, n)
	require.Len(t, m.RecoveredResubmittable(), 2)
	run, ok := m.Get("running")
	require.True(t, ok)
	require.Equal(t, StateAbandoned, run.State)
	require.Equal(t, AbandonCauseAppExit, run.AbandonCause)
	queued, ok := m.Get("queued")
	require.True(t, ok)
	require.Equal(t, StateCancelled, queued.State)
	require.NoError(t, m.Shutdown(time.Second))
}

func TestUnverifiableJobLeasesDoNotTriggerRecovery(t *testing.T) {
	for _, tc := range []struct{ id, token, contents string }{
		{"missing", uuid.NewString(), ""},
		{"swapped", uuid.NewString(), uuid.NewString()},
		{"invalid", "invalid", "invalid"},
		{"truncated", uuid.NewString(), "short"},
		{"legacy", "", uuid.NewString()},
	} {
		t.Run(tc.id, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, saveSnapshot(dir, &Job{ID: tc.id, State: StateRunning, ownerLease: tc.token}))
			if tc.contents != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".job."+tc.id+".lock"), []byte(tc.contents), 0o600))
			}
			loaded, recovered, unreadable, err := loadPersistedJobs(dir, "")
			require.NoError(t, err)
			require.Empty(t, loaded)
			require.Empty(t, recovered)
			require.Len(t, unreadable, 1)
			p, ok := readPersistedJob(filepath.Join(dir, tc.id+".json"))
			require.True(t, ok)
			require.Equal(t, "running", p.State)
			require.False(t, p.Recovered)
		})
	}
}

func TestJobReconciliationRechecksAfterOwnerFinishes(t *testing.T) {
	dir, token := t.TempDir(), uuid.NewString()
	lease, err := acquireJobLease(dir, "finished", token, true)
	require.NoError(t, err)
	lease.release()
	initial := persistedJob{ID: "finished", State: "running", OwnerLease: token}
	final := initial
	final.State, final.Summary = "completed", "worker finished"
	require.NoError(t, savePersistedSnapshot(dir, final))
	j, recovered, err := reconcileJob(filepath.Join(dir, "finished.json"), initial)
	require.NoError(t, err)
	require.False(t, recovered)
	require.Equal(t, StateCompleted, j.State)
	require.Equal(t, final.Summary, j.Summary)
}

func TestConcurrentManagersCannotResubmitTwice(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	seedAbandonedJob(t, dir, "recover1", "run once")
	cfg := func(c *Config) { c.JobsDir, c.Root = dir, root }
	p := &scriptedProvider{turns: scriptedHello()}
	first, _ := newTestManager(t, p, cfg)
	second, _ := newTestManager(t, p, cfg)
	stale, _ := newTestManager(t, p, cfg)
	var wg sync.WaitGroup
	var snaps [2]Snapshot
	var errs [2]*SpawnError
	for i, mgr := range []*Manager{first, second} {
		wg.Go(func() { snaps[i], errs[i] = mgr.Resubmit("recover1") })
	}
	wg.Wait()
	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	require.Nil(t, errs[winner])
	require.NotNil(t, errs[1-winner])
	require.Contains(t, []string{"resubmit_in_progress", "already_resubmitted"}, errs[1-winner].Code)
	require.Equal(t, "recover1", snaps[winner].ResubmitOf)
	_, seen := stale.MarkResultSeen("recover1")
	require.True(t, seen)
	_, perr := stale.Resubmit("recover1")
	require.NotNil(t, perr)
	require.Equal(t, "already_resubmitted", perr.Code)
	require.Empty(t, stale.RecoveredResubmittable())
	persisted, ok := readPersistedJob(filepath.Join(dir, "recover1.json"))
	require.True(t, ok)
	require.Equal(t, snaps[winner].ID, persisted.ResubmittedAs)
	require.Equal(t, "seen", persisted.ResultStatus)
}

func TestUncommittedResubmissionIsNotRecoverable(t *testing.T) {
	dir, token := t.TempDir(), uuid.NewString()
	seedAbandonedJob(t, dir, "original", "run once")
	lease, err := acquireJobLease(dir, "draft", token, true)
	require.NoError(t, err)
	lease.release()
	require.NoError(t, saveSnapshot(dir, &Job{ID: "draft", State: StateQueued, ownerLease: token, ResubmitOf: "original", Prompt: "run once"}))
	mgr, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) { c.JobsDir = dir })
	require.Len(t, mgr.UnreadableRecords(), 1)
	require.Len(t, mgr.RecoveredResubmittable(), 1)
	require.Equal(t, "original", mgr.RecoveredResubmittable()[0].ID)
}
