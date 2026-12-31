package cost

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/packetcode/packetcode/internal/filelock"
	"github.com/packetcode/packetcode/internal/provider"
)

func sharedTracker(t *testing.T, path string) *Tracker {
	t.Helper()
	tr, err := NewTracker(path, fixedPricing)
	require.NoError(t, err)
	return tr
}

func recordRequest(tr *Tracker, session string) error {
	return tr.RecordQuote(session, "p", "m", provider.Usage{InputTokens: 10, OutputTokens: 5},
		provider.Quote{Known: true, USD: 0.25})
}

// Each window loads the ledger once and then runs for hours.
func TestTracker_SecondWindowKeepsTheFirstWindowsReceipts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	first, second := sharedTracker(t, path), sharedTracker(t, path)
	require.NoError(t, recordRequest(first, "one"))
	require.NoError(t, recordRequest(second, "two"))
	require.NoError(t, recordRequest(first, "one"))

	saved := sharedTracker(t, path)
	require.InDelta(t, 0.75, saved.TotalCost(), 1e-9)
	require.Len(t, saved.Receipts(10), 3)
	require.InDelta(t, 0.75, saved.History(time.Now(), 1).Total.USD, 1e-9)
	require.InDelta(t, 0.75, first.TotalCost(), 1e-9)
}

func TestTracker_SimultaneousWindowsLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	const windows, requests = 4, 15
	errs := make(chan error, windows*requests)
	var wg sync.WaitGroup
	for w := range windows {
		tr := sharedTracker(t, path)
		wg.Go(func() {
			for range requests {
				errs <- recordRequest(tr, fmt.Sprintf("window-%d", w%2))
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	saved := sharedTracker(t, path)
	require.Len(t, saved.Receipts(ReceiptLimit), windows*requests)
	require.InDelta(t, 0.25*windows*requests, saved.TotalCost(), 1e-9)
}

func TestTracker_ResetIsNotUndoneByAnotherWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	first, second := sharedTracker(t, path), sharedTracker(t, path)
	require.NoError(t, recordRequest(second, "old"))
	require.NoError(t, first.Reset())
	require.NoError(t, recordRequest(second, "new"))

	saved := sharedTracker(t, path)
	require.InDelta(t, 0.25, saved.TotalCost(), 1e-9)
	require.Len(t, saved.Breakdown(), 1)
	require.Equal(t, "new", saved.Breakdown()[0].SessionID)
}

// A request is already paid for when its save fails. Keep the record, show
// it, and write it once with the next save.
func TestTracker_FailedSaveIsRetriedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	tr, other := sharedTracker(t, path), sharedTracker(t, path)
	blocked := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o600))

	tr.path = filepath.Join(blocked, "tally.json")
	require.Error(t, recordRequest(tr, "one"))
	require.InDelta(t, 0.25, tr.TotalCost(), 1e-9)
	require.NoError(t, recordRequest(other, "two"))

	tr.path = path
	require.NoError(t, recordRequest(tr, "one"))
	require.InDelta(t, 0.75, tr.TotalCost(), 1e-9)
	require.InDelta(t, 0.75, sharedTracker(t, path).TotalCost(), 1e-9)
	require.NoError(t, recordRequest(tr, "one"))
	require.InDelta(t, 1.0, sharedTracker(t, path).TotalCost(), 1e-9)
}

func TestTracker_UnreadableLedgerIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	tr := sharedTracker(t, path)
	require.NoError(t, recordRequest(tr, "one"))
	require.NoError(t, os.WriteFile(path, []byte("{broken"), 0o600))
	require.Error(t, recordRequest(tr, "one"))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "{broken", string(data))
	require.InDelta(t, 0.5, tr.TotalCost(), 1e-9)
}

func TestTracker_SaveWaitsForABriefOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.json")
	tr := sharedTracker(t, path)
	lock, err := filelock.Acquire(path, time.Second)
	require.NoError(t, err)
	time.AfterFunc(50*time.Millisecond, func() { _ = lock.Close() })
	require.NoError(t, recordRequest(tr, "one"))
}
