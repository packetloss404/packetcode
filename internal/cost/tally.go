// Package cost owns the per-session and global token-usage tally that the
// status line and /cost slash command surface.
//
// On-disk format (~/.packetcode/cost-tally.json):
//
//	{
//	  "sessions": {
//	    "<session-uuid>": {
//	      "input": 84000, "output": 12000,
//	      "provider": "openai", "model": "gpt-4.1"
//	    }
//	  },
//	  "start_time": 1736942400
//	}
//
// Per-session counts are recorded as high-water marks (only ever increase
// within a session) — the same pattern the existing Claude Code status
// line bash script uses.
package cost

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/packetcode/packetcode/internal/atomicfile"
	"github.com/packetcode/packetcode/internal/filelock"
	"github.com/packetcode/packetcode/internal/provider"
)

// Tally is the on-disk root document.
type Tally struct {
	Recent       []Receipt               `json:"recent_receipts,omitempty"`
	Daily        map[string][]DailyUsage `json:"daily,omitempty"`
	HistorySince int64                   `json:"history_since,omitempty"`
	Sessions     map[string]SessionCost  `json:"sessions"`
	StartTime    int64                   `json:"start_time"`
}

// SessionCost keeps aggregate high-water marks for callers passing cumulative
// session usage, and attributes each increase to the provider/model that used
// it. Provider and Model retain the most recently recorded label for older
// readers; new readers price UsageByModel instead.
type SessionCost struct {
	Input  int `json:"input"`
	Output int `json:"output"`
	// CacheCreation and CacheRead are the cached-input subsets of Input, not
	// additions to it — every provider that reports them counts them inside
	// its prompt total. price() bills them at the cache rates rather than
	// the fresh input rate, and never adds them on top. Omitted when zero so
	// tallies written before cache plumbing keep their original shape, and
	// so absent fields decode to zero rather than to a wrong number.
	CacheCreation int          `json:"cache_creation,omitempty"`
	CacheRead     int          `json:"cache_read,omitempty"`
	Provider      string       `json:"provider"`
	Model         string       `json:"model"`
	UsageByModel  []ModelUsage `json:"usage_by_model,omitempty"`
}

// ModelUsage is one provider/model's share of a session's aggregate counts.
// Legacy tallies have no shares; their existing usage remains attributed to
// the label they stored, since earlier model switches cannot be recovered.
type ModelUsage struct {
	// Quoted is the subset that has an immutable request-time estimate.
	// A legacy model bucket can contain usage from both sides of an upgrade.
	Quoted        *QuotedUsage `json:"quoted,omitempty"`
	Input         int          `json:"input"`
	Output        int          `json:"output"`
	CacheCreation int          `json:"cache_creation,omitempty"`
	CacheRead     int          `json:"cache_read,omitempty"`
	Provider      string       `json:"provider"`
	Model         string       `json:"model"`
}

// Empty returns a fresh tally rooted at the current time.
func Empty() *Tally {
	return &Tally{
		Sessions:  map[string]SessionCost{},
		StartTime: time.Now().Unix(),
	}
}

// Load reads a tally from path. Missing file returns Empty() with no error
// — first-run is normal.
func Load(path string) (*Tally, error) {
	data, err := atomicfile.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Empty(), nil
		}
		return nil, fmt.Errorf("load tally: %w", err)
	}
	t := Empty()
	if err := json.Unmarshal(data, t); err != nil {
		return nil, fmt.Errorf("decode tally: %w", err)
	}
	if t.Sessions == nil {
		t.Sessions = map[string]SessionCost{}
	}
	return t, nil
}

// Save writes the tally atomically: temp file, fsync, rename, the same way
// sessions, job records, and config.toml are written. The previous
// temp-then-rename had no fsync, so a crash could publish a correctly named
// empty tally -- which Load then refuses to decode, taking /cost and the
// statusline down with it until the file is deleted by hand.
func (t *Tally) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, data, 0o600, ".tally.*.json.tmp")
}

