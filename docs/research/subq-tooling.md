# Tool designs for SubQ Savant in PacketCode

Research and design review, December 17, 2026. PacketCode already supports
direct `subq-savant-1.4` through Chat Completions. SubQ documents a shared 4M-token
window for input, reasoning, and output. The proposals here build on that
adapter and PacketCode's existing tools. [Provider research](subq-provider.md) ·
[SubQ Chat Completions](https://docs.subq.ai/endpoints/chat-completions-api/)

## Evidence Preview

Build a reviewable selection of source excerpts for one Savant task. The user
sees the exact ranges, their selection reasons, omissions, and estimated input
size. Savant gets short IDs it can cite and can use the existing tools to
investigate beyond the initial selection. Aider already ranks repository symbols
and Repomix already packs repository contents. PacketCode can connect source
selection to the actual bytes sent in an agent turn. [Aider repo map](https://aider.chat/docs/repomap.html) ·
[Repomix configuration](https://repomix.com/guide/configuration)

### First demo

> Where does PacketCode reject a Savant stream missing `[DONE]`, what happens
> to pending tool calls and usage, and which tests cover that?

The proposed `/evidence preview` would select excerpts from the stream parser,
agent turn handling, and relevant tests. The proposed
`/evidence ask <preview-id> <question>` would attach the reviewed excerpts for
one user turn and its tool continuations. The answer could link to the parser's
terminal check, the agent's usage handling, and the interrupted-stream test.
[Savant stream parser](../../internal/provider/openaicompat/savant_stream.go) ·
[Agent turn handling](../../internal/agent/agent.go) ·
[Savant agent fixtures](../../internal/agent/subq_remediation_test.go)

### First implementation

1. Build the preview locally. Start from explicit file or directory scope and
   rank bounded ranges using path matches, task terms, symbol references, and
   nearby tests. Show when search or the evidence budget cut off results.
2. Record a root-relative path, line range, content digest, and short ID per
   excerpt. Bind the preview to the workspace, session, and provider. Recheck
   scope, read policy, and file content before sending. Ask for a fresh preview
   after drift. Use the existing workspace checks, redaction, and request
   estimate. Keep source excerpts as data and use `/instructions` for reviewed
   project guidance.
3. Attach the reviewed bytes through transient turn content. Record which
   excerpts actually entered the model-facing request so the citation check can
   distinguish a present source from an omitted, unknown, or stale one. An
   excerpt can resolve correctly even when the claim needs additional support.
4. Test exact outbound bytes using the existing loopback fixtures. Include
   denied reads, ignored paths, edits or deletions after preview, projection
   truncation, compaction, and provider changes.

[Repository map](../../internal/tools/repo_map.go) ·
[Code intelligence](../code-intelligence.md) ·
[Transient turn content](../../internal/agent/turn_content.go) ·
[Model-facing projection](../../internal/session/projection.go) ·
[Project instructions](../manual.md)

### Ideas to build on it

| Tool | Scope |
| --- | --- |
| Change impact | From a diff, identify changed declarations, likely callers, related tests, and docs. Label language-server references and lexical matches separately. |
| Search and log drill-down | Report when code search hits its cap. Parse existing `go test -json` output into build failures, failed tests, and links to bounded log ranges. [Go test event format](https://pkg.go.dev/cmd/test2json#hdr-Output_Format) |
| Source-backed agent review | Run read-only scouts on the same revision. Have them return claims with source ranges. Let the parent open retained artifacts and display conflicting or stale claims. [Agent result collection](../../internal/tools/collect_agent_results.go) |
| Whole-repo snapshot | Try an explicit, versioned source snapshot for deep cross-package work and for [Repository Review](#repository-review). Measure real cache hits and check whether source changes leave superseded evidence in the prompt. [SubQ Chat Completions](https://docs.subq.ai/endpoints/chat-completions-api/) |

### Benchmark and decision

Compare the current PacketCode tool loop, Evidence Preview with bounded
follow-up reads, and a full scoped snapshot. Hold the Savant version, effort,
permissions, and follow-up budget fixed. Use ordinary cross-package tasks with
known facts and relationships, including tests with plausible outdated source.
Score required facts and claim support, then measure discovery calls, time to
first visible answer, total time, and cost per correct answer. Report usage
receipt coverage and keep missing usage unknown. Repeat cold and warm trials
separately. Conduct source-order tests independently of the warm trials so a
changed prefix does not confound cache observations. [PacketCode benchmarks](../benchmarks/README.md) ·
[LongBench v2](https://longbench2.github.io/) ·
[Lost in the Middle](https://aclanthology.org/2024.tacl-1.9/)

Start with Evidence Preview. Advance it if it preserves required cross-file
facts and materially reduces discovery calls or unsupported claims. Advance the
whole-repo snapshot if it consistently recovers critical facts after bounded
follow-up reads and meets the latency and cost budget. The session cache key
improves the likelihood of a hit. Use reported `cached_tokens` to measure it.
[SubQ Chat Completions](https://docs.subq.ai/endpoints/chat-completions-api/)

### Verification so far

Focused offline checks passed for interleaved Savant tool replay, context
admission, immutable projections, repo maps, output paging, and structured
workflow verdicts. The provider, OpenAI-compatible transport, and cost suites
passed, as did targeted session context and compaction tests. Four rewind and
checkpoint tests failed with Windows file-operation errors on both attempts.
The preview and snapshot designs have no implementation measurements yet.
Live Savant quality, latency, cost, and cache behavior remain unmeasured.
[Existing offline checks](../testing.md#subq-savant-remediation)

## Patch Trial

Run the same focused test on a pinned baseline and a proposed fix. Let Savant
suggest the test and explain the result. PacketCode records what actually ran
on each revision. The existing `/plan verify` records a shell check's exit
status, and workflow verification accepts a structured verdict from a verifier
agent. Patch Trial would add a deterministic comparison based on named test
events from both runs. SWE-bench uses the related distinction between tests
that must improve and tests that must continue to pass.
[Plan checks](../../internal/app/plan_check.go) ·
[Workflow verification](../workflows.md) ·
[SWE-bench grading](https://github.com/SWE-bench/SWE-bench/blob/main/swebench/harness/grading.py)

### First demo

Consider a model picker that loses its selection when the list is reordered.
A focused test checks that the same model stays selected, and a guard test checks
that filtering still works. The user picks two revisions and previews the exact
checks. An example interaction with proposed commands and test names is below.

```text
/trial preview --base <commit> --candidate <commit> --test ./internal/app::TestPickerSelectionSurvivesReorder --guard ./internal/app::TestPickerFiltering
/trial run <preview-id>

Trial result
TestPickerSelectionSurvivesReorder  fail -> pass
TestPickerFiltering                pass -> pass
```

A mistyped test name would produce `Inconclusive · selected test did not run`.
Showing the same targeted check on both sides helps the user decide whether the
candidate addressed the observed behavior. A later version could compare two
competing patches against the same checks and show ties, leaving application to
the existing confirmed worktree flow. [Worktree controls](../feature-background-agents.md)

### First implementation

1. Start with local Git, two committed revisions, and one Go package. The preview
   resolves commit IDs and freezes the named test, optional guard, their source
   and declared fixture digests, exact arguments, toolchain, and execution
   settings. Require the same selected test inputs on both sides. A later version
   could apply a reviewed test overlay verbatim to each revision.
2. After confirmation, materialize two detached checkouts at the resolved
   commits and run the tests through PacketCode's command approval, execution
   policy, timeout, and cancellation facilities. Existing job worktrees resolve
   current `HEAD`, so this path needs pinned revision support. Run the check
   from the runner and retain sanitized excerpts through the existing artifact
   path. [Worktree creation](../../internal/jobs/worktree.go) ·
   [Command execution](../../internal/tools/execute_command.go)
3. Use `go test -json -count=1` with an exact test selector. Parse the runner's
   structured stream before display truncation. Require matching package and
   named test events with a terminal outcome on each side. Record exit status,
   test outcomes, elapsed time, and bounded output with the commit IDs. Go 1.26
   supports named outcomes and build failures. If the user specifies an expected
   baseline failure phrase, check the raw test output for it before display
   redaction. [Go test flags](https://pkg.go.dev/cmd/go#hdr-Testing_flags) ·
   [Go test events](https://pkg.go.dev/cmd/test2json#hdr-Output_Format)
4. Show both observed outcomes. A skipped or missing test, build failure,
   interruption, incomplete test stream, or changed test inputs makes the run
   inconclusive. Present `fail → pass` as an observed transition. Require each
   configured guard to pass on both revisions for a positive trial result, and
   show its actual outcomes alongside the target test.

### Offline observation and evaluation

On Go 1.26.2, the following two commands both exited zero and emitted a package
pass. The first had zero named test passes and explicitly warned that no tests
ran. The second emitted a pass for the requested test and its subtests.

```powershell
go test -json -count=1 -run '^TestPacketCodeExperimentIntentionalNoMatch$' ./internal/workflow
go test -json -count=1 -run '^TestParseVerdict_FailClosedContract$' ./internal/workflow
```

Compare the trial with ordinary post-edit checks and a manual before-and-after
test on fixes with cheap, deterministic tests. Include no matching test, a skip,
a build error, a weakened test, and a genuinely passing fix with a failing guard.
Measure false greens and time to trustworthy verification. The first release
should catch every planted false green in these fixtures. Two checkouts and two
test runs add overhead. Reconsider the tool if comparable manual checks catch
the same errors at similar effort, or if clean committed revisions exclude most
of the pilot tasks. [Aider post-edit testing](https://aider.chat/docs/usage/lint-test.html)

## Repository Review

Review a pinned repository revision and show which parts were assessed, what
the reviewers found, and what remains open. A maintainer could run an initial
review before a release and then refresh affected checks at later revisions.
The full source snapshot remains a useful input option when it fits and helps
Savant discover relationships across packages. Coverage comes from the review
plan and completed checks. The context window governs how much a single request
can carry. [SubQ Chat Completions](https://docs.subq.ai/endpoints/chat-completions-api/)

PacketCode's current `/review` examines a bounded patch with four read-only
reviewers and synthesis. Claude Code's hosted review also uses specialists to
review pull requests in repository context. The opportunity here is a durable
review of existing code across a defined repository scope, with concrete checks
at boundaries between components and results comparable across revisions.
[PacketCode review](../manual.md#inspect-and-review-local-changes) ·
[Claude Code Review](https://support.claude.com/en/articles/14233555-set-up-code-review-for-claude-code)

### First demo

> At this revision, trace how cancellation reaches a terminal state through
> interactive chat, headless `run`, ACP, and background jobs. For each entry
> point, show the implementation path and tests that cover an interrupted turn.
> Flag gaps where the terminal state or cleanup responsibility is unclear.

A proposed `/repo-review plan --ref HEAD --profile cancellation` would show the
resolved revision, the four entry points, shared lifecycle code to inspect, scope
exclusions, and the review budget. Cross the four entry points with three
scenarios to start with twelve checks. Review cancellation before the first
event, during active work, and when completion and cancellation race. Each check
traces entry point, shared runner, and terminal outcome. Compare behavior across
surfaces while allowing their messages and exit codes to differ.
`/repo-review run <plan-id>` would dispatch read-only jobs, and Savant would
explore disagreements across packages. These are proposed commands and demo
checks. [Interactive turn handling](../../internal/app/app_turns.go) ·
[Headless command](../../cmd/packetcode/run_command.go) ·
[ACP server](../../internal/acp/server.go) ·
[Background jobs](../feature-background-agents.md)

### Review plan, coverage, and refresh

1. **Inventory a committed revision.** Resolve its commit and tree locally and
   enumerate tracked paths and blob IDs. Preview source scope before sending it
   to the provider. Report user exclusions and files outside policy separately,
   including protected paths, generated or binary assets, symlinks, and
   submodules. Mark limits and failures explicitly. PacketCode's tree at
   `7c47775` contains 827 tracked paths. The count is an inventory observation.
   [Git tree inventory](https://git-scm.com/docs/git-ls-tree)
2. **Plan review units before dispatch.** For broader review, divide eligible
   source into deterministic component units such as CLI, providers, session
   persistence, jobs, and docs. Add a separate checklist for cross-component
   behaviors such as cancellation, saved-state compatibility, and agreement
   between defaults and the manual. Each unit names a check, the source to
   inspect, and its completion criteria. Give jobs a verified commit view, such
   as a reader over eligible tracked blobs. Existing read-only jobs use live
   workspace files. Reuse their scheduling, policy, and cancellation mechanics.
   [Workflow engine](../../internal/workflow/engine.go) ·
   [Read-only jobs](../feature-background-agents.md)
3. **Count accepted checks.** Persist one outcome per planned unit, with the
   revision, check version, inspected source ranges, and finding or reason.
   Record ranges that actually reached the reviewer and treat incomplete reads
   as partial. Show assessed, partial, blocked, and pending counts against the
   planned denominator. Report tracked paths and exclusions alongside the
   separate behavior matrix. Within an assessed row, show whether behavior
   matches, diverges, has an expected exception, or remains unresolved. Label
   its basis as source trace, existing test, or observed run. A finding needs a
   concrete trigger, user impact, and a file or test reference. Corroborate
   high-impact findings before ranking them.
4. **Resume a review or refresh it at a new commit.** Stop dispatch and cancel
   active workers when the review is cancelled. Keep saved outcomes. An explicit
   continuation on the same revision and checklist revalidates policy, imports any
   valid terminal result once, and starts fresh jobs for unfinished units. For a
   new commit, compare relevant blobs and dependencies, including shared helpers,
   and rerun impacted checks. Mark safe carry-forwards as such. Widen the rerun
   when impact is uncertain. Track findings by check and stable code anchors, and
   record resolution after the original assertion is checked again. This follows
   the distinction between existing and changed results used in architecture
   checks and SARIF comparisons. [Job persistence](../feature-background-agents.md#results-and-persistence) ·
   [ArchUnit rule baselines](https://www.archunit.org/userguide/html/000_Index.html#_freezing_arch_rules) ·
   [SARIF baseline states](https://docs.oasis-open.org/sarif/sarif/v2.1.0/sarif-v2.1.0.html)

### Fixes, features, and experiments

Use the review synthesis to recommend what to build or investigate. Savant can
look across specialist results for recurring friction, fixes shared by multiple
entry points, and combinations of existing capabilities that would help users.
Each recommendation should explain who benefits, what prompted it, the smallest
useful change or experiment, and how to tell whether it worked. Check the
current CLI, docs, and backlog for existing or planned work before recommending
a feature. Rank proposals by likely impact and effort, and surface assumptions
that could change the choice.

| Recommendation | Illustrative output from the cancellation review |
| --- | --- |
| Fix | If two paths can report conflicting terminal outcomes for the same cancelled operation, propose centralizing terminal-state handling. Name the affected paths and the focused regression test that would establish the fix. |
| Feature | Give the workflow view a cancellation timeline that shows which child jobs are still stopping and when the run has fully stopped. Prototype the display with the existing workflow state before expanding it to other interfaces. |
| Experiment | Replay cancellation at a few different event boundaries using a fake provider. Check whether the same scenario fixtures catch ordering regressions across interfaces with less duplicated test setup. |

Mark untested product ideas as hypotheses and give the maintainer a cheap way to
test them. An accepted recommendation can carry its source references, proposed
scope, and acceptance check into `/plan`. A proposed bug fix can use Patch Trial
to compare the baseline and candidate. [Plan before editing](../manual.md#plan-before-editing) ·
[Patch Trial](#patch-trial)

### Smallest useful release and evaluation

Start with the cancellation checklist at one local Git revision, a bounded
number of review jobs, and a saved report that can continue unfinished units.
For subsequent profiles, give Savant the component summaries and the source
needed to trace important cross-package paths. When the approved corpus fits,
compare that approach with the same review plan backed by a whole-source
snapshot. Use the same pinned model, approved scope, reasoning effort, and
review budget. Track accepted findings, required checks completed, unsupported
findings, reviewer time, and provider usage. Use whole-source input when it
improves useful findings or cuts review time within budget.

Seed ordinary lifecycle and documentation inconsistencies, including one in a
shared helper whose callers stay unchanged. Add an unrelated rename and one
explicitly truncated task. Compare the planned review with an ad hoc repository
review. Include `/review` on change commits and a fresh pass to check refresh
accuracy. Ask a maintainer to judge usefulness before showing which run found an
issue. Continue if the plan finds more actionable cross-component issues at
comparable human effort and keeps skipped checks visible. The
[first PacketCode pilot](#packetcode-repository-review-pilot) below exercises
this design manually.
[Microsoft empirical study of useful reviews](https://www.microsoft.com/en-us/research/publication/characteristics-of-useful-code-reviews-an-empirical-study-at-microsoft/)

## PacketCode Repository Review pilot

December 17, 2026. Three Codex subagents and a cross-surface verification pass
reviewed commit `7c47775070acbbaffc01959e77de428063eef698`. The inventory included
all 827 tracked paths. Review evidence comes from sampled dependency paths,
source traces, and named checks. The tests and additional probes used an
exported commit or verified matching source, with isolated state. A concurrent
commit, `abf6285`, landed after the snapshot. The top session, workflow, and
accounting findings concern paths unchanged by that commit. The two ACP paths
were checked again after it landed.

### Coverage observed

| Area | What the reviewers checked |
| --- | --- |
| Providers and state | SubQ discovery, efforts, shared-window admission, retry boundaries, stream termination and receipts. MiniMax reasoning replay, concurrent session and tally writes, config saves, compaction, rewind, and local discovery. The seven assigned directories contained 164 tracked paths. |
| Tools and orchestration | Workflow routing, verification, fail-fast and retries, job cancellation and result delivery, local and SSH teardown paths, bounded output, MCP discovery and shutdown, shell wrapping, and hook errors. Three failing behaviors reproduced with offline fake jobs or resolvers. Live SSH and Linux sandbox execution remain unverified. |
| User surfaces and release | Headless workspace binding and JSONL cancellation, ACP session load, rename, receipt projection and shutdown, TUI cancellation and picker ownership, abandoned job rendering, and a browser check of nested 404 navigation. Installer and publication rules were sampled. Native installer downloads and the full browser matrix were outside the checks. |
| Cross-surface checks | Fifteen selected tests passed against the pinned export. They cover TUI interruption and terminal rendering, JSONL cancellation, ACP cancellation and late approval, background cancellation and SubQ budgets, native adapter tool replay, incomplete streams, receipt persistence and usage validation. Eight additional package suites passed for compatibility, Git, instructions, permissions, handoff, skills, diagnostics and redaction. Early and simultaneous cancellation across every entry point remain open. |

Existing rewind checks failed in the managed Windows environment. A standalone
Go 1.26.2 probe reproduced the `os.Root.Rename` invalid-handle error on a scratch
file while `os.Rename` succeeded, and both hard-link calls were denied. Recheck
on a separate native Windows host before classifying this as a PacketCode defect.

### Fixes to prioritize

| Order | Finding and evidence | Smallest useful fix and check |
| --- | --- | --- |
| 1 | **Concurrent resumes silently lose chat messages.** Two managers opened the same session, both appends succeeded, and a fresh load contained one message. [Session manager](../../internal/session/session.go) | Give an active chat a single writer or reject stale saves under a per-session lock. Keep unsaved messages available for recovery. Test two independent runtimes writing the same chat. |
| 2 | **A workflow can change workspaces mid-run.** A two-step probe re-resolved the target between steps. The second job used the new workspace while the workflow still displayed the first. [Workflow dispatch](../../internal/workflow/engine.go) · [Workspace resolver](../../internal/jobs/workspace.go) | Freeze workspace identity at start and validate it before each later job. Check that a resolver change cannot redirect the second step. |
| 3 | **A canceled collection can lose a child handoff.** A child that finished after the collection returned canceled was marked consumed. The result stayed in job history but left the pending queue. [Collection tool](../../internal/tools/collect_agent_results.go) · [Job consumption](../../internal/jobs/manager.go) | Observe children under the caller context and acknowledge delivery only when the parent receives the result. Cancel the collector before releasing a child in the regression test. |
| 4 | **Concurrent cost trackers can erase receipts.** Two independently opened trackers saved different receipts successfully. A reload retained one. A separate probe also found that a stale full-config save could revert a newer SubQ effort setting. [Cost tally](../../internal/cost/tally.go) · [Config saves](../../internal/config/save.go) | Lock reload, mutation and publish around shared receipt writes, including reset. Use selected-field writes for device sign-in. Test both flows with two independently loaded writers. |
| 5 | **ACP loses a rename and omits receipt uncertainty.** A successful rename of an open session reverted on its next save. A separate probe stored estimated context and an unconfirmed request, but the ACP usage result carried neither qualifier. [ACP runtime](../../cmd/packetcode/acp.go) · [ACP usage fields](../../internal/acp/server.go) | Rename through the active session owner and include optional receipt and estimate qualifiers in ACP usage. Check rename, prompt and reload in sequence. Exercise measured zero and missing usage separately. |
| 6 | **Fail-fast can hide the original workflow error.** A three-child probe failed the middle job. The reported run error pointed to the earlier sibling that was subsequently canceled. [Workflow failure selection](../../internal/workflow/engine.go) | Preserve the result that triggered fail-fast independently of display order. Assert the triggering cause alongside sibling states. |

Static follow-ups include route-specific replay of stored reasoning across
provider changes and bounded pagination for stdio MCP catalogs. Both warrant
regression tests. The browser probe also reproduced the nested 404 skip link
leaving the current document. [Chat serializer](../../internal/provider/openaicompat/client.go) ·
[Stdio MCP client](../../internal/mcp/client.go) · [404 page](../../site/404.html)

### Best feature ideas from the run

1. **Workflow receipt in Agent View.** Show the frozen target, the first
   failure, which jobs are still draining, and which handoffs reached their
   parent. Let Savant explain that receipt when a workflow stops. Validate it
   against the target-switch, fail-fast, and late-child fixtures.
2. **Provider handoff preview.** Before switching an active chat, show the
   destination, estimated context, which history fields are eligible for replay,
   and whether tools are available. Derive the preview from the request
   serializer and verify it against the actual outgoing payload.
3. **Receipt reconciliation and resume health.** Show when a session is already
   being written, whether usage is measured or unconfirmed, and which saved
   receipts disagree with the cost tally. Start with read-only diagnostics and
   stable receipt IDs, then expose the same information in TUI, ACP and JSONL.

### Live SubQ dispatch

The authenticated model catalog returned HTTP 200 over HTTP/2 and listed
`subq-savant-1.4`. On the same network path, forcing HTTP/1 for that same catalog
request produced an HTTP/2 frame where Go expected an HTTP/1 response.
PacketCode's stock Savant adapter forces HTTP/1. A 793-file committed-source
request and a separate 14-file lifecycle request through that adapter both
ended with uncertain delivery and no usage receipt. Prioritize negotiating a
supported protocol with explicit coverage for ambiguous POST delivery and
duplicate-generation prevention. The protocol result describes the route used
in this pilot. [Native SubQ transport](../../internal/provider/subq/subq.go) ·
[SubQ Models API](https://docs.subq.ai/endpoints/models-api/)

A disposable build using HTTP/2 opened a stream for the 793-file review. The
prepared request contained about 2.32 million estimated input tokens. The
stream reached the 220-second deadline without visible review text or a final
usage receipt. The repository adapter was unchanged by these probes.

Two smaller live Savant 1.4 comparisons returned independent reviews and usage
receipts. The inputs contained committed PacketCode source and omitted the
Codex team's findings.

| Live run | Scope and result |
| --- | --- |
| Streaming through the HTTP/2 diagnostic build | 14 files covering TUI, headless CLI, ACP, jobs, workflows, and collection. First visible text at 132.0 seconds, complete at 137.9 seconds. 87,214 input tokens and 11,290 output tokens, including 10,524 reasoning tokens. |
| Non-streaming HTTP/2 control | Three job-collection source files or excerpts. Complete in 16.0 seconds. 5,916 input tokens and 1,211 output tokens, including 942 reasoning tokens. |

Both live reviews independently identified the canceled collection that can
consume a child result. The offline failing assertion corroborates that finding.
Savant also pointed out that `waitAll` can wait on an independently timed child
after cancellation. The code supports the concern when a child fails to reach
terminal state. A stuck-child run still needs a dedicated test. The other
candidate about temporarily pending results during active injection needs a
handoff contract check before it is treated as a defect.
[Workflow wait](../../internal/workflow/engine.go) ·
[Job collection](../../internal/jobs/spawner_adapter.go)

Savant proposed cancellation provenance in JSONL and incremental collection
results. Both fit the workflow receipt idea. Show results as children finish
and mark delivery only after the parent receives them. Distinguish timed-out
authorized jobs from IDs outside the caller's visible scope.

This pilot supports using bounded review jobs with a cross-component synthesis
pass. It validated ordinary Savant reasoning on a real PacketCode issue. The
793-file request did not yield a result for evaluating full-source quality.

## Savant component review at abf6285

December 17, 2026. The review used `subq-savant-1.4` for independent component
jobs on committed tree `81e6305cad95592b9e2c701cf0394d1724d6890e` at
`abf6285a70d6ac002689f0b723bafdc9f6abd199`. The dispatcher used the authorized
SubQ credential and the HTTP/2 transport verified in the pilot. The working
tree's local edits were outside the snapshot.

The inventory found 832 tracked paths. Each of the 802 eligible files had a
verified SHA-256 digest against the export and was assigned to one of 37
component jobs. Each initial job received at most 205 kB of labeled source,
with at most eight active requests. The 30 exclusions were 14 historical audit
files, four generated or lock files, and 12 assets or unsupported formats.

### Completed coverage

| Component | Eligible files in a completed reply | Completed jobs |
| --- | ---: | ---: |
| Agent, session, config, and cost | 82 | 4 |
| CLI and ACP | 47 | 5 |
| Documentation and behavior contracts | 61 | 5 |
| Jobs, workflows, and computers | 89 | 4 |
| MCP | 29 | 2 |
| Other providers and shared provider code | 87 | 8 |
| Release tooling, site, and fixtures | 50 | 4 |
| Savant and compatible transport | 17 | 1 |
| Terminal UI | 220 | 8 |
| Tools and workspace | 120 | 5 |
| **Total** | **802** | **46** |

Three initial jobs and one follow-up exhausted the 18,000-token output budget
with no visible review. Nine smaller follow-ups and four final provider slices
recovered those inputs. Coverage counts paths sent to a job with a complete
response. The reviewers' specific evidence and the local checks establish
individual findings.

Savant completed a cross-component synthesis and a supplement after the last
12 provider files returned. The supplement kept the same top-three fixes and
top-two features. The 50 component attempts and two synthesis requests had 52
usage receipts totaling 2,060,516 input tokens and 487,575 output tokens,
including 444,928 reasoning tokens. The receipts reported zero cached input.

### Checks reproduced on the pinned revision

The component jobs inspected source. Separate local test probes checked these
claims against the same extracted commit using only disposable state.

| Observation | Result |
| --- | --- |
| A failed prompt append changes the live session | The first append returned a disk error. Retrying after restoring write access saved two copies of the same prompt. [Session save](../../internal/session/session.go) |
| A failed cost reset changes the displayed total | `Reset` returned a disk error while the current tracker showed zero and the saved tally retained the previous total. [Cost tally](../../internal/cost/tally.go) |
| A failed computer registration changes the live registry | `Upsert` returned a save error, but the result appeared in `List`. [Computer registry](../../internal/computers/registry.go) |
| An ACP rename can revert | The new name was on disk after rename. The open session owner's next autosave restored the old name. [ACP session renamer](../../cmd/packetcode/acp.go) |
| An incomplete Ollama pull is shown as complete | A loopback server sent a progress frame and ended before the terminal success frame. The slash command returned `ollama: pulled review-fixture`. [Ollama adapter](../../internal/provider/ollama/manage.go) · [Ollama command](../../internal/app/slashcmd_ollama.go) |
| The chat-stream cancellation check can skip its assertion | The existing targeted test skipped because it could not detect the parser on the stack. This establishes a test gap. [Cancellation test](../../internal/provider/openaicompat/cancel_leak_test.go) |
| Patch matching can select the wrong location | In a mixed-line-ending fixture, the tool left a unique literal match intact and edited a separate normalized match. [Patch matching](../../internal/tools/patch_file.go) |
| An invalid attachment can drop a queued draft | A rejected image draft left the queue before validation and was unavailable for restaging. [Turn queue](../../internal/app/app_turns.go) |

Some source hypotheses did not survive cross-checking. For example, the session
manager returns a defensive copy for compaction estimates, the welcome splash
is idempotent, and directory entry metadata describes a symbolic link itself.
Main advanced to `5b4c61f` during the run. An Ollama fix requiring a success
frame and surfacing read failures was visible in later working-tree edits.
The failing Ollama probe applies to the pinned snapshot.

### Priority fixes from the synthesis

1. **Publish state after the save succeeds.** Stage the candidate session,
   tally, or computer registry update and publish it in memory after durable
   save. Cover failure followed by retry, including prompt duplication, apparent
   cost resets, and registrations that show up after a failed write.
2. **Resolve patch matching before writing.** Prefer the unique literal span or
   report ambiguity when the literal and normalized candidates differ. Preserve
   whitespace normalization when both identify the same span. Use the detected
   span for the approval diff and the write.
3. **Keep rejected queued drafts available.** Validate the destination and
   applicable plan before dequeuing, or put the draft back on rejection. Keep
   the queue paused and show what the user needs to review or restage.
4. **Rename active ACP sessions through their owner.** Save through the active
   manager while the chat is open. Keep the existing disk path for a closed
   chat. Verify successful rename, next prompt, then reload or list.
5. **Make the parser cancellation check observe the parser.** Prefer a
   deterministic start signal, or match the receiver-qualified stack frame and
   fail if an active test never sees it. Rerun the assertion before treating the
   cancellation behavior as verified.

Two defensive source follow-ups are to reapply the attachment file policy to the
resolved file and run configured pre-tool checks on the final approved
arguments. These were code-inspected. [Attachment reader](../../internal/app/mentions.go) ·
[Tool execution](../../internal/agent/agent.go)

### Best feature ideas from the synthesis

| Idea | First useful release |
| --- | --- |
| **Persistence health in Agent View** | Show when a job has unsaved state, and clear the indicator after a successful write. Verify the indicator across a write failure and recovery. [Job persistence](../../internal/jobs/persistence.go) |
| **Config save preview** | Display a redacted field-level diff before a provider or configuration change. Reuse the existing candidate patch and protect credential values in the display. [Config saves](../../internal/config/save.go) |
| **Checkpoint coverage report** | Show how many files were captured or excluded and group the reasons. Surface budget and scope limits in the checkpoint view using the scan's existing decisions. [Checkpoint capture](../../internal/session/shadow_git.go) |
| **Documentation freshness checks** | Start with reviewed dates and supersession links on research docs, plus a check that those links resolve. Then verify factual contract tables against authoritative source where possible. |

The last provider jobs also converged on exposing why Sugar's runtime has
fallen back. A status field for the disabled reason would make it visible when
runtime capabilities disappear after an endpoint becomes unavailable.
[Sugar runtime](../../internal/provider/sugar/runtime.go)

### Verified implementation

The top three findings were still open at `5b4c61f`. The team ran each permanent
regression against the original behavior before changing production code and
reran the same test after the change.

| Fix | Before | After |
| --- | --- | --- |
| Publish state after saving | Retrying a failed prompt append saved two copies. Failed workspace and provider changes altered live state, a failed cost reset displayed zero, and failed computer additions or removals affected the registry. | All four focused tests passed. Session appends and setters, cost resets, and registry writes save a candidate before publishing it. Registry updates serialize the commit and publication. [Session regression](../../internal/session/session_test.go) · [Cost regression](../../internal/cost/tally_test.go) · [Registry regression](../../internal/computers/registry_test.go) |
| Prefer the unique literal patch location | The preview and execution targeted a different normalized span in a mixed LF/CRLF file. | The same preview-and-execution test passed. The companion test confirmed that normalization at the literal span still preserves whitespace. The related patch tests passed on native Windows. [Patch regressions](../../internal/tools/patch_file_test.go) |
| Preserve rejected queued drafts | An image destination change and a stale plan each removed the rejected draft and left only the following entry. | Both cases now keep the original order, pause the queue, report one validation notice, and start no turn. [Queue regression](../../internal/app/queue_edit_test.go) |

The broader managed Windows session and computer checks hit existing path-handle
and PowerShell initialization errors. An overlay with the original production
files reproduced them. An equivalent overlay also reproduced the existing plan
checkpoint-coverage failure. The broader checks passed with those cases
excluded. The full cost suite passed.

Release verification used two clean exports of parent `7d73d39` and the staged
tree. The same seven tests ran in each export. On the parent, six reproduced
the defects and the same-location normalization control passed. All seven
passed on the staged tree. The full affected package suites passed on native
Windows with live tests excluded.

```powershell
go test -count=1 -timeout 120s -skip Live ./internal/session ./internal/cost ./internal/computers ./internal/tools ./internal/app
```

### Remaining plans and fixes

**Handoff update, December 17.** The [review record](../backlog-history.md#savant-review-follow-up)
tracks these recommendations and their acceptance checks. The [audit handoff](../handoff.md#december-17-savant-review-follow-up)
records the verification at `b51e824`. The review results above refer to
their pinned revisions.

1. **Keep sessions consistent across clients and processes.** Route open-session
   ACP renames through the live owner and preserve estimated and unconfirmed
   usage in ACP output. Next, add a per-session writer lease or disk revision
   check, coordinate shared cost-ledger writes, and update device sign-in to save
   only its owned settings. Verify two active clients, rename then autosave,
   and a missing receipt alongside a measured zero.
2. **Make workflow cancellation and result delivery observable.** Freeze the
   workspace identity for the run, retain the triggering failure, and bound the
   wait for canceled children. Acknowledge a handoff when the parent receives
   it. Verify registry changes between steps, failure and sibling cancellation,
   and a child that finishes after collection is canceled.
3. **Make provider failures diagnosable.** Repair the skipped parser cancellation
   assertion. Exercise native Savant protocol negotiation and ambiguous-send
   handling with the existing no-replay contract. Recheck the HTTP/1 and HTTP/2
   paths used in this pilot. Preserve reasoning replay provenance across provider
   switches. The interrupted Ollama pull fix landed in `7d73d39`. Its
   [regression test](../../internal/provider/ollama/manage_test.go) passed again at `b51e824`.
4. **Close the remaining tool-boundary and MCP gaps.** Apply the attachment
   policy to the resolved file and run configured checks on final approved
   arguments. Review stdio MCP catalog pagination and process reaping. Keep
   verification local and use synthetic inputs.
5. **Carry forward the product proposals.** Start with the persistence-health
   indicator and redacted config preview, then scope the checkpoint coverage
   report, documentation freshness checks, and Sugar's runtime fallback reason.
   For a future repository review, retain the commit and job coverage record,
   and preserve the distinction between an observed finding and a proposal.

The [pilot findings](#packetcode-repository-review-pilot) and
[Savant synthesis](#priority-fixes-from-the-synthesis) retain the evidence and
related ideas for these follow-ups.
