# Backlog

PacketCode is pre-1.0. Reconciled against source on 2026-12-16. The queue
below tracks outstanding work. The [changelog](../CHANGELOG.md#unreleased)
tracks implemented changes awaiting a release. Dated design
decisions and test evidence explain the scope of the open items.

Several items below came from reading two upstream agents against this tree.
[`docs/research/upstream-adoption-plan.md`](research/upstream-adoption-plan.md)
carries the evidence, effort, risk, and sequencing, plus the list of things
deliberately **not** taken and why; the per-upstream notes are
[`upstream-opencode.md`](research/upstream-opencode.md) and
[`upstream-crush.md`](research/upstream-crush.md). crush is FSL-licensed
and packetcode competes with it, so those documents are written as clean-room
specifications: implement from them with the upstream source closed, and never
copy its code or prompt text.

## Priorities and acceptance criteria

P0 blocks publication. P1 is next, P2 is planned and P3 needs a design
decision or an external dependency. This is the local engineering backlog.

| Area | Priority and status | Completion criteria and dependencies |
| --- | --- | --- |
| Release blockers | P0 · per release | Complete the [clean native checks](testing.md#publication-gate) and verify the signed artifacts on the exact release commit. |
| Reliability and daily use | P1 · implemented, unreleased | Items 1–6 in [the agreed sequence](#agreed-implementation-order) have local regression coverage. Continue with items 7–9 in order. |
| Remote workspaces | P1 · implemented for supervised groups | [OpenSSH and worktree checks](testing.md#openssh-and-git-worktrees) cover remote child termination and transport reuse. Detached descendants remain outside the guarantee. |
| Infrastructure | P2 · needs credentials | Validate signed, notarized Mac and Authenticode Windows binaries on clean machines. Depends on certificate access and a Windows signing integration. |
| Interface and accessibility | P2 · planned | Add tall approval and narrow-screen keyboard cases before migrating terminal libraries. Validate POSIX and Windows console behavior. |
| Features | P2 · planned | Cover queue edits and workflow pipelines with explicit confirmation and recovery tests. |
| Testing and docs | P2 · planned | Exercise first-run through session resume and refresh the manual from those verified interactions. Use disposable accounts or offline fixtures. |
| Technical debt | P2 · planned | Compare both filesystem confinement implementations on symlinks and non-regular files before consolidating. Upgrade Go after compatible lint tooling is available. |
| Future integrations | P3 · deferred | HTTP MCP has an approved trust contract. Daemon work and durable handoff have separate cross-project dependencies. |

## Agreed implementation order

The December 16 review compared Codex CLI, Claude Code, Gemini CLI, GitHub
Copilot CLI, OpenCode, Crush and Aider against PacketCode. This ordering takes
precedence across the topic sections below. Items 1–6 and the parallel SSH
P1 are implemented in [Unreleased](../CHANGELOG.md#unreleased). See
[test coverage](testing.md#workspace-and-context-regressions) and the limits
under [Packet Computers](#packet-computers). The release gate still applies.

| Order | Priority | Scope and acceptance |
| --- | --- | --- |
| 1 | P1 | **Isolate sessions and workspaces.** On resume, fork, rewind, new chat or replacement after deletion, isolate temporary grants, bypass, shell handles, todos, queued inputs and loops. Preserve deny rules. Exercise local, worktree and SSH transitions. |
| 2 | P1 | **Protect concurrent instances.** Verify ownership before recovering persisted jobs. A second terminal in the same project must leave live or uncertain owners alone. Allow explicit resubmission after confirmed interruption. |
| 3 | P1 | **Surface provider refusals.** Handle split and terminal-only Responses refusals, including mixed tool events. Keep usage once and prevent retries, tool execution and false success. |
| 4 | P1 | **Project-aware sessions.** Add `/new`, `--continue` and searchable, project-aware `/resume`. Separate worktrees and SSH targets. Exclude empty, job and unbound histories from automatic selection. Preserve explicit legacy access and the view-only `/clear`. |
| 5 | P1 | **Trusted project guidance.** Discover root and nested `AGENTS.md` in scope. Inspect sources, refresh and disable through `/instructions`. Review changes before activation. Keep trust independent of permission bypass and compare existing project skills, commands and workflows. |
| 6 | P1 | **Understand and recover context.** Show local estimates by category alongside available provider counts in `/context`. Preview compaction and retain a bounded per-session recovery copy. Restore without replaying tools or duplicating usage. |
| 7 | P2 | **Editable queue.** Edit, reorder and reclaim drafts. Park cancelled prompts safely, require explicit resume and protect loop and goal metadata. |
| 8 | P2 | **Interactive questions.** Add `ask_user` with choices, free text, cancellation and timeouts for foreground and background agents, including read-only jobs. Keep questions independent of approvals. |
| 9 | P2 | **Plan review and verification.** Review, revise and approve plans separately from shell authority. Report approved local checks, exit status and evidence as passed, failed or unverified. The `/plan off` message now correctly describes restoring the previous profile. |

### Following the first nine

1. P2 — Opt-in screenshot and image attachments for verified vision models.
2. P2 — Native web search alongside URL fetch, with source links and untrusted results.
3. P2 — A repository map bounded by a token budget, respecting workspace exclusions.
4. P2 — Keyboard scrolling for tall approvals and command-aware `/permissions explain`.
   Test compound commands, narrow windows and resize before a terminal library migration.
5. P2 — Reliable provider metadata, tiered per-request pricing and usage receipts
   backed by sanitized replay fixtures. Prioritize existing providers.
6. P2 — Versioned JSONL progress for headless automation with redacted errors.
7. P2 — Per-session MCP tool selection and schema token budgets.
8. P2 — Opt-in LM Studio discovery with verified capabilities and bounded probes.
9. P3 — Optional OS sandbox profiles with clear containment limits.
10. P3 — Streamable HTTP MCP under the [approved contract](mcp-http-trust-contract.md).
    OAuth requires a separate amendment.

Defer persistent daemons, major terminal rewrites, speculative providers,
unrestricted executable plugins and large autonomous orchestration projects.
Durable execution belongs to PacketAgent.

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
- Add end-to-end smoke coverage for first-run setup, provider switching, session resume, approvals, background jobs, workflows, and MCP.
- Keep provider catalogs, pricing, context windows, and tool-capability metadata
  current; prefer live discovery when authoritative. **Decided 2026-08-14: fetch
  models.dev with stdlib, do not import `charm.land/catwalk`.** Catwalk pulls
  prometheus and protobuf for what
  is 70 lines of stdlib HTTP, has no `mistral` entry, prices MiniMax-M3 at the
  long-context tier, and has no tiered-pricing field at all — so it structurally
  cannot express the MiniMax billing item below. models.dev carries the tiers
  and cached rates verbatim. Ship a trimmed embedded snapshot as the offline
  fallback (~150 KB) so the single-binary property holds and startup never
  blocks on the network; precedence is user config > live catalog > snapshot >
  today's hand tables.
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

- Evaluate matching across wrapped lines in transcript search. Current
  results are per visible line. Keep the displayed position stable during
  resize and streaming updates before widening the matching scope.
- Follow item 7 for queue editing and recovery. List, drop and clear already ship.
- Improve visibility when cancellation is draining a provider or child process that has not exited yet.
- Add golden coverage for very tall approval/tool blocks.
- Continue comparing lifecycle states against Claude Code while preserving packetcode provider colors and multi-provider controls.
- Migrate to Bubble Tea v2 for enhanced keyboard reporting (including true
  Shift+Enter where supported) and synchronized-output rendering, preserving
  the committed inline/native-scrollback, no-mouse, and PTY safety contract.

## Context and Cost Efficiency

- Native preflight is opt-in for Anthropic Messages, Gemini and API-key OpenAI Responses. Verify a matching structured count endpoint or tokenizer before extending coverage to other routes.
- Review result count caps on `search_codebase` and `list_directory`.
  Foreground shell output now uses the session spill store.
- Preserve/replay encrypted Codex reasoning items for multi-turn continuity if the subscription backend requires them; never attempt to display opaque reasoning.

## Agents, Loops, and Workflows

- Add explicit workflow pipeline stages beyond the current ordered
  phases/steps and step-level verifier/retry contract.
- Add a broader versioned example workflow library.
- **Ruled 2026-08-14: packetcode does not resume jobs across a restart.** Durable
  execution after the originating app closes belongs to PacketAgent, so PCMP9 is
  cut rather than deferred. An interrupted job can be explicitly re-run via
  `/jobs resubmit` (PCH4, 2026-07-31), which starts a new job and never claims
  the old process resumed. That remains the whole story; "jobs survive restart"
  must not be claimed by this repo at all. The honest reporting of an
  interrupted job is now carried by the `abandoned` state under Packet
  Computers, promoted from PCMP9 precondition to the primary terminal state and
  shipped 2026-08-14 as PCMP10.
- Let background agents request user clarification through Agent View. Routing
  half-exists: `jobApprover` already forwards to `uiApprover.PromptApproval`.
  **Two of the four obstacles were cleared 2026-09-03.** The approver is now a
  priority queue of id-bound envelopes rather than one slot, so a question can
  no longer head-of-line-block every approval from every job; and
  `Snapshot.AwaitingApproval`/`AwaitingAnswer`/`Blocked` give Agent View and
  the workflow view a distinct signal, rendered distinctly today.
  Two remain, and both are policy decisions rather than plumbing. Read-only
  jobs are still refused before reaching the parent approver, which is correct
  for a *tool* approval and wrong for a *question* — a read-only job is
  precisely the one that should be able to ask. And there is still no timeout,
  so a blocked question holds a slot out of `background_max_concurrent`
  indefinitely; the queue now drops an envelope whose context expires, so
  adding one is mechanical once someone picks the duration. `NeedsInput` and
  `NeedsApproval` are already set independently in `internal/jobs/worker.go`;
  a real question path must set `NeedsInput`, which nothing does yet.
- Add optional live sub-agent transcript streaming without injecting it into foreground model context.

## Tools, Execution, and Code Intelligence

Most of this section came out of the upstream research in
[`docs/research/`](research/upstream-adoption-plan.md); that plan carries
the evidence, effort, and risk for each item.

- Add a per-session byte budget for undo backups. Startup already prunes
  inactive backup trees by age (14 days by default), and deleting a session
  removes its backups. Preserve undo for the active session.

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
- Expose `doctor` as a read-only self-diagnostic tool. `buildDoctorReport`
  already emits a versioned structured report with redaction, so this is a thin
  adapter that turns "it's broken" into a self-diagnosing session. Move the
  checks out of `cmd/` first — `internal/doctor/` is an empty directory — and
  give the model-facing surface its own redaction test.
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

- Implement Streamable HTTP MCP against the approved
  [`packetcode-mcp-http-trust-v1`](mcp-http-trust-contract.md) contract and
  existing fail-closed validator. Do not add a second policy or weaken exact
  origin/address, redirect, credential, provenance, approval, or reconnect
  rules.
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

- **SubQ Savant live verification** requires a separately authorized test
  account and synthetic inputs. Check streamed usage, tool replay, cache
  hits, actual pricing and latency near the context ceiling. Keep Snap out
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
- Expand Ollama pull progress, cancellation, and model-removal management.
- Add optional MLX/local-runtime backends only if they can match the native tool
  and streaming contracts without weakening Ollama's zero-config path. LM
  Studio, llama.cpp, and LiteLLM are already usable through the `custom`
  provider; the missing half is zero-config discovery — probe the well-known
  ports and register what answers, reusing Ollama's existing capability
  enrichment. The constraint above is the trap: a server that advertises tool
  support but mangles parallel tool calls is worse than no discovery, because it
  silently degrades a working setup. Gate on a real capability probe, default
  tool support to false when unverified, put discovery behind an opt-in config
  key so a stray listener cannot hijack a provider list, and use a short client
  timeout so a dead endpoint cannot delay startup. One file per runtime; ship LM
  Studio first and stop if it does not earn its keep.
- Add provider-specific output/reasoning controls to the model picker when the upstream catalog exposes them.
- Verify the MiniMax reasoning wire shape against a live key. The inline
  `<think>` path is implemented from the published tool-use guide, not from an
  observed response; confirm it, then decide whether to adopt
  `reasoning_split=true` + verbatim `reasoning_details` echo instead of
  reconstructing the tags.
- Verify MiniMax cached-input and long-context billing against receipts.
  The shared OpenAI-compatible client already parses cached token counts.
  Check provider-specific wire fields, rates and whole-request pricing at
  tier boundaries with sanitized fixtures.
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
- Use the ownership semantics from P1 item 2 for future daemon recovery.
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
- Add audit events for live permission-mode changes and remembered approvals.
- Keep Bypass Permissions explicit, visible, outside the normal Shift+Tab cycle, and subordinate to deny rules.
- Treat remote/browser/desktop content as untrusted evidence rather than instructions.
- Decide whether `ask` command-prefix rules should hold across compound
  commands. The deny direction was fixed 2026-08-14, but the same
  allow-direction refusal still applies to `ask` rules, so under a permissive
  profile `git status; :` falls through to allow where `git status` would
  prompt. Lower severity than the deny bypass and currently pinned by
  `TestPolicy_CommandPrefixMatchesFields`, so changing it is a deliberate
  decision rather than a bug fix.
- Add substring or regex command matching to permission rules. Today there is
  only exact `command` and `command_prefix`, which is a narrow vocabulary for
  expressing "never run this".
- Collapse the two filesystem-confinement implementations.
  `internal/tools/safefs.go` is largely superseded by
  `internal/computers/local_backend.go`, which every core tool actually routes
  through, and their semantics differ slightly. Two jails with one purpose is a
  place for a gap to hide.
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
- Answer audit question U1: can anything other than a same-user editor write
  the stdin of `packetcode acp`? F-09 is medium or high depending on the
  answer, because an ACP client may choose any absolute `cwd` and supply
  arbitrary MCP `command` and `env`, which the server then execs. The
  evidence needed is PacketADE's launch code — whether it spawns the process
  itself and owns both pipe ends — plus any service unit or socket wrapper
  around `packetcode acp` anywhere.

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