// PricingFunc looks up USD per 1M tokens for legacy totals that lack a
// captured rate. New receipts retain their original per-request estimate.
type PricingFunc func(providerSlug, modelID string) (inputPer1M, outputPer1M float64)

// CacheRateFunc returns the multipliers on the input rate for tokens served
// from (read) and written into (write) the provider's prompt cache. Optional:
// a tracker without one uses the provider package defaults, which are right
// for OpenAI and for Anthropic reads.
type CacheRateFunc func(providerSlug, modelID string) (readMultiplier, writeMultiplier float64)

// Tracker is a thread-safe wrapper around a Tally tied to a single
// session. It implements the high-water-mark logic and is the type the
// agent loop and status line both consume.
//
// Every window shares one ledger file. tally is what this one last read or
// saved, plus pending: the changes a failed save could not write.
type Tracker struct {
	path       string
	pricing    PricingFunc
	cacheRates CacheRateFunc
	mu         sync.Mutex
	tally      *Tally
	pending    []func(*Tally)
}

func (t *Tracker) lockLedger() (*filelock.Lock, error) {
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return nil, err
	}
	lock, err := filelock.Acquire(t.path, filelock.SaveWait)
	if err != nil {
		return nil, fmt.Errorf("lock tally: %w", err)
	}
	return lock, nil
}

// commitLocked applies change to the ledger on disk, not to the copy this
// window read earlier. A change that cannot be saved still counts here and is
// written once by the next save that works.
func (t *Tracker) commitLocked(change func(*Tally)) error {
	t.pending = append(t.pending, change)
	next, err := t.savePendingLocked()
	if err != nil {
		change(t.tally)
		return err
	}
	t.tally, t.pending = next, nil
	return nil
}

func (t *Tracker) savePendingLocked() (*Tally, error) {
	lock, err := t.lockLedger()
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	next, err := Load(t.path)
	if err != nil {
		return nil, err
	}
	for _, change := range t.pending {
		change(next)
	}
	return next, next.Save(t.path)
}

// SetCacheRates installs the cache-multiplier lookup used when pricing
// cached input. Safe to call before any usage is recorded.
func (t *Tracker) SetCacheRates(fn CacheRateFunc) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cacheRates = fn
}

func NewTracker(path string, pricing PricingFunc) (*Tracker, error) {
	t, err := Load(path)
	if err != nil {
		return nil, err
	}
	return &Tracker{path: path, pricing: pricing, tally: t}, nil
}

// RecordUsage records a session's totals without cache detail. It is the
// pre-cache-plumbing form, kept so callers that have no cache figures to
// offer are not forced to pass two zeros; those zeros would be
// indistinguishable from a provider genuinely reporting no cache hits, so
// it leaves any previously recorded cache counts alone.
func (t *Tracker) RecordUsage(sessionID, providerSlug, modelID string, input, output int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recordTotalsLocked(sessionID, ModelUsage{Provider: providerSlug, Model: modelID, Input: input, Output: output})
}

// RecordUsageWithCache applies the high-water-mark rule for the given
// session: each count is *replaced* by the max of the existing value and the
// new value. This matches the Claude Code status line behaviour where a
// stream completion's running totals are the source of truth.
//
// cacheCreation and cacheRead are subsets of input, never addends — the
// caller passes the same cumulative figures the session tracks, and pricing
// still derives from input alone.
func (t *Tracker) RecordUsageWithCache(sessionID, providerSlug, modelID string, input, output, cacheCreation, cacheRead int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recordTotalsLocked(sessionID, ModelUsage{Provider: providerSlug, Model: modelID, Input: input, Output: output,
		CacheCreation: cacheCreation, CacheRead: cacheRead})
}

