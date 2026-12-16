# Backlog

packetcode is pre-1.0. This file contains only work that has not shipped; completed work belongs in [CHANGELOG.md](../CHANGELOG.md).
Last reconciled against the code on 2026-12-12: shipped entries were removed
(they remain in the changelog and in Git history) and the remaining items were
re-checked against the tree.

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

No open GitHub issues or PRs were found at the start of the 0.7 review on
2026-12-12. Track the work here. P0 blocks publication, P1 is next, P2 is
planned and P3 awaits a design decision or external dependency. The sections
below retain implementation evidence, decisions and scope limits.

| Area | Priority and status | Completion criteria and dependencies |
| --- | --- | --- |
| Release blockers | P0 · per release | Complete the [clean native checks](testing.md#publication-gate) and verify the signed artifacts on the exact release commit. |
| Security and reliability | P1 · implemented in source | Synthetic tests cover hook and status-line output, job artifacts and provider streams on success and failure. See [redaction coverage and limits](security.md#output-redaction). |
| Bugs | P1 · covered in source | [Lifecycle checks under load](testing.md#lifecycle-checks-under-load) cover slow disk syncs, CPU contention, cancellation, retries and separate MCP and Git deadlines. |
| Remote workspaces | P1 · covered in source | [Controlled SSH tests](testing.md#ssh-cancellation-and-late-replies) cover stalled setup, channel isolation, late replies and disconnect after rename. [OpenSSH and Git checks](testing.md#openssh-and-git-worktrees) cover worktree isolation, SFTP replacement and connection reuse after cancellation. Remote process supervision remains open. |
| [SubQ Savant](#providers-and-local-models) | P1 · released in v0.8.0 | PacketCode integration and handoff are complete. Confirm service behavior separately before reporting live benchmark results. |
| Infrastructure | P2 · needs credentials | Validate signed, notarized Mac and Authenticode Windows binaries on clean machines. Depends on certificate access and a Windows signing integration. |
| Performance | P2 · covered in source | [Context accounting](testing.md#context-token-accounting) keeps bounded numeric samples and compares opt-in [provider counts](providers.md#native-input-token-counts) with the local compaction estimate. |
| Interface and accessibility | P2 · planned | Add tall approval and narrow-screen keyboard cases before migrating terminal libraries. Validate POSIX and Windows console behavior. |
| Features | P2 · planned | Cover queue edits, worktree cleanup and workflow pipelines with explicit confirmation and recovery tests. |
| Testing and docs | P2 · planned | Exercise first-run through session resume and refresh the manual from those verified interactions. Use disposable accounts or offline fixtures. |
| Technical debt | P2 · planned | Compare both filesystem confinement implementations on symlinks and non-regular files before consolidating. Upgrade Go after compatible lint tooling is available. |
| Future integrations | P3 · deferred | Resolve protocol ownership and trust boundaries before remote MCP, a session daemon or durable handoff. Follow the linked contracts and cross-project dependencies below. |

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

## Coding CLI priorities (2026-12-15)

The six P1 and six P2 items have initial implementations in source as of
2026-12-16. See the [manual](manual.md#side-questions-and-forks) for examples
and [usage tracking](manual.md#cost) for accounting limits. Review accepts bounded local patches. File rewind covers
verified native edits in the current run. Full worktree snapshots, including
shell changes, remain open below.

| Priority | Feature | Acceptance criteria |
| --- | --- | --- |
| P1 | `/diff` | Browse staged, unstaged and untracked files across the local worktree. Show change counts and open a bounded, searchable patch without sending it to a provider. |
| P1 | `/review` | Launch the built-in read-only review directly. Prioritize actionable regressions and security findings with file references. Keep minor findings opt-in. |
| P1 | Mid-turn steering | Deliver a correction at the next safe model boundary. Keep ordinary queued prompts separate, honor prompt hooks and report delivery or cancellation. |
| P1 | Session-only model switching | Let the picker and exact IDs change the current session without replacing saved defaults. Recover the choice on resume. |
| P1 | Rate-limit awareness | Show retry countdowns and known reset times. Distinguish temporary throttling from exhausted credit and avoid replaying uncertain requests. |
| P1 | `/rewind` | Preview a conversation checkpoint and confirm before restoring. Offer optional file recovery with conflict checks and clear coverage limits. See [snapshot work](#tools-execution-and-code-intelligence). |
| P2 | `/btw` | Answer a read-only side question without interrupting a turn or injecting the answer into its context. Report separate usage. |
| P2 | `/fork` | Branch from a saved conversation, optionally in a new Git worktree. Preserve the original and enforce workspace and permission boundaries. |
| P2 | `/goal` | Track explicit completion criteria, progress and stopping conditions through follow-up turns. Respect cancellation, budgets and no-progress checks. |
| P2 | `/stats` | Show daily usage, model comparisons, cache counts and cost trends using local numeric history. Label missing data. |
| P2 | `/reasoning` summaries | Separate provider-supported summary detail (off, concise, detailed) from tool verbosity and reasoning effort. Default to quiet. |
| P2 | `/limits` | Show provider-reported limits separately from local monthly budgets and configurable spending warnings. Label unsupported data. |

Remaining P2 verification includes real provider summary availability and
limit headers. Goal completion depends on the model's report. Tests use
synthetic responses and disposable local repositories.

## TUI and Interaction Parity

- Evaluate matching across wrapped lines in transcript search. Current
  results are per visible line. Keep the displayed position stable during
  resize and streaming updates before widening the matching scope.
- Add queue reorder/edit controls; list, drop, and clear already ship.
- Improve visibility when cancellation is draining a provider or child process that has not exited yet.
- Add golden coverage for very tall approval/tool blocks.
- Continue comparing lifecycle states against Claude Code while preserving packetcode provider colors and multi-provider controls.
- Migrate to Bubble Tea v2 for enhanced keyboard reporting (including true
  Shift+Enter where supported) and synchronized-output rendering, preserving
  the committed inline/native-scrollback, no-mouse, and PTY safety contract.

## Context and Cost Efficiency

- Native preflight is opt-in for Anthropic Messages, Gemini and API-key OpenAI Responses. Verify a matching structured count endpoint or tokenizer before extending coverage to other routes.
- The session retains the latest 32 request samples for diagnostics. [Fixture checks](testing.md#context-token-accounting) cover cache subsets, reasoning, missing counts, compaction and billing separation.
- Raise or remove `execute_command`'s own output cap (`maxExecOutputBytes`,
  100 KiB). It discards bytes before `internal/toolout` ever sees them, and
  `toolout` now spills oversized results to a per-session store with a
  head-and-tail excerpt, so the early cap only loses output. Review the
  per-tool count caps on `search_codebase` and `list_directory` at the same
  time.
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
- Add safe worktree merge/apply assistance and explicit cleanup commands.

## Tools, Execution, and Code Intelligence

Most of this section came out of the upstream research in
[`docs/research/`](research/upstream-adoption-plan.md); that plan carries
the evidence, effort, and risk for each item.

- Prune session backups. `internal/session/backup.go` copies the whole file on
  every write and never cleans up: the undo stack is in-memory only, so `.bak`
  files orphan on restart, `Cleanup()` has no production caller, and background
  jobs get their own manager whose backups are never cleaned and never reachable
  from `/undo`. Age-based prune plus a per-session byte cap.
- Add git shadow-repo snapshots for message-level revert. Separate `--git-dir`
  under the packetcode home with `--work-tree` at the project root, one commit
  per user message, prune and size caps, and explicit `core.autocrlf=false`,
  `core.longpaths=true`, `core.symlinks=true`, `core.quotepath=false`. The
  user's own git state is never touched. This is not just a nicer `/undo`: only
  `write_file` and `patch_file` call `Backup`, so **deletions and renames made
  by `execute_command` are currently unrecoverable**. Snapshot the job worktree
  rather than the parent, or a job commit captures unrelated foreground edits.
- Refuse stale writes. Nothing records when the model last read a file, so
  `write_file` silently clobbers a concurrent formatter, a rebase, or a second
  agent in the same worktree. Record `(path, mtime, size, hash)` per session on
  read and refuse a write with "re-read first". Key it off the existing session
  store; do not add a database for it. Local backends only in v1, and say so
  when it is skipped for remote ones.
- Add an LSP client for **type** diagnostics and non-Go languages. Post-edit
  diagnostics already ship for Go, syntax-only and without shelling out
  (`behavior.post_edit_diagnostics_disabled` turns them off): running `go
  build` behind a write would execute an unapproved command on every edit. The
  syntax check catches a broken edit, not a wrong one.
  `code_intelligence.go` stays as the zero-dependency Go fast path; LSP layers
  above it and must degrade silently when no server is installed.
  **Import `github.com/charmbracelet/x/powernap`** (MIT, `go 1.24`, two pure-Go
  deps) rather than hand-rolling: it carries 388 KB of generated protocol
  bindings and a 372-server config table. The stdlib-only rule is scoped to LLM
  provider and MCP wire code, where hand-rolling is the differentiator; it does
  not reach a published protocol with standard generated bindings. Two caveats:
  `mitchellh/mapstructure` is archived upstream, and `pkg/lsp/protocol` ships
  its own nested licence (gopls-derived) needing its own notice entry.
  **Skip `lsp_rename`/`lsp_replace_symbol` in v1** — LSP-driven mutation
  bypasses the diff preview, the backup call, and the approval renderer.
- Add background shell jobs with output and kill tools. `execute_command` is
  synchronous with a hard 10-minute timeout, so there is no way to start a dev
  server, watcher, or long build and keep working. Compatible with the no-PTY
  contract — a detached process with piped output is not a PTY. `job_kill` must
  be scoped to jobs this session started, never arbitrary pids.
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
- Add a reusable **process-group handle** before background shell jobs or an
  in-process shell: one containment boundary that multiple `exec.Cmd`s can join
  so a pipeline is not split across unrelated trees. The earlier tracked-
  process gaps are closed: POSIX release sweeps the process group, local
  `execute_command` participates in containment, and cancellation returns
  structured mechanism/confirmation/survivor evidence. SSH remains explicitly
  unconfirmed because it has no remote process-group mechanism.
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

- **SubQ Savant (P1).** PacketCode is the first implementation. The native
  provider uses the existing OpenAI-compatible transport and API-key flow,
  preserves custom `subq` endpoints and keeps the application default unchanged.
  The [research and PacketBench handoff](research/subq-provider.md) covers the
  verified model IDs, 4M context, effort, usage, caching and offline fixtures.
  - **Local remediation, 2026-12-15.** SQ-01, SQ-02, SQ-06, SQ-07, SQ-08,
    SQ-11 and SQ-12 have [offline regressions](testing.md#subq-savant-remediation).
    These changes are separate from the published v0.8.0 binaries.
  - **Remaining, opt-in only.** With a separately authorized test account and
    synthetic inputs, confirm streamed usage, tool replay, cache hits, actual
    pricing and latency near the context ceiling. Keep Snap out of generation
    benchmarks. PacketBench implementation remains a separate task.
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
- Track MiniMax cached-input and long-context billing. `/cost` currently bills
  M3 at a flat $0.30/$1.20: cached input reads are cheaper, and a request over
  512K tokens bills entirely at the 2x long-context tier, so long sessions on a
  1M window are under-reported. Needs `usage` cache fields parsed into
  `provider.Usage` and a tiered entry in the MiniMax pricing table.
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
- Add a data-dir advisory lock holding pid, start time, and workspace root.
  Cross-project clobbering is fixed (job records now carry their owning project
  root), but two instances rooted at the *same* project still cannot be told
  apart, and a daemon sharing the jobs directory makes that case reachable.
  Share one vocabulary across the lock, stale-socket classification, and the
  `abandoned` state — all three are the same three-way "running / died / owned
  by someone else" question.
- Finish PCMP6/PCMP7 daemon parity: the foreground direct-SSH backend now
  supplies host verification and `RuntimeBackend` for core tools, but the
  planned SSH-forwarded daemon transport, backend parity suite, and remote code
  intelligence remain open. "Reconnect semantics" here means recovering a
  dropped transport *within* one session — reconnect after the app exits is out
  of scope per the PCMP9 ruling.
- **Still open from PCMP10: remote cancellation evidence.** Local teardown now
  reports the mechanism, whether containment was confirmed, and surviving PIDs;
  POSIX process groups and Windows Job Objects are both covered. SSH can only
  signal the channel leader and therefore always reports unconfirmed teardown;
  there is no remote process-group mechanism or evidence path yet. Until that
  exists, `transport-lost` is claimed only where a transport error was actually
  observed.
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
