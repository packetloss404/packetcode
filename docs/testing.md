# Testing and coverage limits

The terminal application ships through GitHub Releases. Run
`python3 scripts/release.py check` on each platform from the repository root
(`python` on Windows). See the [release guide](releases.md) for dependencies.
The public website builds from `site/`. The offline browser manual is
`docs/packetcode-manual.html`.

## Reproduce the checks

Run process-heavy Go checks sequentially. The language minimum is Go 1.26.0.
The release driver pins Go 1.26.12 for the standard-library fixes.

```text
go mod verify
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

`make smoke-e2e` drives the actual binary and a local stub provider with an
isolated home. Each native release check runs it. The Go suite also builds
and drives the CLI as a subprocess, so command dispatch, exit codes, stdout,
stderr, configuration, and saved state participate in the assertions.

### Offline interactive restart

```sh
go test -count=1 ./cmd/packetcode -run '^TestOfflineInteractiveE2E$'
```

Three launches share a disposable project and data home. The first
has loopback provider definitions but no default. It completes the setup
wizard, uses a stdio MCP fixture, changes provider, approves a write,
reuses the session grant, injects one agent result and runs a two-phase
workflow. The second exercises the updater restart described below.
The third uses `--continue` and rejects a new write. The test
checks disk state, history, usage, credential storage, tool selection,
completed jobs and request counts. It drives the real Bubble Tea update
loop using messages, with terminal rendering disabled.

The [ACP review](audit/acp-stdio-2026-12-17.md) describes the separate
stdin subprocess check and operator ceiling tests. Run `go test -count=1
./internal/permissions ./internal/app` for compound commands, logged
mode transitions, grant lifetimes and redaction.

### Windows checkout and Savant regressions

Use local Git repositories and loopback providers. Leave `SUBQ_LIVE` and
`SUBQ_VERIFY_PAID` unset.

```text
go test -count=1 -run 'TestSourcePreview|TestRepositoryReviewPinnedComponents' ./internal/tools ./internal/app
go test -count=1 -run 'TestSubQ|TestSavant15|TestCatalog|TestLateEmptyCatalog' ./internal/provider/subq ./internal/app ./cmd/packetcode
```

Review a clean Git checkout with automatic CRLF and explicit `eol=crlf`.
Check that real edits stay excluded and a byte change invalidates the preview.
Open a saved 1.4 chat with the new 1.5 default, then resume a saved 1.5 chat
with 1.4 explicitly configured. Confirm the model and history survive,
then exercise an empty catalog and refresh.

### Signed updates and restart

Run these offline checks on each native host. They also run as part of
`scripts/release.py check`.

```text
go test -count=1 ./internal/update
go test -count=1 -run '^TestUpdate|^TestOfflineInteractiveE2E$' ./internal/app ./cmd/packetcode
```

- The [installer tests](../internal/update/install_test.go) verify the
  pinned v0.9.1 signature and use a temporary signing key and a copy of the
  test executable for replacement. Invalid files leave the old executable
  intact. A failed replacement restores it. Repeated updates must work
  while earlier copies are still running.
- The [TUI tests](../internal/app/slashcmd_update_test.go) withhold
  automatic restart when it would lose a session ask or deny rule.
  A temporary bypass must never carry over. A failed job save or a chat
  deleted by a second window must prevent automatic restart. Exercise
  `/jobs retry` after storage recovers and check that no job runs twice.
- The [interactive test](../cmd/packetcode/interactive_e2e_test.go) invokes
  the real restart command with the test executable as its target. Check
  the saved session ID, read-only mode, in-place flag and absence of a
  prompt. The transcript, token usage and nine provider requests must
  remain unchanged until the next user action.

After publication, verify the [signed downloads](releases.md#verifying-a-download)
and installers separately. Install into a disposable directory and compare
the executable with the verified archive. Check `--version` and `run --help`
on each platform. The fixtures use no published v0.10.0 assets.

### Browser and terminal checks

For the HTML manual, install Node.js 20 or newer (Node.js 24 recommended), then run:

```text
npm ci
npx playwright install chromium
npm run test:browser
```

For Linux setup use `npx playwright install --with-deps chromium`. The lockfile pins
the test runner and its matching Chromium revision. Browser failures retain a
trace and report under `test-results/` and `playwright-report/`. Browser tests
open the real manual and exercise its section/local-file links, layout, offline behavior, Chromium
print CSS/PDF output, and print-mode reset. Native print dialogs remain a manual
check. These browser tests do not exercise the terminal agent.

The [POSIX PTY gate](tui-parity-harness.md) runs `make tui-golden-check` with
Python and `scripts/requirements-tui.txt`. It checks actual terminal output,
resize, styled cells, and terminal protocol safety. On Windows,
`go test -count=1 ./cmd/packetcode -run '^TestTUIConPTY$'` checks a native
pseudoconsole child, including paging, live resizing, keyboard decisions
and recovery of the tool output after rejection.

The harness refuses to run outside POSIX. From Windows without WSL, run it in a
throwaway container against a cross-compiled Linux binary, from Git Bash:

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/packetcode ./cmd/packetcode
MSYS_NO_PATHCONV=1 docker run --rm -v "$PWD:/w" -w /w python:3.13-slim sh -c '
  pip install -q -r scripts/requirements-tui.txt
  cp -r testdata/tui/golden /tmp/golden
  find /tmp/golden -type f -exec sed -i "s/\r$//" {} +
  sed "s/\r$//" scripts/tui_golden.sh > /tmp/g.sh
  TUI_GOLDEN_ROOT=/tmp/golden sh /tmp/g.sh check'
```

