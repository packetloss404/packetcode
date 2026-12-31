package jobs

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/ui/terminaltext"
)

// WorkflowGroup owns one live run's jobs. Membership is assigned at admission
// under Manager.mu, before the worker can spawn anything. It is never restored
// from saved parent IDs or exposed to the model.
type WorkflowGroup struct {
	manager     *Manager
	stop        <-chan struct{}
	maxAgents   int
	tokenBudget int

	members  []*Job
	active   int
	idle     chan struct{}
	draining bool
	tokens   int
	usageErr error
}

func (m *Manager) NewWorkflowGroup(ctx context.Context, maxAgents, tokenBudget int) *WorkflowGroup {
	return &WorkflowGroup{manager: m, stop: ctx.Done(), maxAgents: maxAgents, tokenBudget: tokenBudget}
}

// Four equal shares keep reviewer text within the 28 KiB patch budget.
const maxReviewReplyBytes = 7 << 10

// ReviewEvidence reads only a direct job's final visible answer from the
// terminal snapshot. Never search earlier turns or reopen a mutable session
// file. Tool output, questions and provider reasoning stay in the job.
func (g *WorkflowGroup) ReviewEvidence(id string) (text string, truncated bool) {
	m := g.manager
	m.mu.RLock()
	j := m.jobs[id]
	if j == nil || j.workflow != g || j.ParentJobID != "" || j.State != StateCompleted || len(j.Transcript) == 0 {
		m.mu.RUnlock()
		return "", false
	}
	last := j.Transcript[len(j.Transcript)-1]
	unconfirmed := j.UsageUnconfirmed
	m.mu.RUnlock()
	if last.Role != provider.RoleAssistant || len(last.ToolCalls) != 0 {
		return "", false
	}
	// Filter the complete reply before either cut can split a credential.
	text = strings.TrimSpace(m.cfg.OutputFilter.Text(terminaltext.Clean(last.Content)))
	if text == "" {
		return "", false
	}
	if unconfirmed {
		text = agent.UnconfirmedUsage + "\n" + text
	}
	if len(text) <= maxReviewReplyBytes {
		return text, false
	}
	// Preserve concluding findings and citations as well as the opening.
	const gap = "\n\n[review evidence truncated by Packetcode]\n\n"
	const half = (maxReviewReplyBytes - len(gap)) / 2
	return strings.ToValidUTF8(text[:half], "") + gap + strings.ToValidUTF8(text[len(text)-half:], ""), true
}

// workflowForSpawnLocked checks the actual parent at admission, even if
// provider and workspace resolution started before cancellation.
func (m *Manager) workflowForSpawnLocked(req SpawnRequest) (*WorkflowGroup, *SpawnError) {
	group := req.Workflow
	if req.ParentJobID != "" {
		parent := m.jobs[req.ParentJobID]
		if parent == nil {
			return nil, &SpawnError{Code: "unknown_parent", Reason: req.ParentJobID}
		}
		group = parent.workflow
		if group != nil && (parent.State.IsTerminal() || parent.CancelRequest != CancelRequestNone) {
			return nil, &SpawnError{Code: "workflow_stopped", Reason: "workflow parent is no longer active"}
		}
	}
	if group == nil {
		return nil, nil
	}
	if group.manager != m || group.draining {
		return nil, &SpawnError{Code: "workflow_stopped", Reason: "workflow is stopping"}
	}
	select {
	case <-group.stop:
		return nil, &SpawnError{Code: "workflow_stopped", Reason: "workflow is stopping"}
	default:
	}
	if len(group.members) >= group.maxAgents {
		return nil, &SpawnError{Code: "workflow_agent_limit", Reason: fmt.Sprintf("workflow agent cap reached: limit %d", group.maxAgents)}
	}
	if req.ParentJobID != "" {
		if err := group.budgetErrorLocked(); err != nil {
			return nil, &SpawnError{Code: "workflow_token_budget", Reason: err.Error()}
		}
	}
	return group, nil
}

func (g *WorkflowGroup) addLocked(j *Job) {
	if g.active == 0 {
		g.idle = make(chan struct{})
	}
	g.members = append(g.members, j)
	g.active++
}

