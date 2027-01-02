# Backlog

Updated 2027-01-02. The latest public release is [v0.9.1](../CHANGELOG.md#091---2026-12-17).
Main at `f7d9914` includes the [11 P1 fixes and 20 P2 changes](backlog-history.md).
See the [maintainer handoff](maintainer-handoff.md) for the release baseline.

## Agreed implementation order

Next up is [v0.10.0 release verification](#release-v0100) on the final commit.
All five [original regression cases](handoff.md#offline-regression-checks)
passed on Windows in the working branch.

### P0 — Release baseline established

1. Synchronized the Windows checkout with main at `f7d9914` and preserved the local Savant patch.
2. Made `subq-savant-1.5` the built-in SubQ default. Preserved 1.4 pins,
   saved chats and custom `subq` profiles. Snap remains excluded.
3. Aligned the changelog, README and developer guides. Moved the
   [completed batches](backlog-history.md) out of the active queue.

### P1 — Release reliability fixes implemented

4. Unsaved job records prevent automatic restart. After storage recovers,
   `/jobs retry` saves the records without rerunning work.
5. The updater rechecks the saved chat before quitting and stays open
   if the chat was removed, changed or became unreadable.
6. `/repo-review` recognizes verified Windows CRLF checkouts. Real edits
   and ambiguous conversions stay excluded.
7. An empty SubQ model catalog shows a fallback notice. Successful discovery
   clears it and rejected credentials still produce an error.

### Release v0.10.0

8. Include the integrated P2 work. Check one clean final commit on Windows,
   macOS and Linux, including the [updater checks](testing.md#signed-updates-and-restart).
   Earlier native passes for `10a6d94` cover only that revision. GitHub main
   advanced 53 commits to `f7d9914` before this review.
9. Follow the [local publication gate](testing.md#publication-gate).
   Confirm the checked commit matches GitHub main, sign with the existing
   release key, publish and verify the nine downloads and native installers.
   Refresh the screenshots and website. [Upgrade instructions](../CHANGELOG.md#upgrading-to-v0100)
   cover the last installer run for v0.9.1 and earlier.

### P2 — Real-world verification

Follow the [verification record](p2-progress.md#remaining-verification) in this order.

1. Complete [native terminal checks](supported-terminals.md#evidence-matrix)
   for clipboard, font rendering and shortcuts, including Windows and WSL.
2. Exercise [LM Studio](p2-providers.md#local-lm-studio-check) with loaded
   tool-capable and text-only models.
3. Test [SSH reuse and interruption](p2-workflows.md#remote-jobs) across
   machines with site-specific policies. Check for unintended replays.
4. With separate authorization, check [SubQ](p2-providers.md#authorized-savant-verification)
   and [MiniMax](p2-providers.md#minimax-and-sugar) against live usage and
   billing records. Keep ordinary checks offline.

## P3 evaluations and design decisions

Prioritize terminal usability and discoverability after v0.10.0. Evaluate
these in order before committing to new features.

1. **[Bubble Tea v2](#tui-and-interaction-parity).** Evaluate enhanced keyboard
   reporting and synchronized rendering against Windows and POSIX terminal tests.
2. **[Evaluate `packetcode web`](research/gui-integrations.md#standalone-browser-concept).**
   Use the [Zed findings](research/gui-integrations.md#disposable-zed-check) to identify a browser workflow that PacketBench
   does not cover. Assess a localhost ACP interface for saved chats, streaming,
   approvals, cancellation and Git diffs. Document tab authentication, pending
   approvals on disconnect, reconnect without replay and [single-writer protection](backlog-history.md#1-session-ownership-and-accounting).
   Recommend building or deferring it. Define how an open chat would transfer control between clients.
3. **[Packet Computers](#packet-computers).** Design a session-scoped daemon,
   transport recovery and remote code intelligence.
4. **[Skill execution and project trust](#skill-ecosystem-gaps--found-2026-08-30).**
   Decide how to handle dynamic commands and automatic project skill discovery.
5. **[MCP OAuth](#mcp-and-extensions).** Define credential storage, refresh and
   callback handling in a separate trust contract.
6. **Research freshness.** Track review dates, superseded documents and broken links.
7. **[Embedded POSIX shell](#tools-execution-and-code-intelligence).** Evaluate
   confinement, cancellation and how approvals would reflect shell state.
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

- Clearing a running call keeps its final error visible once.
  Multiline `/spawn` treats flags after the first newline as task text.
  Composer tests cover newlines at the display limit. Finish the native
  [clipboard, font and shortcut checks](supported-terminals.md#evidence-matrix).
- Continue comparing lifecycle states against Claude Code while preserving packetcode provider colors and multi-provider controls.
- Reassess Bubble Tea v2 for enhanced keyboard reporting (including true
  Shift+Enter where supported) and synchronized-output rendering, preserving
  the committed inline/native-scrollback, no-mouse, and PTY safety contract.

## Context and Cost Efficiency

- Native preflight is opt-in for Anthropic Messages, Gemini and API-key OpenAI Responses. Verify a matching structured count endpoint or tokenizer before extending coverage to other routes.
- Preserve/replay encrypted Codex reasoning items for multi-turn continuity if the subscription backend requires them; never attempt to display opaque reasoning.

## Agents, Loops, and Workflows

- [Three versioned examples](workflows.md#runnable-examples) run through the workflow engine.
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
- `arguments:` accepts a list of up to ten simple names.
  Trusted skills can interpolate `$0` through `$9` in prose. Code spans
  and fenced examples remain literal. Project skill arguments stay outside
  the untrusted body. See the [argument tests](../internal/skills/arguments_test.go).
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
- [ACP command discovery](advanced-guide.md#acp-server-surface)
  includes invocable skills when the client requests `includeSkills`.
  Legacy clients keep the Markdown command menu.
- Reconsider commands-vs-skills precedence. packetcode gives a name collision
  to `commands/<name>.md`; Claude Code gives it to the skill. Deliberate, and
  marked as a divergence in the README rather than presented as the ecosystem
  rule — but a project carrying both resolves `/name` differently here than
  upstream, which is exactly the surprise a porting user cannot debug.

## MCP and Extensions

- [Streamable HTTP tools](mcp.md#streamable-http) now use
  [`packetcode-mcp-http-trust-v1`](mcp-http-trust-contract.md). Preserve the
  existing validator and test each new capability against its trust boundary.
- [Stdio resources](mcp.md#local-resources) return bounded,
  labelled tool results. Server-supplied prompts remain out of scope.
  Keep any future prompt proposal in a draft for explicit user review.
- Do not scope MCP OAuth inside the Streamable HTTP work. It needs HTTP
  transport, adds a third credential mode beyond `none`/`bearer-env`, and a
  callback server is an **inbound listener** in an executable whose trust
  contract states it adds no network listener. It needs its own contract
  amendment covering token storage, refresh, and loopback redirect-URI binding.
- [Local packs](plugins.md#local-extension-packs) support commands, MCP,
  hooks, themes and workflows. Agent View surfaces timeout, exit and
  reconnect details.
- Pass the manager's context to MCP children instead of `context.Background()`
  (`internal/mcp/process.go:27`). Audit finding F-14. `cmd.Cancel` can never
  fire today, so shutdown leans entirely on closing stdin and then
  `KillTree`. It works, which is why this is cosmetic rather than a bug —
  but it means the one mechanism designed to stop these processes is dead
  code, and the 2026-09-05 shutdown race in `client.go` sat next door to it.

## Providers and Local Models

- [OpenRouter cold-start checks](p2-providers.md#first-generation-and-native-counts)
  use a small catalog fixture without tool support and cover
  unavailable metadata. Reviewed sources require confirmed limits.
- **SubQ Savant live verification.** The [December 17 pilot](research/subq-tooling.md#live-subq-dispatch)
  received usage over a diagnostic HTTP/2 path. The [component review](research/subq-tooling.md#completed-coverage)
  reported zero cached input. The [transport fix](backlog-history.md#subq-delivery-and-multiline-input)
  has offline coverage. With a separately authorized test account and
  synthetic inputs, verify live delivery, time to first token on long
  prompts, streamed usage receipts, tool replay, cache hits and billed
  costs near the context ceiling. Keep Snap out
  of generation benchmarks. The [native integration](research/subq-provider.md)
  shipped in v0.8.0. The [remediation checks](testing.md#subq-savant-remediation)
  cover subsequent fixes offline. PacketBench implementation is separate.
- Evaluate [Savant continuity](research/subq-provider.md) with synthetic
  tool turns. Keep opaque reasoning out of visible output and verify
  model and endpoint identity and token accounting before any replay.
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
- [MiniMax effort settings](p2-providers.md#minimax-and-sugar)
  follow the selected model's capabilities. Check the live wire format separately.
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
- Use the ownership semantics from [v0.9.0 item 2](backlog-history.md#shipped-in-v090) for future daemon recovery.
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
- Main includes [exclusive connection leases](p2-workflows.md#remote-jobs),
  [remote workflow discovery](workflows.md#discover-a-remote-projects-workflows)
  and [explicit read-only access to a writer’s worktree](workflows.md#reading-a-candidate-worktree).
  Check the lease lifecycle on a dedicated SSH target.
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
- Substring and regex command rules can request review or
  deny a command. Hooks and permissions use the same tool globs.
  See [configuration](configuration.md) and [hooks](hooks-and-statusline.md).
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
