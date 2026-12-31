# Background Agents, Loops, and Workflows

This document describes the current shipped orchestration model. Every delegated agent is an `internal/jobs` job with its own session, provider/model selection, context, usage, cancellation, transcript, and result lifecycle.

## Starting Agents

```text
/spawn inspect the authentication flow
/spawn --provider gemini --model gemini-2.5-flash inspect the tests
/spawn --write implement the focused fix
/spawn --computer production inspect the server
/spawn --computer production --write migrate the app
```

The model can delegate through `spawn_agent` using the same manager. `wait=true`
returns a compact result when the child finishes; asynchronous children can be
joined with the read-only `collect_agent_results` tool.

If Codex reports a model retirement or cannot use the configured reasoning
effort, the TUI shows the warning beside the job ID. For `/spawn` it appears
after the queued line. For agent and workflow jobs it appears on the first
update. To review it during the same session, open `/agents <id>` or
`/jobs <id>` and press `g` to scroll to the top. The notices stay out of
the job's messages and result.

Concurrency is bounded by:

```toml
[behavior]
background_max_concurrent = 4
background_max_depth = 2
background_max_total = 32
background_default_provider = ""
background_default_model = ""
background_token_budget = 0
```

`background_token_budget` is a per-job input+output boundary checked after completed provider/tool iterations. Zero disables it.

## Isolation and Permissions

Read-only jobs inspect the foreground project root. Write-capable jobs require a git repository and create:

```text
~/.packetcode/worktrees/<repo-key>/<job-id>
branch: packetcode-job-<job-id>
base: current HEAD
```

Uncommitted foreground changes are not copied. If worktree creation fails, the job fails closed instead of editing the foreground checkout. Remote write jobs follow the same rule: they create a Git worktree under the remote user's PacketCode state directory and never fall back to the registered checkout.

The active foreground permission profile is snapshotted when a job starts. `/spawn --write` can request file/command approval through the parent UI; read-only jobs reject mutations. Remote jobs also apply the registered computer's write/shell policy as a restrictive overlay—computer `allow` never broadens the global policy, while `ask`, `deny`, and explicit approval remain floors. Completed worktrees are preserved for inspection and are never merged or deleted automatically.

A remote foreground session defaults new jobs to its active Packet Computer. A local session can select one with `--computer <name>`. The resolved `ComputerID`, endpoint/root identity, and working directory are frozen into the job before it is queued. Nested jobs inherit that binding and cannot pivot to another computer. Each active remote job opens and owns a separate SSH/SFTP connection, so a long command does not serialize workflow siblings.

### After a local write job

