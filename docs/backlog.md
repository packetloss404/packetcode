# Backlog

Updated 2026-12-31 after [v0.9.1](../CHANGELOG.md#091---2026-12-17).
The [previous 19 items and SSH fix](#shipped-in-v090) shipped in v0.9.0.
The [ten earlier P2s, shared saves and signed updater](#implemented-since-v091),
[Savant fixes](#savant-fixes-on-main), [terminal changes](supported-terminals.md#geometry)
and [SubQ and composer fixes](#subq-delivery-and-multiline-input) are on main awaiting release.

## Agreed implementation order

All P1 items are implemented. [v0.10.0 preparation](#release-v0100) is
underway. Continue with [P2](#p2-product-improvements)
and [P3](#p3-evaluations-and-design-decisions). Run [v1 readiness work](#parallel-v1-work)
alongside these batches.

## P1 reliability and correctness

The [Savant review](#savant-review-follow-up) records what was reproduced
and how to verify each fix. For findings based on source inspection, reproduce
the issue locally before changing behavior.

| ID | Work | Acceptance check |
| --- | --- | --- |
| 1 | [ACP session usage](#1-session-ownership-and-accounting) | **Implemented.** Open chats retain renames. Usage queries and prompt results distinguish estimated context, missing receipts and measured zero. |
| 2 | Concurrent session protection | **Done on main.** Two writers must preserve both messages or report a conflict while retaining the unsaved draft. |
| 3 | Shared cost and configuration writes | **Done on main.** Serialize ledger updates and resets so concurrent writes cannot silently lose receipts. Sugar sign-in must leave a concurrent SubQ effort change intact. |
| 4 | [Workflow workspace identity](#2-workflow-cancellation-and-child-results) | **Implemented.** The run binds its target before preview. A changed or missing target stops the next job before it queues. |
| 5a | [First workflow failure](#2-workflow-cancellation-and-child-results) | **Implemented.** The step and run report the job that triggered sibling cancellation, even when a cancelled sibling appears first. |
| 5b | [Bounded cancellation](#2-workflow-cancellation-and-child-results) | **Implemented.** Direct children share a five-second cancellation deadline. The run identifies outstanding jobs and preserves the original failure. |
| 5c | [Nested agent budgets and cancellation](#2-workflow-cancellation-and-child-results) | **Implemented.** Descendants share the run's agent and token limits and cancellation deadline. Each receipt counts once. |
| 6a | [Background agent result delivery](#2-workflow-cancellation-and-child-results) | **Implemented.** After cancellation or a failed session save, the next authorized collection can deliver each report once. |
| 6b | [Review input](#built-in-review-evidence) | **Implemented.** All four reviewers receive the same selected local diff and a count of omissions by reason. |
| 6c | [Review synthesis](#built-in-review-evidence) | **Implemented.** The fifth job receives findings and citations beyond the 280-byte display summary. Both commands report shortened replies. |
| 7 | [Attachment and approval enforcement](#4-tool-boundaries-and-mcp) | **Implemented.** File mentions skip protected symlink targets. Permission rules and pre-tool hooks can each block an edited call before execution. |
| 8 | [Stream cancellation](#3-provider-reliability) | **Verified.** The parser exits on cancellation while its event buffer is full and the consumer has stopped reading. [SubQ transport is complete](#subq-delivery-and-multiline-input). |
| 9 | [Reasoning history on provider switches](#3-provider-reliability) | **Implemented.** Only the originating MiniMax model and endpoint can replay eligible reasoning. Summaries and unknown origins stay local. |
| 10 | [MCP reliability and ACP compatibility](#4-tool-boundaries-and-mcp) | **Implemented.** ACP accepts omitted and explicit stdio types. Discovery follows all pages and rejects repeated cursors. Cancelled startup and shutdown wait for child cleanup. |
| 11 | [Signed self-updater](releases.md#self-updates) | **Implemented on main.** Native installation, rollback and restart checks remain part of [release verification](#release-v0100). |

### Release v0.10.0

- **Corrected.** The [offline manual](packetcode-manual.html#pipeline-stages)
  and [advanced guide](advanced-guide.md#9-workflows-and-loops) describe
  [pipeline stages](workflows.md#pipeline-stages) as supported. A
  [browser test](../tests/browser/manual.spec.js) checks the instructions
  and feature table together.
- **Candidate prepared.** The [release notes](../CHANGELOG.md#0100---2026-12-31)
  include upgrade instructions for v0.9.1 and earlier. The [preflight results](handoff.md#v0100-release-preparation)
  cover local changes only.
- Apply the [P0 publication gate](testing.md#publication-gate) to this and every
  release. Run native checks on Windows, macOS and Linux at the same clean
  commit, then verify the signed downloads and installers.
- Exercise the [updater](testing.md#signed-updates-and-restart) on each platform. Verify
  rollback on failure and saved-chat restart without replaying a prompt.
  Check that session restrictions survive or automatic restart is withheld.
  Users on v0.9.1 and earlier need one more installer run.

## P2 product improvements

Start with Zed. Review [who can write to ACP input](audit/acp-stdio-2026-12-17.md)
before connecting an editor or browser. The three [Savant tool designs](#5-product-proposals)
follow the session, workflow and provider visibility improvements.

| Order | Work | First useful result |
| --- | --- | --- |
| 1 | [Test Zed compatibility](research/gui-integrations.md#zed-and-delta) | Register `packetcode acp` in Zed with a disposable checkout and local provider. Start and reopen a chat, stream a tool call, approve one edit, deny another and cancel a turn. Check files and saved history. Record versions, setup and gaps. |
| 2 | Unsaved job indicator | Show failed saves in Agent View and clear the warning after a successful retry. |
| 3 | Redacted configuration diff | Preview changed fields before saving without exposing credentials. |
| 4 | Provider-switch preview | Show the destination, estimated context, eligible history and tool availability. Compare the preview with the outgoing request. |
| 5 | Workflow receipts | Show the bound workspace, first failure, jobs still stopping and results delivered to the parent. |
| 6 | Session health and cost reconciliation | Show competing writers, unconfirmed usage and discrepancies between saved receipts and the cost ledger. |
| 7 | [Evidence Preview](research/subq-tooling.md#evidence-preview) | Inspect selected excerpts, omissions and estimated input before sending. |
| 8 | [Patch Trial](research/subq-tooling.md#patch-trial) | Compare the same regression and guard tests before and after a proposed patch. |
| 9 | [Repository Review](research/subq-tooling.md#repository-review) | Coordinate reviews against one revision and show coverage, exclusions and supporting evidence. |
| 10 | Checkpoint coverage | Report captured and excluded file counts with reasons and budget limits. |
| 11 | [MCP resources and diagnostics](#mcp-and-extensions) | Bound untrusted resource content and surface timeouts, crashes and reconnects consistently. |
| 12 | [Skill arguments and ACP discovery](#skill-ecosystem-gaps--found-2026-08-30) | Support indexed arguments and expose invocable skills through the ACP command catalog. |
| 13 | Declarative extension packs | Install, list and enable packs of commands, MCP servers, hooks, themes and workflows. |
| 14 | [Workflow templates](#agents-loops-and-workflows) | Expand the library of versioned workflow examples. |
| 15 | [SSH reuse and shared worktrees](#packet-computers) | Reuse connections without replaying writes or commands. Define how workflow steps share changes. |
| 16 | [Provider verification](#providers-and-local-models) and [native token counts](#context-and-cost-efficiency) | Check OpenRouter metadata on the first request. Verify SubQ usage, caching and billing with authorization. Extend preflight only where the count matches the request. |
| 17 | Model controls and provider diagnostics | Add MiniMax reasoning controls, verify LM Studio tool use and explain Sugar runtime fallback. |
| 18 | [Permission rules and hooks](#security-and-trust) | Extend command matching and hook patterns while retaining explicit denies. |
| 19 | [Terminal compatibility](#tui-and-interaction-parity) | Keep tool errors visible after `Ctrl+L` and preserve multiline `/spawn` instructions. Check keys, clipboard, fonts and scrollback in real terminals. |
| 20 | [Nested 404 skip link](../site/404.html) | Add a browser regression test. Activating the link must focus the current page's main content without navigating to the site root. |

## P3 evaluations and design decisions

1. **[Evaluate `packetcode web`](research/gui-integrations.md#standalone-browser-concept).**
   Evaluate alongside the Zed test. Identify a browser workflow that PacketBench
   does not cover. Assess a localhost ACP interface for saved chats, streaming,
   approvals, cancellation and Git diffs. Document tab authentication, pending
   approvals on disconnect, reconnect without replay and [single-writer protection](#1-session-ownership-and-accounting).
   Recommend building or deferring it. Implementation depends on session ownership.
2. **[Bubble Tea v2](#tui-and-interaction-parity).** Evaluate enhanced keyboard
   reporting and synchronized rendering against Windows and POSIX terminal tests.
3. **[Embedded POSIX shell](#tools-execution-and-code-intelligence).** Evaluate
   confinement, cancellation and how approvals would reflect shell state.
4. **[Packet Computers](#packet-computers).** Design a session-scoped daemon,
   transport recovery and remote code intelligence.
5. **Research freshness.** Track review dates, superseded documents and broken links.
6. **[Skill execution and project trust](#skill-ecosystem-gaps--found-2026-08-30).**
   Decide how to handle dynamic commands and automatic project skill discovery.
7. **[MCP OAuth](#mcp-and-extensions).** Define credential storage, refresh and
   callback handling in a separate trust contract.
8. **[Subscription providers](#providers-and-local-models).** Consider integrations
   where providers explicitly support third-party clients.

## Parallel v1 work

- Complete Apple Developer ID signing and notarization, integrate Windows
  Authenticode, and verify both on clean machines when credentials are available.
- Upgrade the Go toolchain with a compatible linter. Add sanitized provider
  recording and replay tests. Recheck model metadata and prices before release.
  See [v1 release readiness](#v1-release-readiness).
- [Extract prompts into embedded files](#tools-execution-and-code-intelligence)
  and continue [code cleanup](#code-health) and documentation maintenance.

## Deferred work

- Revisit managed cloud computers and snapshots when local and SSH behavior is stable.
- Defer GitHub Copilot until after v1 and confirmation of a supported integration path.
- Defer large autonomous orchestration projects and unrestricted executable plugins.
- Complete packaged PacketADE certification when signed builds and test hosts are available.
- [PacketAgent](#packetade-integration-and-bridgecode-plus) owns persistent jobs
  after exit. PacketCode reports interrupted jobs and supports explicit resubmission.

## Completed work on main

### Implemented since v0.9.1

1. **[Offline end-to-end coverage](testing.md#offline-interactive-restart).**
   Two interactive launches verify setup, switching providers, MCP selection,
   approvals and rejection, agent injection, workflows and recovery. The
   [manual](manual.md) describes which choices persist across restarts.
2. **[Permission rules](security.md#rules) and [ACP review](audit/acp-stdio-2026-12-17.md).**
   Compound command prompts, deny preservation, the ACP input boundary
   and [opt-in permission logging](runbooks.md) have regression coverage
   or recorded source evidence.
3. **[Native Windows terminal checks](tui-parity-harness.md#native-windows-conpty).**
   Real ConPTY tests exercise paging, live resizes, keyboard decisions
   and return to long tool output. POSIX snapshots still run separately.
4. **[Workflow pipelines](workflows.md#pipeline-stages).** Preview runs and
   confirm stages individually. Recovery is limited to verified steps with
   remaining budget and never replays completed writes.
5. **[Live background-agent transcripts](feature-agent-view.md#follow-a-running-agent).**
   Press `f` on a running agent to follow bounded, filtered output without
   sending it to the foreground model.
6. **[Transcript search](feature-agent-view.md#find-text-in-a-transcript) and
   cancellation feedback.** Search follows occurrences across soft wraps,
   resizing and new output. Foreground turns, jobs and managed shell commands
   show pending stop requests separately from final outcomes.
7. **[Undo storage and result limits](configuration.md).** A 128 MiB
   per-session default protects existing snapshots by refusing edits
   that would exceed the budget. Search and directory tools report truncation.
8. **[Filesystem confinement](code-intelligence.md).** Native local tools
   and code intelligence share workspace resolution and bounded regular-file
   reads. Tests cover symlink routes, special files and changed parents.
9. **[Read-only `doctor` tool](security.md#read-only-diagnostics).** The
   foreground agent can inspect sanitized startup checks. Current host
   probes stay in the standalone CLI.
10. **[Providers and local models](providers.md#per-chat-model-options).**
    `Ctrl+O` opens per-chat model controls. Ollama supports layer progress,
    cancellation and confirmed removal. Offline tests cover the embedded
    catalog, pricing boundaries and model-specific requests.
11. **Shared chats, costs, settings, skill approvals and computers.**
    Windows, headless runs and ACP lock each file while they save it. A stale
    chat reports a conflict. The others change what is on disk, not the copy
    each process loaded. Tests cover independent writers, resets, revoked
    skills, failed saves and settings changed during Sugar sign-in.
12. **[Signed self-updates](releases.md#self-updates).** `17cdd57` and
    `b872ad9` added daily checks, release notes and installation from the
    TUI and CLI. Local tests cover signature checks, failed replacement,
    repeated updates and saved-chat restart with permission limits.

### Savant fixes on main

[`b51e824`](https://github.com/packetloss404/packetcode/commit/b51e8241ce23f59220923be114efc83b0d92ffd9)
fixed three findings from the review. Session appends and setters, cost
resets and computer registry changes now publish after saving. Patch preview
and execution prefer the unique literal location when normalization points
elsewhere. Rejected image and plan drafts keep their queue position.
See the [before-and-after tests](research/subq-tooling.md#verified-implementation).
The earlier [provider work](#implemented-since-v091) fixed interrupted
Ollama pulls in `7d73d39`.

### SubQ delivery and multiline input

[`0207f2d`](https://github.com/packetloss404/packetcode/commit/0207f2d325067ed699bf3a30f19dc6f89998d7fb)
completed the transport part of P1 item 8. Native SubQ negotiates HTTP/2
and HTTP/1.1. The [loopback test](../internal/provider/subq/remediation_test.go)
reset an HTTP/2 stream after reading the full POST. PacketCode reported
uncertain delivery and the server saw exactly one submission.

The [queue test](../internal/app/subq_remediation_test.go) verified that
unsent drafts stay paused and `/queue resume` starts with the next unsent
draft. [Ctrl+J and Alt+Enter](../internal/ui/components/input/input_test.go)
now insert newlines beyond the visible row limit. In [Agent View](../internal/app/app_slashcmd_test.go),
backslash followed by Enter adds a line without dispatching the task.
These offline checks passed on Windows and WSL. [Live SubQ verification](#providers-and-local-models)
remains open.

## Savant review follow-up

These checks support the [P1 queue](#p1-reliability-and-correctness).
Follow the [implementation order](#agreed-implementation-order). The [December 17 handoff](handoff.md#december-17-savant-review-follow-up),
[pilot](research/subq-tooling.md#fixes-to-prioritize) and
[component review](research/subq-tooling.md#checks-reproduced-on-the-pinned-revision)
record the evidence.

### 1. Session ownership and accounting

- [ACP usage](advanced-guide.md#acp-server-surface) now includes
  `contextEstimated` and `unconfirmedRequests`. The [saved-session test](../cmd/packetcode/acp_test.go)
  compares measured zero, missing usage with and without an estimate, and a
  later confirmed zero. The [protocol tests](../internal/acp/server_test.go)
  check both the usage query and the prompt result.
- ACP rename, concurrent chats and shared cost and settings writes are
  [on main](#implemented-since-v091).

### 2. Workflow cancellation and child results

- **4. Implemented.** At `d9bde2b`, stage two ran on a replacement computer
  while the run still displayed the original target. The [jobs manager](../internal/jobs/workspace.go)
  now compares the computer ID, endpoint identity and root with the run's
  original target before queuing each job. [Offline tests](../internal/workflow/workspace_test.go)
  change the registration during confirmation, fan-out, verification,
  retry and recovery. No job queues on the replacement.
- **5a. Implemented.** The [engine](../internal/workflow/engine.go) records the
  triggering result before cancelling siblings and keeps results in declaration
  order. The [fan-out tests](../internal/workflow/engine_test.go) fail the middle
  job or cancel the last one independently. Both the step and run identify
  the triggering job and preserve its reason.
- **5b. Implemented.** At `6d90875`, a stopped run could wait for a stuck
  child until its normal 30-minute timeout. [Cancellation tests](../internal/workflow/cancellation_test.go)
  now check one five-second deadline across multiple children after user
  stop, parent cancellation or sibling failure. They also cover a late
  result, an exit during the grace period and a stuck verifier.
- **5c. Implemented.** The [jobs manager](../internal/jobs/workflow.go)
  assigns descendants to the same run as their parent. [Nested workflow
  tests](../internal/workflow/nested_test.go) verify a 35-token boundary
  across three generations with and without waiting for results. A stop
  reaches a grandchild even after its parent finishes. Stuck descendants
  share the five-second deadline and unrelated jobs stay active.
- **6a. Implemented.** The [jobs adapter](../internal/jobs/spawner_adapter.go)
  waits under the caller's context. The [parent session](../internal/agent/collection_test.go)
  must save the tool message before the manager marks its results consumed.
  [Collection tests](../internal/jobs/collection_test.go) cancel the wait
  between two completions, retry after cancellation and check that a
  timeout delivers only the finished subset. Job visibility rules still apply.

#### Built-in review evidence

These fixes cover the existing four-agent review. The
[Repository Review proposal](#5-product-proposals) remains separate.

- **6b. Implemented.** The [built-in review](workflows.md#built-in-review)
  shares [`/review`'s filtered patch](../internal/app/slashcmd_review.go).
  [Offline tests](../internal/app/workflow_review_test.go) inspect all four
  transcripts for tracked, staged and unstaged selections. Reviewers and
  synthesis see omission counts by reason. User and project overrides keep
  their own prompts. Remote runs never receive a local patch.
- **6c. Implemented.** The [workflow group](../internal/jobs/workflow.go)
  supplies up to 7 KiB per reviewer from the final visible reply.
  [Synthesis tests](../internal/app/review_synthesis_test.go) check that
  both commands pass all four findings and citations after byte 280 to the
  fifth job. Longer replies keep their beginning and end, with a marker in
  the prompt and job IDs in chat. Display summaries stay short.

### 3. Provider reliability

- [The parser cancellation test](../internal/provider/openaicompat/cancel_leak_test.go)
  uses `testing/synctest` to verify the parser is blocked on a full event
  channel before cancelling. It requires the parser to return without
  further reads. See [verification results](handoff.md#december-30-backlog-review).
- Keep the [SubQ no-replay checks](#subq-delivery-and-multiline-input) in
  the offline suite. The parser cancellation check above remains independent.
- **9. Implemented.** The [provider switch test](../internal/agent/reasoning_replay_test.go)
  checks requests during a tool call, a switch to SubQ and a return to
  MiniMax after reloading the chat. The [serializer and byte count](../internal/provider/openaicompat/client.go)
  both check each message's recorded origin. Changing the endpoint or
  model excludes the earlier reasoning while preserving visible history.

### 4. Tool boundaries and MCP

- **7. Implemented.** [File mentions](../internal/app/mentions.go) check
  both the typed path and the resolved target against the dotenv rules.
  [Attachment tests](../internal/app/mentions_test.go) keep safe aliases working.
  [Approval tests](../internal/agent/approval_hooks_test.go) verify that
  changed arguments pass permission rules before the hooks run again.
  A denial stops execution and post-tool hooks. Unchanged approvals
  run each matching pre-tool hook once.
- **10. Implemented.** [ACP tests](../internal/acp/server_test.go) cover
  omitted and explicit `stdio` types on session creation and load, validation
  of commands and environment entries, and absent versus empty server lists.
  [Stdio discovery](../internal/mcp/catalog.go) follows `nextCursor` under
  one deadline. [Page tests](../internal/mcp/stdio_catalog_test.go) verify
  that tools appear once and a bad page or repeated cursor fails the whole
  listing. [Process tests](../internal/mcp/manager_test.go) check that a
  cancelled handshake and shutdown both reap the child, even when it
  closes stdout before exiting.

### 5. Product proposals

The [P2 queue](#p2-product-improvements) combines the
[component proposals](research/subq-tooling.md#best-feature-ideas-from-the-synthesis)
and [pilot proposals](research/subq-tooling.md#best-feature-ideas-from-the-run).
Use these checks to evaluate the three Savant designs.

| Proposal | First proof |
| --- | --- |
| [Evidence Preview](research/subq-tooling.md#evidence-preview) | Show selected ranges, omissions and estimated input. Verify citations against the exact excerpts sent and reject a stale preview. |
| [Patch Trial](research/subq-tooling.md#patch-trial) | Run the same named regression and guard tests before and after a patch. A skipped or unmatched test cannot establish a fix. |
| [Repository Review](research/subq-tooling.md#repository-review) | Pin a commit, record coverage and exclusions, then synthesize bounded component reviews. Separate reproduced defects, hypotheses and ideas. Benchmark whole-source input before making it a default. |

## Topic notes

Several items below came from reading two upstream agents against this tree.
[`docs/research/upstream-adoption-plan.md`](research/upstream-adoption-plan.md)
carries the evidence, effort, risk, and sequencing, plus the list of things
deliberately **not** taken and why; the per-upstream notes are
[`upstream-opencode.md`](research/upstream-opencode.md) and
[`upstream-crush.md`](research/upstream-crush.md). crush is FSL-licensed
and packetcode competes with it, so those documents are written as clean-room
specifications: implement from them with the upstream source closed, and never
copy its code or prompt text.

## v1 Release Readiness

- Move the release toolchain to Go 1.27 once golangci-lint ships a build against
  it. Attempted 2026-09-05 and reverted the same day: golangci-lint v2.9.0
  (pinned in `scripts/release.py`) is itself built with Go 1.26 and
  panics on a 1.27 standard library with
  `file requires newer Go version go1.27 (application built with go1.26)`,
  so the release Go version cannot move ahead of the linter's own build.
  Local releases pin Go 1.26.12 for the current standard-library security fixes. The
  module floor is `go 1.26.0` and does not need to move with it.
- Sign the release binaries. New releases use OpenSSH for the checksum
  file. OS signatures are separate. The hooks need local credentials.
  `REQUIRE_SIGNING=1` enforces both. The macOS notarization path runs on
  the Linux build host with an Apple Developer account. **Windows is
  not just a purchase:** `scripts/sign-windows.sh` takes an exportable PKCS#12
  and runs `osslsigncode -pkcs12`, but since June 2023 public CAs only issue
  code-signing keys held in an HSM, so a bought certificate cannot be used
  that way. Move the signing step to PKCS#11 (a cloud HSM) or a signing
  service first; SignPath Foundation (free for open source) or Azure Artifact
  Signing are the candidates. EV certificates no longer buy an instant
  SmartScreen bypass. See [releases](releases.md).
- Review the [embedded provider metadata](providers.md#model-metadata-and-pricing)
  before releases. The December 16 snapshot and explicit `/cost refresh` use
  the models.dev schema directly, preserving cache rates and context tiers
  without adding a Catwalk dependency or a network request at startup.
- Sugar now uses the authenticated chat catalog for sections, billing, capabilities
  and context. Verify the transport byte limit separately before testing large
  prompts. Extend the offline fixture when Sugar publishes additional model kinds
  or per-request limits. Keep non-chat IDs out of the agent picker.
- Add opt-in live-provider contract tests that never run in ordinary CI.
  **Decided 2026-08-14: own the recorder** (~300-LOC `http.RoundTripper` plus
  JSON cassettes) rather than importing `charm.land/x/vcr` or `dnaeon/go-vcr` —
  the requirement is SSE frame chronology with controllable inter-frame timing
  so `StallGuard` is exercised, which a generic HTTP recorder does not give.
  Record on an env flag, replay always, and **fail on a missing cassette when
  `CI=true`**; without that rule cassettes silently re-record drift and assert
  nothing. Allow-list headers on write and test that the scrubber ran — a key
  committed inside a cassette is unrecoverable once pushed. Extend the existing
  `CODEX_LIVE=1` convention rather than inventing a second harness.

## Remaining CLI verification

The twelve CLI additions from December 15 are implemented in `a7c6d21`
and `d4bd104`. See [the manual](manual.md#side-questions-and-forks) for
commands and [usage tracking](manual.md#cost) for accounting limits.

- Confirm real provider summary availability and rate-limit headers in
  authorized opt-in tests. Current tests use synthetic responses.
- Keep goal completion claims tied to evidence. The model reports progress
  and completion. A successful tool exit alone cannot establish correctness.

## TUI and Interaction Parity

- Press `Ctrl+L` during a running tool call, then make the tool fail.
  [Clearing the display](../internal/app/slashcmd_clear.go) can hide the
  final error. Verify the outcome appears once after the clear.
- [`/spawn` parsing](../internal/app/slashcmd.go) flattens multiline
  instructions. Test flags followed by an indented task with blank lines
  and compare the dispatched prompt with the original text. The [composer
  fix](#subq-delivery-and-multiline-input) covers entering the text.
- For P2 item 19, fill the composer to its display height. With completion
  closed, verify `Ctrl+J` and `Alt+Enter` still insert a newline and keep
  the draft unsent on terminals that report those keys.
- Check terminal-specific clipboard, font and scrollback behavior on
  real emulators alongside the [automated checks](supported-terminals.md).
- Continue comparing lifecycle states against Claude Code while preserving packetcode provider colors and multi-provider controls.
- Reassess Bubble Tea v2 for enhanced keyboard reporting (including true
  Shift+Enter where supported) and synchronized-output rendering, preserving
  the committed inline/native-scrollback, no-mouse, and PTY safety contract.

## Context and Cost Efficiency

- Native preflight is opt-in for Anthropic Messages, Gemini and API-key OpenAI Responses. Verify a matching structured count endpoint or tokenizer before extending coverage to other routes.
- Preserve/replay encrypted Codex reasoning items for multi-turn continuity if the subscription backend requires them; never attempt to display opaque reasoning.

## Agents, Loops, and Workflows

- Expand the versioned workflow example library.
- **Ruled 2026-08-14: packetcode does not resume jobs across a restart.** Durable
  execution after the originating app closes belongs to PacketAgent, so PCMP9 is
  cut rather than deferred. An interrupted job can be explicitly re-run via
  `/jobs resubmit` (PCH4, 2026-07-31), which starts a new job and never claims
  the old process resumed. That remains the whole story; "jobs survive restart"
  must not be claimed by this repo at all. The honest reporting of an
  interrupted job is now carried by the `abandoned` state under Packet
  Computers, promoted from PCMP9 precondition to the primary terminal state and
  shipped 2026-08-14 as PCMP10.

## Tools, Execution, and Code Intelligence

Most of this section came out of the upstream research in
[`docs/research/`](research/upstream-adoption-plan.md); that plan carries
the evidence, effort, and risk for each item.

- Keep recovery and diagnostics within the [documented limits](testing.md#local-editing-recovery-and-shell-jobs).
  Local stale-write checks, foreground shell checkpoints, background shells,
  paged command output and [language servers](code-intelligence.md) are
  implemented. Remote shell supervision and remote code intelligence remain
  under [Packet Computers](#packet-computers). Language-server edits stay
  outside the v1 scope because they require equivalent approval and backups.
- Evaluate an in-process POSIX shell (`mvdan.cc/sh`, BSD-3) with Go coreutils on
  Windows, replacing the `sh -c` / `cmd /C` wrapper. It would retire the
  per-host capability string currently baked into the tool description, and
  routing the interpreter's exec/open/stat handlers through
  `RuntimeBackend.Resolve` would give `execute_command` **root confinement for
  builtins for the first time** — today only `cwd` is confined and the command
  itself can read anything. Three things must be settled first: persistent shell
  state invalidates the approved command string (ship without it, or render the
  effective env/cwd delta in the approval prompt); in-process builtins are not
  killable by `procrun`, which assumes a separate OS process, so a tight loop
  becomes an unkillable goroutine; and the whole permission suite must be
  re-validated against the new execution path. Start with the handler stack, not
  a coreutils reimplementation. Do this **after** the cheaper items above.
- Move tool prompts and the system prompt out of Go string literals into
  embedded files, so prompt changes are reviewable in diffs. The system prompt
  first, since it has two call sites. Write our own text.

### Skill ecosystem gaps — found 2026-08-30

**Every count in this section was re-measured on 2026-08-30 by reading each
file.** The original figures came from a research pass that mixed two
populations: the 37 top-level skills packetcode discovers under
`~/.agents/skills`, and the 28 under `~/.claude/plugins`, which it does not
load. Three entries were wrong as first written. The table below is the
measured state of the loaded population; anything not listed is zero there.

| Feature | Loaded (37) | Plugins (28) |
| --- | --- | --- |
| Block-scalar `description` | 22 | 0 |
| `allowed-tools` | 3 | 7 |
| `$ARGUMENTS` | 1 | 8 |
| `` !`command` `` | 0 | 1 |
| Indexed `$0`/`$1` | 0 | 1 |
| `${CLAUDE_SKILL_DIR}` | 0 | 0 |
| `${CLAUDE_PLUGIN_ROOT}` | 0 | 5 |
| Missing `description` | 0 | 1 |
| Over packetcode's description or body cap | 0 | 0 |
| `when_to_use`, `context: fork`, invalid name | 0 | 0 |

The 22 block-scalar descriptions are the reason that fix mattered: before it,
those skills loaded with `">-"` as their entire index entry.


Measured against the 37 skills in one real `~/.agents/skills`, and against the
published [Claude Code skills docs](https://code.claude.com/docs/en/skills) and
[Agent Skills spec](https://agentskills.io/specification). Published skills now
*load* here; not all of them *work*. Ordered by how often each bites.

- `${CLAUDE_PLUGIN_ROOT}` is a separate question and probably a no. It resolves
  to the root of a plugin bundle, and packetcode has no plugin bundles:
  `docs/plugins.md` is explicit that the plugin model is declarative (MCP
  servers, custom providers, skills) with no in-process plugin runtime. The 27
  files using it here all live under `~/.claude/plugins`, which packetcode does
  not discover. Mapping it to the skill directory would be inventing a meaning
  the ecosystem does not give it; leaving it literal is at least honest. Revisit
  only if plugin-bundle discovery is ever added.
- Decide whether to execute `` !`command` `` dynamic context injection in
  skill bodies. Today it is refused, and `skills.BodyNotes` tells the model
  that nothing ran and no output is present, so the backticked command is never
  read as a filled slot. Execution would run shell text from a skill body
  before the model sees it (upstream ships `disableSkillShellExecution` for the
  same concern), but Claude Code's own `/commit` is built on it, so it will
  come up again. Measured 0 of the 37 loaded skills on 2026-08-30.
- Support an `arguments:` frontmatter list and indexed `$0`/`$1` substitution.
  An unfilled `$1` in a skill body is already reported rather than left to read
  as a supplied value; the check skips fenced and inline code and resources,
  because shell positional parameters, SQL bind parameters and dollar amounts
  made a broader check wrong every time. Plain `$ARGUMENTS` already works. One
  accepted over-match is asserted in the tests: a bare `$5` in prose is
  indistinguishable from a placeholder, and upstream substitutes anyway.
- Accept skills packetcode currently refuses. **Measured: 0 of the 37 loaded
  skills are refused today** — none lack a `description`, none exceed
  `MaxDescriptionBytes`, none exceed `MaxBodyBytes`. One of the 28 plugin skills
  has no description. The block-scalar case, which the original entry called
  theoretical at "0/28", was in fact 22 of the 37 loaded skills, and is fixed.
  What remains is a policy question with no current victims: upstream loads a
  skill with no `description` by falling back to the first paragraph, and
  truncates an oversized one rather than dropping it, while packetcode refuses
  both. A published skill that works everywhere else and vanishes here reads as
  packetcode being broken. The caps exist for real reasons — decide which are
  worth a refusal and which should degrade.
- Decide whether a repository's own `.packetcode/skills` should need the
  approval a `.claude/skills` one now does. Today it does not: the 2026-08-30
  gate exists to avoid opening a *new* automatic-loading surface across every
  repo that already ships `.claude/skills`, not to fence off a directory
  existing projects depend on. That leaves the gate looking like a general
  project-skill trust boundary when it is not — a hostile repo can still use
  the native layout. Tightening it breaks existing projects, so it needs to be
  a decision rather than a drift.
- Offer user-invocable skills through the ACP command catalogue. The ACP server
  already exposes Markdown prompt commands through `_packetcode/commands/list`
  and expands them in `session/prompt`; this remaining item is specifically
  about skills. It is blocked on the
  wire vocabulary: `CommandInfo.Source` is a closed `builtin`/`user`/`project`
  set that clients group menus by, and a builtin skill would arrive as a
  `builtin` entry — the one thing that catalogue promises never to emit.
  Extending the protocol comes first; `ListCommands` passes nil skills until
  then, so an ACP client's menu is missing verbs the TUI has.
- Reconsider commands-vs-skills precedence. packetcode gives a name collision
  to `commands/<name>.md`; Claude Code gives it to the skill. Deliberate, and
  marked as a divergence in the README rather than presented as the ecosystem
  rule — but a project carrying both resolves `/name` differently here than
  upstream, which is exactly the surprise a porting user cannot debug.

## MCP and Extensions

- [Streamable HTTP tools](mcp.md#streamable-http) now use
  [`packetcode-mcp-http-trust-v1`](mcp-http-trust-contract.md). Preserve the
  existing validator and test each new capability against its trust boundary.
- Add MCP resources/prompts only after their context and trust model is defined.
  **Split ruled 2026-08-14: resources yes, prompts no.** A resource can be
  delivered by a tool returning bounded tool-role content with the trust
  contract's labelled-untrusted-boundary treatment. An MCP *prompt* is
  server-supplied text intended to become a conversation message, and
  auto-injecting it is exactly what that contract forbids; the only safe shape
  is a slash command that inserts the text into the user's input buffer for a
  human to read and send. Both halves are stdio-only and neither weakens the
  contract.
- Do not scope MCP OAuth inside the Streamable HTTP work. It needs HTTP
  transport, adds a third credential mode beyond `none`/`bearer-env`, and a
  callback server is an **inbound listener** in an executable whose trust
  contract states it adds no network listener. It needs its own contract
  amendment covering token storage, refresh, and loopback redirect-URI binding.
- Add a declarative pack manifest and install/list/enable workflow for prompt commands, MCP, hooks, themes, and workflows.
- Surface MCP timeout, crash, and reconnect details consistently in transcripts and Agent View.
- Pass the manager's context to MCP children instead of `context.Background()`
  (`internal/mcp/process.go:27`). Audit finding F-14. `cmd.Cancel` can never
  fire today, so shutdown leans entirely on closing stdin and then
  `KillTree`. It works, which is why this is cosmetic rather than a bug —
  but it means the one mechanism designed to stop these processes is dead
  code, and the 2026-09-05 shutdown race in `client.go` sat next door to it.

## Providers and Local Models

- **OpenRouter first request.** Before discovery, the [adapter](../internal/provider/openrouter/openrouter.go)
  can assume tool support and a 128,000-token window. Start with an empty
  cache and a local catalog fixture for a smaller model without tools.
  Verify the first request respects its context and tool limits without
  opening the picker first. Cover unavailable metadata separately.
- **SubQ Savant live verification.** The [December 17 pilot](research/subq-tooling.md#live-subq-dispatch)
  received usage over a diagnostic HTTP/2 path. The [component review](research/subq-tooling.md#completed-coverage)
  reported zero cached input. The [transport fix](#subq-delivery-and-multiline-input)
  has offline coverage. With a separately authorized test account and
  synthetic inputs, verify live delivery, time to first token on long
  prompts, streamed usage receipts, tool replay, cache hits and billed
  costs near the context ceiling. Keep Snap out
  of generation benchmarks. The [native integration](research/subq-provider.md)
  shipped in v0.8.0. The [remediation checks](testing.md#subq-savant-remediation)
  cover subsequent fixes offline. PacketBench implementation is separate.
- Add sanctioned subscription-backed providers only when the provider publishes
  and supports a third-party integration path; otherwise use API-key providers.
  **GitHub Copilot parked until after v1** (ruled 2026-08-14). The engineering
  is largely done — `sugar_login.go` is a working, security-tested OAuth device
  grant and `codexauth.go` does refresh-token exchange with atomic write-back —
  so this is blocked only on a written answer to whether Copilot's published
  integration path sanctions a third-party terminal agent. Reputational risk,
  not technical.
- Validate [LM Studio discovery](providers.md#lm-studio) against real loaded
  models, including a model without tool training and parallel tool requests.
  Native metadata and isolated replay tests cannot guarantee model behavior.
  Evaluate adoption before adding discovery for llama.cpp, LiteLLM or MLX.
  Keep other endpoints available through explicit custom providers.
- Verify the MiniMax reasoning wire shape against a live key. The inline
  `<think>` path is implemented from the published tool-use guide, not from an
  observed response; confirm it, then decide whether to adopt
  `reasoning_split=true` + verbatim `reasoning_details` echo instead of
  reconstructing the tags.
- Compare MiniMax estimates with an authorized, redacted billing statement.
  Offline fixtures now exercise cached input and whole-request pricing at
  and above the M3 boundary. Account-specific discounts remain unverified.
- Map `/effort` onto MiniMax `thinking.type=disabled` so thinking can be turned
  off for cheap turns; MiniMax does not implement `ReasoningEffortController`.
- Evaluate `api.minimax.io/anthropic` as an alternate MiniMax transport, where
  thinking blocks are first-class and the existing Anthropic parser already
  handles them. Trade-off: MiniMax stops sharing `openaicompat`.

## Packet Computers

Product source: [packet-computers.md](packet-computers.md). Bounded Phase 1
ledger: [docs/packet-computers-loop.md](packet-computers-loop.md)
(PCMP1–PCMP10; PCMP9 cut 2026-08-14). PCMP1/PCMP2 shipped 2026-07-31. PCMP3 and a bounded foreground
direct-SSH backend shipped 2026-08-01: pinned persistent SSH/SFTP plus
root-confined core tools via `packetcode --computer <name>`. PCMP8 direct-SSH
routing shipped 2026-08-02 (`/spawn --computer <name>`, whole-workflow
placement, per-job SSH connections, fail-closed remote Git worktrees), and
PCMP10's `abandoned` terminal state shipped 2026-08-14. **PCMP9 is cut**; see
the ruling under Agents, Loops, and Workflows. Anything not genuinely resumed
is reported as abandoned.

- PCMP4/PCMP5 — daemon RPC plus heartbeat, so status stops being a stored value
  and becomes a probed one. **Scope ruled 2026-08-14: the daemon is
  session-scoped.** It exists to reach Packet Computers and dies with the app;
  it holds no durable job state (see the PCMP9 ruling above).
- **Ledger edit needed before PCMP4 starts:** replace the `--listen
  127.0.0.1:<port>` acceptance condition with an AF_UNIX socket on POSIX and a
  named pipe (or stdlib AF_UNIX) on Windows. PCMP4 carries two conditions —
  refuse non-loopback binds *and* write no credentials to disk — and loopback
  TCP is reachable by every local UID, so satisfying the first that way forces
  an auth token that breaks the second. A socket at `0600` inside a `0700`
  directory gets both from filesystem permissions and makes the loopback rule
  structural rather than a validation check a config path or `--network host`
  can regress. There is no network listener anywhere in production code today,
  so nothing is being migrated. Carry two caveats: SSH forwarding needs
  `AllowStreamLocalForwarding` on the remote sshd and must fail with a clear
  diagnostic rather than a hang; and try stdlib AF_UNIX on Windows before
  reaching for `go-winio`.
- Use the ownership semantics from [v0.9.0 item 2](#shipped-in-v090) for future daemon recovery.
  Same-project ownership is a local requirement independent of PCMP4.
- Finish PCMP6/PCMP7 daemon parity: the foreground direct-SSH backend now
  supplies host verification and `RuntimeBackend` for core tools, but the
  planned SSH-forwarded daemon transport, backend parity suite, and remote code
  intelligence remain open. "Reconnect semantics" here means recovering a
  dropped transport *within* one session — reconnect after the app exits is out
  of scope per the PCMP9 ruling.
- PCMP10 remote cancellation evidence is implemented for supervised SSH
  process groups. Keep [the verification contract](feature-packet-computers.md)
  conservative for unsupported hosts, lost replies and detached descendants.
  Extend coverage for site-specific policies and interruptions across machines.
- Add a generation-aware SSH connection manager only with a no-replay rule for
  writes/commands; current jobs intentionally own independent connections.
- Add asynchronous remote project workflow discovery and an explicit
  workflow-scoped shared-worktree contract. Today write steps are isolated and
  exchange summaries, not unmerged filesystem state.
- Defer managed cloud machines, snapshots, and process supervision until the
  local/SSH contracts are stable.

## Packet Control

**Split to PacketADE 2026-07-31.** Packet Control Phases 1–2 are implemented
in PacketADE (`D:\projects\PacketADE\dev\packet-control-loop.md`, CTL1–CTL9),
because evidence bundles need a viewer and PacketADE already has the diff,
review-gate, and Flight surfaces to show them in. See
[packet-computers.md](packet-computers.md) for the product definition.

- No packetcode work is scheduled. If Control is later wanted in the TUI, it
  must consume CTL1's manifest schema rather than defining a second evidence
  format.

## Security and Trust

- Define shared policy axes for filesystem, shell, network, MCP, browser, desktop, secrets, and remote computers.
- Add redaction tests to future control evidence when its format is defined.
  Existing synthetic fixtures cover HTTP errors, split provider deltas,
  command output and stored job artifacts. Include new encodings when a
  service introduces them. Arbitrary transformations can escape detection.
- Keep Bypass Permissions explicit, visible, outside the normal Shift+Tab cycle, and subordinate to deny rules.
- Treat remote/browser/desktop content as untrusted evidence rather than instructions.
- Add substring or regex command matching to permission rules. Today there is
  only exact `command` and `command_prefix`, which is a narrow vocabulary for
  expressing "never run this".
- Widen the hook matcher from exact-tool-name-or-`*` to globs, reusing
  `permissions.toolPatternMatches` so hooks and permission rules share one
  pattern language.
- Consider hook verdicts beyond block and context injection — rewrite tool
  input and auto-approve. **Sequencing is the security design:** `PreToolUse`
  currently fires *after* the policy decision, so a rewrite bolted onto that
  call site would be evaluated against no policy at all. Move the hook above
  the first `Decide`, keep deny as an absolute floor over any hook verdict, make
  both mutating verdicts opt-in per hook, and assert that a rewrite lands before
  the approval prompt renders.

- Decide whether unchecked type assertions in tests should stay exempt from
  errcheck. `.golangci.yml` keeps `check-type-assertions` on for shipping
  code and excludes it under `_test.go` only, by matching errcheck's
  unnamed message. The reasoning was that a panicking assertion in a test
  already fails the test and names the offending type, so rewriting ~40
  inline assertions like `assert.Equal(t, root, tool.(*ReadFileTool).Root)`
  into two-statement checked forms costs readability for no safety.
  Unchecked *errors* are still enforced in tests. It is one config block to
  reverse if the project would rather have the rewrites.
- Revisit [ACP input ownership](audit/acp-stdio-2026-12-17.md) before
  introducing a new editor integration, service or relay.

## Code Health

- Trim essay-style comments outside the TUI. `internal/app` and `internal/ui`
  were done on 2026-12-12 (rhetorical framing and bug-history narration cut,
  reasoning kept). About 155 comment blocks of eight or more lines remain,
  concentrated in `internal/skills`, `internal/acp`, `cmd/packetcode/acp.go`,
  `internal/jobs`, `internal/mcp` and `internal/tools`. Many carry security
  reasoning, so trim one package at a time and prove each pass is
  comment-only by comparing the files with comments stripped.

## PacketADE Integration and BridgeCode-Plus

Approved 2026-07-27. The cross-repository source of truth is
`D:\projects\PacketADE\dev\bridgemind\packetcode-bridgecode-loop.md` (PC1–PC10).
The evidence audit and bounded follow-up ledger are
[`docs/bridgecode-feature-truth-2026-07-27.md`](bridgecode-feature-truth-2026-07-27.md)
and
[`docs/bridgecode-plus-hardening-loop-2026-07-27.md`](bridgecode-plus-hardening-loop-2026-07-27.md).

- Complete the signed clean-machine release matrix and packaged PacketADE
  compatibility gates when published artifacts/runners exist.
- Consume PacketAgent's versioned durable-handoff contract when that sibling
  runtime publishes it; do not create a competing PacketCode daemon contract.
- Preserve PacketCode as an independently installable product; durable execution
  after its originating app closes belongs to PacketAgent. **This line governs
  (ruled 2026-08-14):** it was in tension with PCMP4/5/9, which committed to a
  packetcode daemon retaining job state across a restart. The tension is
  resolved in favour of this rule — PCMP9 is cut and the daemon is
  session-scoped. See Agents, Loops, and Workflows.

## Shipped in v0.9.0

The December 16 review compared Codex CLI, Claude Code, Gemini CLI, GitHub
Copilot CLI, OpenCode, Crush and Aider against PacketCode. The table records
the completed sequence. The parallel SSH P1 covers supervised process
groups. Detached descendants remain outside that guarantee. See
[test coverage](testing.md#workspace-and-context-regressions), the
[OpenSSH checks](testing.md#openssh-and-git-worktrees) and the limits under
[Packet Computers](#packet-computers).

| Order | Priority | Scope and acceptance |
| --- | --- | --- |
| 1 | P1 | **Isolate sessions and workspaces.** On resume, fork, rewind, new chat or replacement after deletion, isolate temporary grants, bypass, shell handles, todos, queued inputs and loops. Preserve deny rules. Exercise local, worktree and SSH transitions. |
| 2 | P1 | **Protect concurrent instances.** Verify ownership before recovering persisted jobs. A second terminal in the same project must leave live or uncertain owners alone. Allow explicit resubmission after confirmed interruption. |
| 3 | P1 | **Surface provider refusals.** Handle split and terminal-only Responses refusals, including mixed tool events. Keep usage once and prevent retries, tool execution and false success. |
| 4 | P1 | **Project-aware sessions.** Add `/new`, `--continue` and searchable, project-aware `/resume`. Separate worktrees and SSH targets. Exclude empty, job and unbound histories from automatic selection. Preserve explicit legacy access and the view-only `/clear`. |
| 5 | P1 | **Trusted project guidance.** Discover root and nested `AGENTS.md` in scope. Inspect sources, refresh and disable through `/instructions`. Review changes before activation. Keep trust independent of permission bypass and compare existing project skills, commands and workflows. |
| 6 | P1 | **Understand and recover context.** Show local estimates by category alongside available provider counts in `/context`. Preview compaction and retain a bounded per-session recovery copy. Restore without replaying tools or duplicating usage. |
| 7 | P2 | **Editable queue.** `/queue` edits, reorders and reclaims drafts. Cancellation pauses unsent drafts until explicit resume. Generated loop, goal and plan entries remain protected. |
| 8 | P2 | **Interactive questions.** `ask_user` and `/answer` support choices, free text, skipping, cancellation and five-minute timeouts for foreground and background agents, including read-only jobs. Answers grant no tool permissions. |
| 9 | P2 | **Plan review and verification.** Review, revise and approve a revision before explicit implementation. Confirm each local shell command separately. Inspect exit status and evidence for passed, failed and unverified checks. |
| 10 | P2 | **Image attachments.** Stage local screenshots with `/image` and explicitly send a single turn to a verified vision model. Keep pixels out of saved history. |
| 11 | P2 | **Native web search.** Opt into `web_search` with a Brave key. Preview queries under the default policy and use bounded, untrusted results with source links. |
| 12 | P2 | **Repository map.** `/map` and the read-only `repo_map` tool rank paths and symbols within a conservative token budget and apply workspace exclusions. |
| 13 | P2 | **Approval navigation and explanations.** Page through tall requests, keep decisions accessible on resize and explain literal shell commands, including compound commands, without execution. |
| 14 | P2 | **Provider metadata and usage receipts.** Support offline metadata, explicit refresh, per-request tiers, cached input and unknown rates. Replay sanitized usage across the tier boundary. |
| 15 | P2 | **Headless progress.** `run --jsonl` emits versioned progress and a final result. Keep tool payloads, reasoning and raw errors out of the stream. |
| 16 | P2 | **MCP tool selection.** `/mcp select` and `/mcp budget` apply to saved chats, request estimates, advertised schemas and execution. Native tools and permissions remain independent. |
| 17 | P2 | **LM Studio discovery.** Opt into bounded loopback probes for loaded text instances. Use their reported context and tool capabilities, preserve custom providers and recheck before generation. |
| 18 | P3 | **Optional OS sandbox profiles.** Confine local Linux shell commands and jobs with Bubblewrap. Check prerequisites, refuse unsupported launches and document [containment limits](security.md). |
| 19 | P3 | **Streamable HTTP MCP.** Enforce the [approved contract](mcp-http-trust-contract.md) during discovery, approval, tool calls and manual reconnect. Keep OAuth separate. |

### Comparison notes from December 16

These references explain the priority decisions. Use PacketCode's own
implementation and permission model.

- [Codex 0.178.0](https://github.com/openai/codex/releases/tag/rust-v0.178.0)
  and [OpenCode 2.5.1](https://opencode.ai/changelog/v2.5.1) informed the
  session isolation and refusal tests.
- [Claude Code sessions](https://code.claude.com/docs/en/sessions),
  [Codex project guidance](https://developers.openai.com/codex/guides/agents-md/),
  [Copilot CLI instructions](https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/add-custom-instructions)
  and [Gemini trusted folders](https://geminicli.com/docs/cli/trusted-folders/)
  informed the separation of workspace, guidance and tool authority.
- [Claude Code commands](https://code.claude.com/docs/en/commands) and
  [OpenCode compaction](https://opencode.ai/docs/compaction/) informed
  context visibility. Recovery took precedence over queue editing because
  compaction replaces saved history.
- For items 7–9, compare [Claude Code interactive mode](https://code.claude.com/docs/en/interactive-mode),
  [Gemini questions](https://geminicli.com/docs/tools/ask-user/),
  [Gemini planning](https://geminicli.com/docs/cli/plan-mode/) and
  [Aider verification](https://aider.chat/docs/usage/lint-test.html).
- Later work draws on [Aider repository maps](https://aider.chat/docs/repomap.html),
  [Crush provider updates](https://crush.charm.land/advanced/provider-updates/),
  [Codex headless output](https://developers.openai.com/codex/noninteractive/)
  and [OpenCode MCP configuration](https://opencode.ai/docs/mcp-servers/).
