# Security and Permissions

packetcode runs provider requests and local tools as your user. The permission policy is a decision layer, not an OS sandbox. Review projects, hooks, MCP servers, commands, and custom provider endpoints before trusting them.

## Modes and Profiles

| TUI mode | Config profile | Behavior |
| --- | --- | --- |
| Manual | `ask` | Read/search/list auto; edits, shell, MCP, and agents ask. |
| Accept Edits | `accept_edits` | File edits auto; shell, MCP, and agents ask. |
| Auto | `auto` | File edits and shell auto; MCP and other approval-gated tools ask. |
| Plan | `read_only` plus plan instruction | Read/search/list auto; mutations denied. |
| Bypass Permissions | `bypass` | Tools auto unless a deny rule matches. |

Shift+Tab cycles the first four, including during an active foreground turn. The new profile applies to subsequent tool actions and re-evaluates a visible approval. An already-running command is not interrupted. Plan's safety profile applies immediately; its model-facing planning instruction is naturally strongest on turns started in Plan mode.

Bypass is deliberately outside the forward cycle and shown distinctly. Enter with `--trust`, `trust_mode = true`, or `/trust on`; Shift+Tab exits it to Manual. Explicit deny rules remain a floor.
Entering Bypass from Plan exits Plan atomically. `/trust off` restores the
pre-Bypass profile (the profile that preceded Plan in that case) and preserves
session rules added before or during Bypass; `/permissions reset`, not
`/trust off`, is the session-rule revocation command.

## Approval Menu

1. Allow once
2. Allow exact command this session (shell), or allow this tool this session
3. Reject this request

Option 2 installs a session rule. For `execute_command`, it matches exact
command text and foreground or background mode in any working directory. For other tools it covers all arguments
and paths for that tool name. Running background jobs keep their existing
policy, and explicit denies remain effective. Inspect session policy with
`/permissions`; use `/permissions reset` to revoke all session rules and restore
the startup policy. The display escapes decoded control characters without
changing the arguments being approved.

## Rules

```toml
[permissions]
profile = "ask"

[[permissions.rules]]
tool = "execute_command"
action = "deny"
command_prefix = ["rm", "-rf"]
reason = "refuse broad recursive deletes"

[[permissions.rules]]
tool = "filesystem__*"
action = "ask"
```

Actions are `allow`, `ask`, and `deny`. Rules can match exact tool names, suffix wildcards, `mcp:*`, all tools (`*`), exact shell commands, or tokenized command prefixes. Explicit deny matches are safety floors; among non-deny matches, the later rule wins. The `read_only`/Plan profile separately denies every non-read-only tool even when an allow or ask rule matches.

`[permissions.tools]` remains accepted for backward compatibility; prefer named profiles and `[[permissions.rules]]`.

## Project Boundaries

- Native file tools resolve paths inside the project and reject symlink escapes.
- Reads are bounded and skip binary content where appropriate.
- Write-capable background agents require isolated git worktrees based on current `HEAD`; uncommitted foreground changes are not copied.
- Background jobs snapshot their permission policy at launch. A snapshot-bound `ask` still requires the visible user prompt if foreground trust later broadens; a later live deny can revoke the pending request.
- packetcode does not merge or delete completed worktrees automatically.
- The model normally receives a bounded excerpt of large tool responses. See the command output limits below.

## Shell processes and command output

Local interactive sessions can run `execute_command` with `background: true`.
The shell runs as the current user in the foreground checkout and inherits
the environment. PacketCode confines the initial working directory. Shell
programs can still reach other paths and the network. The ordinary shell
permission rules, hooks and explicit denies apply. The approval screen shows
the requested lifetime. A remembered exact foreground command does not grant
a background launch. Plan mode denies launches and agent-initiated stops.