Use `/worktree list` to identify a managed checkout. Preview the job ID
with `/worktree apply <id>` for unstaged changes, `/worktree merge <id>`
for a committed fast-forward or `/worktree cleanup <id>` for removal.
Confirmation requires the same command with `--yes` and a matching preview.
See [worktree limits](manual.md#manage-local-worktrees).

Shell jobs are independent of the agent queue. A foreground local shell
runs in the current checkout, has no model or job worktree, and stops when
the user changes sessions or exits. Use `/shell` for its status and output.

## Agent View

Open with `/agents` or Left Arrow from an empty idle prompt. The full-screen workspace groups jobs into Needs Input, Working, Completed, Failed, and Cancelled sections. Press `n`, type in its bottom prompt, and press Enter to spawn a new task.

Every job has an independent bounded `todo_write` plan. Agent View shows the
completed/total count and current item, and the plan is persisted as job
evidence rather than shared with the foreground or another worker.

| Key | Action |
| --- | --- |
| `Up` / `Down`, `j` / `k` | Move selection. |
| `p` | Peek. |
| `Enter` / `o` | Open transcript. |
| `f` | Follow a running job's redacted output. |
| `c` | Request cancellation. The job shows `cancelling` until the worker finishes. |
| `i` | Inject a completed handoff. |
| `x` | Ignore a completed handoff. |
| `Esc` | Clear a draft or return to chat. |

### Follow a running job

Select a running job and press `f`. The panel opens at the latest output.
Scroll up or press `/` to search. Press `G` to return to the newest output.
Press `q` or `Esc` to return to the list without stopping the job. During
search, `Esc` first leaves search. To switch jobs, select another row and
press `f` again.

The live view shows assistant replies as they arrive and the names of tools
the agent calls. It omits reasoning, prompts, tool arguments and results,
answers to questions and raw errors. PacketCode masks configured credentials
and common credential fields. It holds possible credential fragments across
updates. Redaction cannot recognize every transformation of a secret.

The panel retains up to 24 messages and 16 KiB of message content. It marks
omitted history and clips a long reply at the limit. When the job ends, the
header shows its outcome and the panel keeps the redacted view. Close the
panel and press `Enter` to inspect the regular transcript, which can include
sensitive tool output. Following creates no extra saved transcript and sends
no messages to the foreground model.

## Results and Persistence

Jobs persist snapshots under `~/.packetcode/jobs/`. Queued, running, and terminal transitions are written immediately; high-frequency activity updates are coalesced and flushed at shutdown. Jobs left active by an unclean prior exit recover as terminal evidence; execution is never resumed. A job that was **running** recovers as `abandoned` with cause `app-exit`, because nothing witnessed how it ended; a job that was only **queued** recovers as `cancelled`, because it provably never started. Abandoned is a distinct terminal state precisely so a loss is never reported as a cancellation somebody chose. packetcode does not resume jobs across a restart (ruled 2026-08-14) — that is a scope boundary, not a missing feature. For SSH jobs, PacketCode cannot guarantee that a detached remote descendant stopped when the connection disappeared.

Recovered jobs carry a durable `Recovered` flag and can be explicitly re-run
with `/jobs resubmit <id>`. This starts a new job from the saved prompt and
links both records through `ResubmitOf` / `ResubmittedAs`; the original keeps
its reconciliation state and evidence. Resubmit is allowed once per job,
rejects jobs that ended normally, and refuses prompts larger than
`jobs.MaxResubmitPromptBytes` (32 KiB) rather than truncating them. There is no
reconnect-and-continue path: durable execution after the originating app closes
belongs to PacketAgent. See [the implementation history](packet-computers-loop.md).

Recovery applies to eligible terminal records marked `Recovered`, including
jobs cancelled before starting. `/jobs resubmit` lists complete IDs and exact
commands; inspect `/jobs <id>` first. Empty or oversized saved prompts are
omitted from that list, but their records remain available for inspection.
The original keeps its reconciliation state and evidence.

The manager reserves a job ID during resubmission, so concurrent requests
cannot create duplicate successors. Validation or initial-storage failure
releases the reservation for a later manual attempt. Initial job records must
be durable before execution starts; failed later snapshots remain pending for
retry and unresolved writes are reported at shutdown. See
`internal/jobs/resubmit_recovery_test.go`, `persistence_failure_test.go`, and
`internal/app/recovery_guidance_test.go` for the regression contract.

Agent View marks completed results seen and lets the user inject or
ignore them. A synchronous `spawn_agent` wait consumes its result.
For asynchronous jobs, `collect_agent_results` reserves available reports
until the parent saves its reply. Cancellation or a failed save releases
them for another authorized collection. A timeout consumes only reports
in the saved reply, including any reports of failed jobs.

Each result includes a bounded artifact manifest derived from tool activity:

- changed files and worktree metadata;
- command/test summaries;
- searches and code-intelligence operations;
- spawned child jobs;
- bounded previews and errors.

Full logs, diffs, and files remain in the job transcript/worktree rather than being copied into foreground context.

## Workflows

`/workflows` runs a Go-native orchestration layer over the same jobs manager. Current step modes are `single` and `parallel`; phases and steps run in declaration order, while a parallel step fans out one child per item and joins the results.

```text
/workflows
/workflows list
/workflows validate focused-review
/workflows run review
/workflows run --computer production review
/workflows run review target="the staged diff"
/workflows confirm <run-id> <stage-number>
/workflows recover <run-id> <code>
/workflows stop <run-id>
/workflows stop all
```

The [built-in review](workflows.md#built-in-review) prepares one filtered
patch for four read-only reviewers. A fifth job receives the coverage
note and up to 7 KiB of each filtered final answer. A longer reply keeps
its beginning and end with an explicit gap. Earlier messages, tool results
and reasoning stay in the reviewer's transcript. A remote review inspects
the checkout without a diff.

Local definitions load in precedence order: built-in, user (`~/.packetcode/workflows/*.toml`), then project (`.packetcode/workflows/*.toml`). A project file with the same name wins. Remote sessions expose built-ins plus local user definitions; remote project workflow discovery is deferred until it can be asynchronous rather than freezing the TUI on SFTP. Malformed higher-precedence files report an error instead of silently falling back.

Write-enabled workflow agents keep the jobs manager's isolation contract: each
gets a separate worktree. Later steps see bound summaries, not another job's
unmerged files. Put one cohesive mutation in one write step; workflow-scoped
shared workspaces are deferred.

Example:

```toml
schema_version = 1
name = "focused-review"

[inputs]
target = "the current working tree"

[[phases]]
name = "analysis"

[[phases.steps]]
name = "review"
mode = "parallel"
bind = "review"
fan_out = ["correctness", "security", "performance"]
prompt = "Review {{.inputs.target}} for {{.item}}. Return concrete findings."

[[phases]]
name = "synthesis"

[[phases.steps]]
name = "synthesize"
mode = "single"
prompt = "Synthesize these findings:\n\n{{.steps.review}}"
```

Optional step fields are `provider`, `model`, `system_prompt`, and `allow_write`. Workflows without stages support `continue_on_error = true` on phases. Runs have a default 16-agent guard plus the global job limits. `workflow_token_budget` prevents later steps from starting after completed child usage reaches the configured boundary. A fan-out already running may finish above it.

Version 1 workflows may attach a read-only `[phases.steps.verify]` agent and a
hard `[phases.steps.retry]` cap. Missing or malformed structured verdicts fail
closed, and every work/verifier attempt consumes the same agent and token
budgets. Steps without verifiers remain unverified. See
[Workflows](workflows.md) for the complete schema.

Cancellation is cascading and race-safe: registered children are cancelled, sibling fan-out jobs are stopped after a failure, and terminal results are drained with bounded waits.

Version 1 workflows can group phases into explicit `[[stages]]` with a
unique `name` and a list such as `phases = ["analysis", "synthesis"]`.
List every phase exactly once in declaration order. For these pipelines,
`/workflows run` previews the work and `/workflows confirm <run-id> <stage-number>`
authorizes one stage. If a step fails, use `/workflows recover` only with
the code offered for that attempt. See [Workflows](workflows.md) for
verification, retry limits and recovery without repeating completed writes.

## Clarification questions

Foreground agents and interactive jobs, including read-only jobs, can use
`ask_user`. Pending questions appear separately from tool approvals. Press
`a` in Agent View or list the questions with `/answer`. Reply with the
displayed ID, for example `/answer q1 --choice 1` or `/answer q1 Use Go`.
The requesting agent receives the reply as a tool result. Its transcript,
provider and configured post-tool hooks can see the answer. Keep secrets
out of replies.

Each unanswered question holds a worker slot for at most five minutes.
`/answer q1 --skip` ends the requesting turn or job immediately. Cancellation
also releases the wait. Headless runs have no interactive question tool.

## Loops

`/loop [interval] <prompt|/command>` repeats normal foreground work:

- `/loop 10m /cost` runs immediately, then every ten minutes.
- `/loop Continue reviewing until complete` runs self-paced.
- `/loop list` shows active loops.
- `/loop stop <id|all>` stops future iterations and removes its queued work.

Self-paced loops ask the model for a versioned `packetcode-loop-decision`
block, retain `LOOP_DONE` for compatibility, and stop after 25 iterations
regardless. Interval ticks skip while foreground work is active or its queue
is paused. Failures pause pending prompts for explicit `/queue resume`; Ctrl+C
stops self-paced continuation. Loop ownership is assigned only when the agent
turn begins, after any compaction, so discarded work cannot restart on a later
ordinary prompt.
Loop bodies can spawn agents or invoke workflows.

## Current Limits

- Active jobs do not resume after packetcode restarts. This one is a permanent
  boundary rather than a limit awaiting work: durable execution after the app
  closes belongs to PacketAgent (ruled 2026-08-14). Recovered jobs are reported
  as abandoned if they had started, or cancelled if still queued, and eligible
  saved prompts can be explicitly resubmitted as new runs.
- Concurrent processes use a per-job OS lock through the terminal write.
  Another manager skips live jobs and leaves unverifiable owners alone.
  Keep `.job.<id>.lock` alongside the corresponding JSON record. Close older
  versions before upgrading because legacy jobs have no ownership evidence.
  Locked resubmission links each original to at most one successor and
  rechecks the selected workspace. A result injection holds the job lock
  while the receiving session records the result. The transcript and job
  status use separate files. After a crash during injection, inspect the
  receiving transcript before retrying.
- SSH cancellation allows time for [remote process group verification](feature-packet-computers.md).
  Detached descendants, unsupported hosts and transport loss still require
  inspection. Job status alone cannot prove that all side effects stopped.
- [Live output](#follow-a-running-job) stays in Agent View.
- Managed local transfers require explicit `/worktree` confirmation. Use Git directly for remote checkouts or conflicts.