`MSYS_NO_PATHCONV=1` stops Git Bash rewriting `-w /w` into a Windows path. The
`sed` passes strip CRLF from checkouts using `core.autocrlf=true`: `dash`
rejects the script with `set: Illegal option -` otherwise, and the goldens would
differ only in line endings. To update the goldens, run
`sh /tmp/g.sh update` against the real `testdata/tui/golden` instead, and
restore any golden whose diff is only line endings.

For the public website, build the static output and run its browser checks:

```text
npm run build:site
npm run test:site
```

The website checks use the GitHub Pages project path `/packetcode/` and cover
installation controls, download links, navigation, documentation, and mobile
layout. The installation-tab test checks the browser's platform default,
then exercises both choices. See [website maintenance](website.md).

## Lifecycle checks under load

Use a Linux host with disk-backed temporary storage. Check `df -T /var/tmp`
first and choose another directory if it reports `tmpfs`. Run from the
repository root. The second command starts two CPU workers for the duration
of the test, so use an isolated machine or container.

```bash
go test -race -count=10 -timeout=420s -run 'Test(WaitForJob_|Manager_ReadOnlyJobWithoutVerifyRoot|Engine_(ParentCancellation|Cancel|RetryCap|JoinTimeout)|McpTool_Execute_(CtxCancellation|ToolTimeout)|Client_CallTool_Timeout|IsRepo_FreshInit)' ./internal/jobs ./internal/workflow ./internal/mcp ./internal/git
TMPDIR=/var/tmp bash scripts/test-lifecycle-load.sh --cpu-load
```

Omit `--cpu-load` to isolate storage delay. The [script](../scripts/test-lifecycle-load.sh)
uses a temporary Go build overlay to add 850 ms before each temporary
file sync in `internal/atomicfile`. Real syncs, renames and cleanup still
run. The source checkout and production deadlines stay unchanged. Use the
verbose test output to compare phase times and terminal states.

On 2026-12-14, a three-CPU Linux container with two CPU workers and
disk-backed `/var/tmp` reproduced three failures on `4d23efa`. The same
seven job and workflow tests passed with the revised waits.

| Test | Before | After |
| --- | --- | --- |
| Job completion and result consumption | Failed after 7.79 s | Passed in 8.66 s |
| Parent cancellation during fan-out | Failed after 16.48 s | Passed in 17.37 s |
| Retry cap with three work and verifier pairs | Failed after 52.60 s | Passed in 51.94 s |
| Read-only job without a verifier root | Passed in 20.87 s | Passed in 20.86 s |

These are whole-test times including setup and shutdown. The short job
wait and MCP call still exercise 50 ms deadlines. The workflow join still
uses 20 ms. The Git test checks real success and an expired context
separately. The eleven focused cases also passed ten times each on Windows
and Linux with default Go concurrency and no injected storage delay.

## Workspace and context regressions

Run these local tests sequentially. They use temporary data, loopback
providers and child processes. Live provider access is unnecessary.

```text
go test -count=1 ./internal/session ./internal/instructions ./internal/app ./cmd/packetcode
go test -count=1 ./internal/jobs ./internal/provider/responses ./internal/agent
```

