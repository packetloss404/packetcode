package jobs

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func blockJobStorage(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.Remove(dir)) // The test directory is empty.
	require.NoError(t, os.WriteFile(dir, []byte("not a directory"), 0o600))
}

func restoreJobStorage(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.Remove(dir))
	require.NoError(t, os.Mkdir(dir, 0o700))
}

func TestSpawnRejectsUnwritableJobRecord(t *testing.T) {
	p := &scriptedProvider{turns: scriptedHello()}
	m, _ := newTestManager(t, p)
	blockJobStorage(t, m.cfg.JobsDir)
	snap, err := m.Spawn(SpawnRequest{Prompt: "hello"})
	require.NotNil(t, err)
	assert.Equal(t, "persistence_failed", err.Code)
	assert.Empty(t, snap.ID)
	assert.Empty(t, m.List())
	assert.Zero(t, m.totalSpawned)
	assert.Zero(t, atomic.LoadInt32(&p.turnIdx), "worker ran without a durable record")
	assert.NoError(t, m.Shutdown(time.Second), "a rejected job must not leave pending work")
}

func TestShutdownRetryStillWaitsForWorkers(t *testing.T) {
	m, _ := newTestManager(t, &scriptedProvider{})
	m.wg.Add(1)
	// Hold a worker beyond both deadlines without depending on scheduling.
	assert.Error(t, m.Shutdown(time.Millisecond))
	assert.Error(t, m.Shutdown(time.Millisecond), "closed must not mean workers have exited")
	m.wg.Done()
	require.NoError(t, m.Shutdown(time.Second))
}

func TestRecordsSavedWaitsForTerminalWrite(t *testing.T) {
	m, _ := newTestManager(t, &scriptedProvider{})
	id, token, lease, err := m.reserveIDLocked()
	require.NoError(t, err)
	t.Cleanup(lease.release)
	// markTerminal publishes the new state just before saving it. The
	// result is already visible and has no failure badge at this point.
	j := &Job{ID: id, State: StateCompleted, ownerLease: token, Seq: 2}
	m.jobs[id] = j
	m.persistLeases[id] = lease
	require.Zero(t, m.ActiveCount())
	require.False(t, m.List()[0].Unsaved)
	require.False(t, m.RecordsSaved())
	require.NoError(t, m.saveTerminalSnapshot(toPersisted(j)))
	require.True(t, m.RecordsSaved())
}

func TestFailedJobSnapshotsRemainPendingUntilDurable(t *testing.T) {
	for _, immediate := range []bool{false, true} {
		name := "debounced"
		if immediate {
			name = "terminal"
		}
		t.Run(name, func(t *testing.T) {
			m, _ := newTestManager(t, &scriptedProvider{})
			m.persistDelay = time.Hour
			blockJobStorage(t, m.cfg.JobsDir)
			// Repair storage before helper cleanup even if an assertion fails.
			t.Cleanup(func() {
				if st, err := os.Stat(m.cfg.JobsDir); err == nil && !st.IsDir() {
					restoreJobStorage(t, m.cfg.JobsDir)
				}
			})
			p := persistedJob{ID: "unsaved", State: "running", Seq: 2, LastMessage: "latest"}
			if immediate {
				p.State = "completed"
				require.Error(t, m.savePersistedSnapshot(p))
			} else {
				require.NoError(t, m.savePersistedSnapshot(p))
				m.flushPendingSnapshot(p.ID)
			}
			assert.Zero(t, m.persistSeq[p.ID], "failed write advanced durable sequence")
			assert.False(t, m.RecordsSaved())
			assert.Equal(t, p, m.persistPending[p.ID])
			require.ErrorContains(t, m.Shutdown(time.Second), "persist job unsaved")
			require.ErrorContains(t, m.Shutdown(time.Second), "persist job unsaved", "a failed flush was forgotten")
			// An older lifecycle callback must not replace the failed latest state.
			require.Error(t, m.savePersistedSnapshotImmediate(persistedJob{ID: p.ID, State: "running", Seq: 1}))
			assert.Equal(t, p, m.persistPending[p.ID])
			restoreJobStorage(t, m.cfg.JobsDir)
			require.NoError(t, m.Shutdown(time.Second))
			stored, ok := readPersistedJob(filepath.Join(m.cfg.JobsDir, p.ID+".json"))
			require.True(t, ok)
			assert.Equal(t, p.Seq, stored.Seq)
			assert.Equal(t, p.State, stored.State)
			assert.Equal(t, p.LastMessage, stored.LastMessage)
			assert.Empty(t, m.persistPending)
			assert.True(t, m.RecordsSaved())
			assert.Equal(t, p.Seq, m.persistSeq[p.ID])
		})
	}
}

func TestUnsavedIsVisibleUntilWriteSucceeds(t *testing.T) {
	m, _ := newTestManager(t, &scriptedProvider{})
	m.persistDelay = time.Hour
	j := &Job{ID: "unsaved", State: StateRunning, Seq: 2}
	m.jobs[j.ID] = j
	notifications := make(chan Snapshot, 4)
	m.Subscribe(func(s Snapshot) { notifications <- s })
	blockJobStorage(t, m.cfg.JobsDir)
	t.Cleanup(func() {
		if st, err := os.Stat(m.cfg.JobsDir); err == nil && !st.IsDir() {
			restoreJobStorage(t, m.cfg.JobsDir)
		}
	})
	require.NoError(t, m.savePersistedSnapshot(toPersisted(j)))
	assert.False(t, m.List()[0].Unsaved, "a scheduled write has not failed")
	m.flushPendingSnapshot(j.ID)
	select {
	case snap := <-notifications:
		assert.True(t, snap.Unsaved)
		assert.Equal(t, int64(2), snap.Seq)
	case <-time.After(time.Second):
		t.Fatal("missing unsaved event")
	}
	ok, failed := m.RetryUnsaved()
	assert.Equal(t, 0, ok)
	assert.Equal(t, 1, failed)
	assert.True(t, m.List()[0].Unsaved)
	restoreJobStorage(t, m.cfg.JobsDir)
	ok, failed = m.RetryUnsaved()
	assert.Equal(t, 1, ok)
	assert.Equal(t, 0, failed)
	select {
	case snap := <-notifications:
		assert.False(t, snap.Unsaved)
	case <-time.After(time.Second):
		t.Fatal("missing save recovery event")
	}
	s, _ := m.Get(j.ID)
	assert.False(t, s.Unsaved)
	assert.Equal(t, StateRunning, s.State)
}
