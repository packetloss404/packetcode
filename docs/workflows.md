# Workflows

Packetcode workflows are versioned TOML specifications that orchestrate
ordinary background jobs. Phases and steps run in declaration order; a
`parallel` step fans out over its `fan_out` values. A step may also declare an
independent, read-only verifier and a hard retry cap. Optional
[pipeline stages](#pipeline-stages) let you review and confirm groups of phases.

## Runnable examples

The [example library](../examples/workflows/) contains complete version 1
files. Copy only the template you intend to activate into your project's
`.packetcode/workflows/` directory. For example, from this repository's root
on macOS or Linux, run

```sh
mkdir -p .packetcode/workflows
cp -i examples/workflows/change-impact.toml .packetcode/workflows/
```

On Windows, create the same directory and copy the file in Explorer. You
can also put a file in `~/.packetcode/workflows/` for use across projects.
Validate it in PacketCode before running it.

```text
/workflows validate change-impact
/workflows run change-impact target="the configuration loader"
```

| Template | What runs | Before starting |
| --- | --- | --- |
| [change-impact](../examples/workflows/change-impact.toml) | Three readers trace callers, compatibility and tests. A fourth combines their findings into a plan. | Set `target`. The read-only run starts immediately. |
| [release-evidence](../examples/workflows/release-evidence.toml) | Three readers gather local evidence. A report and independent verifier check the conclusions. | Set `version`. Confirm each stage separately. One read-only recovery is available. A passing report can still advise holding the release. |
| [docs-candidate](../examples/workflows/docs-candidate.toml) | A reader finds a broken relative link. After approval one writer prepares a candidate. Two readers and their verifier inspect the same worktree. | Set `document` to a tracked file in a Git project. Review the first finding before confirming stage two. Inspect the resulting worktree before merging anything. |

The last two examples send evidence to the explicitly configured verifier
(`codex`, `gpt-6.3-astra`). Review that choice and substitute a provider
and model available to you in the copied file before running it. Validation
checks structure offline. It does not check account access or spend tokens.
Use `/workflows receipt <run-id>` to inspect the jobs and
`/workflows stop <run-id>` to stop before another stage.

## Commands

```text
/workflows
/workflows list
/workflows discover
/workflows receipt <run-id>
/workflows validate <name>
/workflows run [--computer <name>] <name> [key=value...]
/workflows confirm <run-id> <stage-number>
/workflows recover <run-id> <code>
/workflows <run-id>
/workflows stop <run-id>
/workflows stop all
```

`/workflow` is an alias. Validation parses the file, checks its schema and
templates, and reports verified versus unverified steps without starting any
agent or spending tokens.

In a remote foreground session, every work agent, retry, and verifier inherits
the active Packet Computer. From a local session, `--computer <name>` routes
the whole run to that registered SSH computer. Choose the target when you
start the run. Workflow TOML has no placement setting.

Packetcode binds the computer and project root before the first job or
pipeline preview. Each confirmation shows that target. If the registration
disappears or the computer ID, SSH endpoint, host key or root changes,
Packetcode stops before queuing the next job, including a retry or verifier.
This also applies to phases with `continue_on_error`. Check the registration
and start a new run to use the changed target.

Definitions are resolved in this order, highest precedence first:

1. `<project>/.packetcode/workflows/<name>.toml`
2. `~/.packetcode/workflows/<name>.toml`
3. Built-in workflows such as `review`

A malformed higher-precedence file fails loudly; Packetcode never falls back
to a lower-precedence definition with the same name.

## Discover a remote project's workflows

In an SSH foreground session, run `/workflows discover` to refresh a snapshot
of `.packetcode/workflows` through the current backend. Discovery runs
asynchronously with a ten-second timeout. It reads regular TOML files with
simple names and allows up to 32 files, 64 KiB per file and 512 KiB total.
Refreshing clears the previous snapshot even if discovery fails. Built-ins
and local user workflows stay available under their ordinary names.

Use `/workflows validate remote/check` to inspect the snapshot of `check.toml`
and `/workflows run remote/check` to start the approval process. Remote
definitions always require confirmation on the originating computer. Review
untrusted prompts, providers and write access before approving. A definition
without stages receives a single approval stage. Use unique phase names
and omit `continue_on_error`. A remote file named `review.toml` leaves
`/workflows run review` unchanged. Refresh explicitly to pick up edits.

## Reading a candidate worktree

Each write-enabled step works in its own isolated Git worktree. Later steps
receive summaries by default. Set `read_worktree_of` on a read-only step to
inspect the files from one earlier writer in this run.

```toml
[[phases.steps]]
name = "edit"
bind = "candidate"
allow_write = true
prompt = "Correct the broken README link."

[[phases.steps]]
name = "inspect"
read_worktree_of = "candidate"
mode = "parallel"
fan_out = ["target exists", "link text matches"]
prompt = "Inspect the README change for {{.item}} and cite evidence."
```

The source must be a unique earlier single writer's binding (its name if
`bind` is omitted). Readers, their verifier and nested read-only
agents all see that writer's worktree. The manager resolves a successful job within this run. Paths, other runs,
parallel writers and writable readers are ineligible. If the worktree is
missing or a writer failed, inspection stops. A reader cannot be resubmitted
after restart against the project checkout. Nothing merges the candidate
or grants extra permissions. Use `/workflows receipt <run-id>` to inspect job
results and any outstanding cancellation.

