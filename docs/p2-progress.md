# P2 implementation and verification

The [20 P2 items](backlog-history.md#p2-product-improvements) were developed
from `10a6d94` and integrated on main at `f7d9914`. These results cover the
work described below. The [release checklist](backlog.md#release-v0100)
requires fresh native evidence for the final commit.

| Work | Approach | Verification |
| --- | --- | --- |
| 1 | Isolated Zed, private ACP pipes and loopback replies | Approval, rejection, cancellation, reload and file state |
| 2, 5, 6, 10, 15 | Jobs, workflow and session state, checkpoint limits and remote placement | Save failures, competing writers, receipts, exclusions and no replay |
| 3, 4, 16, 17 | Redacted previews, metadata before dispatch, reasoning and diagnostics | Compare preview and wire requests with local fixtures |
| 7–9 | Review bounded evidence, compare named tests and inspect pinned source | Drift, exclusions, citation ranges, false pass prevention and input budgets |
| 11–13, 18 | Stdio resources, skill catalog, declarative packs and matcher consistency | Opt-in, bounded inputs, explicit denies and failure paths |
| 14, 19, 20 | Runnable workflow examples, terminal events and 404 navigation | Validate templates, exercise terminal input and test focus in Chromium |

## Integration and peer review

The four workstreams were developed in local Git worktrees. Each used
focused fixtures, then the combined branch went through cross-review and
a second review of fixes. The [backlog table](backlog-history.md#p2-product-improvements)
links each item to its implementation or operating instructions.

| Review area | Correction and regression coverage |
| --- | --- |
| Evidence and repository jobs | Kept the confirmed provider instance, checked the final context window, disabled shadow requests and barred generic resubmission after restart. The source scan rejects PacketCode state directories. |
| Patch Trial | Included activated pack hooks in confirmation and execution. Required matching, completed nested test cases. A skipped case invalidates a parent pass. |
| Remote work | Refused authority increases after preview, stopped in-flight connection setup on retirement and preserved earlier rejection information across cancellation. |
| Permission rules and ACP | Rejected empty text selectors. Exact command spelling wins before legacy case folding. |
| Terminal and editor | Stopped parsing flags at the first newline. Kept earlier composer rows visible. The Zed runner checks for an actual cancellation receipt and rejects timeouts. |
| Provider preparation | Rechecked cancellation during OpenRouter discovery. A partial Sugar catalog reproduced a false tool count. Previews now check reported tools and context independently. Source requests require a reported context limit. |

### Verification on the integration branch

- The complete Go race suite covered 65 packages with tests on macOS ARM64.
  Module verification, vet and all 27 offline smoke checks passed.
  One run under load hit the two-second ledger lock timeout in
  `TestTracker_SimultaneousWindowsLoseNothing`. The unchanged test passed
  15 focused race runs and two full reruns with six packages in parallel.
  No timeout or assertion was relaxed.
- The pinned linter reported zero issues for macOS, Linux and Windows
  targets, including a separate Linux check of the OpenSSH tests. Native
  release results for `10a6d94` apply only to the release candidate.
- In a disposable home the compiled CLI redacted a configuration draft
  and installed, enabled and disabled the [documented pack](plugins.md#local-extension-packs).
  In a two-commit test repository, Patch Trial observed `TestSum` fail
  and then pass while `TestZero` passed on both revisions.
- The TUI goldens matched at both sizes. Twenty capture tests and two
  Zed cancellation tests passed. A [tmux exercise](supported-terminals.md#p2-verification-on-macos)
  verified actual multiline job storage after paste and resize.
- Chromium passed all 30 site and 14 offline-manual tests on desktop and
  mobile layouts. The nested error page failed the new checks before the fix.
- All five [OpenSSH scenarios](testing.md#openssh-and-git-worktrees) passed
  three consecutive runs in an isolated Linux container. The new lease test
  exposed a shutdown race. SFTP can report EOF or a closed socket after
  the SSH transport closes successfully. Other errors still propagate.
- [Zed 1.33.0](research/gui-integrations.md#disposable-zed-check) ran against
  the original candidate with a loopback provider. The stronger cancellation
  assertion was added after that GUI pass and tested separately.

## Remaining verification

1. [Real terminal checks](supported-terminals.md#evidence-matrix) still need
   OS clipboard, visual font rendering and native shortcuts, including Windows.
2. [LM Studio](p2-providers.md#local-lm-studio-check) needs a loaded tool
   model and a text-only instance. The checks here used fixtures.
3. Check site-specific SSH policies and interruptions between machines.
   The OpenSSH test used loopback inside the container.
4. [SubQ](p2-providers.md#authorized-savant-verification) requires an authorized
   paid account and redacted billing evidence for cache and long-context checks.
   No paid generation ran. Match MiniMax wire behavior and charges against
   a live account separately.

## Scope of the first implementation

Patch Trial requires two commits with matching test inputs in one Go package.
Repository Review uses bounded HEAD excerpts. Its job receipts count finished
component jobs. They do not establish full-source or behavioral coverage.
Cross-revision refresh and whole-source comparison remain research work.
See the [maintainer handoff](maintainer-handoff.md) for publication status.
