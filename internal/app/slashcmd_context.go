package app

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/packetcode/packetcode/internal/provider"
)

// handleContext uses only local data. The estimate describes the saved
// history with current settings. A receipt describes a past request.
func (a *App) handleContext() (tea.Model, tea.Cmd) {
	cur := a.deps.Sessions.Current()
	if cur == nil {
		a.conversation.AppendSystem("context: no session loaded")
		return a, nil
	}
	var out strings.Builder
	tools := a.activeToolDefinitions()
	p, model := a.deps.Registry.Active()
	est := a.contextMgr.EstimateProviderRequest(p, model, a.deps.SystemPrompt, cur.Messages, tools)
	fmt.Fprintf(&out, "Context · local estimate %d tokens", est.Total)
	if p != nil {
		if window := p.ContextWindow(model); window > 0 {
			fmt.Fprintf(&out, " / %d (%.1f%%) · compact threshold %d%%", window, 100*float64(est.Total)/float64(window), a.contextMgr.Threshold())
		}
	}
	fmt.Fprintf(&out, "\nSystem prompt ~%d · history ~%d (%d messages) · tool schemas ~%d (%d tools)",
		est.SystemPrompt, est.Transcript, len(cur.Messages), est.ToolSchemas, len(tools))
	if n, ok := p.(provider.ModelNoticer); ok {
		for _, notice := range n.ModelNotices(model) {
			fmt.Fprintf(&out, "\n%s", notice)
		}
	}
	if s := a.mcpSelection(); s.configured() {
		fmt.Fprintf(&out, "\n%s · /mcp select for details", s.summary())
	}
	if len(cur.ContextSamples) > 0 {
		last := cur.ContextSamples[len(cur.ContextSamples)-1]
		count := func(n int, estimated bool) string {
			if estimated {
				return fmt.Sprintf("~%d estimated", n)
			}
			return fmt.Sprintf("%d reported", n)
		}
		fmt.Fprintf(&out, "\nLast recorded request · input %s · output %s", count(last.InputTokens, last.InputEstimated), count(last.OutputTokens, last.OutputEstimated))
		if last.CacheRead != 0 || last.CacheCreation != 0 || last.Reasoning != 0 {
			fmt.Fprintf(&out, "\nIncluded in those counts · cache read %d · cache write %d · reasoning %d", last.CacheRead, last.CacheCreation, last.Reasoning)
		}
	} else {
		out.WriteString("\nNo request counts recorded yet.")
	}
	if cur.TokenUsage.UnconfirmedRequests > 0 {
		fmt.Fprintf(&out, "\nRequests with unconfirmed usage · %d", cur.TokenUsage.UnconfirmedRequests)
	}
	out.WriteString("\n/compact --preview [--keep N] to check the next summary")
	if cur.HasCompactionBackup() {
		out.WriteString("\n/compact --restore to recover the last pre-compaction history and keep later turns")
	}
	a.conversation.AppendSystem(out.String())
	return a, nil
}

func (a *App) restoreCompact() (tea.Model, tea.Cmd) {
	cur := a.deps.Sessions.Current()
	if !cur.HasCompactionBackup() {
		a.conversation.AppendSystem("compact: no recovery copy for this session")
		return a, nil
	}
	if len(a.loops) != 0 || a.goal.running() {
		a.conversation.AppendSystem("compact: stop active loops and goals before restoring history")
		return a, nil
	}
	tools := a.activeToolDefinitions()
	p, model := a.deps.Registry.Active()
	restored, err := a.deps.Sessions.RestoreCompaction(cur.ID, func(messages []provider.Message) int {
		return a.contextMgr.EstimateProviderRequest(p, model, a.deps.SystemPrompt, messages, tools).Total
	})
	if err != nil {
		a.conversation.AppendSystem("compact: restore failed: " + err.Error())
		return a, nil
	}
	a.marks = turnMarks{}
	a.showResumedSession(restored)
	a.pauseQueuedInputs()
	a.conversation.AppendSystem("Recovered pre-compaction history and kept later turns. No requests sent, tools replayed or files changed.")
	a.refreshTopBar()
	return a, nil
}
