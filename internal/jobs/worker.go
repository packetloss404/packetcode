package jobs

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/packetcode/packetcode/internal/agent"
	"github.com/packetcode/packetcode/internal/computers"
	"github.com/packetcode/packetcode/internal/provider"
	"github.com/packetcode/packetcode/internal/session"
	"github.com/packetcode/packetcode/internal/toolout"
	"github.com/packetcode/packetcode/internal/tools"
)

// summaryMaxLen caps the auto-extracted job summary surfaced to the
// main conversation. Per spec ~280 chars (one tweet's worth).
const summaryMaxLen = 280

// runJob is the per-job worker goroutine. It blocks on the manager's
// semaphore (honouring MaxConcurrent), then builds the per-job session,
// backups, tool registry, and agent. It consumes the agent's event
// channel until terminal and then publishes the final snapshot via
// markTerminal. Panics inside the agent loop are recovered and
// translated to StateFailed.
//
// jobCtx is allocated by Manager.Spawn (with its CancelFunc already
// registered into m.cancel) so /cancel works while the job is still
// queued for a sem slot.
func (m *Manager) runJob(j *Job, req SpawnRequest, jobCtx context.Context) {
	var runtimeBackend computers.RuntimeBackend
	defer m.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			m.finishLiveReply(j, false)
			if runtimeBackend != nil {
				_ = runtimeBackend.Close()
			}
			stack := string(debug.Stack())
			m.markTerminal(j, StateFailed,
				"", fmt.Sprintf("worker panic: %v\n%s", r, stack), "panic",
				j.InputTokens, j.OutputTokens, j.CostUSD, j.Transcript, nil)
		}
	}()

	// Acquire the semaphore (Queued → Running barrier). Watch jobCtx
	// so /cancel on a queued job aborts before consuming a slot.
	select {
	case m.sem <- struct{}{}:
	case <-jobCtx.Done():
		// Cancelled while queued.
		m.markTerminal(j, StateCancelled, "", "", "cancelled while queued",
			j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
		return
	case <-m.baseCtx.Done():
		// Manager shut down before we got a slot. Still Cancelled, not
		// Abandoned: the job provably never ran, so its outcome is known.
		m.markTerminal(j, StateCancelled, "", "", "manager shutdown before start",
			j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
		return
	}
	// This job's tools execute serially. While waiting for another job,
	// release our slot and reacquire it before the agent can continue.
	// Cancellation must also interrupt reacquisition behind unrelated jobs.
	held := true
	defer func() {
		if held {
			<-m.sem
		}
	}()
	jobCtx = tools.WithJobWait(jobCtx, func() func() {
		<-m.sem
		held = false
		return func() {
			select {
			case m.sem <- struct{}{}:
				held = true
			case <-jobCtx.Done():
			}
		}
	})

	// jobCtx already wired into m.cancel by Spawn(). No additional
	// registration needed; just check it hasn't been cancelled while
	// we were waiting.
	if jobCtx.Err() != nil {
		m.markTerminal(j, StateCancelled, "", "", "cancelled before start",
			j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
		return
	}

	// Recovery interprets a persisted queue entry as proof work never ran.
	if err := m.markRunning(j); err != nil {
		m.markTerminal(j, StateFailed, "", err.Error(), "could not persist job start", 0, 0, 0, nil, nil)
		return
	}
	var jobRoot string
	if j.ComputerID != "" {
		var backendErr error
		runtimeBackend, backendErr = m.prepareRemoteBackend(jobCtx, j)
		if backendErr != nil {
			if jobCtx.Err() != nil {
				// Past markRunning, so work may already have begun on the
				// remote host. Preserve the real setup error instead of
				// discarding it behind "context canceled". backendErr is
				// concrete evidence the transport failed, so it earns the
				// transport-lost cause when nothing requested the stop.
				state, cause := m.classifyCancelledWithCause(j, AbandonCauseTransportLost)
				m.markTerminalCause(j, state, cause, "", "prepare remote workspace: "+backendErr.Error(), jobCtx.Err().Error(),
					j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
				return
			}
			m.markTerminal(j, StateFailed, "", "prepare remote workspace: "+backendErr.Error(), "",
				j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
			return
		}
		defer runtimeBackend.Close()
		stopBackendWatcher := closeBackendOnCancel(jobCtx, runtimeBackend)
		defer stopBackendWatcher()
		jobRoot = runtimeBackend.Root()
	} else {
		worktree, worktreeErr := m.prepareWorktree(jobCtx, j)
		if worktreeErr != nil {
			if jobCtx.Err() != nil {
				state, cause := m.classifyCancelled(j)
				m.markTerminalCause(j, state, cause, "", "prepare worktree: "+worktreeErr.Error(), jobCtx.Err().Error(),
					j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
				return
			}
			m.markTerminal(j, StateFailed, "", "prepare worktree: "+worktreeErr.Error(), "",
				j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
			return
		}
		jobRoot = worktree.Root
		if jobRoot == "" {
			jobRoot = m.cfg.Root
		}
		if binding, ok := m.verifyRootFor(j.ID); ok && !j.AllowWrite {
			// A verifier rooted at the project tree can only re-read code the
			// work agent never touched, so a "pass" would attest to nothing
			// but the work agent's own summary. Point it at the candidate
			// worktree instead, re-validating first: this job may have been
			// queued for a while, and a root that no longer checks out must
			// fail the verifier rather than quietly verify the wrong tree.
			if err := m.validateLocalVerifyRoot(binding.Root); err != nil {
				m.markTerminal(j, StateFailed, "", "verifier root unusable: "+err.Error(), "",
					j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
				return
			}
			jobRoot = binding.Root
		}
	}

	// Build the per-job dependencies.
	subSession, sessErr := m.openSubSession(j)
	if sessErr != nil {
		m.markTerminal(j, StateFailed, "", "open sub-session: "+sessErr.Error(), "",
			j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
		return
	}
	m.attachLiveSession(j.ID, subSession)
	defer m.detachLiveSession(j.ID)
	backups := session.NewBackupManager(m.cfg.BackupsDir, j.SessionID)
	backups.SetByteLimit(m.cfg.BackupMaxBytes)

	subRegistry, regErr := m.buildJobProviderRegistry(j)
	if regErr != nil {
		m.markTerminal(j, StateFailed, "", "build provider registry: "+regErr.Error(), "",
			j.InputTokens, j.OutputTokens, j.CostUSD, nil, nil)
		return
	}

	// Snapshot the late-bindable config fields under the read lock so
	// SetSpawnToolFactory/SetApprover (which take the write lock) don't
	// race with our reads here.
	m.mu.RLock()
	spawnToolFactory := m.cfg.SpawnTool
	collectToolFactory := m.cfg.CollectTool
	systemPromptFor := m.cfg.SystemPromptFor
	parentApprover := m.cfg.Approver
	permissionPolicy := m.cfg.PermissionPolicy
	hookRunner := m.cfg.Hooks
	maxDepth := m.cfg.MaxDepth
	m.mu.RUnlock()
	if runtimeBackend != nil {
		// Hook commands are local processes and must never be pointed at a
		// remote POSIX path or implied to execute on the Packet Computer.
		hookRunner = nil
	} else {
		if hookRunner != nil {
			hookRunner = hookRunner.WithCWD(jobRoot)
		}
	}

	// Conditionally include spawn_agent only when the new job's depth
	// is below MaxDepth-1 (so its children would still be inside the
	// cap). The SpawnAgentTool factory is threaded through extraTools.
	var extraTools []tools.Tool
	if asker, ok := parentApprover.(tools.Questioner); ok {
		extraTools = append(extraTools, tools.NewAskUserTool(asker, j.ID, m.cfg.OutputFilter))
	}
	if spawnToolFactory != nil && j.Depth < maxDepth-1 {
		if t := spawnToolFactory(j.ID, j.Depth, j.AllowWrite); t != nil {
			extraTools = append(extraTools, t)
		}
	}
	if collectToolFactory != nil {
		if t := collectToolFactory(j.ID, j.Depth); t != nil {
			extraTools = append(extraTools, t)
		}
	}
	// Wired here rather than cloned in the registry so the tool and the Job
	// share one store: that is what lets Agent View show a background agent's
	// plan while it works, instead of only after it finishes.
	extraTools = append(extraTools, tools.NewTodoWriteTool(j.todos))
	// One spill store per job, for the same reason the todo store is per job:
	// a background agent must not be able to read -- or evict -- the output
	// the foreground session captured. A store that will not open is left nil,
	// which the agent and the tool both read as "no spilling"; a job that
	// cannot spill is worse off than one that can, but not a job that should
	// refuse to run.
	var outputStore *toolout.Store
	if store, storeErr := toolout.OpenDefault(toolout.Options{}); storeErr == nil {
		outputStore = store
		defer store.Close()
	}
	extraTools = append(extraTools, tools.NewReadToolOutputTool(outputStore))
	toolReg := m.buildJobToolRegistryForBackend(j.Depth, j.AllowWrite, j.ID, backups, extraTools, runtimeBackend, jobRoot)
	if req.ReviewProvider != nil {
		toolReg = tools.NewRegistry()
		hookRunner = nil
	}
	tools.SetShellOutputFilter(toolReg, m.cfg.OutputFilter)

	systemPrompt := req.SystemPrompt
	if systemPrompt == "" && systemPromptFor != nil {
		systemPrompt = systemPromptFor(j.Depth)
	}
	if runtimeBackend != nil {
		systemPrompt += fmt.Sprintf(
			"\n\n# Remote Packet Computer Job\nAll workspace file and shell tools target Packet Computer %q. The registered source root is %s; this job's active root is %s. Paths are relative to the active root. Local hooks, code-intelligence tools, MCP tools, and /undo are unavailable. This SSH execution is process-lifetime only: it does not survive PacketCode exit, SSH loss, or restart.",
			j.ComputerName, j.WorkingDir, jobRoot,
		)
	}

	approver := NewJobApprover(parentApprover, j.ID, j.AllowWrite)
	policy := policyForWorkspace(permissionPolicy, workspaceOfJob(j, m.cfg.Root))

	var observeUsage func(*provider.Usage)
	if j.workflow != nil {
		observeUsage = func(u *provider.Usage) { j.workflow.recordUsage(j.ID, u) }
	}
	a := agent.New(agent.Config{
		PinnedReview:         req.ReviewProvider != nil,
		ObserveUsage:         observeUsage,
		RequireUsage:         req.RequireUsage,
		AutoCompactThreshold: m.cfg.AutoCompactThreshold,
		LoopDetection:        m.cfg.LoopDetection,
		Registry:             subRegistry,
		Tools:                toolReg,
		Session:              subSession,
		CostTracker:          m.cfg.CostTracker,
		Approver:             approver,
		Policy:               policy,
		SystemPrompt:         systemPrompt,
		Hooks:                hookRunner,
		TokenBudget:          m.cfg.TokenBudget,
		SugarCache:           m.cfg.SugarCache,
		ConduitShadow:        m.cfg.ConduitShadow,
		ToolOutput:           jobToolOutput(outputStore),
	})

	events := a.Run(jobCtx, j.Prompt)
	m.consumeEvents(j, jobCtx, events, subSession, runtimeBackend, j.AllowWrite && parentApprover != nil)
}

// consumeEvents drains the agent event channel, updating job
// counters as usage events arrive and recording the final assistant
// text for the summary. On EventDone we mark Completed; on EventError
// we mark Failed; on ctx cancellation we mark whatever classifyCancelled
// decides — Cancelled only when a stop was actually requested, otherwise
// Abandoned.
func (m *Manager) consumeEvents(j *Job, ctx context.Context, events <-chan agent.AgentEvent, sess *session.Manager, runtimeBackend computers.RuntimeBackend, canPrompt bool) {
	filter := m.cfg.OutputFilter
	var lastAssistantText strings.Builder
	var inflightAssistant strings.Builder
	var reasoningActive bool
	var artifacts []Artifact
	var lastErr error
	var sawDone, unconfirmed bool

	for ev := range events {
		switch ev.Type {
		case agent.EventReasoningDelta:
			// Keep Agent View on the last meaningful update. A provider
			// may stream thousands of reasoning tokens between actions.
			if !reasoningActive {
				reasoningActive = true
				m.updateActivity(j, "working", "", false, false)
			}
		case agent.EventTextDelta:
			reasoningActive = false
			inflightAssistant.WriteString(ev.Text)
			m.updateActivity(j, activityResponding, inflightAssistant.String(), false, false)
		case agent.EventToolCallProposed:
			reasoningActive = false
			m.finishLiveReply(j, true)
			m.liveTool(j, ev.ToolCall.Name)
			// A proposed call ends the provider reply even on rejection.
			inflightAssistant.Reset()
			m.updateActivity(j, "tool proposed", ev.ToolCall.Name, false, false)
		case agent.EventToolApprovalRequested:
			// The job adapter resolves read-only requests and missing
			// parent approvers locally without prompting anyone.
			if canPrompt {
				m.updateActivity(j, "needs approval", ev.ToolCall.Name, false, true)
			}
		case agent.EventQuestion:
			m.updateActivity(j, "needs input", ev.Text, true, false)
		case agent.EventToolCallApproved:
			m.updateActivity(j, "tool approved", ev.ToolCall.Name, false, false)
		case agent.EventToolCallRejected:
			m.updateActivity(j, "tool rejected", ev.Text, false, false)
			artifacts = appendTextArtifact(artifacts, "tool_rejection", filter.Text(ev.ToolCall.Name), filter.Text(ev.Text), filter.Text(ev.ToolCall.Name), true, time.Now().UTC())
		case agent.EventToolCallExecuted:
			msg := ev.ToolResult.Content
			if msg == "" {
				msg = ev.ToolCall.Name
			}
			if ev.ToolCall.Name == "ask_user" {
				// Keep answers in the requesting transcript, out of previews,
				// activity snapshots and transferable job artifacts.
				activity := "question answered"
				if ev.ToolResult.IsError {
					activity = "question unanswered"
				}
				m.updateActivity(j, activity, "", false, false)
			} else {
				m.updateActivity(j, "tool executed", msg, false, false)
				artifacts = appendToolArtifact(filter, artifacts, ev.ToolCall, ev.ToolResult, time.Now().UTC())
			}
		case agent.EventUsageUpdate:
			if err := m.applyUsage(j, ev.Usage, ev.Quote); err != nil {
				lastErr = errors.Join(lastErr, fmt.Errorf("persist job usage: %w", err))
			}
		case agent.EventUsageUnconfirmed:
			unconfirmed = true
			m.mu.Lock()
			j.UsageUnconfirmed = true
			m.mu.Unlock()
		case agent.EventDone:
			sawDone = true
			// Flush the assistant text accumulated since the last tool
			// call into the "last assistant text" capture.
			if inflightAssistant.Len() > 0 {
				lastAssistantText.Reset()
				lastAssistantText.WriteString(inflightAssistant.String())
				inflightAssistant.Reset()
			}
		case agent.EventError:
			lastErr = errors.Join(lastErr, ev.Error)
		}
	}

	m.finishLiveReply(j, sawDone && lastErr == nil && ctx.Err() == nil)
	transcript := snapshotTranscript(sess)
	artifacts = appendWorktreeArtifactsForBackend(ctx, artifacts, j, runtimeBackend, filter)
	// A terminal snapshot is an ownership boundary: publish it only after the
	// job has released its exclusive remote backend lease. The connection
	// may safely serve a later worker after preflight.
	if runtimeBackend != nil {
		_ = runtimeBackend.Close()
	}

	summary := summarise(filter.Text(lastAssistantText.String()))
	if unconfirmed {
		summary = agent.UnconfirmedUsage + " " + summary
	}
	errMsg := ""
	if lastErr != nil {
		errMsg = filter.Text(lastErr.Error())
		artifacts = appendTextArtifact(artifacts, "error", "agent error", errMsg, "", true, time.Now().UTC())
	}
	// Order of precedence for terminal state:
	//   1. ctx cancelled → Cancelled if a stop was actually requested,
	//      otherwise Abandoned (the context died without anyone asking)
	//   2. EventError received → Failed
	//   3. EventDone received → Completed
	//   4. Channel closed without Done → Failed (treat as silent error)
	//
	// Rule 1 previously wrote Cancelled unconditionally and dropped lastErr
	// on the floor, so a dead transport was reported as a confirmed
	// cancellation with no error text at all. Both halves of that are fixed
	// here: the request record decides the state, and any error observed on
	// the way down is preserved as evidence.
	if ctx.Err() != nil {
		state, cause := m.classifyCancelled(j)
		m.markTerminalCause(j, state, cause, summary, errMsg, "",
			j.InputTokens, j.OutputTokens, j.CostUSD, transcript, artifacts)
		return
	}
	if lastErr != nil {
		m.markTerminal(j, StateFailed, summary, errMsg, "",
			j.InputTokens, j.OutputTokens, j.CostUSD, transcript, artifacts)
		return
	}
	if sawDone {
		m.markTerminal(j, StateCompleted, summary, "", "",
			j.InputTokens, j.OutputTokens, j.CostUSD, transcript, artifacts)
		return
	}
	artifacts = appendTextArtifact(artifacts, "error", "agent stream closed", "agent stream closed without Done event", "", true, time.Now().UTC())
	m.markTerminal(j, StateFailed, summary,
		"agent stream closed without Done event", "",
		j.InputTokens, j.OutputTokens, j.CostUSD, transcript, artifacts)
}

// classifyCancelled decides what a context cancellation after the job began
// actually means. It reads the request stamped by Cancel/CancelAll/Shutdown
// before the context was cancelled — the only durable evidence that a human
// or an app exit asked for this, since context.Canceled itself is identical
// in every case.
//
// No request on record means nothing asked the job to stop and it stopped
// anyway: the transport died, and packetcode cannot say what happened to the
// work. That is Abandoned. Guessing Cancelled there is the specific
// dishonesty this exists to remove, and the SSH case makes it concrete —
// a detached remote descendant may still be running right now.
func (m *Manager) classifyCancelled(j *Job) (State, AbandonCause) {
	return m.classifyCancelledWithCause(j, AbandonCauseUnknown)
}

// classifyCancelledWithCause is classifyCancelled for callers holding
// independent evidence of *why* the job stopped. The fallback applies only
// when nothing requested the stop; a recorded request always wins, because
// the request is the stronger fact.
//
// The fallback exists so transport-lost is claimed only where a transport
// error was actually observed. Every canceller stamps a request, so without
// that evidence the honest default is Unknown rather than a guess dressed up
// as a diagnosis.
func (m *Manager) classifyCancelledWithCause(j *Job, fallback AbandonCause) (State, AbandonCause) {
	m.mu.RLock()
	req := normalizeCancelRequest(j.CancelRequest)
	m.mu.RUnlock()
	switch req {
	case CancelRequestUser:
		return StateCancelled, ""
	case CancelRequestShutdown:
		// The app exited underneath a running job. It was not resumed and
		// will not be, so the outcome is genuinely unknown.
		return StateAbandoned, AbandonCauseAppExit
	default:
		return StateAbandoned, normalizeAbandonCause(fallback)
	}
}

// The agent already wrote the session and shared ledger. Mirror only the
// current request here, since aggregate counts can cross a pricing tier.
func (m *Manager) applyUsage(j *Job, usage provider.Usage, quote *provider.Quote) error {
	m.mu.Lock()
	if j.State.IsTerminal() {
		m.mu.Unlock()
		return nil
	}
	j.InputTokens += usage.InputTokens
	j.OutputTokens += usage.OutputTokens
	// Subsets of InputTokens, not addends -- see provider.EstimateCost.
	j.CacheReadTokens += usage.CacheReadInputTokens
	j.CacheCreationTokens += usage.CacheCreationInputTokens
	if quote != nil {
		j.CostUSD += quote.USD
		j.CostUnpriced = j.CostUnpriced || !quote.Known
	} else if m.cfg.PricingFor != nil {
		in, out := m.cfg.PricingFor(j.Provider, j.Model)
		read, write := provider.CacheReadMultiplier, provider.CacheWriteMultiplier
		if m.cfg.CacheRatesFor != nil {
			read, write = m.cfg.CacheRatesFor(j.Provider, j.Model)
		}
		j.CostUSD += provider.EstimateCost(
			usage.InputTokens, usage.OutputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens,
			in, out, read, write)
		j.CostUnpriced = j.CostUnpriced || in == 0 && out == 0
	}
	m.stampSnapshotLocked(j, time.Now().UTC(), "", "", j.NeedsInput, j.NeedsApproval)
	subs := snapshotCallbacks(m.subscribers)
	snap := snapshotOf(j)
	persisted := toPersisted(j)
	m.mu.Unlock()

	err := m.savePersistedSnapshot(persisted)
	m.fanOut(snap, subs)
	return err
}

// openSubSession creates the per-job session.Manager rooted at
// SessionsDir, deriving its session id from the parent's main id (or
// "main" if there is none) plus the job's short id. The resulting
// Manager has Current() set; callers can pass it straight into
// agent.New.
//
// session.Manager.New() generates a fresh UUID with no public
// override, so we hand-write the initial session file under our
// deterministic id and then Load() it. This keeps the Backup directory
// and cost-tracker key in sync with j.SessionID.
func (m *Manager) openSubSession(j *Job) (*session.Manager, error) {
	if m.cfg.SessionsDir == "" {
		// Tests that don't care about persistence may leave SessionsDir
		// empty — fall back to a brand-new in-memory manager.
		sm := session.NewManager("")
		_, err := sm.New(j.Provider, j.Model)
		return sm, err
	}
	if err := writeInitialSubSession(m.cfg.SessionsDir, j); err != nil {
		return nil, err
	}
	sm := session.NewManager(m.cfg.SessionsDir)
	if _, err := sm.Load(j.SessionID); err != nil {
		return nil, err
	}
	return sm, nil
}

// snapshotTranscript copies the current session's messages into a
// fresh slice so the Job's transcript field shares no mutable state
// with the underlying session.Manager.
func snapshotTranscript(sm *session.Manager) []provider.Message {
	if sm == nil {
		return nil
	}
	cur := sm.Current()
	if cur == nil {
		return nil
	}
	return cloneTranscriptMessages(cur.Messages)
}

// summarise extracts the final user-facing summary from the last
// assistant text. We simply trim and cap at summaryMaxLen, appending an
// ellipsis when truncated.
func summarise(text string) string {
	t := strings.TrimSpace(text)
	if len(t) <= summaryMaxLen {
		return t
	}
	// Trim on a rune boundary by walking back to the previous word
	// break — avoids slicing inside a multibyte sequence and keeps the
	// result readable.
	cut := summaryMaxLen
	for cut > 0 && (t[cut]&0xC0) == 0x80 {
		cut--
	}
	out := strings.TrimRight(t[:cut], " \t\n")
	return out + "…"
}

// jobToolOutput converts the job's spill store to the agent's interface
// without handing it a non-nil interface wrapping a nil pointer, which is how
// a "no store configured" check silently stops working.
func jobToolOutput(store *toolout.Store) agent.ToolOutputStore {
	if store == nil {
		return nil
	}
	return store
}
