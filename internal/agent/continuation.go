package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/provider/subq"
	"github.com/packetcode/packetcode/internal/session"
)

// A summary is a separate generation. Check both boundaries so it cannot
// silently spend the last of a job's budget and still trigger a follow-up.
func (a *Agent) checkBudget(cur *session.Session) error {
	if a.needsReceipt() && cur.TokenUsage.UnconfirmedRequests > 0 {
		return ErrUnconfirmedUsage
	}
	used := cur.TokenUsage.TotalInput + cur.TokenUsage.TotalOutput
	if a.tokenBudget > 0 && used >= a.tokenBudget {
		return fmt.Errorf("token budget exhausted at turn boundary: used %d tokens (budget %d)", used, a.tokenBudget)
	}
	return nil
}

// prepareContinuation runs only between completed tool batches. It never
// resubmits the user prompt, runs hooks again, or resets the loop detector.
func (a *Agent) prepareContinuation(ctx context.Context, events chan<- AgentEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cur := a.session.Current()
	if cur == nil {
		return errors.New("session closed during tool execution")
	}
	if err := checkGoalBudget(ctx, cur); err != nil {
		return err
	}
	if err := a.checkBudget(cur); err != nil {
		return err
	}
	prov, model := a.registry.Active()
	if prov == nil {
		return errors.New("no active provider")
	}
	window := prov.ContextWindow(model)
	if _, savant := prov.(*subq.Provider); savant {
		window -= a.Generation(cur.ID, prov, model).MaxTokens
	}
	if window <= 0 {
		return nil
	}
	cm := a.contextMgr
	data := contentFor(ctx)
	used := a.continuationTokens(prov, model, cur, cur.TokenUsage.ContextTokens, data)
	if int64(used)*100 < int64(window)*int64(cm.Threshold()) {
		return nil
	}
	keep := DefaultCompactKeep
	// At capacity try a shorter tail, preserving at least the latest
	// complete tool group. Never summarize a previous summary by itself.
	if used >= window {
		keep = 1
	}
	body := cur.Messages
	if len(body) > 0 && body[0].Role == provider.RoleSystem {
		body = body[1:]
	}
	if compactTailStart(body, len(body)-keep) <= 1 {
		if _, savant := prov.(*subq.Provider); savant {
			// Preserve Savant's native admission check and recovery advice.
			return nil
		}
		if used >= window {
			return fmt.Errorf("tool follow-up needs approximately %d tokens (window %d), reduce the tool output or switch models", used, window)
		}
		return nil
	}
	plan, err := session.PrepareCompaction(cur.ID, cur.Messages)
	if err != nil {
		return fmt.Errorf("automatic compaction skipped before sending a summary request: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	after, usage, err := cm.CompactSession(ctx, prov, model, cur.ID, cur.Messages, keep)
	if usage != nil || err == nil || errors.Is(err, ErrUnconfirmedUsage) {
		err = errors.Join(err, a.recordTurnUsage(prov, model, cur.ID, usage, session.RequestContext{Unconfirmed: usage == nil}, events))
	}
	if err != nil {
		return fmt.Errorf("automatic context compaction: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	active := a.session.Current()
	if active == nil || active.ID != cur.ID {
		return errors.New("session changed during automatic context compaction")
	}
	if err := checkGoalBudget(ctx, active); err != nil {
		return err
	}
	if err := a.checkBudget(active); err != nil {
		return err
	}
	active.Messages = after
	next := a.continuationTokens(prov, model, active, 0, data)
	if next >= window {
		return fmt.Errorf("tool follow-up still needs approximately %d tokens after compaction (window %d), try a larger context", next, window)
	}
	saved, err := a.session.CommitCompaction(plan, after)
	if err != nil {
		return fmt.Errorf("save automatic compaction: %w", err)
	}
	if len(saved.Messages) != len(after) {
		next = a.continuationTokens(prov, model, saved, 0, data)
		if next >= window {
			return errors.New("additional messages filled the context window during automatic compaction")
		}
	}
	return a.session.SetContextTokens(next)
}

func (a *Agent) continuationTokens(prov provider.Provider, model string, cur *session.Session, previous int, data *turnContent) int {
	// The latest receipt includes the assistant response but predates its
	// tool results. Savant omits reasoning on replay, so re-project it.
	native, savant := prov.(*subq.Provider)
	// A pending /mcp restart can finish while a tool or approval is in
	// flight. A receipt for the previous declarations no longer covers the
	// next request, so re-estimate it with the current filtered schemas.
	if previous > 0 && !savant && data != nil && a.toolRegistry != nil &&
		!a.toolRegistry.SameMCPOffer(cur.MCPPolicy, data.mcpOffer) {
		previous = 0
	}
	if previous > 0 && !savant {
		start := len(cur.Messages)
		for start > 0 && (cur.Messages[start-1].Role == provider.RoleTool || cur.Messages[start-1].Role == provider.RoleUser) {
			start--
		}
		tail := session.ModelMessages(cur.Messages[start:])
		data.project(tail)
		return previous + a.contextMgr.EstimateTokens(tail)
	}
	req, _ := a.chatRequest(prov, model, cur)
	data.project(req.Messages)
	req.SessionID = cur.ID
	if savant {
		if n, err := native.EstimateInput(req); err == nil {
			return n
		}
	}
	return a.contextMgr.EstimateProviderRequest(prov, model, "", req.Messages, req.Tools).Total
}

type goalBudgetKey struct{}
type goalBudget struct{ baseline, limit, missing int }

// WithGoalBudget scopes a receipt-based limit to this run. The budget
// includes tool follow-ups and compaction, never another session's usage.
func WithGoalBudget(ctx context.Context, baseline, limit, missing int) context.Context {
	return context.WithValue(ctx, goalBudgetKey{}, goalBudget{baseline, limit, missing})
}
func checkGoalBudget(ctx context.Context, s *session.Session) error {
	budget, ok := ctx.Value(goalBudgetKey{}).(goalBudget)
	if !ok {
		return nil
	}
	if s == nil || s.TokenUsage.UnconfirmedRequests > budget.missing {
		return ErrUnconfirmedUsage
	}
	if s.TokenUsage.TotalInput+s.TokenUsage.TotalOutput-budget.baseline >= budget.limit {
		return errors.New("goal token budget reached")
	}
	return nil
}
