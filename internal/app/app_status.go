package app

import (
	"context"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/git"
	"github.com/packetcode/packetcode/internal/permissions"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/statusline"
)

func (a *App) refreshTopBar() {
	if prov, modelID := a.deps.Registry.Active(); prov != nil {
		a.topbar.SetProvider(prov.Slug(), prov.Name(), modelID)

		// Context window from active model. We keep this best-effort —
		// providers like Ollama report 0 (unknown).
		ctxMax := prov.ContextWindow(modelID)
		used := 0
		if cur := a.deps.Sessions.Current(); cur != nil {
			// Gauge current context occupancy, not the cumulative session
			// total — the latter climbs past the window every few turns.
			used = cur.TokenUsage.ContextTokens
		}
		a.topbar.SetContext(used, ctxMax)
	}

	root := a.deps.WorkingDir
	a.topbar.SetProject(filepath.Base(root), a.gitBranch)

	// The ⚙ N jobs counter reflects StateQueued + StateRunning jobs. We
	// pass 0 when no manager is wired so the segment stays hidden in
	// configurations where background agents are disabled. ActiveCount
	// is lock-guarded, so calling it on every refreshTopBar tick (15s)
	// and every job state transition is cheap.
	if a.jobs != nil {
		a.topbar.SetJobs(a.jobs.ActiveCount())
	} else {
		a.topbar.SetJobs(0)
	}
	if a.planMode {
		a.topbar.SetPermissionProfile("plan")
	} else if a.permissionPolicy != nil {
		a.topbar.SetPermissionProfile(permissions.ProfileConfigName(a.permissionPolicy.Profile()))
	} else {
		a.topbar.SetPermissionProfile("")
	}
	a.topbar.SetOperation(a.streaming, a.operationLabel, a.operationStarted, len(a.queuedInputs))

	// When no external statusline command is configured, render packetcode's
	// built-in Claude Code-style statusline natively (no jq/subprocess) and
	// feed it through the top bar's custom-line slot. The per-second refresh
	// keeps the live operation timer current; resize also recomposes the
	// width-prioritized segments. An external [statusline].command, when set,
	// owns the custom line instead (see renderStatusLine).
	a.refreshDefaultStatusLine()
}

func (a *App) refreshDefaultStatusLine() {
	if a.statusLine != nil && a.statusLine.Enabled() {
		return
	}
	contentWidth := a.width - 4 // topbar has two columns of padding per side
	a.topbar.SetCustomLine(statusline.RenderDefaultWidth(a.statusLineSnapshot(), contentWidth))
}

func (a *App) renderStatusLine(manual bool) tea.Cmd {
	if a.statusLine == nil || !a.statusLine.Enabled() {
		return nil
	}
	if !manual {
		if a.statusLineInFlight != 0 {
			return nil
		}
		if !a.statusLineLastRun.IsZero() && time.Since(a.statusLineLastRun) < 15*time.Second {
			return nil
		}
	}
	a.statusSeq++
	seq := a.statusSeq
	a.statusLineInFlight = seq
	a.statusLineLastRun = time.Now()
	snap := a.statusLineSnapshot()
	return func() tea.Msg {
		line, err := a.statusLine.Render(context.Background(), snap)
		return statusLineMsg{seq: seq, line: line, err: err, manual: manual}
	}
}

func (a *App) statusLineSnapshot() statusline.Snapshot {
	root := a.deps.WorkingDir
	project := filepath.Base(root)
	branch := a.gitBranch
	var sessionID string
	var chatCost statusline.CostInfo
	var used, cacheCreation, cacheRead int
	if cur := a.deps.Sessions.Current(); cur != nil {
		sessionID = cur.ID
		// Keep the estimate paired with this transcript across /resume.
		// The shared /cost tally also contains other chats and background jobs.
		chatCost.TotalCostUSD = cur.Cost.TotalUSD
		chatCost.Unpriced = cur.Cost.Unpriced
		// Current context occupancy (see refreshTopBar) — matches the top
		// bar so the two gauges never disagree.
		used = cur.TokenUsage.ContextTokens
		// The context-scoped cache split, not the cumulative one: these
		// describe the same request as ContextTokens and so stay within it.
		cacheCreation = cur.TokenUsage.ContextCacheCreation
		cacheRead = cur.TokenUsage.ContextCacheRead
	}
	var provSlug, provName, modelID, reasoningEffort string
	var max int
	if prov, activeModel := a.deps.Registry.Active(); prov != nil {
		provSlug = prov.Slug()
		provName = prov.Name()
		modelID = activeModel
		max = prov.ContextWindow(activeModel)
		inputRate, outputRate := prov.Pricing(activeModel)
		chatCost.HasPricing = inputRate > 0 || outputRate > 0
		if controller, ok := prov.(provider.ReasoningEffortController); ok {
			reasoningEffort = controller.ReasoningEffort(activeModel)
			if a.agent != nil {
				if effort := a.agent.Generation(sessionID, prov, activeModel).Effort; effort != "" {
					reasoningEffort = effort
				}
			}
		}
	}
	pct := 0
	if max > 0 {
		pct = used * 100 / max
		if pct > 100 {
			pct = 100
		}
	}
	activeJobs := 0
	if a.jobs != nil {
		activeJobs = a.jobs.ActiveCount()
	}
	opElapsed := 0
	if a.streaming && !a.operationStarted.IsZero() {
		opElapsed = int(time.Since(a.operationStarted).Seconds())
	}
	return statusline.Snapshot{
		SessionID:  sessionID,
		WorkingDir: root,
		Project:    project,
		GitBranch:  branch,
		Provider:   statusline.ProviderInfo{Slug: provSlug, DisplayName: provName},
		Model:      statusline.ModelInfo{ID: modelID, ReasoningEffort: reasoningEffort},
		ContextWindow: statusline.ContextInfo{
			Used:           used,
			Max:            max,
			UsedPercentage: pct,
			CacheCreation:  cacheCreation,
			CacheRead:      cacheRead,
		},
		Cost: chatCost,
		Jobs: statusline.JobsInfo{Active: activeJobs},
		Operation: statusline.OperationInfo{
			Active:         a.streaming,
			Label:          a.operationLabel,
			ElapsedSeconds: opElapsed,
			QueuedInputs:   len(a.queuedInputs),
			QueuePaused:    a.queuePaused,
		},
		DurationSeconds: int(time.Since(a.startedAt).Seconds()),
		Version:         a.deps.Version,
	}
}

func (a *App) refreshGitBranch() tea.Cmd {
	if a.deps.RemoteWorkspace {
		return nil
	}
	if a.gitBranchInFlight || (!a.gitBranchLastRun.IsZero() && time.Since(a.gitBranchLastRun) < gitBranchRefreshInterval) {
		return nil
	}
	a.gitBranchInFlight = true
	a.gitBranchLastRun = time.Now()
	root := a.deps.WorkingDir
	return func() tea.Msg {
		return gitBranchMsg{branch: git.Branch(root)}
	}
}

func tickTopbar() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return tickTopbarMsg{}
	})
}
