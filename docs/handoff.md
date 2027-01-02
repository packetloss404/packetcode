# Audit handoff

## January 2, 2027 release review

Use the [maintainer handoff](maintainer-handoff.md) for current status.
The Windows check record and log were verified for `10a6d94` with Go 1.26.12.
The subsequent Windows development install included an additional Savant 1.5
patch. Its model selection was tested locally. The original native results
do not cover that patch or later commits.

The 20 [P2 changes](backlog-history.md#p2-product-improvements) reached
main at `f7d9914`. The [integration record](p2-progress.md) separates
fixture checks from live checks. See the [new release sequence](backlog.md#agreed-implementation-order).

### Offline regression checks

On `f7d9914`, local probes reproduced two unsafe restart decisions. One
requested a restart after another window deleted the chat. The other
requested a restart with a failed job save that still failed at shutdown.
A clean Git checkout with `core.autocrlf=true` also lost its only file
from the review plan. SubQ returned 1.4 silently for an empty catalog
and rejected a saved 1.5 chat. See the [regression checks](testing.md#windows-checkout-and-savant-regressions)
and [updater checks](testing.md#signed-updates-and-restart).

After the fixes, the five original probes passed against the working
tree on Windows. A deleted chat kept the current process open, the unsaved
job blocked installation and the clean CRLF file qualified for review.
Both Savant versions reopened and empty discovery showed a fallback notice.

A temporary Windows build redirected the native SubQ endpoint to a
loopback fixture. Two CLI processes started and resumed the same 1.5 chat
with 1.4 configured as the default. The second request kept the first
exchange, the chosen effort and the prompt cache key. The fixture received
two requests and returned synthetic usage. Account access and billing
remain unverified.

Peer review covered all five fixes. The updater now checks for active work
before reading chat files at install time. A working-tree attribute change
excludes only the paths whose checkout policy no longer matches the commit.
The full Windows Go suite passed with and without the race detector across
65 test packages. All 14 desktop and mobile manual checks passed. These
are development results. Collect new [native release records](testing.md#publication-gate)
from one clean commit before publishing.

## December 30 backlog review

**[P1 item 1, ACP usage](backlog-history.md#1-session-ownership-and-accounting) is implemented.**
At `d9bde2b`, a measured zero and a missing provider receipt produced identical
ACP usage. `TestACPUsageDistinguishesMeasuredZeroFromMissingReceipt` now
checks both cases. A three-turn macOS test of the CLI with a local provider
confirmed that the prompt result and the usage query agreed. When the middle
turn lacked a receipt, the estimate stayed out of the totals. The last turn
cleared the estimate flag and kept the count of one unconfirmed request.

Open-session rename (`bd24d9e`), concurrent chat protection and shared saves
are on main. The [signed updater](releases.md#self-updates) is implemented.
Keep native updater checks in [release preparation](backlog.md#release-v0100).

**[P1 item 8, parser cancellation](backlog-history.md#3-provider-reliability) is verified.**
The old test skipped because it searched for an obsolete stack frame.
The [new test](../internal/provider/openaicompat/cancel_leak_test.go) passed
300 runs on macOS with `-race -count=100 -cpu=1,2,4` and no skips. Two
temporary test overlays confirmed that it fails if the parser returns too
early or if a send ignores cancellation. The provider race suite and the
SubQ no-replay checks passed. The production parser is unchanged.

**[P1 item 4, workflow workspace identity](backlog-history.md#2-workflow-cancellation-and-child-results) is implemented.**
At `d9bde2b`, changing a registration between stages redirected the second
stage while the run still showed the first computer. The preview now shows
the bound computer and root. [Offline workflow tests](../internal/workflow/workspace_test.go)
cover explicit and inherited targets, partial fan-out, retries, verifiers
and both recovery choices. A missing or changed target stops the run
before the next job enters the queue.

**[P1 item 5a, first workflow failure](backlog-history.md#2-workflow-cancellation-and-child-results) is implemented.**
Running the [fan-out tests](../internal/workflow/engine_test.go) against
the engine from `6b0ed48` reproduced the same error in both cases. The run
named the first cancelled sibling. The step and run now name the middle
job and show its provider error when it fails. When the user cancels the
last job individually, both name that job even after all three are cancelled.
Both tests passed 30 times each on macOS with `-race -count=10 -cpu=1,2,4`.

**[P1 item 5b, bounded cancellation](backlog-history.md#2-workflow-cancellation-and-child-results) is implemented.**
At `6d90875`, two children received cancellation but held the workflow open
past five seconds. The [virtual-time tests](../internal/workflow/cancellation_test.go)
now check the deadline after a user stop, parent cancellation and sibling
failure. A job that exits in time is accounted for immediately. The run
lists outstanding job IDs alongside the original error and starts no more
work. A late result stays available in the jobs manager.

**[P1 item 5c, nested budgets and cancellation](backlog-history.md#2-workflow-cancellation-and-child-results) is implemented.**
At `c1ccb9a`, the [three-generation test](../internal/workflow/nested_test.go)
started another step after spending its 35-token budget. A separate run
completed while a grandchild was still working. The engine now waits for
descendants without collecting their results. The run records each receipt
before a tool can spawn another job. Cancelling the run reaches every
generation and reports outstanding job IDs after five seconds.

**[P1 item 6a, background agent result delivery](backlog-history.md#2-workflow-cancellation-and-child-results) is implemented.**
At `be0e030`, cancelling a collection between two child completions left
neither report pending. Cancellation while the parent regained its worker
slot also returned a report. The [collection tests](../internal/jobs/collection_test.go)
now verify both cancellations, a partial timeout and competing collectors.
The [session test](../internal/agent/collection_test.go) forces a save
conflict and checks that only the successful retry consumes the report.
The focused tests passed 30 runs each on macOS with `-race -count=10 -cpu=1,2,4`.
A temporary Go test with a scripted provider also passed three runs under
`-race`. With one worker slot, the parent spawned an asynchronous child
and collected twice. Only the first reply in the saved chat contained
the child's report.

**[P1 item 6b, review input](backlog-history.md#built-in-review-evidence) is implemented.**
At `eaa7fff`, the default, staged and unstaged selections produced twelve
reviewer prompts without a patch. The [workflow review tests](../internal/app/workflow_review_test.go)
now check all twelve prompts against saved job transcripts. Each group of
four receives identical patch data, with protected content filtered out.
The chat and prompts report omissions by reason. If a listed change
disappears, it counts as unavailable. The [Git reader](../internal/git/changes.go)
only runs locally. Remote reviews describe the limits of file inspection.
A temporary test with 67 staged entries included 64 in a 10,382-byte
patch. The coverage note identified one protected entry and two beyond
the entry limit.

**[P1 item 6c, review synthesis](backlog-history.md#built-in-review-evidence) is implemented.**
At `dae820b`, the fifth job received all four opening lines and none of
the findings or file citations placed after byte 280. The [offline tests](../internal/app/review_synthesis_test.go)
now verify that each finding and citation appears once in the saved
synthesis prompt for both review commands. Each specialist has a 7 KiB
allowance. A longer reply keeps its beginning and end, and the chat lists
the affected job IDs. [Evidence tests](../internal/jobs/review_evidence_test.go)
cover filtering, UTF-8 boundaries and isolation between runs.

**[P1 item 7, attachment and approval enforcement](backlog-history.md#4-tool-boundaries-and-mcp) is implemented.**
At `d312d68`, the [mention test](../internal/app/mentions_test.go) attached
two aliases to protected dotenv fixtures. Only the alias to `.env.sample`
now attaches. In the [approval test](../internal/agent/approval_hooks_test.go),
the hook saw only the proposal and the recording tool ran the blocked edit
once. The hook now sees the edit after permission checks. A refusal leaves
one tool result in the chat and skips execution and post-tool hooks.

**[P1 item 9, reasoning history on provider switches](backlog-history.md#3-provider-reliability) is implemented.**
At `302ebb1`, the [loopback test](../internal/agent/reasoning_replay_test.go)
found both SubQ reasoning and reasoning of unknown origin in a MiniMax
request. Returning to MiniMax after a reload now restores only that
model's own reasoning from the same endpoint. A tool follow-up keeps
its `<think>` block and call ID. The [wire checks](../internal/provider/openaicompat/think_test.go)
also verify that the replay byte count matches what the adapter sends.

**[P1 item 10, MCP reliability and ACP compatibility](backlog-history.md#4-tool-boundaries-and-mcp) is implemented.**
At `cd5b86f`, ACP rejected a missing `type` on both session creation and
load, stdio discovery stopped at page one and shutdown could return while
the child was still running after closing stdout. The [offline checks](testing.md#mcp-selection-and-lm-studio)
now cover both forms of stdio configuration, complete discovery, repeated
cursors and child cleanup during startup cancellation and shutdown. Ten
consecutive runs passed with the race detector on macOS.

With a disposable two-page server, the built CLI reported two tools via
`_packetcode/mcp/list` after `session/new` with an omitted type and after
`session/load` with explicit `stdio`. A repeated cursor failed startup
without revealing the cursor value. The child exited on both session
closes and after the failed startup. See the subsequent [Zed check](research/gui-integrations.md#disposable-zed-check).

### v0.10.0 release preparation

The P1 series ends at `e1d082a`. The [browser regression](../tests/browser/manual.spec.js)
reproduced the stale pipeline warning in that checkout. The corrected
[manual](packetcode-manual.html#pipeline-stages) and [advanced guide](advanced-guide.md#9-workflows-and-loops)
explain stage confirmation, recovery and loss of run progress on exit.

**Local preflight on December 30.** The macOS ARM64 release driver passed
12 release tests, module verification, vet, the Go suite and 27 smoke checks.
The full race suite, lint for all three targets, 14 manual browser checks
and 28 website checks passed. These checks ran with local changes and
produced no release record.

The [updater fixtures](testing.md#signed-updates-and-restart) passed on
macOS ARM64 and in an isolated Linux ARM64 container. The restart opened
the saved chat in read-only mode. Its transcript, token usage and request
count stayed unchanged. The Windows x64 test binaries compiled only.

A disposable copy of the macOS installer verified a local archive signed
with a temporary test key. The installed CLI matched the check binary
and passed `--version` and `run --help`. Changing the archive caused the
installer to reject it and preserve the installed copy.

**December 31 update.** Native release records under `dist/checks` on the
build machine report success for Windows, Linux and macOS at `10a6d94`
with Go 1.26.12. At that point main was on the candidate, the release
signer was unavailable on the build host, and the Windows install was
deferred. See the [January update](#january-2-2027-release-review).

## December 17 Savant review follow-up

**December 17 update.** The [ACP input review](audit/acp-stdio-2026-12-17.md)
answers U1 and F-09 for the current PacketBench desktop path. PacketBench
retired the ACP client. An external ACP launcher must keep stdin private.

**Completed on main.** [`b51e824`](https://github.com/packetloss404/packetcode/commit/b51e8241ce23f59220923be114efc83b0d92ffd9)
covers failed-save publication, literal patch matching and retention of
rejected drafts. Six tests reproduced the defects on `7d73d39`. The
same-location whitespace control passed on both trees. All seven passed
after the fixes. See the [test evidence](research/subq-tooling.md#verified-implementation).
The interrupted Ollama pull had already been fixed in `7d73d39`.

**Handoff check.** A clean Windows export of `b51e824` passed those
seven named tests and `TestPullModelFailsClosed`. The separate
`TestParseSSE_CancelledConsumerDoesNotStrandTheParser` skipped before
its assertion. The [December 30 follow-up](#december-30-backlog-review)
records the replacement check. These tests used local fixtures only.

**Review scope.** The [pilot](research/subq-tooling.md#packetcode-repository-review-pilot)
sampled `7c47775`. Its 793-file request timed out without a review or a
receipt. The [component run](research/subq-tooling.md#savant-component-review-at-abf6285)
covered 802 eligible files at `abf6285` across 46 completed component
reviews and two syntheses. Thirty tracked paths were excluded. Keep
revision, exclusions and test evidence with future reviews. The
[three proposed tools](backlog-history.md#5-product-proposals) were subsequently
implemented in the [P2 work](p2-progress.md#scope-of-the-first-implementation).

## September 11 usability and developer update

The behavior baseline is `7f7ecb3`, with
[all 16 CI jobs passing](https://github.com/packetloss404/packetcode/actions/runs/34664539030).
Failures now pause queued prompts for explicit `/queue resume`; cancellation
and loop stops cannot restart discarded work. Approval choices explain their
session scope, and job/MCP/headless recovery gives usable next steps without
automatically repeating actions. Concurrent job resubmission is guarded.

Start new work from [the developer guide](development.md) and
[maintenance guide](maintenance.md). [The root handoff](maintainer-handoff.md) records
the current architecture and verification baseline. The user manuals and
[README](../README.md) describe the shipped controls.

Still open: mixed-model cost estimates, backend file-read bounds and SFTP
cancellation repros, provider replay fixtures, and the trust decisions retained
below. These are tracked in [the backlog](backlog.md). The older proposed
Go upgrades, smoke wiring, and approval-metadata corrections are already done;
do not apply their historical patches.

## September 8 maintenance update

The September 5 narrative below is historical. Its advice to upgrade the Go
floor, wire smoke tests into CI, and resolve `collect_agent_results` approval
metadata has already been implemented. Do not apply the old audit patches.
CI now pins Go 1.26.8, the module floor is Go 1.26.0, and smoke tests run on all
three supported operating systems.

The [September 8 hardening review](audit/hardening-2026-09-08.md) covers the new
permission, persistence, MCP, and secret-file regression tests. Use
[the maintenance guide](maintenance.md) for routine work and recovery during
the next month; use [the backlog](backlog.md) for larger feature decisions.

## September 5 historical handoff

Written 2026-09-05, at the end of the one-shot security, correctness, and
half-built-feature audit. It covers what changed, what is deliberately still
open, and what to do about each of those without a high-capability model
available.

This is the audit's handoff. [The maintainer handoff](maintainer-handoff.md) remains the
general maintainer handoff and is not superseded by this file; read that for
architecture and normal development. The audit's own reasoning, with every
finding and its evidence, is in
[docs/audit/security-audit-2026-09-05.md](audit/security-audit-2026-09-05.md).

## Where things stand

`main` moved from `c1bca77` to the audit tip. Twelve commits, each self-contained
and independently revertable, plus this documentation set. Verified on the merged
tree: `go build`, `go vet`, `go mod verify`, `go test -count=1 ./...` (54 packages,
zero failures), and `bash smoke.sh` (27 of 27).

| Commit | What it changes | User-visible? |
| --- | --- | --- |
| `dd71133` | Gemini key moves from the URL query to `x-goog-api-key` | no |
| `6fece2e` | `read_file`, `search_codebase`, and `@`-mentions refuse dotenv files | **yes** |
| `d4f820c` | `@`-mentions resolve symlinks before leaving the project root | **yes**, narrow |
| `571fa98` | a pending approval no longer also reports `NeedsInput` | Agent View icon |
| `f82868e` | the cost tally is fsynced before its rename | no |
| `f04688d` | the ACP permission ceiling matches the policy the server runs | **yes**, for ACP clients |
| `195060b` | config is validated at boot and the missing variable is named | **yes**, new stderr lines |
| `cea8ef7` | opt-in JSON diagnostic log via `PACKETCODE_LOG_FILE` | opt-in |
| `d61a919` | `golang.org/x/crypto` v0.41.0 to v0.43.0 | no |
| `7aa0951` | dead `atomicWrite` helper removed | no |
| `e0ce868` | `smoke.sh` plus `tools/smokestub`, and `make smoke-e2e` | no |
| docs | audit report, patch files, runbooks, this file, QA workbook | no |

## The four behaviour changes, and what they look like when they bite

1. **`.env` is unreadable by the model.** `read_file .env` now returns
   `read_file: refusing to read .env: dotenv secret files hold provider
   credentials...`. `.env.example`, `.env.sample`, `.env.template` and
   `.env.dist` are unaffected. If you genuinely need the agent to see one,
   `execute_command cat .env` still works and is approval-gated, which is the
   point. Revert: `git revert 6fece2e`.
2. **`@`-mentions no longer follow symlinks out of the project.** A mention that
   used to resolve now silently does not attach. Symlinks that stay inside the
   root still work. Revert: `git revert d4f820c`.
3. **ACP clients may be offered fewer permission modes.** If your config has
   `profile = ""` or a `[permissions.profiles.<name>]` table, the ceiling is now
   `ask` rather than `full`, so a client asking for `auto` or `bypass` is
   refused with `permission mode not allowed`. A client that reads
   `_packetcode.permissionModes` from `initialize` adapts on its own. Revert:
   `git revert f04688d`.
4. **New stderr lines at startup** naming settings that were previously inert.
   A new line after a deploy is a config regression, not a code one. Revert:
   `git revert 195060b`.

## Open, and needing a decision that was not mine to make

Each is written up with evidence in the audit report, section 3. None is
critical; all are medium or low.

| ID | Decision | What settles it |
| --- | --- | --- |
| F-08 | Should repository-authored slash commands and workflows be labelled untrusted the way skills already are? Today a cloned repo's `/review` reaches the model as *your* words, and a project workflow can set `system_prompt`, `provider`, and `allow_write` per step. | A product call. `docs/security.md:3` currently accepts this trust class explicitly. |
| F-09 | Should an ACP client be able to name arbitrary MCP commands and any working directory? Fine for a same-user editor; equivalent to arbitrary code execution for anything else on that pipe. | Whether anything other than a same-user editor can reach `packetcode acp` stdin. Check how PacketADE launches it. |
| F-10 | Should a custom provider over plain `http` to a non-loopback host be refused rather than warned? It sends the Bearer key and the whole conversation in cleartext. | Whether any real config does this. `grep 'base_url = "http://' ~/.packetcode/config.toml` on every machine. |
| F-11 | `collect_agent_results` says `RequiresApproval() == true` but is listed as a read-only tool, so it never prompts. The two disagree; pick one. | A one-line change either way: `policy.go:481` or `collect_agent_results.go:35`. |
| F-13 | Should the installers require a signature by default once signed releases exist? | Whether a signed release has shipped yet. |
| U3 | Move the Go floor to 1.26? | Clears the nine remaining stdlib advisories. CI already runs 1.26.3; README says 1.24.2. Patch prepared: `docs/audit/patches/P10b-x-crypto-v0.56.0-go1.26.patch`. |

## What to do in the next thirty days

Ordered by value per unit of risk. Everything here is small and testable without
a strong model.

1. **Move CI to Go 1.26.6.** One line in each of `.github/workflows/ci.yml` and
   `release.yml` (`GO_VERSION`). That alone clears nine of the sixteen remaining
   reachable advisories, with no code change. Verify with `make vulncheck`.
2. **Decide U3.** If yes, `git apply docs/audit/patches/P10b-*.patch`, then edit
   the Go version in `README.md` and `docs/maintainer-handoff.md`. That clears the rest.
3. **Wire `smoke.sh` into CI.** Add `smoke-e2e` to the `ci` target in the
   `Makefile` and a step to `.github/workflows/ci.yml`. It needs no credentials
   and takes about twenty seconds. Watch the first Windows and macOS runs: the
   script has only been exercised on Windows here.
4. **Answer F-09 and F-10** with the greps named above. Both are cheap to check
   and each turns a "medium, conditional" into either a closed item or a small
   patch.
5. **Prune backups.** Audit item H-08: `$PC/backups/` grows without bound and
   `BackupManager.Cleanup` has no production caller. An age-based prune at
   startup is roughly a hundred lines and closes a real disk-usage leak. See
   runbook R9.
6. **Review the trust boundaries.** Since audit section 5, [Streamable HTTP
   MCP](mcp.md#streamable-http) has been implemented under its approved
   contract. The Packet Computers daemon remains deferred.

## What not to do

- **Do not upgrade bubbletea, lipgloss, or bubbles to v2.** It is a breaking
  migration with a golden-file harness attached; it is on the backlog for a
  reason.
- **Do not bump `mattn/go-runewidth`** without re-running `make tui-golden-check`.
  Width tables change cell goldens.
- **Do not "simplify" `internal/permissions/policy.go`.** The deny-direction
  matching looks redundant and is not: it is what stops `git push origin main; :`
  slipping past a deny rule. `smoke.sh` asserts exactly that case.
- **Do not remove `internal/mcp/http_trust.go`** because the transport does not
  exist. It is the approved contract the transport must be built against, and
  its redaction is live in `/mcp logs`.
- **Keep local path resolution shared (H-10).** Code intelligence and
  native tools now use `LocalBackend.Resolve`. Run `go test -run
  LocalConfinement ./internal/computers ./internal/tools` after changing
  path handling. Include Linux or macOS to exercise the FIFO checks.

## Picking this up again

```bash
git log --oneline c1bca77..HEAD          # the audit series
cat docs/audit/security-audit-2026-09-05.md
bash smoke.sh                            # confirm the seams still hold
make vulncheck                           # confirm the dependency picture
packetcode doctor                        # confirm this machine is sane
```

Then run the QA workbook (`python scripts/build_qa_workbook.py`, output
`packetcode-qa-workbook.pdf`) for the manual passes that no automated check
covers: the TUI surfaces, the approval flows, and the screenshot evidence
shot list.