Coverage includes workspace-filtered continuation and legacy access, chat
changes with paused drafts and temporary approvals, edited instruction
chains, provider refusals containing tools, cross-process job locks and
compaction recovery across reloads. Verify that later turns, provider
receipts and billing survive restoration, and that the preview sends no
request. Test crashes with a disposable jobs directory. Older binaries do
not participate in the per-record lease protocol.

## SSH cancellation and late replies

Run `go test -race -count=20 -timeout=200s -run '^TestSSH' ./internal/computers`
on a race-enabled toolchain. Omit `-race` for a native Windows check without
a C compiler. The [loopback tests](../internal/computers/ssh_transport_test.go)
start an SSH server on an ephemeral IPv4 loopback port, pin its host key,
use a temporary test identity and serve an in-memory SFTP filesystem.
They require no registered computer or external SSH service and execute
no shell commands.

The server withholds channel opens and command acknowledgments while a
second command and SFTP share the transport. Other cases cover startup
cancellation, bounded pending opens, late directory handles, a committed
rename with a lost reply, and the unsupported-extension fallback. The
[file tests](../internal/computers/ssh_cancel_test.go) also pause reads and
uploads before publication.

### OpenSSH and Git worktrees

Run `python scripts/test_openssh.py` from the repository root with Python 3,
Go and a local Docker engine configured for Linux containers. The first
build needs access to the Go image, Debian packages and any missing Go
modules. The [runner](../scripts/test_openssh.py) sends Docker a Dockerfile
and a compiled Linux test binary. It mounts no checkout, publishes no ports
and runs the test with external networking disabled. The container creates
temporary Ed25519 keys, pins its own host key and runs OpenSSH as an
unprivileged account. Docker removes the container on exit and can reuse
the image for later runs.

The [opt-in jobs test](../internal/jobs/openssh_integration_test.go) uses a
scripted provider and a disposable repository. It checks that a write job
creates a Git worktree from committed HEAD, a read-only verifier sees the
candidate without editing it, and the primary checkout stays clean. It
also checks refusal outside Git, file replacement with permissions preserved,
and reuse of SSH and SFTP after command cancellation. The lease test compares
OpenSSH's connection addresses and ports. Concurrent workers must use
different connections. A later worker must reuse the returned connection
and read the expected file over SFTP. The cancellation
fixture runs the production job watcher, waits for a child process to start,
requires an acknowledged empty group and independently checks the child PID.
The image needs `/usr/bin/python3`. Ordinary Go tests exclude this fixture.

On 2026-12-16 the original four scenarios passed, including the supervised
cancellation check. On 2026-12-31 all five scenarios passed three consecutive
runs with OpenSSH 9.2 and Git 2.39.5 after fixing an intermittent SFTP
shutdown error. Site-specific SSH policies, network failures between machines
and cleanup of detached processes still need separate checks.

## SubQ Savant remediation

Run sequentially from the repository root with cached modules, a fresh
home and no ambient keys or live flags. Restrict networking to loopback.
Use `GOPROXY=off`, `GOTOOLCHAIN=local` and `GOTELEMETRY=off`.

```bash
go test -count=1 -skip Live ./internal/provider/subq ./internal/provider/openaicompat ./internal/cost ./internal/session
go test -count=1 -skip Live -run SubQ ./internal/agent ./internal/app ./internal/jobs ./cmd/packetcode
go test -count=1 -skip Live ./internal/provider ./internal/agent ./internal/app ./internal/config ./internal/jobs ./cmd/packetcode
go test -count=1 -skip Live -v -run '^TestSubQLargeRoundTrip$/^control$' ./internal/agent
go test -count=1 -skip Live -v -run '^TestSubQLargeRoundTrip$/^large$' ./internal/agent
```

The [versioned fixtures](../internal/provider/subq/testdata) use synthetic
data and standard estimated rates. The two expected totals are 60 tokens
at $0.00001310 and 4,000,000 at $0.130008. The
[agent tests](../internal/agent/subq_remediation_test.go) check zero
actions on invalid batches, usage on failure and exact transcript replay.
The [TUI sequence](../internal/app/subq_remediation_test.go) switches
effort and providers while a job is running, then checks continuation,
compaction and reload. The [job tests](../internal/jobs/subq_test.go)
exercise a one-token budget with and without compatibility fallback.

On 2026-12-15, fresh Linux amd64 Go 1.26.12 test processes recorded
the following single samples. Elapsed time includes local session creation,
save, reload, serialization, a direct loopback POST and payload comparison.
Disk growth is the session JSON size delta. Peak RSS is process-wide
Linux `VmHWM`, including the test harness.