// RecordReceipt adds only this request. A resumed session can have older
// receipts missing from this ledger. Never price those at the new model's rate.
func (t *Tracker) RecordReceipt(sessionID, slug, model string, input, output, creation, read int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	delta := ModelUsage{Provider: slug, Model: model, Input: input, Output: output, CacheCreation: creation, CacheRead: read}
	return t.recordQuoteLocked(sessionID, delta, 0, t.legacyQuote(delta))
}

func (t *Tracker) recordTotalsLocked(sessionID string, total ModelUsage) error {
	now := time.Now()
	return t.commitLocked(func(y *Tally) {
		y.recordUsage(sessionID, total, func(delta ModelUsage) {
			y.addDay(now, delta, t.legacyQuote(delta))
		}, nil)
	})
}

// recordUsage raises a session to the given totals. Counts below what the
// session already has are ignored, so zero cache counts keep recorded ones.
// record receives the increase when there is one, and always for a receipt.
func (y *Tally) recordUsage(sessionID string, total ModelUsage, record func(ModelUsage), receipt *Receipt) {
	cur := y.Sessions[sessionID]
	if len(cur.UsageByModel) == 0 && (cur.Input > 0 || cur.Output > 0 || cur.CacheCreation > 0 || cur.CacheRead > 0) {
		cur.UsageByModel = []ModelUsage{{
			Input: cur.Input, Output: cur.Output, CacheCreation: cur.CacheCreation, CacheRead: cur.CacheRead,
			Provider: cur.Provider, Model: cur.Model,
		}}
	}
	delta := ModelUsage{
		Input: max(0, total.Input-cur.Input), Output: max(0, total.Output-cur.Output),
		CacheCreation: max(0, total.CacheCreation-cur.CacheCreation), CacheRead: max(0, total.CacheRead-cur.CacheRead),
		Provider: total.Provider, Model: total.Model,
	}
	if receipt != nil || delta.Input > 0 || delta.Output > 0 || delta.CacheCreation > 0 || delta.CacheRead > 0 {
		record(delta)
		index := -1
		for i, usage := range cur.UsageByModel {
			if usage.Provider == total.Provider && usage.Model == total.Model {
				index = i
				break
			}
		}
		if index < 0 {
			index = len(cur.UsageByModel)
			cur.UsageByModel = append(cur.UsageByModel, delta)
		} else {
			usage := &cur.UsageByModel[index]
			usage.Input += delta.Input
			usage.Output += delta.Output
			usage.CacheCreation += delta.CacheCreation
			usage.CacheRead += delta.CacheRead
		}
		if receipt != nil {
			share := &cur.UsageByModel[index]
			if share.Quoted == nil {
				share.Quoted = &QuotedUsage{}
			}
			share.Quoted.add(*receipt)
		}
	}
	cur.Input = max(cur.Input, total.Input)
	cur.Output = max(cur.Output, total.Output)
	cur.CacheCreation = max(cur.CacheCreation, total.CacheCreation)
	cur.CacheRead = max(cur.CacheRead, total.CacheRead)
	cur.Provider = total.Provider
	cur.Model = total.Model
	y.Sessions[sessionID] = cur
}

// SessionCost returns the cumulative USD cost for the named session.
func (t *Tracker) SessionCost(sessionID string) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	sc := t.tally.Sessions[sessionID]
	usd, _ := t.price(sc)
	return usd
}

// TotalCost sums recorded quotes. Only legacy totals use the current rates.
func (t *Tracker) TotalCost() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var total float64
	for _, sc := range t.tally.Sessions {
		usd, _ := t.price(sc)
		total += usd
	}
	return total
}

// SessionCostsForIDs sums the cost of every named session id. Unknown
// ids contribute 0 silently — used by the /jobs panel to subtotal the
// cost across a job's sub-session ids.
func (t *Tracker) SessionCostsForIDs(ids []string) float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var total float64
	for _, id := range ids {
		sc, ok := t.tally.Sessions[id]
		if !ok {
			continue
		}
		usd, _ := t.price(sc)
		total += usd
	}
	return total
}

