package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

func usagePrice(u cost.DailyUsage) string {
	if u.Unpriced {
		if u.USD == 0 {
			return "unpriced"
		}
		return cost.FormatUSD(u.USD) + " + unpriced"
	}
	return cost.FormatUSD(u.USD)
}

func (a *App) handleStats(args []string) (tea.Model, tea.Cmd) {
	days := 7
	if len(args) == 1 {
		days, _ = strconv.Atoi(args[0])
	}
	if len(args) > 1 || days < 1 || days > cost.HistoryDays {
		a.conversation.AppendSystem("usage: /stats [days] (1–90)")
		return a, nil
	}
	if a.deps.CostTracker == nil {
		a.conversation.AppendSystem("stats: local accounting unavailable")
		return a, nil
	}
	h := a.deps.CostTracker.History(time.Now(), days)
	a.conversation.AppendSystem(terminaltext.Clean(renderStats(h)))
	return a, nil
}

func renderStats(h cost.History) string {
	if len(h.Models) == 0 {
		return "No dated usage receipts in this window. Older undated totals remain in /cost."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Usage · %d days UTC · %d in · %d out · %s estimated\n", len(h.Days), h.Total.Input, h.Total.Output, usagePrice(h.Total))
	fmt.Fprintf(&b, "Cached input · %d read · %d created (included in input)\n", h.Total.CacheRead, h.Total.CacheCreation)
	high := 1
	for _, day := range h.Days {
		high = max(high, day.Usage.Input+day.Usage.Output)
	}
	b.WriteString("\nDATE        TOKENS                 COST\n")
	for _, day := range h.Days {
		if day.Date < h.Since.Format(time.DateOnly) {
			continue
		}
		n := day.Usage.Input + day.Usage.Output
		if n == 0 {
			fmt.Fprintf(&b, "%s  · no receipts\n", day.Date)
			continue
		}
		width := max(1, int(12*float64(n)/float64(high)))
		fmt.Fprintf(&b, "%s  %-12s %9d  %s\n", day.Date, strings.Repeat("▇", width), n, usagePrice(day.Usage))
	}
	b.WriteString("\nBY MODEL · input / output · cache read / created · estimated cost\n")
	for _, m := range h.Models {
		fmt.Fprintf(&b, "%s/%s  %d / %d  ·  %d / %d  ·  %s\n", m.Provider, m.Model, m.Input, m.Output, m.CacheRead, m.CacheCreation, usagePrice(m))
	}
	fmt.Fprintf(&b, "Dated history since %s UTC · missing receipts excluded", h.Since.Format("2006-01-02 15:04"))
	return b.String()
}

func windowSummary(w provider.LimitWindow) string {
	if !w.Known() {
		return "unreported"
	}
	var parts []string
	if w.HasRemaining {
		parts = append(parts, fmt.Sprintf("%d remaining", w.Remaining))
	}
	if w.HasLimit {
		parts = append(parts, fmt.Sprintf("limit %d", w.Limit))
	}
	if !w.Reset.IsZero() {
		parts = append(parts, "reset "+w.Reset.Local().Format("Jan 2 15:04:05 MST"))
	}
	return strings.Join(parts, " · ")
}

func (a *App) monthlyBudget() (float64, int) {
	if a.deps.Config == nil {
		return 0, 80
	}
	b := a.deps.Config.Behavior
	threshold := b.BudgetWarningPercent
	if threshold <= 0 || threshold > 100 {
		threshold = 80
	}
	if !(b.MonthlyBudgetUSD > 0 && b.MonthlyBudgetUSD <= 1e9) {
		return 0, threshold
	}
	return b.MonthlyBudgetUSD, threshold
}

func (a *App) checkBudgetWarning() {
	budget, pct := a.monthlyBudget()
	if budget == 0 || a.deps.CostTracker == nil {
		return
	}
	now := time.Now().UTC()
	h := a.deps.CostTracker.History(now, now.Day())
	month := now.Format("2006-01")
	if a.warnedMonth != month {
		a.warnedLevel = 0
		a.warnedMonth = month
	}
	level := 0
	if h.Total.USD >= budget {
		level = 100
	} else if h.Total.USD >= budget*float64(pct)/100 {
		level = pct
	}
	if level <= a.warnedLevel {
		return
	}
	a.warnedLevel = level
	a.conversation.AppendSystem(fmt.Sprintf("Monthly budget warning · %d%% reached · %s of %s locally estimated · /limits", level, usagePrice(h.Total), cost.FormatUSD(budget)))
}

func (a *App) handleLimits(args []string) (tea.Model, tea.Cmd) {
	budget, pct := a.monthlyBudget()
	if len(args) > 0 {
		const usage = "usage: /limits budget <USD|off> [warning percent 1–100]"
		if len(args) < 2 || len(args) > 3 || args[0] != "budget" || a.deps.Config == nil {
			a.conversation.AppendSystem(usage)
			return a, nil
		}
		if len(args) == 3 {
			pct, _ = strconv.Atoi(args[2])
		}
		if args[1] == "off" && len(args) == 2 {
			budget = 0
		} else {
			value, err := strconv.ParseFloat(args[1], 64)
			if err != nil || math.IsNaN(value) || value <= 0 || value > 1e9 || pct < 1 || pct > 100 {
				a.conversation.AppendSystem(usage)
				return a, nil
			}
			budget = value
		}
		if err := a.deps.Config.SetBudget(budget, pct); err != nil {
			a.conversation.AppendSystem("limits: cannot save budget · " + a.deps.Config.OutputFilter().Text(err.Error()))
			return a, nil
		}
		a.warnedLevel = 0
		a.checkBudgetWarning()
	}
	var b strings.Builder
	if p, id := a.deps.Registry.Active(); p != nil {
		n := a.latestLimits[[2]string{p.Slug(), id}]
		fmt.Fprintf(&b, "Provider · %s/%s\n", p.Slug(), id)
		if !n.Observed.IsZero() {
			fmt.Fprintf(&b, "Last foreground report · %s\n", n.Observed.Local().Format("Jan 2 15:04:05 MST"))
		}
		fmt.Fprintf(&b, "Requests · %s\nTokens · %s\n", windowSummary(n.Requests), windowSummary(n.Tokens))
		if n.Status == 429 && !n.Quota {
			b.WriteString("Last response was rate limited\n")
		}
		if n.Quota {
			b.WriteString("Last response reported a quota or billing limit\n")
		}
		if !n.AllowedAt.IsZero() {
			fmt.Fprintf(&b, "Suggested retry · %s\n", n.AllowedAt.Local().Format("Jan 2 15:04:05 MST"))
		}
	}
	now := time.Now().UTC()
	fmt.Fprintf(&b, "\nLocal usage · %s UTC · all providers\n", now.Format("2006-01"))
	if a.deps.CostTracker != nil {
		h := a.deps.CostTracker.History(now, now.Day())
		if h.Since.IsZero() {
			b.WriteString("No dated receipts yet\n")
		} else {
			fmt.Fprintf(&b, "Estimated spend · %s · missing receipts excluded\n", usagePrice(h.Total))
			if h.Since.Format("2006-01") == now.Format("2006-01") {
				fmt.Fprintf(&b, "Partial history since %s UTC\n", h.Since.Format("Jan 2 15:04"))
			}
		}
	} else {
		b.WriteString("Local accounting unavailable\n")
	}
	if budget == 0 {
		b.WriteString("Warnings off · /limits budget <USD> [percent]")
	} else {
		fmt.Fprintf(&b, "Budget · %s · warn at %d%% and 100%% · advisory only", cost.FormatUSD(budget), pct)
	}
	a.conversation.AppendSystem(terminaltext.Clean(b.String()))
	return a, nil
}