func (g *WorkflowGroup) finishLocked() {
	g.active--
	if g.active == 0 {
		close(g.idle)
		g.idle = nil
		g.draining = false
	}
}

// Idle closes when the current batch, including jobs started later by its
// members, is terminal. A nil channel means it is already idle. Observing
// completion never acknowledges a result on behalf of a parent.
func (g *WorkflowGroup) Idle() <-chan struct{} {
	g.manager.mu.RLock()
	defer g.manager.mu.RUnlock()
	return g.idle
}

// CancelActive closes admission before taking the snapshot. A later batch
// may start only after this one has drained and the run is still active.
func (g *WorkflowGroup) CancelActive() {
	g.manager.mu.Lock()
	if g.active == 0 || g.draining {
		g.manager.mu.Unlock()
		return
	}
	g.draining = true
	ids := make([]string, 0, g.active)
	for _, j := range g.members {
		if !j.State.IsTerminal() {
			ids = append(ids, j.ID)
		}
	}
	g.manager.mu.Unlock()
	for _, id := range ids {
		g.manager.Cancel(id)
	}
}

func (g *WorkflowGroup) ActiveDescendants() []string {
	g.manager.mu.RLock()
	defer g.manager.mu.RUnlock()
	var ids []string
	for _, j := range g.members {
		if j.ParentJobID != "" && !j.State.IsTerminal() {
			ids = append(ids, j.ID)
		}
	}
	return ids
}

func (g *WorkflowGroup) RemainingAgents() int {
	g.manager.mu.RLock()
	defer g.manager.mu.RUnlock()
	return g.maxAgents - len(g.members)
}

// recordUsage runs before the agent executes tools. The buffered usage
// event may reach the job dashboard after a nested spawn has already begun.
// Count the receipt here only, never again on collection or completion.
func (g *WorkflowGroup) recordUsage(id string, u *provider.Usage) {
	g.manager.mu.Lock()
	defer g.manager.mu.Unlock()
	if u == nil || !u.Valid() || u.InputTokens > math.MaxInt-g.tokens || u.OutputTokens > math.MaxInt-g.tokens-u.InputTokens {
		if g.tokenBudget > 0 && g.usageErr == nil {
			g.usageErr = fmt.Errorf("workflow usage unconfirmed for job %s", id)
		}
		return
	}
	g.tokens += u.InputTokens + u.OutputTokens
}

func (g *WorkflowGroup) Usage() (int, error) {
	g.manager.mu.RLock()
	defer g.manager.mu.RUnlock()
	return g.tokens, g.usageErr
}

func (g *WorkflowGroup) BudgetError() error {
	g.manager.mu.RLock()
	defer g.manager.mu.RUnlock()
	return g.budgetErrorLocked()
}

func (g *WorkflowGroup) budgetErrorLocked() error {
	if g.usageErr != nil {
		return g.usageErr
	}
	if g.tokenBudget > 0 && g.tokens >= g.tokenBudget {
		return fmt.Errorf("workflow token budget exhausted: used %d tokens (budget %d)", g.tokens, g.tokenBudget)
	}
	return nil
}

// WorkflowReceipt excludes prompts and results. Only a saved collection
// records its recipient. Waiting for completion also consumes a result but
// does not establish delivery to the parent's saved conversation.
type WorkflowReceipt struct {
	JobID, ParentID, DeliveredTo string
	State                        State
	Status                       ResultStatus
	Stopping, Unsaved            bool
}

func (g *WorkflowGroup) Receipts() []WorkflowReceipt {
	m := g.manager
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkflowReceipt, 0, len(g.members))
	for _, j := range g.members {
		_, unsaved := m.failedWrites.Load(j.ID)
		out = append(out, WorkflowReceipt{
			JobID: j.ID, ParentID: j.ParentJobID, DeliveredTo: j.deliveredTo,
			State: j.State, Status: j.ResultStatus, Unsaved: unsaved,
			Stopping: !j.State.IsTerminal() && (g.draining || j.CancelRequest != CancelRequestNone),
		})
	}
	return out
}
