# Foreground Cancellation

Ctrl+C cancellation is lifecycle-scoped and propagates through the active foreground turn.

## Behavior

- First Ctrl+C during a turn cancels the provider request, retry/backoff wait, pending approval, or running tool process tree.
- The thinking spinner stops and the conversation shows `turn cancelled`, not a provider-error block.
- Cancellation pauses unsent drafts, including a prompt awaiting its token
  count. An active agent turn is never automatically replayed. Cancelling
  a local plan check leaves the result unverified.
- Cancellation intent is recorded before draining buffered events, so a
  buffered success cannot restart a self-paced loop.
- A second Ctrl+C while the agent goroutine is still draining is ignored rather than exiting.
- Ctrl+C while idle clears a non-empty draft first; from an empty prompt it exits packetcode.
- Background agents, workflows and already-started background shell
  commands have independent lifetimes. Use `/shell stop <id> --yes` for
  a local shell. Changing chats or exiting normally stops those shells.
- `/worktree list` leaves foreground cancellation available. Press Esc or
  Ctrl+C to cancel a worktree preview. A confirmed Git operation runs to
  completion or its timeout.

Provider stream parsers receive the turn context and close promptly on cancellation. Local `execute_command` requests process-tree cancellation. SSH cannot confirm remote descendant termination.

## State Ownership

`App.continueTurn` creates the generation context only after the
auto-compaction guard. It sets loop ownership from the turn options, clearing
old ownership for ordinary prompts. The Bubble Tea update loop owns the cancel
function and streaming flag. Channel close (`agentDoneMsg`) is the canonical
turn boundary; it clears the operation, spinner, and cancellation handle.

On ordinary success the next queued prompt may start. On failure, pending
prompts are retained and paused; compaction/provider/save failures follow the
same rule. New prompts join the paused queue until `/queue resume` while idle
or `/queue clear`. Explicit Ctrl+C also discards pending automatic loop,
goal and plan entries. Display clearing and session switching do not resume
paused work.

Regressions live in `internal/app/turn_recovery_test.go`, `app_cancel_test.go`,
and `slashcmd_loop_test.go`. Use [the developer guide](development.md) when
changing this state machine.

## Related Controls

- `/cancel <id|all>` cancels background agents.
- `/btw --cancel` cancels a side request. `/goal stop` ends a bounded goal.
- `/workflows stop <id|all>` cascades through workflow children.
- `/loop stop <id|all>` stops future iterations and removes already queued
  iterations belonging to that loop, including skill invocations. It does not
  forcibly terminate unrelated foreground work.