// SessionTokens returns the (input, output) token counts for a session.
func (t *Tracker) SessionTokens(sessionID string) (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sc := t.tally.Sessions[sessionID]
	return sc.Input, sc.Output
}

// Reset clears the tally for every window and resets start_time.
func (t *Tracker) Reset() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	lock, err := t.lockLedger()
	if err != nil {
		return err
	}
	defer lock.Close()
	next := Empty()
	if err := next.Save(t.path); err != nil {
		return err
	}
	t.tally, t.pending = next, nil
	return nil
}

// StartTime returns the unix timestamp the current tally window began at.
func (t *Tracker) StartTime() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tally.StartTime
}

// Breakdown returns a snapshot of every session's cost record.
func (t *Tracker) Breakdown() []Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Entry, 0, len(t.tally.Sessions))
	for id, sc := range t.tally.Sessions {
		providerSlug, modelID := sc.Provider, sc.Model
		if len(sc.UsageByModel) == 1 {
			// A no-usage switch or stale report can update the compatibility
			// label without adding a bucket. Label the actual usage instead.
			providerSlug, modelID = sc.UsageByModel[0].Provider, sc.UsageByModel[0].Model
		}
		usd, unpriced := t.price(sc)
		out = append(out, Entry{
			SessionID:     id,
			Input:         sc.Input,
			Output:        sc.Output,
			CacheCreation: sc.CacheCreation,
			CacheRead:     sc.CacheRead,
			Provider:      providerSlug,
			Model:         modelID,
			ModelCount:    len(sc.UsageByModel),
			USD:           usd,
			Unpriced:      unpriced,
		})
	}
	return out
}

// Entry is a per-session row in the breakdown. CacheCreation and CacheRead
// are subsets of Input; a row where they sum close to Input is one the
// provider served almost entirely from cache.
type Entry struct {
	SessionID     string
	Input         int
	Output        int
	CacheCreation int
	CacheRead     int
	Provider      string
	Model         string
	ModelCount    int
	USD           float64
	Unpriced      bool
}

func (t *Tracker) price(sc SessionCost) (total float64, unpriced bool) {
	if len(sc.UsageByModel) == 0 {
		sc.UsageByModel = []ModelUsage{{Input: sc.Input, Output: sc.Output, CacheCreation: sc.CacheCreation,
			CacheRead: sc.CacheRead, Provider: sc.Provider, Model: sc.Model}}
	}
	for _, u := range sc.UsageByModel {
		if q := u.Quoted; q != nil {
			total += q.USD
			unpriced = unpriced || q.Unpriced
			u.Input = max(0, u.Input-q.Input)
			u.Output = max(0, u.Output-q.Output)
			u.CacheRead = max(0, u.CacheRead-q.CacheRead)
			u.CacheCreation = max(0, u.CacheCreation-q.CacheCreation)
		}
		if u.Input > 0 || u.Output > 0 {
			q := t.legacyQuote(u)
			total += q.USD
			unpriced = unpriced || !q.Known
		}
	}
	return total, unpriced
}

func (t *Tracker) legacyQuote(sc ModelUsage) provider.Quote {
	if t.pricing == nil {
		return provider.Quote{Source: "unknown"}
	}
	in, out := t.pricing(sc.Provider, sc.Model)
	// Legacy aggregates preserve cache counts but have no tier boundaries.
	read, write := provider.CacheReadMultiplier, provider.CacheWriteMultiplier
	if t.cacheRates != nil {
		read, write = t.cacheRates(sc.Provider, sc.Model)
	}
	return provider.Quote{
		Source: "legacy", Tier: "standard",
		Known:      (in > 0 || sc.Input == 0) && (out > 0 || sc.Output == 0),
		InputPer1M: in, OutputPer1M: out, CacheReadPer1M: in * read, CacheWritePer1M: in * write,
		USD: provider.EstimateCost(sc.Input, sc.Output, sc.CacheRead, sc.CacheCreation, in, out, read, write),
	}
}
