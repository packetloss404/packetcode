package app

import (
	"fmt"
	"math"
	"strings"

	"github.com/packetcode/packetcode/internal/cost"
	"github.com/packetcode/packetcode/internal/session"
)

func sessionHealth(h session.Health, t *cost.Tracker) string {
	if h.ID == "" {
		return "Session health · no active chat"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Session health · %s\nThis window · unconfirmed requests %d", shortID(h.ID), h.LocalUsage.UnconfirmedRequests)
	if h.LocalUsage.ContextEstimated {
		b.WriteString(" · estimated context excluded from costs")
	}
	switch {
	case h.Busy:
		return b.String() + "\nAnother writer holds the session lock. Retry after it finishes."
	case h.Missing:
		return b.String() + "\nNo saved chat file. Keep this window open."
	case h.Unreadable:
		return b.String() + "\nSaved chat unavailable. Check the session directory."
	case h.Changed:
		b.WriteString("\nAnother writer changed the saved chat. Copy any draft before reloading.")
	case h.LocalUsage != h.SavedUsage || h.LocalCost != h.SavedCost:
		b.WriteString("\nUnsaved usage in this window. The comparison below uses saved data.")
	default:
		b.WriteString("\nSaved revision matches this window.")
	}
	u := h.SavedUsage
	fmt.Fprintf(&b, "\nSaved chat · %d in / %d out · cache %d read / %d created · %s · unconfirmed requests %d", u.TotalInput, u.TotalOutput, u.TotalCacheRead, u.TotalCacheCreation, cost.FormatEstimate(h.SavedCost.TotalUSD, h.SavedCost.Unpriced), u.UnconfirmedRequests)
	if t == nil {
		return b.String() + "\nCost ledger disabled."
	}
	e, found, pending, err := t.SavedSession(h.ID)
	if pending {
		b.WriteString("\nThis window has unsaved ledger updates.")
	}
	if err != nil {
		return b.String() + "\nCost ledger unreadable."
	}
	if !found {
		return b.String() + "\nNo saved ledger entry for this chat. The ledger may have been reset."
	}
	fmt.Fprintf(&b, "\nSaved ledger · %d in / %d out · cache %d read / %d created · %s", e.Input, e.Output, e.CacheRead, e.CacheCreation, cost.FormatEstimate(e.USD, e.Unpriced))
	if u.TotalInput != e.Input || u.TotalOutput != e.Output || u.TotalCacheRead != e.CacheRead || u.TotalCacheCreation != e.CacheCreation {
		b.WriteString("\nToken totals differ. Recheck after pending saves and check for a ledger reset.")
	} else {
		b.WriteString("\nRecorded token totals match.")
	}
	switch {
	case e.Unpriced || h.SavedCost.Unpriced:
		b.WriteString(" Cost comparison incomplete because rates are missing or historical.")
	case math.Abs(e.USD-h.SavedCost.TotalUSD) > 1e-9:
		fmt.Fprintf(&b, " Cost estimates differ (ledger minus chat $%+.9f).", e.USD-h.SavedCost.TotalUSD)
	default:
		b.WriteString(" Recorded costs match.")
	}
	return b.String()
}
