# Maintaining Packetcode

Updated 2027-01-02. The [backlog](backlog.md) sets priorities.
[Completed work](backlog-history.md) links to regression evidence,
including the [P2 integration report](p2-progress.md).
For implementation contracts and regression locations, use
[the developer guide](development.md). [The maintainer handoff](maintainer-handoff.md)
records the latest verified behavior baseline.

## Start with the failure

1. Run `git status --short --branch` and `git log -5 --oneline`. Preserve
   unrelated local work. Start a `codex/` branch for a bounded fix.
2. Capture the failing command or test, its full error, OS, and `go version`.
   Remove credentials and conversation contents from shared evidence.
3. Reproduce with the smallest relevant package test before editing. A timeout
   under load is a signal to inspect deadlines and teardown, not to remove the
   assertion. Use `internal/testwait` for asynchronous test deadlines.
4. Make one behavior change, add a regression test that fails without it, and
   run the package test. Keep a short changelog entry describing user behavior.
5. Run the merge checks below. Use the [local release process](releases.md)
   before tagging.

## Merge checks

Run these sequentially to avoid competing process-heavy test suites:

```powershell
go mod verify
go vet ./...
go test ./...
go test -race -count=1 ./...
golangci-lint run --max-issues-per-linter=0 --max-same-issues=0 ./...
```

Repeat the lint with `GOOS=linux`, `GOOS=darwin` and `GOOS=windows`.
If `internal/jobs` fails or hangs under load, rerun it alone with
`-count=1 -timeout 420s` before treating it as a regression.

For the full platform check, run `python scripts/release.py check` on Windows
or `python3 scripts/release.py check` on macOS and Linux. A clean checkout
records its native result under `dist/checks/`. Local edits can be tested but
cannot produce release evidence. See [testing](testing.md#publication-gate).

Useful focused tests:

| Changed area | Command |
| --- | --- |
| Foreground CLI commands and budgets | `go test ./internal/app ./internal/agent ./internal/cost ./internal/provider` |
| Permissions or skill lifecycle | `go test ./internal/permissions ./internal/skills ./internal/app` |
| Job records or shutdown | `go test -race ./internal/jobs ./internal/workflow` |
| MCP or ACP lifecycle | `go test -race ./internal/mcp ./internal/acp` |
| Worktree changes and recovery | `go test ./internal/git ./internal/jobs ./internal/session ./internal/app` |
| Shell output, lifecycle and language servers | `go test ./internal/tools ./internal/procrun ./internal/toolout ./internal/computers ./internal/agent` |
| File tools or secret-file refusal | `go test ./internal/tools` |
| Provider protocol or context | `go test ./internal/provider/... ./internal/agent` |
| Updates and unsaved work | `go test ./internal/update ./internal/session ./internal/jobs ./internal/app ./cmd/packetcode` |
| Evidence, repository reviews and trials | `go test ./internal/tools ./internal/workflow ./internal/trial ./internal/app` |
| Signing summary | `sh scripts/test-signing-config.sh` |
| Release gates and real signatures | `python -m unittest discover -s scripts -p release_test.py` |
| Legacy installer signature behavior | `bash scripts/test-install-verify.sh` |
| Installer end to end | Pipe `install.sh` to `bash` in a clean `debian:stable-slim` container, once whole and once truncated (`head -c 4000`), which must install nothing |
| Codex model catalog or effort | `go test ./internal/provider/codex ./cmd/packetcode` |

Shell-script checks require Bash/sh (Git Bash works for the signing-summary
check on Windows). `make tui-golden-check` requires the documented Linux,
macOS, or WSL PTY environment; see [the TUI harness](tui-parity-harness.md).
On Windows without WSL, [testing](testing.md) describes a Docker route.

## Protect state and permissions

- A job rejected with `persistence_failed` has not started. Check free disk
  space and the configured jobs directory. A shutdown persistence error means
  a record still needs saving. Leave the window open, restore storage and
  use `/jobs retry`. Inspect `/sessions health` if another client changed
  the current chat. Do not delete records as a generic repair.
- Skill grants are temporary foreground authority. Keep user policy changes
  in the session policy, and do not copy grants into trust snapshots, queued
  turns, or background-job policies.
- Prefix rules cannot safely interpret every shell expression. An approval
  prompt for an expansion or escaped command is intentional. Do not widen the
  rule to the entire shell to silence it.
- Code intelligence must use the same dotenv-file exclusions as file reads,
  including resolved symlinks and discovered files.
- Cancellation during an MCP write can leave a partial JSON frame. The client
  aborts that transport; restart the configured server once its cause is fixed.
  Avoid automatic retry of a tool call that may already have had effects.

## Keep recovery simple

- Failure or cancellation pauses unsent drafts. Inspect `/queue`, remove unwanted
  entries with `/queue drop N`, and use `/queue resume` while idle. New prompts
  join the paused queue; `/queue clear` lets you start fresh.
- A failed headless run prints its session ID and an interactive resume command
  when a session exists. Review saved history from the same directory before
  continuing. Completed tool actions are not automatically undone.
- `/jobs resubmit ID` starts a new run of recovered work using its full job ID.
  It preserves the previous record, and concurrent resubmit requests cannot
  launch duplicate successors.
- For a stopped MCP server, `/mcp status NAME` and `/mcp tools NAME` point to
  logs and manual reconnection. Editing the configuration requires restarting
  Packetcode; reconnecting does not repeat failed tool calls.
- On supported Windows filesystems, Packetcode's state readers and native rename
  path allow atomic replacement during a read. Unsupported filesystems retain
  the bounded legacy retry path. An external process opening a state file
  without deletion sharing can still block replacement; a failed save reports
  its error and retains the prior file rather than truncating it.

Use `packetcode doctor` for configuration/state diagnosis; see
[operational runbooks](runbooks.md) for credential and storage procedures.
For a confirmed regression, revert the specific fix commit on a branch and
run its tests, rather than resetting main or removing saved state. Do not
revert a permission or secret-file protection merely to remove an approval.

Provider catalog updates, backup retention, new MCP transports, and the TUI v2
migration remain separate work. None is needed to keep the current binary
running. The existing audit's external trust questions still need an explicit
decision: ACP client trust, repository-authored instructions, custom HTTP
provider endpoints, and signature policy for legacy installers.

Cost tracking attributes new usage deltas to each provider/model, so switching
models no longer reprices earlier tokens. Existing tallies retain the estimate
under the last model they stored; lost historical attribution cannot be
reconstructed. Mixed sessions are labelled in `/cost`. Provider usage remains
the source for actual billed charges, and downgrading to an older binary can
discard the new attribution buckets. See [compatibility](compatibility.md).