A shell job survives the turn that started it. Use `/shell list`,
`/shell status <id>`, `/shell output <id> [offset]` and
`/shell stop <id> --yes` to inspect or stop one.
The agent can use `job_status`, `job_output` and approval-gated `job_kill`.
IDs belong to the current chat. Arbitrary PIDs are never accepted. Session
switches and orderly exit stop jobs. A timeout is optional and can be up to
24 hours. The session holds up to four active shell jobs and sixteen recent
records. Each keeps a rolling 256 KiB of filtered output in memory. Output
pages enter the model context only when the agent asks for them.

For background shells, Windows uses a kill-on-close Job Object. POSIX uses process groups and
checks the group after teardown. A process that deliberately leaves the
group can survive. Forced termination of PacketCode can also leave processes
on POSIX. SSH sessions, background agents and headless runs do not offer
background shell tools.

Foreground commands keep up to 256 KiB of filtered text inline. Larger
results show a head and tail with a `read_tool_output` handle when the
session store can retain the output. The store has a 64 MiB budget by
default. Older handles can expire. Oversized results or storage errors
leave a bounded excerpt that explicitly marks the unavailable range.
On a very long line with no newline, PacketCode can hide the rest of the
line after a credential label to avoid disclosing a split value.

## Language servers

`lsp_diagnostics` and `lsp_navigation` start installed programs with the
current user's permissions. A server can load configuration, invoke build
tools and access paths outside the project. Approve only trusted servers
and projects. Server output is untrusted. PacketCode declines requests from
servers to apply edits or execute commands.

Automatic checks after local edits are off by default. Enabling
`[behavior] auto_lsp = true` also requires the current policy to allow
`lsp_diagnostics` without a prompt. An edit approval alone cannot launch a
server. See [code intelligence](code-intelligence.md) for availability.

## MCP, Hooks, and Custom Providers

- MCP processes start as local child processes. Calls are policy-gated, but server startup itself is not sandboxed.
- MCP inherits a small environment allowlist plus explicit `env`/`env_from`; configure only trusted binaries.
- Streamable HTTP MCP is not enabled. Its approved
  [trust contract](mcp-http-trust-contract.md) requires exact origins and
  address classes, bounded bodyless same-origin redirect checks, atomically
  bound target-only credentials, labelled/redacted/capped tool-role output,
  per-call approval, and manual reconnect.
- Hooks and statusline commands execute configured shell text as your user.
- Custom providers receive the system prompt, conversation, tool schemas, and tool results. Use HTTPS for hosted endpoints and plain HTTP only on controlled local/private networks.

## Background and Workflow Trust

Running background jobs snapshot policy at startup. Foreground mode changes do not retroactively broaden an already-running background agent. Workflow children obey job caps, per-run caps, worktree requirements, cancellation, and optional token boundaries.

## Diagnostics

For unsuccessful HTTP responses, the shared provider error reader limits
input to 64 KiB, discards incomplete diagnostics and removes terminal controls.
It masks known bearer tokens, API keys and Codex refresh tokens in common
error formats.

```bash
packetcode doctor --check permissions
packetcode doctor --json
```

Never paste secrets into bug reports or commit generated PTY captures without inspection; terminal welcome/status output may contain local paths or account information.

## Output redaction

Shell output, hooks, custom status lines and background jobs
use a snapshot of configured provider keys, credential headers and common
credential variables such as `*_API_KEY` and `*_TOKEN`. Restart PacketCode
after rotating credentials to refresh that snapshot. Hook diagnostics omit
the command text. Job activity, summaries, tool previews and metadata are
filtered before display limits can split a known key.

Provider streams use credentials from the actual HTTP request. Text and
reasoning can arrive in fragments. PacketCode holds a possible credential
prefix until it can tell whether to mask it. A match in tool arguments stops
the call because replacing part of an argument could change the operation.
Keys shorter than four bytes are excluded from streamed content matching
to avoid corrupting ordinary text when a local server uses a placeholder.

The filter recognizes literal values, percent escapes, JSON escapes and
common Base64 forms. A script can still output an unknown secret, a partial
value or a different transformation. Hooks retain access to their input and
inherited environment. Full prompts, tool output, session files and existing
records can contain sensitive data. Review them locally before sharing.