## Built-in review

The bundled `review` runs four read-only jobs and one synthesis job.
For a local Git checkout, choose which changes to send to the reviewers.

| Command | Changes under the project root |
| --- | --- |
| `/workflows run review` or `/workflows run review target=tracked` | Staged and unstaged changes, labelled separately |
| `/workflows run review target=staged` | Only changes in the index |
| `/workflows run review target=unstaged` | Only changes since staging |

`target="the staged diff"` and `target="the unstaged diff"` also work.
Each reviewer receives the same filtered patch. Preparation tries up to
64 entries and includes up to 28 KiB of complete patches. The chat,
reviewers and synthesis job get counts of protected, binary, unavailable
and over-limit entries. When nothing qualifies, no jobs start. Press
Esc during preparation to cancel. To include new, non-ignored files,
use `/review --include-untracked`.

For a subject such as `target="the test suite"`, reviewers can inspect files
directly. A remote run defaults to file inspection and states that Git
changes are unavailable. An explicit remote diff request stops before
launch. Packetcode never sends the local checkout's patch to that run.

The synthesis job combines up to 7 KiB from each reviewer's filtered final
answer. It receives each specialist's name and job ID. If a reply exceeds
the limit, packetcode keeps the beginning and end and marks the gap. The
chat lists the affected job IDs. Use `/jobs <id>` to read a complete reply.

