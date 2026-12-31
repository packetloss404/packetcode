package cost

import (
	"errors"
	"slices"
	"time"

	"github.com/packetcode/packetcode/internal/provider"
)

const ReceiptLimit = 128

// Receipt contains counters and public pricing metadata only. Keep no
// request or response bodies, HTTP headers or provider credentials.
type Receipt struct {
	At        time.Time      `json:"at"`
	SessionID string         `json:"session_id"`
	Provider  string         `json:"provider"`
	Model     string         `json:"model"`
	Input     int            `json:"input"`
	Output    int            `json:"output"`
	Read      int            `json:"cache_read,omitempty"`
	Created   int            `json:"cache_creation,omitempty"`
	Reasoning int            `json:"reasoning,omitempty"`
	Quote     provider.Quote `json:"quote"`
}

// QuotedUsage outlives the bounded receipt list. It distinguishes historical
// totals without per-request rates from reported usage priced at capture.
type QuotedUsage struct {
	Input         int     `json:"input"`
	Output        int     `json:"output"`
	CacheCreation int     `json:"cache_creation,omitempty"`
	CacheRead     int     `json:"cache_read,omitempty"`
	USD           float64 `json:"usd"`
	Unpriced      bool    `json:"unpriced,omitempty"`
}

func (q *QuotedUsage) add(r Receipt) {
	q.Input += r.Input
	q.Output += r.Output
	q.CacheRead += r.Read
	q.CacheCreation += r.Created
	q.USD += r.Quote.USD
	q.Unpriced = q.Unpriced || !r.Quote.Known
}

func (t *Tracker) RecordQuote(sessionID, slug, model string, u provider.Usage, quote provider.Quote) error {
	if !u.Valid() {
		return errors.New("invalid usage counters")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	d := ModelUsage{Provider: slug, Model: model, Input: u.InputTokens, Output: u.OutputTokens,
		CacheRead: u.CacheReadInputTokens, CacheCreation: u.CacheCreationInputTokens}
	return t.recordQuoteLocked(sessionID, d, u.ReasoningTokens, quote)
}

func (t *Tracker) recordQuoteLocked(sessionID string, d ModelUsage, reasoning int, quote provider.Quote) error {
	cur := t.tally.Sessions[sessionID]
	if d.Input < 0 || d.Output < 0 || d.CacheRead < 0 || d.CacheCreation < 0 || reasoning < 0 ||
		cur.Input+d.Input < cur.Input || cur.Output+d.Output < cur.Output ||
		cur.CacheRead+d.CacheRead < cur.CacheRead || cur.CacheCreation+d.CacheCreation < cur.CacheCreation {
		return errors.New("invalid usage counters")
	}
	r := Receipt{At: time.Now().UTC(), SessionID: sessionID, Provider: d.Provider, Model: d.Model,
		Input: d.Input, Output: d.Output, Read: d.CacheRead, Created: d.CacheCreation, Reasoning: reasoning, Quote: quote}
	return t.commitLocked(func(y *Tally) {
		total, cur := d, y.Sessions[sessionID]
		total.Input += cur.Input
		total.Output += cur.Output
		total.CacheCreation += cur.CacheCreation
		total.CacheRead += cur.CacheRead
		y.recordUsage(sessionID, total, func(delta ModelUsage) {
			y.appendReceipt(r)
			y.addDay(r.At, delta, r.Quote)
		}, &r)
	})
}

func (y *Tally) appendReceipt(r Receipt) {
	rows := y.Recent
	if len(rows) >= ReceiptLimit {
		copy(rows, rows[len(rows)-ReceiptLimit+1:])
		rows = rows[:ReceiptLimit-1]
	}
	y.Recent = append(rows, r)
}

// Receipts returns a newest-first snapshot across chats, jobs and side requests.
func (t *Tracker) Receipts(limit int) []Receipt {
	t.mu.Lock()
	defer t.mu.Unlock()
	rows := t.tally.Recent
	out := slices.Clone(rows[len(rows)-min(len(rows), ReceiptLimit, max(limit, 0)):])
	slices.Reverse(out)
	return out
}

// SavedSession reads the durable aggregate even if another process has
// written the tally since this window opened. Recent receipts are capped,
// so their sum is never a substitute for a session total. Do not run
// pricing callbacks or reprice legacy entries as part of a health check.
func (t *Tracker) SavedSession(id string) (e Entry, found, pending bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	pending = len(t.pending) != 0
	y, err := Load(t.path)
	if err != nil {
		return e, false, pending, err
	}
	s, found := y.Sessions[id]
	if !found {
		return e, false, pending, nil
	}
	e = Entry{SessionID: id, Input: s.Input, Output: s.Output, CacheCreation: s.CacheCreation, CacheRead: s.CacheRead}
	var quoted QuotedUsage
	for _, bucket := range s.UsageByModel {
		if q := bucket.Quoted; q != nil {
			quoted.Input += q.Input
			quoted.Output += q.Output
			quoted.CacheCreation += q.CacheCreation
			quoted.CacheRead += q.CacheRead
			e.USD += q.USD
			e.Unpriced = e.Unpriced || q.Unpriced
		}
	}
	e.Unpriced = e.Unpriced || quoted.Input != s.Input || quoted.Output != s.Output || quoted.CacheRead != s.CacheRead || quoted.CacheCreation != s.CacheCreation
	return e, true, pending, nil
}
