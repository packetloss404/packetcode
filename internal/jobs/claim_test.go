package jobs

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/testwait"
)

type claimProvider struct {
	*scriptedProvider
	check func()
}

func (p *claimProvider) ForJob() provider.Provider {
	p.check()
	return p.scriptedProvider
}

func TestResubmitRejectsTargetChangeAfterPreflight(t *testing.T) {
	dir := t.TempDir()
	saved := testRemoteWorkspace("build", "pc_build", "/srv/app")
	require.NoError(t, saveSnapshot(dir, &Job{
		ID: "target01", State: StateRunning, AllowWrite: true, Prompt: "update tests", Provider: "scripted", Model: "scripted-model",
		ComputerID: saved.ComputerID, ComputerName: saved.ComputerName, WorkingDir: saved.WorkingDir, WorkspaceIdentity: saved.Identity,
	}))
	var calls int
	p := &claimProvider{scriptedProvider: &scriptedProvider{}}
	m, _ := newTestManager(t, p, func(cfg *Config) {
		cfg.JobsDir = dir
		cfg.ResolveWorkspace = func(string) (Workspace, error) {
			calls++
			current := saved
			if calls > 1 {
				current.Identity = "different endpoint"
			}
			return current, nil
		}
	})
	p.check = func() {
		if m.mu.TryLock() {
			m.mu.Unlock()
		} else {
			t.Error("provider callback ran under manager lock")
		}
	}
	_, err := m.Resubmit("target01")
	require.NotNil(t, err)
	require.Equal(t, "workspace_identity_mismatch", err.Code)
	require.Len(t, m.List(), 1)
	before, ok := readPersistedJob(filepath.Join(dir, "target01.json"))
	require.True(t, ok)
	require.Empty(t, before.ResubmittedAs)
}

func TestInjectResultClaimsBeforeCallbackAcrossManagers(t *testing.T) {
	const id = "recover2"
	first, dir := managerOverAbandoned(t, id, "recover once")
	cfg := func(c *Config) { c.JobsDir = dir }
	second, _ := newTestManager(t, &scriptedProvider{}, cfg)
	stale, _ := newTestManager(t, &scriptedProvider{}, cfg)
	// The consuming manager's sequence may lag the latest disk sequence.
	second.mu.Lock()
	second.seq += 100
	second.mu.Unlock()
	_, ok := second.MarkResultSeen(id)
	require.True(t, ok)

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, injected, err := first.InjectResult(id, func(r Result) error {
			// The callback may itself read the manager or attempt a decision.
			if !first.mu.TryLock() {
				return errors.New("consumer ran under manager lock")
			}
			first.mu.Unlock()
			if _, exists := first.Get(r.JobID); !exists {
				return errors.New("job disappeared")
			}
			if !first.persistMu.TryLock() {
				return errors.New("consumer ran under persistence lock")
			}
			first.persistMu.Unlock()
			if _, ignored := first.MarkResultIgnored(id); ignored {
				return errors.New("ignore stole the active claim")
			}
			close(entered)
			<-release
			return nil
		})
		if !injected && err == nil {
			err = errors.New("result was not injected")
		}
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("consumer returned too early: %v", err)
	case <-time.After(testwait.Timeout(2 * time.Second)):
		close(release)
		t.Fatal("consumer blocked on manager re-entry")
	}
	consumeAgain := func(Result) error { return errors.New("duplicate injection") }
	_, local, localErr := first.InjectResult(id, consumeAgain)
	_, competing, competingErr := second.InjectResult(id, consumeAgain)
	close(release)
	require.NoError(t, <-done)
	require.False(t, local)
	require.NoError(t, localErr)
	require.False(t, competing)
	require.ErrorIs(t, competingErr, errLeaseBusy)
	for _, mgr := range []*Manager{second, stale} {
		r, injected, err := mgr.InjectResult(id, consumeAgain)
		require.NoError(t, err)
		require.False(t, injected)
		require.Equal(t, ResultStatusInjected, r.Status)
		require.Empty(t, mgr.PendingResults(0))
	}
	p, ok := readPersistedJob(filepath.Join(dir, id+".json"))
	require.True(t, ok)
	require.Equal(t, "injected", p.ResultStatus)
}

func TestInjectResultFailedConsumerReleasesClaim(t *testing.T) {
	const id = "recover3"
	first, dir := managerOverAbandoned(t, id, "retry")
	second, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) { c.JobsDir = dir })
	failure := errors.New("could not save session")
	_, injected, err := first.InjectResult(id, func(Result) error { return failure })
	require.ErrorIs(t, err, failure)
	require.False(t, injected)
	require.Len(t, first.PendingResults(0), 1)
	_, injected, err = second.InjectResult(id, func(Result) error { return nil })
	require.NoError(t, err)
	require.True(t, injected)
	_, injected, err = first.InjectResult(id, func(Result) error { return failure })
	require.NoError(t, err)
	require.False(t, injected)
}

func TestInjectResultFailedStatusWriteRetainsLeaseUntilRetry(t *testing.T) {
	const id = "recover4"
	first, dir := managerOverAbandoned(t, id, "retry only the status")
	second, _ := newTestManager(t, &scriptedProvider{}, func(c *Config) { c.JobsDir = dir })
	_, injected, err := first.InjectResult(id, func(Result) error {
		// Fail only the final write after the session accepted the result.
		first.cfg.JobsDir = filepath.Join(dir, id+".json")
		return nil
	})
	first.cfg.JobsDir = dir
	require.True(t, injected)
	require.Error(t, err)
	again := func(Result) error { return errors.New("duplicate injection") }
	_, injected, err = second.InjectResult(id, again)
	require.False(t, injected)
	require.ErrorIs(t, err, errLeaseBusy)
	require.NoError(t, first.Shutdown(testwait.Timeout(time.Second)))
	result, injected, err := second.InjectResult(id, again)
	require.NoError(t, err)
	require.False(t, injected)
	require.Equal(t, ResultStatusInjected, result.Status)
}