A project or user definition named `review` keeps its own prompts and
inputs. Ordinary TOML step bindings still use short job summaries.
The [`/review` shortcut](manual.md#inspect-and-review-local-changes)
always uses the bundled reviewers and prints a single summary.

## Version 1 schema

Every TOML file must declare `schema_version = 1`. Missing versions, newer
versions, unknown fields, invalid templates, negative retry caps, and
unsupported verdict contracts are refused before execution.

```toml
schema_version = 1
name = "verified-review"

[inputs]
target = "the current working tree"

[[phases]]
name = "analysis"

[[phases.steps]]
name = "review"
mode = "parallel"
bind = "review"
fan_out = ["correctness", "security", "test gaps"]
prompt = "Review {{.inputs.target}} for {{.item}}. Return concrete evidence."

[[phases]]
name = "synthesis"

[[phases.steps]]
name = "synthesize"
mode = "single"
prompt = "Deduplicate and prioritize these findings:\n\n{{.steps.review}}"

[phases.steps.verify]
prompt = "Check attempt {{.attempt}} against the requested review. Candidate:\n{{.result}}"
provider = "codex"
model = "gpt-6.3-astra"
pass_contract = "packetcode-workflow-verdict-v1"

[phases.steps.retry]
max = 2
```

Step fields `provider`, `model`, and `system_prompt` override the work agent;
`allow_write = true` opts that work into the normal write-agent policy and
worktree behavior. A phase outside a pipeline may set `continue_on_error = true`.

If a parallel job fails, Packetcode cancels the other jobs still running in
that step. The step and run report the job that triggered cancellation and
its error. The job list stays in `fan_out` order.

After a stop request, failure or timeout, the workflow waits up to five
seconds in total for all its jobs, including nested agents, to finish.
If any exit is unconfirmed, the run ends and lists those job IDs.
No retry or later step starts, even
with `continue_on_error`. Those jobs may still be running. Check `/agents`
for their latest state before starting replacement work.

Templates may reference:

| Value | Meaning |
| --- | --- |
| `{{.inputs.<name>}}` | A declared input or `/workflows run` override. |
| `{{.steps.<bind>}}` | Final work summaries from an earlier bound step. |
| `{{.item}}` | Current `fan_out` value in a parallel work step. |
| `{{.result}}` | Completed work summary in a verifier prompt. |
| `{{.attempt}}` | One-based attempt number in a verifier prompt. |

## Pipeline stages

Add `[[stages]]` to a version 1 workflow to require approval before each
group of phases. Without stages, `/workflows run` starts immediately as before.
This example lets you review the findings before starting the writer.

```toml
schema_version = 1
name = "checked-edit"

[[stages]]
name = "inspect"
phases = ["analysis", "selection"]

[[stages]]
name = "edit"
phases = ["implementation"]

[[phases]]
name = "analysis"
[[phases.steps]]
name = "review"
prompt = "Find broken cross-references in the README."

[[phases]]
name = "selection"
[[phases.steps]]
name = "plan"
prompt = "Identify the smallest correction supported by these findings. {{.steps.review}}"

[[phases]]
name = "implementation"
[[phases.steps]]
name = "patch"
allow_write = true
prompt = "Correct the documented cross-reference only. {{.steps.plan}}"
```

Stage names must be unique and each stage must list at least one phase.
Give phases unique names and list every phase exactly once, in declaration
order. Pipelines reject `continue_on_error = true`. A failure blocks later
work until recovery succeeds or the run ends.

1. Use `/workflows validate checked-edit` to check the definition offline.
2. Use `/workflows run checked-edit` to preview the target, inputs, prompt
   templates, providers, fan-out, write access, verifiers and retry caps.
   Defaults resolve through the jobs manager. No job starts yet. Edits to
   the TOML file affect future runs only.
3. Enter `/workflows confirm <run-id> 1` in the originating chat to authorize
   both read-only phases. Tool permissions still apply. Open
   `/workflows <run-id>` to inspect jobs and press Esc to return to chat.
4. Review the results, then enter `/workflows confirm <run-id> 2` to start
   the isolated write job or `/workflows stop <run-id>` to cancel. Use
   `/workflows list` to see outstanding decisions.

Each confirmation expires after five minutes and works once. A timeout
fails the run. A cancellation stops pending decisions and requests a stop
for active children. A stopped run cannot be continued. The stage position
and confirmations exist only in the running app. After exit, saved jobs
remain available for inspection and a fresh run starts at stage one.

### Recovering a pipeline step

When a verified step has retries left, Packetcode can offer
`/workflows recover <run-id> <code>` with the failure reason, proposed
action and next attempt number. Use the displayed single-use code within
five minutes. Each recovery consumes one retry and stays within the same
agent and token budgets.

| Outcome | Available action |
| --- | --- |
| A read-only job fails with a known result, or its verifier rejects the work | Retry that read-only step, including its fan-out, then verify again. |
| A verifier fails or returns an invalid verdict | Run only the verifier against the original evidence and any eligible isolated worktree. |
| A writer fails, a verifier explicitly rejects a write, a job is cancelled or lost, or the retry cap is exhausted | The run stops. Inspect the jobs before deciding what to do next. |

Recovery never repeats a write job or advances without a required passing
verdict. A partially spawned fan-out stops. Successful earlier steps retain
their job IDs, usage and bound summaries.

## Verification contract

A verifier must explicitly declare `prompt`, `provider`, `model`, and
`pass_contract`. Verifiers are always read-only even when the work agent may
write. Packetcode appends the completed work and an exact response contract to
the verifier prompt.

The supported contract is `packetcode-workflow-verdict-v1`:

```text
<packetcode-workflow-verdict>{"version":1,"verdict":"pass","reason":"tests and checks are green"}</packetcode-workflow-verdict>
```

The response contains exactly one verdict block and it must be the final block;
`verdict` is exactly `pass` or `fail`. Missing tags, malformed JSON, unknown
fields, unknown versions, unknown verdicts, verifier job failures, and
cancelled verifiers all fail closed. A step without a `[verify]` block remains
**unverified** in Workflow View; successful work is never relabeled as passed.

The verifier receives a bounded evidence bundle containing each work job's
summary plus captured artifact summaries/previews such as diffs and test
commands. Because `verify.provider` may name a different service than the work
agent, configuring it explicitly authorizes sending that evidence to the
verifier provider.

## Retry and budget behavior

`retry.max` limits additional attempts after the initial one. Zero or an
absent `[retry]` block means no retries. A failed verifier's reason
is appended to the next work prompt. The cap cannot be extended by model
output or nested work.

Work agents, verifiers and every job they spawn share the per-run 16-agent
limit and the configured workflow token budget. The global job limits
still apply. Each provider receipt counts once, whether the parent waits
for a result or collects it later. Packetcode checks the budget before
starting a nested job, another attempt or a verifier. Jobs already running
may finish over the boundary.

With `spawn_agent` and `wait = false`, the parent can continue working.
The workflow waits for its descendants before advancing to verification
or the next step. This wait leaves their results available for collection.

In workflows without stages, operational work failures fail the step
immediately and verification failures can trigger automatic retries.
Pipelines use the [explicit recovery rules](#recovering-a-pipeline-step) above.

Outside a pipeline, each write-capable retry is a new ordinary write job with its own Git
worktree. It re-attempts the task with verifier feedback; Packetcode does not
merge attempt worktrees together, apply the winning worktree automatically, or
clean up discarded attempts.

## Live inspection and cancellation

Bare `/workflows` opens Workflow View. Step rows display `unverified`,
`pending`, `passed`, or `failed`; retried work and verifier jobs are labeled by
attempt. Selecting any job opens its ordinary background transcript. Cancelling
a run cancels every registered work and verifier child, then drains their
terminal state through the same bounded jobs manager.
