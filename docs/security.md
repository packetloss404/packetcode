# Security and Permissions

PacketCode runs under your account. Permission policy decides which tools
can run. Linux users can also [isolate local shell commands](#local-shell-sandbox).
Review projects, hooks, MCP servers, commands and custom provider endpoints
before trusting them.

## Modes and Profiles

With no permission settings, the local TUI starts in **Auto**. File edits
and shell commands can run without confirmation, including commands that
change files outside the project or access the network. The local shell
sandbox is off by default. For unfamiliar projects, start with
`packetcode --permission-mode read-only` or use `--permission-mode ask` to
review proposed commands and edits. Check `/permissions` for active rules.
Saved profiles such as `balanced` remain in effect. With no configuration,
`run`, ACP and `--computer` use Ask.

| TUI mode | Config profile | Behavior |
| --- | --- | --- |
| Manual | `ask` | Read/search/list auto; edits, shell, MCP, and agents ask. |
| Accept Edits | `accept_edits` | File edits auto; shell, MCP, and agents ask. |
| Auto | `auto` | File edits and shell auto; MCP and other approval-gated tools ask. |
| Plan | `read_only` plus plan instruction | Read/search/list auto; mutations denied. |
| Read-only | `read_only` | Blocks mutations without requesting a plan. |
| Bypass Permissions | `bypass` | Permission rules and remote MCP consent still apply. |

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

Actions are `allow`, `ask`, and `deny`. Rules can match exact tool names,
suffix wildcards, `mcp:*`, all tools (`*`), exact shell commands, or
tokenized command prefixes. Explicit denies take precedence. Among other
matches, the later rule wins. The `read_only`/Plan profile separately
denies every non-read-only tool even when an allow or ask rule matches.

For `execute_command`, use `command` to match the complete shell text.
The effect of `command_prefix` depends on the action.

- `allow` requires the literal leading words of a single simple command.
  An allowance for `["git", "status"]` cannot approve `git status | cat`.
- `ask` and `deny` check each recognized command in a chain, pipeline,
  substitution or multiline request. An `ask` for `["git", "status"]`
  prompts for the whole request on both `git status; :` and
  `echo ready && git status`, even in Auto and Bypass.
  A later exact session approval can override an `ask`.
- If a script, interpreter or expansion makes a match uncertain, either
  restriction can trigger a prompt. For example, `sh -c 'git status'`
  requires review. An uncertain `deny` blocks automatic approval even
  with a later allow. A definite `deny` blocks the request outright.

The check uses the supplied text and can miss shell behavior or flag
unrelated scripts. With just the `git status` rule above, `git diff && git log`
still follows the profile. Use `/permissions explain execute_command`
followed by the command to inspect the foreground decision without running it.

`[permissions.tools]` remains accepted for backward compatibility; prefer named profiles and `[[permissions.rules]]`.

## Project Boundaries

- Native file tools resolve paths inside the project and reject symlink escapes.
- Reads are bounded and skip binary content where appropriate.
- Write-capable background agents require isolated git worktrees based on current `HEAD`; uncommitted foreground changes are not copied.
- Background jobs snapshot their permission policy at launch. A snapshot-bound `ask` still requires the visible user prompt if foreground trust later broadens; a later live deny can revoke the pending request.
- packetcode does not merge or delete completed worktrees automatically.
- The model normally receives a bounded excerpt of large tool responses. See the command output limits below.

## Local shell sandbox

To restrict local shell commands on Linux, add this block to
`~/.packetcode/config.toml` and restart PacketCode.

```toml
[sandbox]
profile = "read-only"
```

| `[sandbox].profile` | Effect on the shell |
| --- | --- |
| `off` or omitted | Default. The shell inherits the host environment and your account's access. |
| `read-only` | Mount the project read-only at `/workspace`. The shell can use private temporary storage. |
| `workspace-write` | Also allow changes to the project. They persist in the checkout or the job's worktree. |

Run `packetcode doctor --check permissions` from the project root.
The `permissions.sandbox` check runs a fixed local probe when enabled.
It verifies the runner and the isolated environment. Use `/permissions`
to check the active profile. A bad profile, unsupported host, missing
runner or failed isolation step blocks execution. PacketCode never retries
the command outside the requested sandbox.

**Host requirements.** Use an unprivileged Linux account with
[`openat2`](https://man7.org/linux/man-pages/man2/openat2.2.html) support
(Linux 5.6 or later), unprivileged user namespaces and a root-owned,
non-setuid [bubblewrap](https://github.com/containers/bubblewrap) at
`/usr/bin/bwrap`. The read-only profile requires at least 0.11.1.
The write profile requires at least 0.12.0 because it sets up nested
mounts inside the project. See the
[upstream security advisory](https://github.com/containers/bubblewrap/security/advisories/GHSA-pxhw-h44j-8pfx).
Both profiles require mount, PID, IPC, network, UTS and cgroup namespaces.
Choose a dedicated project directory. The runner rejects the filesystem
root, your home directory, its ancestors and system locations.

**Scope.** The profile applies to local `execute_command` calls, including
interactive background shells, local job shells and `/plan verify` checks.
It also applies when the shell tool runs through `packetcode run` or ACP.
Approval rules still apply. Bypass and `/permissions reset` leave the
sandbox in place. Windows and macOS builds do not support these profiles.
With a profile enabled, SSH shell calls are unavailable.

The shell sees the project, read-only system runtime directories, its own
`/proc` and `/dev`, and a private `/tmp` with `HOME=/tmp/home`. Its path
is `/usr/bin:/bin`. It has no host IP network access or inherited API
keys. Commands depending on host configuration, package caches, downloads,
absolute host paths or access to the main Git checkout can fail.

Keep the following limits in mind.

- Both profiles can read the entire mounted project, including `.env` files.
  Shell output can reach the model. Keep sensitive data outside the workspace.
- The write profile mounts existing top-level `.git`, `.packetcode`,
  `.github`, `.agents`, `.claude`, `.codex`, `.gemini` and `.vscode`
  entries read-only. A symlink or special file at one of those locations
  blocks launch. New entries, other files and nested repositories can still
  be modified. Review changes before running them on the host.
- Project submounts, hard links and filesystem-backed Unix sockets can
  expose data or services beyond the project. Use a trusted checkout.
  These profiles impose no CPU, memory or disk quotas.
- Native file tools, language servers, hooks, statusline commands, MCP
  servers, Git operations managed by PacketCode and provider requests run
  outside the shell sandbox. A read-only shell still permits native edits
  if the permission policy allows them.

## Shell processes and command output

Local interactive sessions can run `execute_command` with `background: true`.
The shell starts in the foreground checkout. With the sandbox off, PacketCode
confines the initial working directory and the shell can still reach other
paths and the network. With a profile enabled, the same [local shell
sandbox](#local-shell-sandbox) applies to background launches. The ordinary shell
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

- Only give a trusted editor control of `packetcode acp` standard input.
  The editor can select a working directory and start MCP servers with
  your account's permissions. See the [ACP input review](audit/acp-stdio-2026-12-17.md).
- Stdio MCP servers start as your user with a small environment allowlist
  plus explicit `env`/`env_from`. Configure only trusted programs. Approval
  gates tool calls and does not restrict server startup.
- [Streamable HTTP](mcp.md#streamable-http) connects and discovers tools at
  startup for enabled entries. The [trust contract](mcp-http-trust-contract.md)
  restricts the origin, every resolved address and credential forwarding.
  Review the target and arguments before sending data. Even Bypass requires
  approval unless you granted that exact remote tool session access.
  `/permissions reset` revokes those grants. Remote results are bounded,
  redacted and labelled as untrusted. A lost response can still mean the
  server acted. Check its state before trying again.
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

## Read-only diagnostics

The `doctor` tool in foreground TUI, `run` and ACP sessions reports
PacketCode startup settings. Its snapshot contains fixed check names and
statuses plus aggregate provider counts. Paths, raw errors, credentials,
server and provider identifiers, command lines and endpoint URLs stay out
of the report. Explicit deny rules still apply.

Pass `{}` for all checks or `{"check":"config"}` for one section. Supported
sections are `config`, `providers`, `mcp`, `permissions`, `approvals`,
`automation` and `integrations`. A tool call only filters this snapshot.
It cannot change files, start programs or contact providers. As with other
tools, separately configured pre- and post-tool hooks can run commands.

Restart after changing saved settings to refresh the snapshot. Use
`packetcode doctor` locally for current filesystem, account, Git,
executable and sandbox checks. Its detailed report may contain private
paths and names. Review it before sharing.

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
