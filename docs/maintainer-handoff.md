# PacketCode maintainer handoff

Updated 2027-01-02. Start here for current work. The [backlog](backlog.md)
sets the order, the [development guide](development.md) maps code to tests,
and [audit notes](handoff.md) record results at specific commits.

## Release status

**Run checks and releases locally.** The [release guide](releases.md)
covers one-time key setup, per-platform checks, local preparation and
explicit publication to GitHub Releases. Only the dedicated `gh-pages`
branch uses GitHub's managed Pages deployment. The [publication gate](testing.md#publication-gate)
requires native results for the same clean commit on Windows, macOS and
Linux. The website and release screenshots also have local commands.

### v0.10.0 in preparation

The latest public release is [v0.9.1](#packetcode-v091). Main at `f7d9914`
includes the [P1 fixes](backlog-history.md#p1-reliability-and-correctness)
and all [20 P2 changes](backlog-history.md#p2-product-improvements).
The [integration report](p2-progress.md) lists outstanding live checks.

**A new checked commit is needed.** The [December 31 results](handoff.md#v0100-release-preparation)
apply only to `10a6d94`, 53 commits before `f7d9914`. The
[publisher](../scripts/release.py) requires the checked commit to equal
remote main. Run fresh local checks on all three hosts after the final changes,
then follow the [release checklist](backlog.md#release-v0100).

The [Windows handoff](handoff.md#january-2-2027-release-review) recorded an unsigned `10a6d94` build with a local
Savant 1.5 patch. A plain `f7d9914` build rejects chats saved with that
model. The release candidate defaults to Savant 1.5 for built-in SubQ
and preserves explicit 1.4 selections. Verify [model selection and resume](development.md#preserve-these-contracts)
before replacing a patched installation. Keep developer binaries separate
from signed release evidence.

### Unreleased work on main

The [ten planned P2s](backlog-history.md#implemented-since-v091) landed through
`7d73d39`. The [December 17 Savant handoff](handoff.md#december-17-savant-review-follow-up)
adds three fixes in [`b51e824`](https://github.com/packetloss404/packetcode/commit/b51e8241ce23f59220923be114efc83b0d92ffd9).
Failed saves no longer publish the affected session, tally or registry
changes. A unique literal patch match wins over a different normalized
location. Invalid image and plan drafts stay queued for review.

Open ACP chats now rename through their active manager (`bd24d9e`).
Concurrent chat writers detect conflicts and retain unsent drafts
(`4d00af7`, `8c97857`). Shared saves preserve other windows' cost records,
settings, skill approvals and computer registrations (`d9bde2b`).
The [signed updater](releases.md#self-updates) is implemented (`17cdd57`,
`b872ad9`). Native update and rollback checks remain part of
[v0.10.0 preparation](backlog.md#release-v0100).

### PacketCode v0.9.1

[v0.9.1](https://github.com/packetloss404/packetcode/releases/tag/v0.9.1)
passed the native checks on macOS Apple silicon, Windows x64 and Linux x64
at `262f9b7`. All nine public downloads matched the local release. The
Ed25519 signature covers the checksums of all six archives and `build.json`.
The public installers verified the signature on all three native hosts.
Each installed executable matched the corresponding signed archive and
passed `--version` and `run --help`. The [gallery captures](images/README.md)
use the published Linux executable. Repeat all three checks on the exact
commit for the next release.

The [v0.9.1 changes](../CHANGELOG.md#091---2026-12-17) include the local
Auto default, mode footer, picker and Agent View fixes. The gallery uses
an explicit Manual profile so the approval prompt remains visible. The
native Mac checks passed with the temporary checkout under `/private/tmp`.

### PacketCode v0.9.0

During v0.9.0 verification, `TestLSPCommandTrustAndEnvironment` mistook
`/private/tmp` for the dummy credential `private`. The release check passed
with the equivalent `/tmp` path. The updated test exercises a `private/tmp`
path on every platform and checks the credential name and value separately.
On Apple silicon with Go 1.26.12, the original test reproduced the failure
and the revised test passed 10 consecutive runs using literal `/private/tmp`
paths.

The [release changelog](../CHANGELOG.md#090---2026-12-17) covers all
19 items in the [completed v0.9.0 sequence](backlog-history.md#shipped-in-v090).
The [Linux shell sandbox](security.md#local-shell-sandbox) defaults to off.
[Streamable HTTP MCP](mcp.md#streamable-http) requires a complete trust
configuration and explicit consent for remote tools.

Commits `a7c6d21` and `d4bd104` add local diff and review, steering, scoped
model selection, rate-limit feedback, rewind, side questions, forks, goals,
usage history, summary controls and budgets. Use the
[command reference](feature-slash-commands.md) and [regression map](development.md).
Verify provider-specific reports separately with authorized test accounts.
Ordinary tests use fixtures.

### Local file and process changes

The [developer map](development.md) and [test plan](testing.md) cover
read-version guards, private Git checkpoints, contained background shells,
large output paging, [language servers](code-intelligence.md) and confirmed
[worktree transfers](manual.md#manage-local-worktrees). Use the test fixtures
before exercising a real workspace. Test transfer conflicts and cancellation
on the target OS. Native release checks still apply to the exact commit.

**SubQ fixes in v0.9.0.** [SubQ Savant](providers.md#subq-savant) first
shipped in [v0.8.0](https://github.com/packetloss404/packetcode/releases/tag/v0.8.0).
The [December 15 checks](testing.md#subq-savant-remediation)
cover whole-batch validation, ambiguous delivery, per-request receipts,
effort isolation, compatibility negotiation and shared-window admission.
Use the [offline contract](research/subq-provider.md) when changing the
adapter. Keep the custom gateway path independent.

**December 17 live evidence.** On the [pilot route](research/subq-tooling.md#live-subq-dispatch),
authenticated discovery and smaller generations succeeded over HTTP/2.
The native adapter then forced HTTP/1 to prevent transparent retries. Delivery
of its generation requests was uncertain on that route. The separate
HTTP/2 [component review](research/subq-tooling.md#completed-coverage)
returned 52 usage receipts with zero cached input. Those results leave
live delivery, cache hits, billed cost, quota and effective capacity near 4M
open. [The subsequent fix](backlog-history.md#subq-delivery-and-multiline-input)
negotiates HTTP/2 and HTTP/1.1 with offline no-replay coverage.
Use offline fixtures unless a new live run is explicitly authorized.

[v0.6.4](https://github.com/packetloss404/packetcode/releases/tag/v0.6.4)
is the first locally signed release. Commit `8bd0223` passed native checks
on macOS, Windows and Linux. Users upgrading from v0.6.3 should use the
[current installers](../README.md#install). Anyone who saved the old
model can choose its replacement with `/model`.

**Codex model retirement.** The announced retirement date for `gpt-5.6-sol`
was 2026-12-23. It was packetcode's default Codex model. On `main`:

- The default is `gpt-6.3-astra`, the first model in the Codex model list.
- Hidden models stay in the catalog and are only left out of the picker, so
  `/model` and `/effort` still accept a model the user already has configured.
- `[providers.codex] reasoning_effort` is applied per model instead of being
  dropped silently. A model that cannot use it gets a notice, and a value no
  model offers is reported at startup and by `doctor`.
- Retirement notices come from the model cache's `upgrade` entries, so the
  next retirement needs no code change.
- Background jobs capture notices for their own provider and model at queue
  time. The TUI shows them once per job and in the job transcript. The notices
  are session-only and stay out of agent context.

**Also landed 2026-12-12:**

- `install.sh` runs from a `main` function called on its last line, so a
  truncated `curl | bash` download installs nothing, and it resolves the
  latest release from the GitHub redirect rather than the rate-limited API.
- TUI fixes: the selected-row highlight spans the full row (`theme.Highlight`),
  costs display as cents (`cost.FormatUSD`), and `/spawn` jobs no longer repeat
  their target and provider in the done line.
- `internal/app/app.go` is split by concern into `app_turns.go`,
  `app_jobs.go`, `app_approval.go`, `app_status.go`, `app_pickers.go` and
  `slash_dispatch.go`; see the [developer guide](development.md) code map.
- The maintainer docs moved from the repository root: `docs/backlog.md`,
  `docs/maintainer-handoff.md` (this file), `docs/packet-computers.md`,
  `docs/qa-workbook.md`, and `scripts/build_qa_workbook.py`.
- Long comments in `internal/app` and `internal/ui` were trimmed to their
  reasoning; the rest of the tree is a backlog item.

## Product website

The public site is [packetloss404.github.io/packetcode](https://packetloss404.github.io/packetcode/).
Edit `site/`, run `npm run build:site` and `npm run test:site`, and use the
tested `dist/site/` files for static hosting. The site includes a getting-started
guide and the offline HTML manual. Website maintenance and deployment settings
are documented in [docs/website.md](website.md).

## Platform installation documentation

The README, Getting Started, user manual, and offline HTML manual describe
prebuilt macOS, Linux, and Windows installs. The
[release guide](releases.md) maps all six platform archives and documents
native and cross-compilation commands. Go is only required for source builds.
Local builds use the current checkout's version; published archives, signed
checksums and build metadata come from the local release driver.

## October feature validation

Start with [testing and coverage limits](testing.md) for the advertised
feature map and reproducible checks. The new executable tests drive the actual
CLI through isolated provider, ACP, skills, and Sugar fixtures. Chromium tests
exercise the offline HTML manual on desktop/mobile. The Linux release check
runs them. They do not replace the terminal PTY gate or external service
checks.

This pass fixes command help/argument handling, malformed-skill JSON exit
status, mixed-model cost attribution and labels, bounded regular-file reads,
the manual's mobile/print layouts, and Windows save contention with active
persistent-state readers. The `v0.6.1` preflight blocked publication after
catching the Windows failure; its fix proceeds in `v0.6.2`.
Cost tallies retain aggregate fields, per-model buckets and up to 90 UTC days
of numeric history. New receipts freeze estimates per request. Only the last
128 receipts are retained, with earlier costs preserved in the totals.
Older binaries can discard fields they do not recognize. The
[SSH cancellation tests](testing.md#ssh-cancellation-and-late-replies)
use a pinned loopback server. The external checks in the coverage guide
remain open.

Use current local results for the commit and check the published assets.
The September baseline below is historical evidence.

The latest security and lifecycle hardening is documented in
[the September 8 review](audit/hardening-2026-09-08.md). For routine fixes,
test commands, and recovery during the next month, start with
[the maintenance guide](maintenance.md). The architecture notes below
remain useful; Git and the published release are authoritative for shipped work.
For implementation contracts and regression locations, read
[the developer guide](development.md).

## September verified behavior baseline

The September 11 usability pass is merged as `7f7ecb3`.
[All 16 CI jobs passed](https://github.com/packetloss404/packetcode/actions/runs/34664539030),
including Windows/macOS/Linux tests, Linux race checking, six build targets,
smoke tests, lint, vulnerabilities, TUI goldens/protocol safety, and release dry
run. Local full tests, race tests, vet, and module verification also passed.
This documentation update follows that behavior baseline; inspect Git for the
current tip rather than treating the hash as permanently current.

- Failure or cancellation pauses unsent foreground drafts. Review, edit,
  move or take drafts before `/queue resume`. Automatic entries are protected.
- `ask_user` waits up to five minutes for a reply through `/answer` or
  Agent View, including in read-only jobs. Questions have their own IDs
  and never acquire a tool grant. Headless runs have no question inbox.
- Plan review and approval are revision-specific and stay in the active
  chat. Verification needs a separate single-use confirmation. Keep the
  [integrated tests](testing.md#interactive-prompts-and-plans) passing.
- Ctrl+C prevents self-paced continuation even with buffered success. Stopping
  a loop removes queued iterations. Loop ownership is claimed after compaction,
  only when the actual agent turn starts.
- Approvals name their session scope and revocation path. Shell allowances
  match exact command text in any working directory; other tool allowances
  cover all arguments and paths. Decoded controls are escaped for display
  without changing execution arguments.
- Headless failures report saved-session recovery instructions on stderr.
  JSON retains partial output and the original error; plain stdout stays empty
  on failure. Completed tool actions are not rolled back.
- Job recovery shows full IDs, distinguishes abandoned work from queued jobs
  cancelled before starting, and prevents concurrent duplicate resubmissions.
  MCP recovery explains logs, manual reconnection, and configuration reload.

At that baseline the remaining priority issues were per-model cost accounting,
backend read bounds/SFTP cancellation repros, and broader offline provider
replay fixtures. Per-model cost attribution and bounded regular-file reads have
since shipped (v0.6.2). The SSH tests now reproduce stalled requests and
lost rename replies. See [the backlog](backlog.md) for remaining work.

Historical audit baseline: `main` and `origin/main` began at `d646094` (`Merge
fix/help-lists-commands: help names what dispatch runs`), version
`v0.5.1-127-gd646094`. This handoff also describes the integrated headless-run
and shared-runtime work after that baseline; use the current log for its final
commit identity. This is a capability/priority handoff, not a substitute for
Git.

This file is the quickest way to resume Packetcode work without reconstructing
the repository's recent history. Read it together with [README.md](../README.md),
[CHANGELOG.md](../CHANGELOG.md), and [backlog.md](backlog.md). The current commit,
branch, and working-tree state remain authoritative:

```powershell
git status -sb
git log -5 --oneline --decorate
```

## Current State

Packetcode is a pre-1.0, keyboard-first Go coding agent with a Claude
Code-inspired Bubble Tea TUI. It supports multiple hosted and local providers,
OpenAI Codex subscription authentication, permission-gated native tools,
foreground sessions, background agents, isolated write worktrees, workflows,
loops, MCP servers, hooks, themes, and native/custom statuslines.

The CLI on main adds `update`, `trial`, `config diff` and `plugin` to the
v0.9.1 commands `run`, `doctor`, `skills`, `acp` and `sugar`. Use `run` for
one headless turn to benchmark the engine without ACP setup or permission
round trips.

The current `main` branch includes the recent interaction-polish and
hardening pass:

- Caret-accurate `@file` completion, bounded multiline input, portable newline
  bindings, visual-row history navigation, draft-first Ctrl+C, and native
  scrollback clearing.
- One-row responsive statuslines, asynchronous Git branch refresh, event-driven
  approvals, stable Agent View focus, live background transcripts, and visible
  agent reasoning activity.
- Terminal-output sanitization that prevents tool/provider text from enabling
  mouse modes, changing the clipboard, moving the cursor, or corrupting the
  renderer with split control sequences.
- Codex `/effort` support using catalog-advertised reasoning levels, persistent
  configuration, and a compact status indicator.
- Background-agent fan-out guidance, structured self-paced loop stops,
  workflow hardening, per-server MCP restart, and PacketADE/BridgeCode evidence
  documentation.
- A reviewed user manual, advanced guide, printable cheat sheet, and
  self-contained offline HTML5 manual.
- Reviewed TUI text-and-style cell goldens at 72×24 and 100×30,
  post-SIGWINCH live-resize and terminal-mode safety checks, a cross-platform
  layout matrix, and an explicit supported-terminal contract. Built-in status
  content recomposes at the new width. The model picker uses `Alt+M`; queued
  prompt whitespace and modal keyboard/geometry ownership are preserved.

The 2026-07-31 pass added:

- **PCH4 — abandoned-job resubmit.** `/jobs resubmit [id]` re-runs work a
  previous app exit abandoned. It spawns a *new* job and never claims the old
  process resumed; the abandoned record keeps its state and evidence, and the
  pair links via `ResubmitOf`/`ResubmittedAs`. See
  [docs/bridgecode-plus-hardening-loop-2026-07-27.md](bridgecode-plus-hardening-loop-2026-07-27.md).
- **PCMP1/PCMP2 — Packet Computers registry (Milestone A).** `internal/computers`
  plus read-only `/computers`. Registry-only: no daemon, no transport, and a
  stored status is never shown as a live probe. See
  [docs/packet-computers-loop.md](packet-computers-loop.md) and
  [docs/feature-packet-computers.md](feature-packet-computers.md).
- **Packet Control split to PacketADE.** Phases 1–2 are implemented there
  (`D:\projects\PacketADE\dev\packet-control-loop.md`). No packetcode work is
  scheduled; if it ever lands here it must consume that manifest schema.

The 2026-08-01 pass added:

- **PCH3 — versioned workflow verifier/retry.** Workflow TOML requires
  `schema_version = 1`; `/workflows validate <name>` checks a definition
  without execution. Optional read-only step verifiers use a fail-closed
  `packetcode-workflow-verdict-v1` block and hard retry caps. Every work and
  verifier attempt consumes the same agent and token budgets. See
  [docs/workflows.md](workflows.md).
- **PCH5 — Streamable HTTP MCP trust gate.** The approved v1 contract and
  fail-closed validator now pin exact origins/ports, address classes, bounded
  bodyless same-origin GET/HEAD redirects, disabled ambient proxies, system-
  root TLS, atomically bound target-only environment credentials, credential-
  bound output provenance/redaction,
  bounded response/event/header/output sizes, per-call approval and revocation,
  bounded timeout, and manual reconnect. The opt-in transport now uses that
  contract during startup, tool execution and reconnect.
- **Approval safety review.** Plan mode is now a hard read-only floor and
  explicit denies cannot be weakened by later session allows. Running jobs keep
  snapshot-bound explicit prompts even if foreground trust broadens, while a
  later deny can still revoke them. Mode transitions advance queued approvals,
  `/trust off` is a no-op when already off and otherwise preserves session
  rules, and remembered background rules use the unannotated tool name.

The August 14–31 passes materially changed the product and supersede the old
"Bubble Tea v2 next" recommendation:

- Cached-input counts now flow through providers, sessions, `/cost`, jobs, and
  statusline JSON, and cost estimation discounts cache reads instead of billing
  all input at the fresh-token rate.
- The shared agent loop has bounded no-progress detection, a bounded HTTP(S)
  `fetch` tool with post-DNS SSRF enforcement and untrusted-evidence framing,
  and per-session `todo_write`; background plans persist and appear in Agent
  View.
- Skills grew from five builtins into user/project/foreign discovery,
  user/model invocation controls, resource loading, bounded trusted
  `allowed-tools`, CLI management, and explicit notes for unsupported dynamic
  syntax.
- Local command teardown now reports structured kill evidence. POSIX
  process-group release and Windows Job Objects are covered; MCP process release
  uses the same containment primitives. SSH can verify a supervised group
  on supported POSIX hosts. See [the SSH contract](feature-packet-computers.md).
- ACP gained saved-session, model, usage, permission, MCP, project-file, and
  Markdown prompt-command extensions plus explicit close. When the server
  advertises `_packetcode.commandSkills`, clients can request user-invocable
  skills with `"includeSkills": true` in `_packetcode/commands/list`.
  The default list contains only Markdown commands.
- Local builds verify signed archive checksums before publication. On-disk formats have
  an executable compatibility contract; config reports unknown/newer fields;
  and session/job publication is fsync-backed.
- `packetcode --help` and dispatch share a command table in
  [usage.go](../cmd/packetcode/usage.go). Help requests exit successfully.
- `packetcode run` executes one non-interactive turn through runtime
  construction shared with the TUI and ACP. It supports provider/model,
  permission-mode, session resume, versioned JSON and [JSONL progress](manual.md#json-lines-progress).
  Unavailable approval
  fails closed with exit 3 and cancellation exits 130. Plain stdout is only the
  sanitized final response.
- The controlled [`run` versus ACP benchmark](benchmarks/run-vs-acp-2026-09-01.md)
  matched output, provider/tool calls, token counts, and zero approvals. Median
  end-to-end time was 4.152 s for `run` and 4.027 s for ACP; provider variance
  exceeded the 3% path difference. ACP setup was about 79 ms, so there is no
  measured protocol or permission penalty to optimize.

## Start Here

For normal operation:

```powershell
go run ./cmd/packetcode --provider codex --model gpt-6.3-astra
```

For an optimized native macOS or Linux executable:

```bash
make build
./bin/packetcode --version
./bin/packetcode doctor --check version
```

For an optimized Windows executable:

```powershell
$packetVersion = git describe --tags --always --dirty
$packetCommit = git rev-parse --short HEAD
$env:CGO_ENABLED = "0"
go build -trimpath `
  -ldflags "-s -w -X main.version=$packetVersion -X main.commit=$packetCommit" `
  -o bin\packetcode.exe ./cmd/packetcode
.\bin\packetcode.exe --version
.\bin\packetcode.exe doctor --check version
```

`bin/`, `dist/`, and `*.exe` are intentionally ignored. Cross-compilation
commands and release publication steps are in the [release guide](releases.md).

The common Codex launch is:

```powershell
codex login
.\bin\packetcode.exe --provider codex --model gpt-6.3-astra
```

Inside Packetcode:

```text
/provider codex
/model gpt-6.3-astra
/effort high
/agents
/workflows
/help
```

## Documentation Map

- [README.md](../README.md): project overview, installation, daily commands, and
  the canonical documentation index.
- [docs/development.md](development.md): implementation contracts,
  regression map, validation, and documentation upkeep.
- [docs/maintenance.md](maintenance.md): routine tests and recovery.
- [Release sequence and open work](backlog.md), [completed batches](backlog-history.md)
  and [remaining live checks](p2-progress.md#remaining-verification).
- [Audit handoff](handoff.md) records dated results and open trust decisions.
- [docs/manual.md](manual.md): progressive everyday user manual.
- [docs/advanced-guide.md](advanced-guide.md): architecture, permissions,
  agent orchestration, context, MCP, statusline, security, and advanced
  operating patterns.
- [docs/cheat-sheet.md](cheat-sheet.md): compact terminal reference.
- [docs/packetcode-manual.html](packetcode-manual.html): offline,
  responsive HTML5 synthesis with printable quick-reference mode.
- [docs/configuration.md](configuration.md): configuration fields and
  examples.
- [docs/providers.md](providers.md): provider authentication, model
  discovery, Codex, custom endpoints, and Ollama.
- [docs/security.md](security.md): permission profiles and trust
  boundaries.
- [docs/feature-background-agents.md](feature-background-agents.md) and
  [docs/feature-agent-view.md](feature-agent-view.md): job orchestration
  and result lifecycle.
- [docs/workflows.md](workflows.md): versioned workflow schema, verifier
  contract, retries, budgets, and offline validation.
- [docs/feature-packet-computers.md](feature-packet-computers.md): the
  computer registry as it actually ships, and an explicit list of what does
  not work yet.
- [docs/mcp.md](mcp.md): MCP configuration and runtime management.
- [docs/mcp-http-trust-contract.md](mcp-http-trust-contract.md): approved
  Streamable HTTP configuration and transport constraints.
- [docs/troubleshooting.md](troubleshooting.md): common setup and runtime
  failures.
- [backlog.md](backlog.md) tracks remaining work and scope decisions.

When behavior changes, update the focused reference, the relevant manual
section, README if the user-facing surface changed, and `CHANGELOG.md`.
Regenerate or manually reconcile the offline HTML manual when its source
material changes.

## Architecture Map

The TUI entry wiring is in `cmd/packetcode/main.go`, ACP in
`cmd/packetcode/acp.go`, and headless execution in
`cmd/packetcode/run_command.go`. Their provider/session/tool/policy/MCP setup is
centralized in `cmd/packetcode/runtime.go`; TUI-only remote computer, jobs,
workflows, and presentation layers remain above it. Important packages:

| Area | Location | Responsibility |
| --- | --- | --- |
| Shared runtime | `cmd/packetcode/runtime.go` | Provider/session/tool/policy/MCP construction shared by TUI, ACP, and headless run. |
| TUI orchestration | `internal/app` | Bubble Tea state, input routing, slash commands, provider/model switching, sessions, approvals, jobs, and workflows. `app.go` holds the model, `Update`, key handling and `View`; turns, jobs, approvals, status, pickers and slash dispatch each have their own `app_*.go` or `slash_dispatch.go` file. |
| Foreground agent | `internal/agent` | Provider/tool loop, approvals, cancellation, context estimation, and compaction. |
| Providers | `internal/provider` | Provider contract, registry, model metadata, streaming events, Codex auth/Responses behavior, and hosted/local adapters. |
| Native tools | `internal/tools` | Root-scoped filesystem/search/shell tools and provider definitions. |
| Permissions | `internal/permissions` | Profiles, matching rules, allow/ask/deny decisions, and remembered approvals. |
| Background jobs | `internal/jobs` | Job lifecycle, isolated sessions, write worktrees, transcripts, artifacts, persistence, and nested agents. |
| Workflows | `internal/workflow` | Versioned schema, ordered phases, parallel fan-out, fail-closed verification, bounded retries, cancellation, bindings, and token boundaries. |
| MCP | `internal/mcp` | Stdio server startup, discovery, namespaced adapters, calls, logs, restart, and the transport-independent future HTTP trust validator/output boundary. |
| Persistence | `internal/session`, `internal/config`, `internal/cost` | Sessions, backups, user paths/configuration, and usage/cost tallies. |
| TUI components | `internal/ui/components` | Conversation, input, topbar, approvals, pickers, Agent View, workflow view, and transcripts. |
| Display safety | `internal/ui/terminaltext` | Stateful sanitization of untrusted terminal text. |
| Tool output spill | `internal/toolout` | Per-session store that caps oversized tool results at the agent chokepoint and serves the remainder through opaque handles. |

The foreground App owns visible state. Provider streams, background jobs, and
workflow updates enter it through Bubble Tea messages. Finalized messages are
committed to terminal-native scrollback; only active content remains in the
live region.

## State and Security Boundaries

User state is under `~/.packetcode/`:

| Path | Contents |
| --- | --- |
| `config.toml` | Providers, behavior, permissions, MCP, hooks, and statusline. |
| `sessions/` | Foreground and background transcripts. |
| `jobs/` | Persisted job snapshots and artifact metadata. |
| `worktrees/` | Isolated checkouts for write-capable jobs. |
| `commands/` | User prompt commands. |
| `skills/` | User Agent Skills in packetcode's native layout. |
| `workflows/` | User workflow definitions. |
| `theme.toml` | Optional semantic colors. |
| `cost-tally.json` | Persisted usage and cost data. |

Codex subscription credentials remain in the official Codex store:
`$CODEX_HOME/auth.json` or `~/.codex/auth.json`.

Permission policy controls tool decisions. The optional [Linux shell
sandbox](security.md) separately confines local commands and shell jobs.
Hooks, statusline commands and stdio MCP servers still run as the user.
Direct `/spawn` is already an explicit user action; model-initiated
`spawn_agent` remains policy-gated. Write jobs operate in separate Git
worktrees and are never merged or removed automatically.

Do not commit secrets, local PTY captures, generated binaries, `.env` files, or
machine-specific Codex/Packetcode state.

## Interaction Caveats

- `/model` is the portable model-picker path; `Alt+M` also works when the
  terminal reports Alt distinctly. `Ctrl+M` is intentionally unbound under
  Bubble Tea v1 because terminals encode it as carriage return/Enter.
- Backslash-Enter works in every input state. Ctrl+J inserts a newline while
  completion is closed and moves the completion selection while its popup is
  open; `Alt+Enter` also works when Alt is reported distinctly.
- Esc dismisses ordinary overlays, but in an approval prompt it means **Reject this request**
  and rejects the action.
- Finalized chat output is in terminal-native scrollback. Use the terminal or
  tmux scroll controls; `/transcript` opens saved session content.
- Completion notifications mark background results seen. Injecting or
  collecting is still explicit; results are never silently copied into
  foreground model context.
- Output sanitization protects terminal state, not the safety of the underlying
  command.

## Verification Baseline

Run these sequentially before merging behavior changes:

```powershell
go mod verify
go vet ./...
go test ./...
go test -race -count=1 ./...
golangci-lint run ./...
```

Lint under each target OS as well, since build tags change what is compiled:
`GOOS=linux`, `GOOS=darwin` and `GOOS=windows` with
`--max-issues-per-linter=0 --max-same-issues=0`, so nothing is truncated.

For TUI changes:

```powershell
go build -o bin\packetcode.exe ./cmd/packetcode
.\bin\packetcode.exe --tui-fixture=normal
.\bin\packetcode.exe --tui-fixture=agents
```

On Linux, macOS, or WSL with `scripts/requirements-tui.txt` installed:

```sh
make tui-golden-check
```

On Windows without WSL, use the Docker route in [testing](testing.md).

The PTY harness is documented in
[docs/tui-parity-harness.md](tui-parity-harness.md). Captures under
`testdata/tui/captures/` are ignored because they may contain local account or
machine data.

For documentation changes, check:

- Markdown relative targets and code-fence balance.
- HTML5 doctype, unique IDs, internal anchors, and absence of remote assets in
  `docs/packetcode-manual.html`.
- Command syntax against `internal/app/keymap.go`, the slash registry and
  handlers, and `cmd/packetcode` flags.

## Maintaining the provider snapshot

The December 16 projection in `internal/provider/models.dev.json` came from
[models.dev/api.json](https://models.dev/api.json). The full download had
SHA-256 `43d66645cc7a4a6d33a74e58c6f31638ba5d6f66b9e63bff761d45d17c21beb9`.
Keep the [MIT notice](../internal/provider/models.dev.LICENSE) with it.
The projection retains the seven vendors mapped in `catalog.go` and the
fields consumed by `parseCatalog`, including explicit context tiers and
optional cache prices. The December 17 offline review checked 116 entries
and 36 tier boundaries. When replacing it, update `snapshotDate`, the
documented count and `TestEmbeddedCatalogBoundaries`. Review the affected adapters, tier boundaries and local
[replay tests](testing.md#approval-navigation-receipts-and-headless-progress).
`/cost refresh` only changes metadata in memory.

The session estimate may be partial. Statusline JSON exposes `cost.unpriced`,
ACP session summaries and usage expose `costUnpriced`, and a waited job's
tool metadata exposes `cost_unpriced`. Each flag qualifies the adjacent USD
amount. [ACP usage queries and prompt results](advanced-guide.md#acp-server-surface)
also report `contextEstimated` for the current context and
`unconfirmedRequests` for the whole session. Missing receipts are independent
of missing rates.

## Recommended Next Work

Follow the [ordered backlog](backlog.md#agreed-implementation-order).
The [five regression cases](handoff.md#offline-regression-checks) passed
on the working branch. Collect fresh native results for the final release
commit. After publication,
finish the [live checks](p2-progress.md#remaining-verification), then evaluate
[terminal usability and the browser proposal](backlog.md#p3-evaluations-and-design-decisions).
Continue [v1 readiness](backlog.md#parallel-v1-work) in parallel.

### Contracts from the completed P1 work

The IDs below refer to the [original fixes](backlog-history.md#p1-reliability-and-correctness).

For 6a, the [jobs adapter](../internal/jobs/spawner_adapter.go) shares
result reservations with Agent View injection. The [parent session save](../internal/agent/collection_test.go)
determines delivery, including for a failed child or a partial reply.

For 6b, only the bundled reviewers receive the [bounded local diff](../internal/app/slashcmd_review.go).
Preserve workflow overrides, remote placement and the distinction between
the workflow view and `/review`'s single summary.

For 6c, the [built-in synthesis prompt](../internal/workflow/template.go)
receives up to 7 KiB per specialist from the [completed job](../internal/jobs/workflow.go).
The source is the final visible answer in the same run's in-memory
transcript. Keep the 280-byte summaries for display and TOML step bindings.

For 7, [file mentions](../internal/app/mentions.go) use the same dotenv
check as `read_file` on both names. Keep the initial hook before approval.
The [agent tests](../internal/agent/approval_hooks_test.go) use a scripted
approver and real hooks to check the final arguments. Matching hooks run
once when the approver echoes the original arguments or returns no edits.

For 9, [MiniMax](../internal/provider/minimax/minimax.go) opts in per model.
The [agent](../internal/agent/agent.go) records the origin on eligible
assistant messages and filters a copy for preflight and dispatch.
Keep unknown origins local, including in older [session files](compatibility.md).
The active session's provider can change between turns.

For 10, [ACP](mcp.md#mcp-in-acp-sessions-packetcode-acp) accepts local
commands with an omitted or explicit `stdio` type. Keep one deadline for
all [tool pages](../internal/mcp/catalog.go). The [process tests](../internal/mcp/manager_test.go)
check that shutdown waits for the child even after stdout closes.

Run the [workflow, transcript and stop checks](testing.md#workflow-transcript-and-stop-checks)
and [local tool and provider checks](testing.md#local-tool-and-provider-checks)
alongside the release checks.

Use the [MCP and LM Studio checks](testing.md#mcp-selection-and-lm-studio)
and [shell sandbox and HTTP MCP checks](testing.md#shell-sandbox-and-remote-mcp)
for integration changes. For remote workspaces, run the
[OpenSSH and Git worktree check](testing.md#openssh-and-git-worktrees).
Verify site-specific policies and network failures separately. Inspect
the destination after an unacknowledged rename.

See [PacketADE and BridgeCode](backlog.md#packetade-integration-and-bridgecode-plus)
for the cross-project ledger and deferred compatibility gates.

Avoid mixing these into one large change. Prefer bounded branches with focused
tests and a short changelog entry.

## Resume Checklist

```text
1. Read docs/maintainer-handoff.md, README.md, CHANGELOG.md, and docs/backlog.md.
2. Run git status -sb and inspect the latest commits.
3. Run packetcode doctor and the relevant focused tests.
4. Choose one bounded backlog item.
5. For independent research/review, fan out read-only agents.
6. Serialize overlapping writes; use isolated write jobs where appropriate.
7. Update focused docs, README/CHANGELOG when user-facing, and this handoff if
   the architecture or recommended next work changes.
8. Run the verification baseline before publishing.
```

The earlier reconciliation started at `d646094`; the latest behavior baseline
is recorded at the top of this file. Check the current
branch, log, and working tree for the published tip before resuming; do not
discard unrelated or parallel edits to make the checkout look clean.
