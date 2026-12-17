package app

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/packetcode/packetcode/internal/provider"
)

type rateLimitMsg struct {
	turn   uint64
	notice provider.RateLimitNotice
}

func (a *App) observeLimits(ctx context.Context) context.Context {
	send, turn := a.sendMsg, a.skillTurnID
	if send == nil {
		return ctx
	}
	observe := func(n provider.RateLimitNotice) { send(rateLimitMsg{turn, n}) }
	return provider.WithSuccessfulLimitObserver(provider.WithRateLimitObserver(ctx, observe), observe)
}

func (a *App) rateLimit(msg rateLimitMsg) (tea.Model, tea.Cmd) {
	if !a.streaming || a.steering == nil || a.cancelTurn == nil || msg.turn != a.skillTurnID {
		return a, nil
	}
	n := msg.notice
	if p, id := a.deps.Registry.Active(); p != nil {
		if a.latestLimits == nil {
			a.latestLimits = map[[2]string]provider.RateLimitNotice{}
		}
		a.latestLimits[[2]string{p.Slug(), id}] = n
	}
	if n.Status/100 == 2 {
		a.retryAt = time.Time{}
		return a, nil
	}
	reason := "Rate limited"
	if n.Quota {
		reason = "Provider reported a quota or billing limit"
	} else if n.Status == 529 {
		reason = "Provider overloaded"
	}
	if n.RetryAt.IsZero() {
		a.retryAt = time.Time{}
		reason += " · no further retries"
		if !n.AllowedAt.IsZero() {
			reason += " · provider suggests retrying at " + n.AllowedAt.Local().Format("Jan 2 15:04:05 MST")
		}
		a.conversation.AppendSystem(reason)
		return a, nil
	}
	a.retryAt = n.RetryAt
	a.retryReason = reason
	if !a.spinner.Active() {
		return a, a.spinner.Start("Working…")
	}
	return a, nil
}

func (a *App) retryHint(now time.Time) string {
	if left := a.retryAt.Sub(now); left > 0 && a.cancelTurn != nil {
		seconds := (left + time.Second - 1) / time.Second
		hint := fmt.Sprintf("%s · retrying in %ds · Ctrl+C cancel", a.retryReason, seconds)
		if a.width > 0 && ansi.StringWidth(hint) > a.width {
			return ansi.Truncate(fmt.Sprintf("Retry in %ds · Ctrl+C cancel", seconds), a.width, "…")
		}
		return hint
	}
	return ""
}
