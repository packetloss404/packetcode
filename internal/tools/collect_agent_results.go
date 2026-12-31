package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const collectAgentResultsSchema = `{
  "type": "object",
  "properties": {
    "job_ids": { "type": "array", "description": "Specific background job ids to collect. If omitted, collects jobs in scope.", "items": { "type": "string" } },
    "scope": { "type": "string", "description": "Collection scope: children or descendants. Defaults to children." },
    "timeout_sec": { "type": "integer", "description": "Maximum seconds to wait for running jobs. Default 300, max 600." }
  }
}`

type CollectAgentResultsTool struct {
	Spawner     JobSpawner
	ParentJobID string
	ParentDepth int
}

func NewCollectAgentResultsTool(spawner JobSpawner, parentJobID string, parentDepth int) Tool {
	return &CollectAgentResultsTool{Spawner: spawner, ParentJobID: parentJobID, ParentDepth: parentDepth}
}

func (*CollectAgentResultsTool) Name() string { return "collect_agent_results" }
func (*CollectAgentResultsTool) RequiresApproval() bool {
	// Every built-in profile classifies collection as read-only
	// (permissions.readOnlyTool), and that check allows the call before
	// RequiresApproval is ever consulted. Returning true for the foreground
	// case therefore never produced a prompt -- it only made the two sources
	// disagree about what the tool does, which is worse than either answer.
	// The documented behaviour is that collection is automatic, and that an
	// explicit session rule is how an operator re-adds a gate, so say that.
	return false
}
func (*CollectAgentResultsTool) Schema() json.RawMessage {
	return json.RawMessage(collectAgentResultsSchema)
}
func (*CollectAgentResultsTool) Description() string {
	return "Collect completed background-agent results by job id or by child scope. Returns compact summaries and artifact manifests; raw logs and diffs are not included."
}

type collectAgentResultsParams struct {
	JobIDs     []string `json:"job_ids,omitempty"`
	Scope      string   `json:"scope,omitempty"`
	TimeoutSec int      `json:"timeout_sec,omitempty"`
}

func (t *CollectAgentResultsTool) Execute(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
	// For direct callers returning the reply is the delivery boundary.
	result, finish, err := t.Prepare(ctx, raw)
	if finish != nil {
		err = finish(true)
	}
	return result, err
}

// Prepare leaves the results reserved until the agent saves the tool
// message. If finish is non-nil, call it once, including on a failed save.
func (t *CollectAgentResultsTool) Prepare(ctx context.Context, raw json.RawMessage) (ToolResult, func(bool) error, error) {
	if t.Spawner == nil {
		return ToolResult{Content: "collect_agent_results: no spawner wired", IsError: true}, nil, nil
	}
	var p collectAgentResultsParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return ToolResult{}, nil, fmt.Errorf("collect_agent_results: parse params: %w", err)
		}
	}
	timeout := time.Duration(p.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = spawnAgentDefaultWaitTimeout
	}
	if timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	scope := strings.TrimSpace(strings.ToLower(p.Scope))
	if scope == "" {
		scope = "children"
	}
	if scope != "children" && scope != "descendants" {
		return ToolResult{Content: "collect_agent_results: scope must be children or descendants", IsError: true}, nil, nil
	}
	jobIDs := compactJobIDs(p.JobIDs)

	resume := yieldForJobWait(ctx)
	batch, err := t.Spawner.CollectResults(ctx, JobCollectRequest{
		ParentJobID: t.ParentJobID,
		ParentDepth: t.ParentDepth,
		JobIDs:      jobIDs,
		Scope:       scope,
		Timeout:     timeout,
	})
	resume()
	// A background parent can also be cancelled while reacquiring its
	// worker slot, after the children have finished.
	if ctx.Err() != nil {
		if batch.Finish != nil {
			_ = batch.Finish(false)
		}
		return ToolResult{Content: "collect_agent_results: cancelled: " + ctx.Err().Error(), IsError: true}, nil, nil
	}
	if err != nil {
		return ToolResult{}, nil, fmt.Errorf("collect_agent_results: %w", err)
	}
	return collectedReply(jobIDs, scope, batch.Results), batch.Finish, nil
}

func collectedReply(jobIDs []string, scope string, results []JobWaitResult) ToolResult {
	missing := missingRequestedJobIDs(jobIDs, results)
	content := "collect_agent_results: no matching jobs found or wait timed out"
	meta := map[string]any{"scope": scope, "missing_job_ids": missing}
	if len(results) == 0 {
		meta["job_ids"] = jobIDs
	} else {
		content = renderCollectedResults(results)
		meta["count"] = len(results)
		meta["requested_count"] = len(jobIDs)
	}
	if len(missing) > 0 {
		content += "\n\nMissing jobs: " + strings.Join(missing, ", ") + " (not found, not authorized, already delivered, or timed out)"
	}
	return ToolResult{
		Content:  content,
		IsError:  len(results) == 0 || anyCollectedError(results) || len(missing) > 0,
		Metadata: meta,
	}
}

func renderCollectedResults(results []JobWaitResult) string {
	if len(results) == 0 {
		return "No background job results."
	}
	blocks := make([]string, 0, len(results))
	for _, res := range results {
		summary := strings.TrimSpace(res.Summary)
		if summary == "" {
			summary = strings.TrimSpace(res.Error)
		}
		if summary == "" {
			summary = strings.TrimSpace(res.Reason)
		}
		if summary == "" {
			summary = "(no summary)"
		}
		block := fmt.Sprintf("[job:%s — %s] %s", res.JobID, res.State, summary)
		if manifest := jobArtifactManifest(res.Artifacts, 8); manifest != "" {
			block += "\nArtifacts:\n" + manifest
		}
		if wt := waitWorktreeSummary(res); wt != "" {
			block += "\n" + wt
		}
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n")
}

func anyCollectedError(results []JobWaitResult) bool {
	for _, res := range results {
		if !jobStateIsSuccess(res.State) {
			return true
		}
	}
	return false
}

func compactJobIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func missingRequestedJobIDs(requested []string, results []JobWaitResult) []string {
	if len(requested) == 0 {
		return nil
	}
	found := map[string]bool{}
	for _, res := range results {
		found[res.JobID] = true
	}
	var missing []string
	for _, id := range requested {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	return missing
}