| Input bytes | Request bytes | JSON growth (bytes) | Elapsed | Peak RSS (KiB) |
|---:|---:|---:|---:|---:|
| 134 | 257 | 222 | 81 ms | 11,392 |
| 12,000,006 | 12,000,129 | 12,000,094 | 1.210 s | 129,908 |

Both samples preserved every byte through `THEEND`. The large input used
3,000,000 copies of `abc ` followed by that sentinel. This transport test
deliberately exercises the shared wire codec without admission.
`TestSubQSharedWindowRefusal` separately verifies that the native estimate
refuses the same prompt before dispatch. Neither test measures live token
capacity. See the [local policy and open questions](research/subq-provider.md).

## Context token accounting

Run the accounting checks offline from the repository root.

```bash
go test -count=1 -run '^(TestRequestContext|TestContext|TestSubQToolRoundTrip)' ./internal/session ./internal/agent
```

The [provider fixtures](../internal/agent/context_usage_test.go) exercise
Anthropic Messages, Gemini, OpenAI Chat Completions and Responses, and
Ollama through local HTTP servers. Each fixture expects one request.
The [SubQ tool round trip](../internal/agent/subq_test.go) checks two
separate samples and a final occupancy of 4,000,000 tokens. Cache reads
and writes are included in input. Reported reasoning is part of output.
Neither subset adds tokens to occupancy.

Run the [reasoning replay checks](../internal/agent/reasoning_replay_test.go)
with synthetic history and local HTTP servers.

```bash
go test -race -count=1 -run 'ReasoningReplay|ReasoningOrigin|TestContextOnlyCountsReasoning|TestToWireMessages' ./internal/agent ./internal/provider/minimax ./internal/provider/openaicompat ./internal/app
```

Check the MiniMax tool follow-up, switch to SubQ, reload the session and
switch back. The same MiniMax model and endpoint should receive only their
own reasoning. Check preflight, request JSON and local estimates for
unknown origins, model changes and endpoint changes. Keep visible answers
and tool results intact.

To inspect the latest sample, read `context_samples[-1]` in the local
session JSON. Add `input_tokens` and `output_tokens` for the request size.
The optional `window` is the active model's limit when known. An
`input_estimated` or `output_estimated` flag identifies a local estimate.
The input fallback counts the assembled messages, projected tool results
and tool definitions. Interrupted streams without usage add no estimate.

The live gauge uses `token_usage.context_tokens` and the optional
`context_estimated` flag. After compaction the gauge describes the
shortened transcript, while a reported summarization request remains in
the sample history. The [session tests](../internal/session/context_test.go)
cover the 32-sample limit, reload, independent snapshots and billing totals.
The fixtures check accounting against supplied counts. They do not measure
live tokenizer accuracy.

