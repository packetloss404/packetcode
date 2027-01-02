# Developing Packetcode

Updated 2027-01-02. Start with [the maintainer handoff](maintainer-handoff.md),
[the changelog](../CHANGELOG.md), and `git status --short --branch`. The
[backlog](backlog.md) records remaining work; historical audits are evidence,
not instructions to reapply old patches.

## Code and regression map

| Area | Implementation | Focused checks |
| --- | --- | --- |
| TUI model, keys and layout | `internal/app/app.go` (model, `Update`, key handling, autocomplete, `View`), `app_status.go`, `app_pickers.go` | `app_autocomplete_test.go`, `app_picker_test.go`, TUI goldens |
| Slash commands | `internal/app/slash_dispatch.go`, `slash_registry.go`, `slashcmd*.go` | `slash_dispatch_test.go` (reads the dispatch `switch` from the package source), `slash_registry_test.go`, `slashcmd_test.go` |
| Foreground turns and queue | `internal/app/app_turns.go`, `slashcmd_queue.go`, `slashcmd_compact.go`, `slashcmd_loop.go` | `turn_recovery_test.go`, `app_cancel_test.go`, `slashcmd_loop_test.go` |
| Agent questions | `internal/tools/ask_user.go`, `internal/app/slashcmd_answer.go`, `internal/jobs/worker.go` | `ask_user_test.go`, `slashcmd_answer_test.go`, `question_test.go` |
| Plan review and verification | `internal/app/slashcmd_plan.go`, `plan_check.go` | `plan_review_test.go`, `interactive_commands_test.go` |
| Images and turn-only search results | `internal/app/slashcmd_image.go`, `internal/provider/vision.go`, `internal/agent/turn_content.go`, `internal/tools/web_search.go` | `vision_test.go`, `turn_content_test.go`, `web_search_test.go` |
| Repository maps | `internal/tools/repo_map.go`, `repo_map_files.go`, `internal/app/slashcmd_local.go` | `repo_map_test.go`, `slashcmd_local_test.go` |
| Steering, goals and side questions | `internal/app/app_turns.go`, `slashcmd_goal.go`, `slashcmd_btw.go`, `internal/agent/continuation.go` | `goal_test.go`, `side_fork_test.go`, `continuation_test.go` |
| Diff, review and session forks | `internal/app/slashcmd_diff.go`, `slashcmd_review.go`, `slashcmd_fork.go`, `internal/git` | `coding_features_test.go`, `side_fork_test.go` |
| Local budgets, daily stats and provider headers | `internal/app/slashcmd_stats.go`, `internal/cost/history.go`, `internal/provider/rate_limit.go` | `stats_test.go`, `history_test.go`, `limits_test.go` |
| Background job lines and Agent View | `internal/app/app_jobs.go`, `internal/ui/components/agentview`, `workflowview` | `app_worktree_test.go`, `app_jobs_e2e_test.go`, `agentview_test.go` |
| Transcript search, scrolling and refresh | `internal/ui/components/jobs` | `search_test.go`, `refresh_test.go`, `BenchmarkRefreshJobStatus` |
| Workspace and project guidance | `internal/session/workspace.go`, `internal/instructions`, `internal/app/slashcmd_sessions.go` | `workspace_test.go`, `session_isolation_test.go`, `slashcmd_instructions_test.go` |
| Context inspection and recovery | `internal/session/compaction.go`, `internal/app/slashcmd_context.go` | `compaction_test.go`, `slashcmd_context_test.go` |
| Concurrent job ownership | `internal/jobs/lease.go`, `persistence.go`, `resubmit.go` | `lease_test.go` |
| SSH cancellation | `internal/computers/ssh_backend.go`, `ssh_supervisor.go`, embedded `ssh_supervisor.py` | `ssh_cancel_test.go`, `ssh_transport_test.go` and [OpenSSH verification](testing.md#openssh-and-git-worktrees) |
| Provider HTTP diagnostics | `internal/provider/errors.go` | `errors_test.go`, `openaicompat/diagnostics_test.go` |
| Sugar catalog and selection | `internal/provider/sugar/catalog.go`, `internal/agent/agent.go`, `internal/app/picker_items.go`, `internal/ui/components/picker` | `catalog_test.go`, `sugar_catalog_test.go`, `sugar_picker_test.go`, `sugar_login_test.go` |
| Approval display and remembered scope | `internal/ui/components/approval`, `internal/app/app_approval.go`, `approval_remember.go`, `slashcmd_permissions.go` | `scroll_test.go`, `approval_controls_test.go`, `approval_remember_test.go`, `approval_queue_test.go` |
| Temporary skill authority | `internal/app/skillgrant.go` | `skillgrant_lifecycle_test.go` |
| Background recovery and persistence | `internal/jobs/manager.go`, `resubmit.go`, `internal/app/app_jobs.go`, `job_recovery.go` | `resubmit_recovery_test.go`, `persistence_failure_test.go`, `recovery_guidance_test.go` |
| MCP transport and reconnection | `internal/mcp`, `internal/app/slashcmd_mcp.go` | `manager_lifecycle_test.go`, `write_cancellation_test.go`, `slashcmd_mcp_test.go` |
| Streamable HTTP policy and lifecycle | `cmd/packetcode/mcp_http.go`, `internal/mcp/http_*.go`, `internal/permissions/remote.go` | `mcp_http_test.go`, `http_client_test.go`, `http_transport_test.go`, `remote_approval_test.go` |
| Linux shell sandbox | `internal/sandbox`, `internal/computers`, `internal/tools/execute_command.go`, `internal/jobs/registry.go` | `profile_linux_test.go` and [opt-in checks](testing.md#shell-sandbox-and-remote-mcp) |
| Session MCP selection and schema estimates | `internal/session/mcp_policy.go`, `internal/tools/mcp_policy.go`, `internal/agent/agent.go`, `internal/app/slashcmd_mcp_session.go` | `mcp_policy_test.go` in each backend package, `slashcmd_mcp_session_test.go` |
| LM Studio discovery | `internal/discover/lmstudio.go`, `cmd/packetcode/discovery.go`, `runtime.go` | `internal/discover` tests, `lmstudio_test.go`, `discovery_test.go` and `mcp_discovery_test.go` |
| Headless runtime and failures | `cmd/packetcode/runtime.go`, `run_command.go`, `run_jsonl.go` | `run_recovery_test.go`, `run_integration_test.go`, `run_jsonl_test.go` |
| Executable CLI workflows | `cmd/packetcode` | `cli_e2e_test.go` builds and runs the real binary |
| Mixed-model accounting and cost display | `internal/cost`, `internal/app/slashcmd_cost.go`, `internal/agent/agent.go` | `receipts_test.go`, `tally_test.go`, `cost_receipts_test.go`, `internal/jobs/receipt_test.go` |
| Native metadata and request estimates | `internal/provider/catalog.go`, `quote.go`, `cmd/packetcode/providers.go` | `catalog_test.go`, `quote_test.go`, `model_overrides_test.go`, `minimax/testdata/usage.sse` |
| Codex model catalog and effort | `internal/provider/codex/models.go`, `codex.go`, `cmd/packetcode/providers.go` | `codex_test.go`, `cmd/packetcode/providers_test.go` (fixture catalogs in a temp `CODEX_HOME`) |
| Selected-row rendering | `internal/ui/theme/highlight.go` | `highlight_test.go`, TUI goldens |
| Local edit guards and recovery | `internal/session/file_versions.go`, `checkpoints.go`, `shadow_git.go`, `rewind.go`, `internal/app/slashcmd_rewind.go` | `checkpoints_test.go`, `rewind_shell_test.go` and stale-write tests under `internal/tools` |
| Local background shells and output | `internal/tools/shell_jobs.go`, `shell_output.go`, `internal/procrun/group.go`, `internal/toolout/stream.go` | `shell_jobs_test.go`, `stream_test.go`, `group_test.go` |
| Language servers | `internal/tools/lsp_*.go`, `internal/agent/language_diagnostics.go` | `lsp_test.go` and [server requirements](code-intelligence.md) |
| Managed transfers | `internal/jobs/transfer.go`, `internal/git/transfer.go`, `internal/app/slashcmd_worktree.go` | `transfer_test.go`, `worktree_shell_test.go` |
| Bounded workspace reads | `internal/computers`, `internal/tools` | `local_backend_read_test.go`, `local_backend_fifo_test.go`, `read_file_test.go` |
| Windows state persistence | `internal/atomicfile` and its persistent-state readers | `share_windows_test.go`, `share_race_test.go`; the Windows release check repeats the package ten times |
| Signed updates and chat restart | `internal/update`, `internal/app/slashcmd_update.go`, `cmd/packetcode/update.go` | `install_test.go`, `slashcmd_update_test.go`, `interactive_e2e_test.go` |
| Session health and failed job saves | `internal/session/health.go`, `internal/jobs/manager.go`, `internal/app/session_health.go` | `session_health_test.go`, `persistence_failure_test.go` |
| Evidence and repository review | `internal/tools/source_preview.go`, `internal/app/slashcmd_source.go`, `internal/workflow/repository_review.go` | `source_preview_test.go`, `slashcmd_source_test.go`, `internal/agent/evidence_test.go` |
| Patch Trial | `cmd/packetcode/trial.go`, `internal/trial` | `trial_test.go`, `events_test.go` |
| SubQ and provider selection | `internal/provider/subq`, `cmd/packetcode/providers.go`, `internal/app/provider_preview.go` | `subq_test.go`, `providers_test.go`, `provider_preview_test.go` |
| Offline browser manual | `docs/packetcode-manual.html` | `tests/browser/manual.spec.js` |

Test filenames are relative to the owning package. See
[maintenance](maintenance.md) for package commands and recovery procedures.

## Preserve these contracts

- Check [restart eligibility](testing.md#signed-updates-and-restart) before
  leaving a chat. Keep the window available for recovery if the saved chat
  disappears or a job record is still unsaved. Never replay a prompt.
- Test a named SubQ model through discovery, explicit selection and saved
  chat resume. Preserve custom profiles with the same slug. An empty catalog
  needs a visible fallback reason. Use loopback fixtures for ordinary tests.
- A [repository review](manual.md#preview-evidence-or-review-a-revision)
  must stay bound to its commit. Test clean Windows line endings alongside
  actual edits and reject any change that cannot be verified.
- The Bubble Tea update loop owns foreground state. Drain a cancelled turn
  before starting another. Record cancellation immediately, since provider
  success may already be buffered.
- Failure and cancellation retain unsent human drafts in a paused queue.
  Never replay a partially executed turn. Preserve command provenance on
  edits and exclude automatic work from draft recovery on a chat switch.
- Keep question IDs separate from tool approvals. Answers must go only to
  the requesting agent. Expiry, cancellation and shutdown release waiters.
- Plan approval identifies one reviewed revision. Never extract a command
  from model output. Check the local root and policy again at confirmation.
- Claim loop ownership only when the agent turn actually begins, after the
  compaction guard. Ordinary turns clear old ownership; stopping a loop removes
  its queued iterations without dropping unrelated prompts.
- Approval rendering must describe the actual rule: exact command text across
  working directories, or all arguments of one tool, for this session. Escape
  decoded display text without changing the approved arguments or preview input.
- Keep session policy separate from temporary skill grants. Running background
  jobs keep their captured policy; foreground changes do not broaden it.
- Validate the worktree registration, revision and current file set again
  before acting on a preview. Cleanup retains the branch and refuses local
  changes, hidden index flags and ignored files. Recover only paths shown
  by rewind. Preserve the user's Git history and staging area.
- Keep a side question's messages, tools and usage separate from the
  foreground request. Reset session approvals when switching to or from
  a fork. Automated goals must stop on cancellation, repeated progress,
  ambiguous decisions or exhausted budgets.
- Display provider summaries only for explicitly marked summary events.
  Reasoning effort and tool output detail are separate controls.
- Persist a new job before publishing or launching it. Keep failed snapshots
  pending, and report unresolved saves at shutdown. Reserve a recovered job
  during resubmission so concurrent requests cannot launch two successors;
  release the reservation on validation or storage failure.
- Reconnection and session recovery must not repeat tool actions automatically.
  Preserve terminal records, worktrees, and partial JSON failure output. Plain
  headless stdout contains only successful final output; diagnostics use stderr.
- Construct MCP pipe wrappers before reader/reaper goroutines start. Do not
  replace live transport fields in test fixtures.
- The Codex catalog keeps models the backend hides; only the picker leaves them
  out. A configured `reasoning_effort` is applied per model and never dropped
  silently: report a model that cannot use it through `ModelNotices`.
  Background jobs use `ModelRecognizer` for hidden IDs and capture notices
  at spawn time. See `internal/app/app_jobs_notices_test.go`. Tests
  must not read the developer's real `~/.codex`; point `CODEX_HOME` (or the
  provider's auth path) at a temp directory with a fixture catalog.
- Highlight a selected row with `theme.Highlight`, not by wrapping styled text
  in a background style: each styled segment's reset clears an outer
  background.

## Validate a change

Reproduce the failure in the owning package. Add a regression that exercises
observable behavior, then run the relevant package before the integrated checks:

```text
go mod verify
go vet ./...
go test ./...
go test -race -count=1 ./...
golangci-lint run ./...
```

Run these sequentially. For asynchronous tests use `internal/testwait`; prove
concurrency with barriers instead of elapsed-time ceilings. A timeout needs
investigation, not a removed assertion. The module floor is Go 1.26.0.
[The release driver](../scripts/release.py) pins Go 1.26.12 and
golangci-lint v2.9.0.

Lint under `GOOS=linux`, `GOOS=darwin` and `GOOS=windows`, since build tags
change what is compiled, and pass `--max-issues-per-linter=0
--max-same-issues=0` so nothing is truncated. If your checkout uses
`core.autocrlf=true`, `gofmt -l` reports CRLF files that are fine once
committed; check formatting on LF copies instead. See the
[local release guide](releases.md) for the full check on each OS.

For TUI changes, follow [the PTY harness](tui-parity-harness.md): inspect both
72×24 and 100×30 captures, update intentional text/style changes, and run
`make tui-golden-check`. Use Linux, macOS, or WSL with
`scripts/requirements-tui.txt`, or the Docker route in [testing](testing.md)
on Windows. Commit reviewed goldens, not raw ANSI captures, credentials, local
state, or generated binaries.

Executable end-to-end tests in `cmd/packetcode` build the actual CLI and use
isolated state with local provider fixtures. The HTML manual has a separate
Chromium gate: run `npm ci`, `npx playwright install chromium`, then
`npm run test:browser` (or `make browser-test`). See [testing](testing.md) for
the feature map, reproducible commands, and external coverage limits.

## Keep documentation aligned

Update the focused `docs/feature-*.md` contract and user reference first, then
the README, changelog, and handoff when behavior or maintenance priorities change.
Keep `docs/manual.md`, `docs/advanced-guide.md`, `docs/cheat-sheet.md`, and
`docs/packetcode-manual.html` consistent with command help. Preserve dated audit
findings as history and add current status above them. For documentation-only
changes, check relative links and command syntax against the source; runtime
tests are unnecessary unless code or fixtures also change.
