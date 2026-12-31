package session

import "errors"

var errCheckpointBudget = errors.New("file rewind exceeds 32 MiB limit")
var errCheckpointPaths = errors.New("too many checkpoint paths")

type exclusion uint8

const (
	included exclusion = iota
	ignoredPath
	privatePath
	unsupportedPath
	budgetPath
	ambiguousPath
	storagePath
	exclusionCount
)

// Count once per path per turn, even across multiple before/after scans.
// Discard names at the end of the turn. Keeping totals separately from Git
// batches means read-only commands cannot evict useful restore points.
type coverageTotals struct {
	excluded                            [exclusionCount]int
	failedScans, budgetStops, truncated int
}

func (turn *commandCapture) exclude(name string, reason exclusion) {
	if turn.skipped == nil {
		turn.skipped = make(map[string]exclusion)
	}
	if _, ok := turn.skipped[name]; ok {
		return
	}
	if len(turn.skipped) >= maxCheckpointPaths {
		turn.truncated = 1
		return
	}
	turn.skipped[name] = reason
	turn.excluded[reason]++
}

func (turn *commandCapture) scanResult(images worktreeImages, err error) {
	if err != nil {
		turn.incomplete = true
		turn.failedScans++
		if errors.Is(err, errCheckpointBudget) || errors.Is(err, errCheckpointPaths) {
			turn.budgetStops++
		}
	}
	for name, image := range images {
		if image.exclude != included {
			turn.exclude(name, image.exclude)
		}
	}
}

func (totals *coverageTotals) add(delta coverageTotals) {
	for i, n := range delta.excluded {
		totals.excluded[i] += n
	}
	totals.failedScans += delta.failedScans
	totals.budgetStops += delta.budgetStops
	totals.truncated += delta.truncated
}

type CheckpointReport struct {
	Paths                                                               []string
	Available, Shell, Incomplete                                        bool
	Excluded, Ignored, Private, Unsupported, Budget, Ambiguous, Storage int
	FailedScans, BudgetStops                                            int
	Truncated                                                           bool
	PathLimit, ByteLimit, BatchLimit, HistoryByteLimit                  int
}

// Report snapshots the exact restore list and the coverage for the same
// window under the backup lock. Exclusions can include unchanged files.
func (p Checkpoint) Report() (r CheckpointReport) {
	b := p.owner
	if b == nil {
		return r
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !p.valid() {
		r.Incomplete = true
		return r
	}
	r.Available = true
	r.Paths = p.paths()
	r.PathLimit, r.ByteLimit = maxCheckpointPaths, maxCheckpointBytes
	r.BatchLimit, r.HistoryByteLimit = maxShadowCount, maxShadowBytes
	for _, batch := range b.work.batches[p.shadow-b.work.offset:] {
		r.Shell = r.Shell || len(batch.edits) != 0
		r.Incomplete = r.Incomplete || batch.incomplete
	}
	end, start := b.work.totals, p.totals
	counts := end.excluded
	for i := range counts {
		counts[i] -= start.excluded[i]
		r.Excluded += counts[i]
	}
	r.Ignored, r.Private, r.Unsupported = counts[ignoredPath], counts[privatePath], counts[unsupportedPath]
	r.Budget, r.Ambiguous, r.Storage = counts[budgetPath], counts[ambiguousPath], counts[storagePath]
	r.FailedScans, r.BudgetStops = end.failedScans-start.failedScans, end.budgetStops-start.budgetStops
	r.Truncated = end.truncated > start.truncated
	return r
}