Use `go test -run '^(TestNativeCount|TestPreflight)' ./internal/provider ./internal/app`
for [native preflight](providers.md#native-input-token-counts). The
[provider tests](../internal/provider/token_count_test.go) compare count
and generation payloads on loopback servers, including tool calls and
results. They exercise authentication, malformed and oversized replies,
redirect refusal, rate limits and stalled response bodies. The
[terminal tests](../internal/app/preflight_test.go) cover both directions
of disagreement with the local estimate, prompt hooks, queue order,
timeouts, Ctrl+C and stale replies after switching models or sessions.

## Interactive prompts and plans

```text
go test -race -run 'Queue|Question|AskUser|Answer|Plan|InteractiveCommands' ./internal/app ./internal/agent ./internal/jobs ./internal/tools
```

The [combined flow](../internal/app/interactive_commands_test.go) uses
the terminal app's tool registry and a fake provider. A question during
read-only planning must reach the intended request while an edited follow-up
remains paused. Queue tests cover cancellation, literal slashes, protected
automatic entries, custom commands and skill grants. Question tests cover
concurrent IDs, read-only jobs, skipped answers, timeouts and shutdown.
[Plan checks](../internal/app/plan_review_test.go) use local processes in
temporary directories to verify one-use consent, denied checks, exit status,
redaction and stale revisions. No provider credentials are needed.

## Image, web and repository context

```text
go test -race -run 'Vision|Image|Search|RepoMap|LocalMap' ./internal/... ./cmd/packetcode
```

Use generated local PNG and JPEG fixtures and mock transports. Check the
destination, token count and generation payload, tool follow-ups, cancellation,
unsupported models and omission of image bytes from transcripts and
diagnostics. Verify the search preview and outbound JSON agree. Exercise
redirect refusal, timeouts, error redaction, hostile source links, expired
snippets and absent credentials. Repository map tests use temporary trees
with tracked and nested ignores, symlinks, small budgets and missing Git.
These checks verify local contracts. They make no paid requests.

## Local tool and provider checks

```text
go test -race -count=1 ./internal/session ./internal/tools ./internal/computers ./internal/doctor ./cmd/packetcode
go test -race -count=1 ./internal/app ./internal/agent ./internal/provider/...
```

- Test exact backup capacity, a fresh session, existing snapshots and
  over-budget edits. Verify the original stays intact and undo remains
  available. Check result limits at the cap and one entry beyond it.
- Run native path tests on Windows and Unix. Cover parent aliases, links
  that leave and re-enter a project, dangling links, replaced directories
  and non-regular files. Unix fixtures include a FIFO.
- [File mention tests](../internal/app/mentions_test.go) check that an alias
  can attach a sample file but cannot attach a protected dotenv target.
- [Approval tests](../internal/agent/approval_hooks_test.go) record the JSON
  received by a local hook. Check the original and edited arguments,
  one hook invocation for unchanged approvals and zero executions or
  post-tool hooks for a denied edit.
- Compare the model-facing `doctor` report with the CLI. Only the CLI
  probes the host. Try synthetic credentials, malformed URLs and private
  paths. Check for both redaction and absence of unintended writes.
- `TestEmbeddedCatalogBoundaries` replays every snapshot row and both
  sides of each context tier. Use local fixtures for model settings and a
  stub daemon for pulls, interrupted streams, cancellation and removal.
  Change an installed tag or select it while the removal recheck is pending.
  Neither case should issue a DELETE. Live compatibility checks remain opt-in.

## Workflow, transcript and stop checks

```text
go test -race -count=1 ./internal/workflow ./internal/ui/components/workflowview ./internal/jobs ./internal/ui/components/agentview ./internal/ui/components/jobs ./internal/app ./internal/tools ./internal/agent
```

- With the offline workflow fixtures, check that previewing a pipeline
  starts no jobs. Confirm one stage, reject stale confirmations and stop
  at a later gate. Force a verifier failure and check the job IDs, work
  counts, retry limits and token totals after an offered recovery.
- In the [workspace tests](../internal/workflow/workspace_test.go), change
  the registration between stages and before a verifier, retry or recovery.
  Check that the run keeps its original target and queues no job on the
  replacement. Remove the registration during fan-out and check that the
  engine cancels an already queued sibling.
- The [workflow cancellation tests](../internal/workflow/cancellation_test.go)
  use a virtual clock and the real jobs manager. Hold two jobs open past a
  stop request. Check that both IDs appear at five seconds, the original
  failure survives and late results remain available. Check that an earlier
  exit ends the wait immediately and a stuck verifier prevents a retry.
- In the [nested workflow tests](../internal/workflow/nested_test.go), run
  `spawn_agent` through three generations with both settings of `wait`.
  Verify that 14 + 14 + 7 tokens exhaust a 35-token budget, an exhausted
  parent cannot start another job, and an asynchronous result stays
  available. Stop the run after the parent returns and check the grandchild.
- In the [collection tests](../internal/jobs/collection_test.go), cancel
  between child completions and while the parent regains a worker slot.
  Verify the next authorized collection gets each report once. Let the
  tool time out and check that the parent can collect the late child later.
  Force a [session save conflict](../internal/agent/collection_test.go)
  and check the saved tool message before acknowledging the retry.
- In the [built-in review tests](../internal/app/workflow_review_test.go),
  stage one line and add another in the worktree. Check all four saved
  reviewer prompts for each selection. Verify the patch is identical
  across reviewers, template syntax stays literal and protected content
  stays out. Check the omission counts, project boundary, cancellation,
  file-based overrides and both forms of remote placement.
- In the [synthesis tests](../internal/app/review_synthesis_test.go), put
  a distinct finding and file citation after byte 280 in every reply.
  Inspect the fifth job's saved input for both review commands. Check
  that long replies keep their opening and closing text, that only the
  affected job IDs appear in the warning and that a TOML override still
  uses summaries. [Evidence tests](../internal/jobs/review_evidence_test.go)
  check filtering before clipping, valid UTF-8 and isolation between runs.
- Press `f` on a running agent. Check that credentials split across
  chunks, reasoning and tool arguments stay out of this view and the
  foreground context. Complete the job while following and verify the
  display remains filtered.
- Search for a phrase across a soft wrap. Select a later occurrence, resize
  and append text. The same occurrence should remain selected. Use `G` to
  return to the latest output.
- Delay cancellation in the fake provider and shell tests. Verify pending
  status until the turn drains or the process exits. Test late completion,
  timeout and unconfirmed process tree cleanup separately.

## Approval navigation, receipts and headless progress

```text
go test -race -count=1 -run 'Approval|PermissionsExplain' ./internal/ui/components/approval ./internal/app
go test -race -count=1 -run 'Catalog|Quote|Receipt|InvalidUsage|MissingOutputRate|PartialCost' ./internal/provider/... ./internal/cost ./internal/agent ./internal/jobs ./internal/app ./cmd/packetcode
go test -race -count=1 -run 'RunJSONL|ServerUsageReader' ./cmd/packetcode
```

- Page through wrapped command text and diffs, resize, then check the
  selected decision and draft. Try a window below 12×5 and verify that
  hidden approval choices cannot be activated. Exercise exact commands,
  prefixes, quoted arguments, compound prompts, explicit denies and
  read-only mode. The [terminal harness](tui-parity-harness.md) covers
  POSIX rendering and native Windows ConPTY interaction.
- Keep fixtures local. The MiniMax job test uses a loopback server and a
  tool follow-up at 512,000 and 512,001 input tokens. Compare both receipts
  with the job, session, daily and cumulative totals. Check that malformed
  counts cannot satisfy a budget and that a missing rate preserves a
  partial estimate. The catalog tests exercise refresh and failure retention
  with a local HTTP fixture. No live refresh or provider account is required.
- Parse each line independently. Check sequence numbers, redaction,
  cancellation, broken pipes and a single final result. The CLI test uses
  the built binary and local stub to check an approved and a blocked write.
  The [JSON Lines contract](manual.md#json-lines-progress) explains the
  difference between request usage and final totals.

## MCP selection and LM Studio

```text
go test -race -count=10 -run 'MCPStdioTransport|MCPServersAbsentEmptyExplicit|TestStdio|TestManager_Shutdown|TestClient_BlockedWriteHonorsCancellation' ./internal/acp ./internal/mcp
go test -race -count=1 -run 'MCP|LMStudio' ./internal/session ./internal/tools ./internal/agent ./internal/app ./cmd/packetcode
go test -race -count=1 ./internal/discover ./internal/provider/openaicompat
```

The first command checks `session/new` and `session/load` with omitted and
explicit stdio types. The [discovery fixtures](../internal/mcp/stdio_catalog_test.go)
check an empty middle page, duplicate tools, invalid or repeated cursors,
the combined size limit and failure or cancellation on a later page.
The [process tests](../internal/mcp/manager_test.go)
start a local child and verify that cancellation during initialization and
shutdown after an early stdout close both collect its exit status.

`TestLMStudioResumedMCPSelection` launches a disposable stdio server and
uses a loopback HTTP fixture. It resumes a saved chat with three MCP tools.
Only one tool is both selected and within budget. Check its presence in the
preflight preview and both generation requests, the real stdio tool result
in the follow-up and the two local usage receipts.

Additional cases cover hidden calls under bypass, a server replacement
during approval, stale preflight results, compaction and session isolation.
Discovery cases cover keyless setup, inactive or conflicting configurations,
timeouts, redirects, unloaded instances, capability changes and unsolicited
tool calls. Interleaved call fixtures check argument ordering and rejection
of an entire batch with duplicate IDs. These tests require neither LM Studio
nor a live model.

For an optional manual check, use a disposable directory and a trusted local
LM Studio server. Verify that the picker lists only loaded LLMs and matches
their actual context lengths. Compare a text-only model with a tool-trained
model before evaluating single and parallel tool calls. Record model and
server versions separately from the offline results.

## Shell sandbox and remote MCP

Run the local fixtures without a live MCP service or provider credentials.

```text
go test -race -count=1 ./internal/mcp ./internal/sandbox
go test -race -count=1 -run 'RemoteMCP|HTTPApproval|HTTPStatus|Sandbox|JobShellInherits' ./cmd/packetcode ./internal/app ./internal/computers ./internal/jobs
```

The [HTTP MCP](mcp.md#streamable-http) fixtures cover offline configuration
checks, mixed DNS answers, redirects, rejected certificates, cancelled and
stalled requests, JSON and SSE framing, bounded output, credential echoes,
discovery, manual restart and approval under Bypass. Check that both
untrusted markers survive the tool-role projection. On Linux,
`TestHTTPTransportSystemTLS` trusts a loopback test certificate in a child
process, verifies SNI and checks that a mismatched host receives no request.
The fixture leaves host certificates untouched. These tests do not establish
interoperability with a public service or its TLS chain.

Run the following on a supported unprivileged Linux account with working
namespaces and [Bubblewrap](security.md#local-shell-sandbox). The first
command exercises the real foreground and background read-only shell paths.
The second also checks writes inside the project and read-only Git metadata.

```sh
PACKETCODE_TEST_BWRAP=read-only go test -count=1 ./internal/sandbox ./internal/computers -run 'ShellSandboxIsolation|SandboxReadOnlyShellIntegration'
PACKETCODE_TEST_BWRAP=workspace-write go test -count=1 ./internal/sandbox -run ShellSandboxIsolation
```

The normal suite checks unsupported platforms and invalid settings without
requiring Bubblewrap. On an unsupported host an explicit profile must fail
before the proposed command runs. Keep the profile off for ordinary launches.

## Local editing, recovery and shell jobs

Use a disposable local Git repository. These focused checks use temporary
files, synthetic messages, local processes and controlled responses.

```text
go test ./internal/tools -run 'Test(StaleWrite|Shell|BackgroundShell|LSP)'
go test ./internal/session -run 'Test(ShellCheckpoint|Rewind|PruneBackups)'
go test ./internal/app -run 'Test(Rewind|Fork|Worktree|Shell)'
go test ./internal/jobs -run TestManaged
go test ./internal/toolout ./internal/procrun
```

- **Stale edits.** Read a file, change it outside the app, and try both
  `write_file` and `patch_file`. Each should request a fresh read and preserve
  the external change. The tests include same-size changes with a restored
  timestamp, empty files, partial reads, deleted files and session switches.
  The local guard compares the recorded file version and backup immediately
  before replacement. Another process can still race that final check.
  SSH edits and commands issued through a shell do not have this guard.
- **Rewind.** The [checkpoint tests](../internal/session/checkpoints_test.go)
  verify mixed shell and native edits, renames, deletions, ignored files,
  permission-sensitive paths, conflicts, failed-save rollback and retention.
  The [picker test](../internal/app/rewind_shell_test.go) runs a foreground
  shell, previews a new file, confirms restoration and checks the resulting
  conversation. Also check that Cancel is initially selected and that the
  project Git index and HEAD remain unchanged.
- **Recovery limits.** The live session records eligible worktree changes
  around approved synchronous shell commands, including failed commands.
  Concurrent edits during that window can appear in the same preview.
  Check every listed path. The private Git stores contain changed
  before-images. Ignored untracked files, sensitive filenames, recognized
  credentials, symlinks and non-regular files are excluded from shell
  recovery. Scans stop at 10,000 paths or 32 MiB of regular file data.
  The shadow history retains up to 32 batches and 128 MiB per run.
  Restores validate up to 32 MiB of file images. Shell effects outside the
  project, background jobs, staging and Git commits are outside its scope.
  Resuming, undoing and restarting invalidate earlier file checkpoints.
  Startup prunes inactive backup trees after 14 days by default.
- **Shell lifetime and output.** Start a harmless local background command
  with `execute_command` and `background: true`. Use `/shell` and
  `/shell output <id>` to inspect it. Confirm `/shell stop <id> --yes`
  stops the command and that a new session cannot access its ID or output.
  The tests exercise deadlines, process groups, bounded tail paging,
  redaction before storage and spill-handle invalidation.
- **Worktrees.** For a completed write job or a local fork, use
  `/worktree list` and preview `apply`, `merge` or `cleanup` with its ID.
  Confirm only after inspecting the preview. Test a change between preview
  and confirmation. It must invalidate the preview. The [managed worktree
  tests](../internal/jobs/transfer_test.go) also check protected paths,
  changed branches and cleanup with ignored files present.
- **Language servers.** The `TestLSP` tests cover availability, local
  executable trust, protocol bounds, navigation and diagnostics using
  a temporary server. A missing server returns an unavailable result.
  To exercise a trusted installed `gopls`, explicitly set
  `PACKETCODE_TEST_GOPLS=1` for `go test ./internal/tools -run TestLSPInstalledGopls`.
  Check `lsp_diagnostics` and `lsp_navigation` in a local session.
  Optional automatic checks require `[behavior] auto_lsp = true` and
  an applicable permission grant.

## Advertised feature map

- **CLI and headless automation:** `cmd/packetcode` tests cover public command
  help, argument validation, JSON output, approvals, provider selection,
  session persistence/resume, error recovery, diagnostics, skills, ACP, and
  Sugar sign-in. Subprocess tests use local deterministic services rather than
  paid provider credentials.
- **Terminal interaction:** `internal/app` and `internal/ui` cover command
  dispatch, pickers, multiline input, completion, approvals, queue recovery,
  permissions, sessions, background views, loops, and rendering. The PTY suite
  separately checks terminal output and resize.
- **Tools and workspace boundaries:** `internal/tools`, `internal/computers`,
  `internal/permissions`, and `internal/session` cover reads, edits, backups,
  shell execution, root confinement, secret-file refusal, fetch limits, plans,
  and permission enforcement. Tests use temporary workspaces and local services.
- **Background agents and workflows:** `internal/jobs`, `internal/workflow`,
  and app integration tests cover spawning, concurrency limits, isolated Git
  worktrees, persistence, abandoned-job recovery, cancellation, result
  injection, verifiers, retry limits, and budgets.
- **Skills, MCP, hooks, and statusline:** their owning packages and app tests
  cover discovery, trust/temporary authority, local skill installation,
  subprocess protocol lifecycles, reconnect/cancellation, hook failures,
  custom statusline input, and theme loading.
- **Providers and usage:** `internal/provider/...`, `internal/agent`, and
  `internal/cost` cover protocol encoding, streaming completion/failure,
  authentication/configuration contracts, context accounting, loop detection,
  cache usage, and persisted cost attribution. Fixtures establish client
  behavior against controlled responses, not each upstream service's health.
- **Distribution** includes all six binary targets and a GoReleaser snapshot.
  Temporary signing keys exercise the installer and tamper checks. The Windows
  check repeats the persistence package ten times, including held-reader
  replacement and external-lock regressions.

These groups make the feature claims traceable. Passing them is not a claim
that every possible feature combination or external environment was tested.

During the 2026-10-25 pass, the opt-in live Codex text, tool-call, and reasoning
smokes passed using one existing account with `gpt-5.6-sol`. Other live provider
accounts and the environments below remain external checks.

## External end-to-end checks

The following require their actual service, client, hardware, or credentials:

- Every hosted provider's current catalog, account entitlement, rate limits,
  billing, and live tool execution. `CODEX_LIVE=1 go test
  ./internal/provider/codex -run TestLive -v` is an opt-in live test using the
  local Codex login; ordinary tests skip it.
- A real Ollama daemon and local models; an SSH host with a trusted fingerprint,
  remote tools and worktrees; independently installed MCP servers; and an ACP
  editor client. Controlled protocol/server tests do not replace those checks.
- Sugar's member approval page, production device authorization, coding-task
  bridge, routing, and upstream compute. A local login fixture validates the
  client's request/poll/save sequence only.
- Emulator-specific clipboard, font rendering, native scrollback and
  shifted keys in the user's terminal, including Windows Terminal.
- FAT, UNC/network shares, and crash/power-loss durability. The Windows
  held-reader and contention regressions establish local filesystem behavior;
  filesystem-specific replacement support and external locking still vary.
- Clean-machine release installation, upgrade/rollback, Apple notarization,
  and Windows certificate/reputation behavior. OS signing runs only when the
  build host has the required certificates.

Daemon job resumption, managed-computer provisioning and isolation of the
whole application remain out of scope. [Shell and HTTP checks](#shell-sandbox-and-remote-mcp)
cover local Linux shells and outbound tool calls only.

## Publication gate

Only `scripts/release.py prepare` should tag a release. It requires a clean
checkout with passing Windows, macOS and Linux records for that exact commit.
Cross-compilation alone cannot establish that native tests passed. Linux
also covers the browser suites, PTY goldens, screenshots, vulnerability
scan, lint and packaging. Recheck all platforms after a commit changes.

The separate `publish` command verifies the remote branch, tag, signature,
six archive hashes and build metadata, then verifies the uploaded draft
before publication. Follow [the release steps](releases.md). Local records
are maintainer evidence and do not provide an independent build attestation.
