# Agent View

Agent View is packetcode's full-screen workspace for background jobs. It uses the same job manager as `/spawn`, model-initiated `spawn_agent`, loops, and workflows.

## Open and Start Work

- Run `/agents`.
- Press Left Arrow from an empty, idle chat prompt.
- Run `/agents <id>` to open one transcript directly.

Agent View opens in list mode. Press `n` to focus the task composer, then
Enter to start a read-only agent. Esc returns from the composer to the list
and a second Esc closes the workspace.

### Follow a running agent

Select a running job and press `f`. The live view shows recent assistant text
and tool names. It filters secrets before display and omits prompts, reasoning,
tool arguments, tool results and answers to questions. It holds up to 24
messages and 16 KiB of content. Look for a notice when output is clipped.
The view keeps the same filtered history when the job ends. Use Enter or
`o` from the list to inspect the ordinary transcript separately.

Scrolling up pauses automatic scrolling. Press `G` or End to catch up.
Closing the view leaves the job running. Following a job does not add its
output to the foreground model's context.

### Find text in a transcript

Press `/` and type a phrase. Search ignores case and matches across soft
wraps within one line of the original text. Resizing or receiving new
output keeps the selected occurrence in view while it remains available.
While typing, use the up and down arrows
to step through results. Press Enter to keep the query, then `n` or `N`
to move forward or back. Esc clears the search before it closes the view.
`G` or End returns to the latest output. The same controls work in the
foreground `/transcript` view.

## Layout and Controls

Jobs are grouped into Needs Input, Working, Completed, Failed, and Cancelled. Rows show identifier, activity/summary, age, provider/model, state, API token counts, cost, and result status.

| Key | Action |
| --- | --- |
| `n` | Focus the new-agent task composer. |
| Up/Down or `j`/`k` | Move. |
| `p` | Peek at current/completed output. |
| `f` | Follow a running agent's filtered output. |
| Enter or `o` | Open transcript. |
| `c` | Request cancellation. The row shows pending cancellation until the worker reports its outcome. |
| `a` | Return to chat to answer the selected job's question. |
| `i` | Inject a completed result into foreground context. |
| `x` | Ignore a completed result. |
| Esc | Clear draft or return to chat. |

Live snapshots use monotonic sequence numbers so stale asynchronous updates do not overwrite newer activity. Each job owns a bounded `todo_write` list; its row shows completed/total items and the current in-progress (or next pending) item. The list persists with the job record, so an abandoned run retains the plan it was working through.

## Questions

Read-only and write jobs can ask questions. Press `a` on a waiting job to
open the question and prefill `/answer <id>` when the input is empty. Use
`/answer` to see all pending questions. Replies use question IDs, even if a
job asks again. An answer goes to the requesting transcript and provider.
Tool permissions remain unchanged. Skipping a question or waiting five
minutes ends the job.

## Result Lifecycle

Terminal results become `seen`; they are not silently inserted into the next prompt. Injection appends a bounded handoff containing outcome, summary, artifacts, and worktree metadata. Explicit parent-agent wait/collection marks a result `consumed` so it is not offered a second time.

Artifact manifests summarize file changes, commands/tests, searches, child jobs, errors, and worktree diffs without copying raw logs or complete files into foreground model context.

## Write-Capable Jobs

`/spawn --write` creates a dedicated git worktree and branch from current `HEAD`. Agent View and transcript headers show their paths. packetcode never merges or removes them automatically.

## Current Limits

- Active jobs never resume after a restart. A job that was running recovers as
  **abandoned** — its outcome was never observed — and a job that was only
  queued recovers as cancelled, because it provably never started. Neither is
  resumed; `/jobs resubmit` starts a new job instead.
- Live sub-agent output stays in its transcript instead of foreground chat.
- Renaming, pinning, and grouping by future Packet Computer are deferred.

See [Background agents, loops, and workflows](feature-background-agents.md).
