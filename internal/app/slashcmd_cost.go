package app

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// handleCostCommand keeps inspection local. Only an explicit refresh
// contacts models.dev, and a reset requires confirmation.
func (a *App) handleCostCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 1 {
		switch args[0] {
		case "catalog":
			a.conversation.AppendSystem(provider.CatalogStatus() + "\n/cost refresh fetches public metadata for this process. Saved receipts keep their original rates.")
			return a, nil
		case "refresh":
			return a.refreshCatalog(provider.RefreshCatalog)
		}
	}
	if a.deps.CostTracker == nil {
		a.conversation.AppendSystem("cost: cost tracker not available")
		return a, nil
	}
	if len(args) > 0 && args[0] == "receipts" {
		limit := 10
		var err error
		if len(args) == 2 {
			limit, err = strconv.Atoi(args[1])
		}
		if err != nil || limit < 1 || limit > cost.ReceiptLimit || len(args) > 2 {
			a.conversation.AppendSystem(fmt.Sprintf("Use /cost receipts [n] with 1 to %d requests.", cost.ReceiptLimit))
			return a, nil
		}
		text := renderReceipts(a.deps.CostTracker.Receipts(limit))
		a.conversation.AppendSystem(terminaltext.Clean(a.deps.Config.OutputFilter().Text(text)))
		return a, nil
	}
	reset, yes, err := parseCostArgs(args)
	if err != nil {
		a.conversation.AppendSystem("cost: " + err.Error())
		return a, nil
	}
	if !reset {
		a.conversation.AppendSystem(terminaltext.Clean(a.deps.Config.OutputFilter().Text(renderCostTable(a.deps.CostTracker))))
		return a, nil
	}
	if !yes {
		a.conversation.AppendSystem("cost: refusing to reset without --yes; re-run: /cost reset --yes")
		return a, nil
	}
	if err := a.deps.CostTracker.Reset(); err != nil {
		a.conversation.AppendSystem("cost: reset failed: " + err.Error())
		return a, nil
	}
	a.refreshTopBar()
	a.warnedLevel = 0
	a.conversation.AppendSystem("cost tally cleared · daily usage history cleared · recent receipts cleared")
	return a, nil
}

type catalogRefreshDone struct {
	count int
	err   error
}

func (a *App) refreshCatalog(fetch func(context.Context) (int, error)) (tea.Model, tea.Cmd) {
	if a.catalogRefreshCancel != nil {
		a.conversation.AppendSystem("Catalog refresh already in progress")
		return a, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	a.catalogRefreshCancel = cancel
	a.conversation.AppendSystem("Refreshing public model metadata from models.dev…")
	return a, func() tea.Msg {
		defer cancel()
		n, err := fetch(ctx)
		return catalogRefreshDone{n, err}
	}
}

func (a *App) finishCatalogRefresh(msg catalogRefreshDone) (tea.Model, tea.Cmd) {
	a.catalogRefreshCancel = nil
	if msg.err != nil {
		a.conversation.AppendSystem("Could not refresh models.dev. Keeping previous metadata. " + provider.CatalogStatus())
		return a, nil
	}
	a.deps.Registry.InvalidateCatalogModels()
	a.refreshTopBar()
	a.conversation.AppendSystem(fmt.Sprintf("Refreshed %d models from models.dev for this process. Reopen /model to see updated metadata.", msg.count))
	return a, nil
}

func renderReceipts(receipts []cost.Receipt) string {
	if len(receipts) == 0 {
		return "No recent request receipts. Older totals remain in /cost."
	}
	var b strings.Builder
	b.WriteString("Recent requests · newest first · UTC · local estimates")
	for _, r := range receipts {
		q := r.Quote
		fmt.Fprintf(&b, "\n%s · %s · %s/%s · %s", r.At.UTC().Format("2006-01-02 15:04:05"),
			shortID(r.SessionID), r.Provider, r.Model, cost.FormatEstimate(q.USD, !q.Known))
		fmt.Fprintf(&b, "\n  %d in (%d read, %d created) · %d out (%d reasoning) · %s",
			r.Input, r.Read, r.Created, r.Output, r.Reasoning, q.Source)
		if q.Known {
			if q.Tier != "" {
				fmt.Fprintf(&b, " · %s", q.Tier)
			}
			if q.AboveTokens > 0 {
				fmt.Fprintf(&b, " (> %d input tokens)", q.AboveTokens)
			}
			fmt.Fprintf(&b, "\n  USD per 1M · in %g · out %g · cache read %g · write %g",
				q.InputPer1M, q.OutputPer1M, q.CacheReadPer1M, q.CacheWritePer1M)
		}
	}
	return b.String()
}

// renderCostTable formats the bare /cost output: total line, top-5 rows,
// optional "[showing top 5 of N]" footer.
func renderCostTable(tracker *cost.Tracker) string {
	entries := tracker.Breakdown()
	start := time.Unix(tracker.StartTime(), 0).UTC().Format("2006-01-02 15:04 UTC")

	if len(entries) == 0 {
		return "no usage recorded yet"
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].USD > entries[j].USD
	})

	var total float64
	var unpriced bool
	for _, e := range entries {
		total += e.USD
		unpriced = unpriced || e.Unpriced
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Total: %s (since %s) · estimated · /cost receipts\n\n", cost.FormatEstimate(total, unpriced), start)
	b.WriteString("SESSION   PROV/MODEL              TOK(IN/OUT)   CACHE(R/W)    USD\n")

	top := entries
	if len(top) > 5 {
		top = top[:5]
	}
	for _, e := range top {
		provModel := e.Provider
		if e.Model != "" {
			if provModel != "" {
				provModel += "/" + e.Model
			} else {
				provModel = e.Model
			}
		}
		if provModel == "" {
			provModel = "(none)"
		}
		if e.ModelCount > 1 {
			provModel = fmt.Sprintf("mixed (%d models)", e.ModelCount)
		}
		tok := fmt.Sprintf("%s/%s", fmtTokensShort(e.Input), fmtTokensShort(e.Output))
		// Read/write, not in/out: cached tokens are already inside e.Input, so
		// the column reports how much of that input was served from cache
		// (read) versus written into it (creation), never a further total.
		cache := fmt.Sprintf("%s/%s", fmtTokensShort(e.CacheRead), fmtTokensShort(e.CacheCreation))
		fmt.Fprintf(&b, "%s  %s  %s  %s  %s\n",
			padRight(shortID(e.SessionID), 8),
			padRight(trunc(provModel, 22), 22),
			padRight(tok, 12),
			padRight(cache, 12),
			cost.FormatEstimate(e.USD, e.Unpriced),
		)
	}
	if len(entries) > 5 {
		fmt.Fprintf(&b, "[showing top 5 of %d sessions]\n", len(entries))
	}
	return strings.TrimRight(b.String(), "\n")
}

// fmtTokensShort renders a token count with a K suffix at ≥10k or an M
// suffix at ≥1M. Below 10k, the raw integer is returned.
func fmtTokensShort(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%dK", n/1000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
