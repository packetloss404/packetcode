package cost

import (
	"sort"
	"time"

	"github.com/packetcode/packetcode/internal/provider"
)

const HistoryDays = 90
const dayFormat = "2006-01-02"

// DailyUsage contains numeric receipts and their public model labels only.
// Capture the estimate at receipt time. A later price change must not rewrite
// the apparent spending trend or turn an unknown historical rate into zero.
type DailyUsage struct {
	ModelUsage
	USD      float64 `json:"usd"`
	Unpriced bool    `json:"unpriced,omitempty"`
}

func (u *DailyUsage) merge(add DailyUsage) {
	u.Provider, u.Model = add.Provider, add.Model
	u.Input += add.Input
	u.Output += add.Output
	u.CacheRead += add.CacheRead
	u.CacheCreation += add.CacheCreation
	u.USD += add.USD
	u.Unpriced = u.Unpriced || add.Unpriced
}

func (t *Tracker) recordDay(now time.Time, delta ModelUsage) {
	now = now.UTC()
	if t.tally.Daily == nil {
		t.tally.Daily = make(map[string][]DailyUsage)
	}
	if t.tally.HistorySince == 0 {
		t.tally.HistorySince = now.Unix()
	}
	day := now.Format(dayFormat)
	if _, ok := t.tally.Daily[day]; !ok {
		cutoff := now.AddDate(0, 0, 1-HistoryDays).Format(dayFormat)
		for k := range t.tally.Daily {
			if k < cutoff {
				delete(t.tally.Daily, k)
			}
		}
	}
	add := DailyUsage{ModelUsage: delta, Unpriced: true}
	if t.pricing != nil {
		in, out := t.pricing(delta.Provider, delta.Model)
		if in > 0 || out > 0 {
			read, write := provider.CacheReadMultiplier, provider.CacheWriteMultiplier
			if t.cacheRates != nil {
				read, write = t.cacheRates(delta.Provider, delta.Model)
			}
			add.USD = provider.EstimateCost(delta.Input, delta.Output, delta.CacheRead, delta.CacheCreation, in, out, read, write)
			add.Unpriced = (in <= 0 && delta.Input > 0) || (out <= 0 && delta.Output > 0)
		}
	}
	rows := t.tally.Daily[day]
	for i, u := range rows {
		if u.Provider == delta.Provider && u.Model == delta.Model {
			rows[i].merge(add)
			return
		}
	}
	t.tally.Daily[day] = append(rows, add)
}

type Day struct {
	Date  string
	Usage DailyUsage
}
type History struct {
	Since  time.Time
	Days   []Day
	Models []DailyUsage
	Total  DailyUsage
}

// History returns the requested UTC window including days without receipts.
func (t *Tracker) History(now time.Time, days int) History {
	t.mu.Lock()
	defer t.mu.Unlock()
	var h History
	if t.tally.HistorySince > 0 {
		h.Since = time.Unix(t.tally.HistorySince, 0).UTC()
	}
	models := make(map[[2]string]DailyUsage)
	for back := min(max(days, 1), HistoryDays) - 1; back >= 0; back-- {
		day := Day{Date: now.UTC().AddDate(0, 0, -back).Format(dayFormat)}
		for _, u := range t.tally.Daily[day.Date] {
			k := [2]string{u.Provider, u.Model}
			sum := models[k]
			sum.merge(u)
			models[k] = sum
			day.Usage.merge(u)
			h.Total.merge(u)
		}
		h.Days = append(h.Days, day)
	}
	for _, u := range models {
		h.Models = append(h.Models, u)
	}
	sort.Slice(h.Models, func(i, j int) bool {
		a, b := h.Models[i], h.Models[j]
		if a.Input+a.Output != b.Input+b.Output {
			return a.Input+a.Output > b.Input+b.Output
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		return a.Model < b.Model
	})
	return h
}
