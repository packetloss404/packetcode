# Completed PacketCode work

See the [active backlog](backlog.md) for the release checklist and remaining verification.
The P1 and P2 numbers below identify the original implementation batches on main through `f7d9914`.

## P1 reliability and correctness

The [Savant review](#savant-review-follow-up) records what was reproduced
and how to verify each fix. The [active checklist](backlog.md#release-v0100)
tracks publication separately.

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
| 11 | [Signed self-updater](releases.md#self-updates) | **Implemented on main.** Native installation, rollback and restart checks remain part of [release verification](backlog.md#release-v0100). |

## P2 product improvements

The 20 changes were peer reviewed and integrated on main. Each row links to
the user flow or its evidence. Live checks still open are marked below.
The [verification record](p2-progress.md) gives the test scope and limits.

| Order | Result | Verification |
| --- | --- | --- |
| 1 | [Zed 1.33.0 with local ACP](research/gui-integrations.md#disposable-zed-check) | Approved and denied edits, stopped a stream, reopened the chat and checked history. |
| 2 | [Unsaved jobs and retry](p2-workflows.md#job-records) | Failed writes set the badge and durable saves clear it. |
| 3 | [Configuration draft diff](p2-providers.md#review-a-configuration-draft) | Only schema labels and change types appear. |
| 4 | [Provider-switch preview](p2-providers.md#preview-a-provider-switch) | Compared history, reasoning eligibility and offered tools with a recorded request. |
| 5 | [Workflow receipts](p2-workflows.md#workflow-receipt) | Checked original workspace, first failure, pending stops and delivered results. |
| 6 | [Session health](p2-workflows.md#session-health) | Checked concurrent edits, unknown usage and ledger differences. |
| 7 | [Evidence Preview](manual.md#preview-evidence-or-review-a-revision) | Verified excerpts on the request, drift rejection, citations and one-turn lifetime. |
| 8 | [Patch Trial](patch-trial.md) | Compared a pinned regression and guard in Go. Skipped, missing or changed cases are inconclusive. |
| 9 | [Repository Review](manual.md#preview-evidence-or-review-a-revision) | Checked HEAD, coverage and exclusions, tool-free component jobs and bounded synthesis. |
| 10 | [Checkpoint coverage](p2-workflows.md#rewind-coverage) | Checked capture counts, exclusions and budget limits. |
| 11 | [Local MCP resources](mcp.md#local-resources) | Checked size bounds, approval, URI selection, timeouts and reconnect status. |
| 12 | [Skill arguments and opt-in ACP discovery](advanced-guide.md#acp-server-surface) | Checked trusted interpolation, menu precedence and compatibility. |
| 13 | [Declarative packs](plugins.md#local-extension-packs) | Checked local install, listing, activation, changed files and executable consent. |
| 14 | [Workflow templates](workflows.md#runnable-examples) | Ran three versioned examples with scripted providers. |
| 15 | [SSH leases](p2-workflows.md#remote-jobs) and [shared worktrees](workflows.md#reading-a-candidate-worktree) | [OpenSSH](testing.md#openssh-and-git-worktrees) verified exclusive use, idle reuse and reader scope. Fixtures covered no replay and registration changes. **Open** — site-specific networks. |
| 16 | [First request metadata and native counts](p2-providers.md#first-generation-and-native-counts) | Local checks passed. **Open** — authorized SubQ delivery, caching and billing. |
| 17 | [Model controls and runtime fallback](p2-providers.md#minimax-and-sugar) | Fixture checks passed. **Open** — real LM Studio instances and MiniMax account checks. |
| 18 | [Permission selectors](configuration.md) and [hook globs](hooks-and-statusline.md) | Checked explicit denies, empty selectors and matching. |
| 19 | [Terminal compatibility](supported-terminals.md#p2-verification-on-macos) | Checked clear, multiline jobs, paste, resize and tmux scrollback. **Open** — native emulator matrix. |
| 20 | [Nested 404 skip link](../tests/site/site.spec.js) | Chromium desktop and mobile kept the current page and focused main. |

## Completed work on main

The [pipeline stages](workflows.md#pipeline-stages) guidance in the
[offline manual](packetcode-manual.html#pipeline-stages) and
[advanced guide](advanced-guide.md#9-workflows-and-loops) was corrected.
The [browser regression](../tests/browser/manual.spec.js) checks the
instructions and feature table together.

### Implemented since v0.9.1

1. **[Offline end-to-end coverage](testing.md#offline-interactive-restart).**
   Three interactive launches verify setup, switching providers, MCP selection,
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
These offline checks passed on Windows and WSL. [Live SubQ verification](backlog.md#providers-and-local-models)
remains open.

## Savant review follow-up

These checks support the [P1 implementation](#p1-reliability-and-correctness).
See the current [implementation order](backlog.md#agreed-implementation-order). The [December 17 handoff](handoff.md#december-17-savant-review-follow-up),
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

The [P2 work](#p2-product-improvements) combined the
[component proposals](research/subq-tooling.md#best-feature-ideas-from-the-synthesis)
and [pilot proposals](research/subq-tooling.md#best-feature-ideas-from-the-run).
See the [verification record](p2-progress.md) for the scope of each implementation.

| Proposal | First proof |
| --- | --- |
| [Evidence Preview](research/subq-tooling.md#evidence-preview) | Show selected ranges, omissions and estimated input. Verify citations against the exact excerpts sent and reject a stale preview. |
| [Patch Trial](research/subq-tooling.md#patch-trial) | Run the same named regression and guard tests before and after a patch. A skipped or unmatched test cannot establish a fix. |
| [Repository Review](research/subq-tooling.md#repository-review) | Pin a commit, record coverage and exclusions, then synthesize bounded component reviews. Separate reproduced defects, hypotheses and ideas. Benchmark whole-source input before making it a default. |

## Shipped in v0.9.0

The December 16 review compared Codex CLI, Claude Code, Gemini CLI, GitHub
Copilot CLI, OpenCode, Crush and Aider against PacketCode. The table records
the completed sequence. The parallel SSH P1 covers supervised process
groups. Detached descendants remain outside that guarantee. See
[test coverage](testing.md#workspace-and-context-regressions), the
[OpenSSH checks](testing.md#openssh-and-git-worktrees) and the limits under
[Packet Computers](backlog.md#packet-computers).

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
