# Packetcode GUI and agent integrations

Research snapshot, December 17, 2026. PacketBench is the existing desktop
workspace for running Packetcode alongside other agents. The browser interface
described below is a design option. This note records the findings for reference.

## What PacketBench already covers

PacketBench, formerly PacketADE, runs the actual Packetcode TUI in a
pseudoterminal (PTY) pane alongside Claude Code, Codex, OpenCode, and other
CLIs. It already provides a desktop workspace with project and session
management, Git-host review, and support for worktrees. Its Packetcode
integration includes CLI install and update controls.

PacketBench removed its native `api-packetcode` route and ACP v1 client on
September 1, 2026. The remaining use case for the adapter was cost governance
and Flight execution. Flights use PacketBench's API-agent backends, so the
separate Packetcode adapter no longer justified its maintenance cost. The PTY
integration remains the supported desktop path and saved conversations from the
retired route remain readable. PacketBench also retired the dedicated
**Continue in PacketCode** handoff. See the PacketBench checkout's `README.md`,
`AGENTS.md`, `ROADMAP.md`, `dev/archive/workspace-agents-wa3-handoff-evidence.md`,
and commit `b4d00080`.

## What Packetcode exposes

`packetcode acp` serves Agent Client Protocol (ACP) **v1** as newline-delimited
JSON-RPC over local stdio. It uses the same agent runtime, provider
configuration, and permission policy as the terminal UI. Clients can start or
load a session, stream assistant text and tool activity, answer permission
requests, and cancel a turn or close a session. Packetcode extensions add
saved-session listing and renaming, configured models and startup overrides,
usage, configured MCP tools, project file search, and prompt commands. Generic
ACP clients may omit features that depend on these extensions. [ACP guide](../advanced-guide.md#acp-server-surface) ·
[Protocol implementation](../../internal/acp/server.go) ·
[Runtime construction](../../cmd/packetcode/acp.go)

`packetcode run` is a one-turn command with structured output, streaming
progress via `--jsonl`, and saved-session resume. When permission policy
requires an interactive decision, the command fails closed. A GUI with live
approval controls can use ACP's bidirectional request and response flow.
[Run command](../../cmd/packetcode/run_command.go)

## OpenChamber

OpenChamber is an OpenCode workspace for desktop, browser, VS Code, and mobile.
It includes project sessions, parallel runs and worktrees, diff review, and
remote access. Its `OPENCODE_HOST` and `OPENCODE_SKIP_START` settings connect it
to an already-running **OpenCode-compatible HTTP and event server**. Packetcode's
stdio ACP endpoint cannot satisfy that contract directly.
[OpenChamber overview](https://github.com/openchamber/openchamber#what-you-can-do-with-openchamber) ·
[External server setup](https://docs.openchamber.dev/opencode-server/#connect-to-a-server-you-already-run) ·
[OpenCode server API](https://opencode.ai/docs/build/api)

Two integration designs came up. A compatibility service could translate the
OpenCode HTTP API and event stream into Packetcode ACP. It would have to map
session history, model selection, tool events, and approval semantics, and
track changes in the OpenCode contract. An OpenChamber fork could add an ACP
client directly. An unofficial fork demonstrated streaming and reopening Pi
sessions in the web UI, with gaps in tool-history replay and untested desktop
and mobile surfaces. OpenChamber closed the upstream ACP request as *not
planned* on October 5, 2026. Packetcode interoperability with that fork remains
unverified. [Upstream ACP request](https://github.com/openchamber/openchamber/issues/2010) ·
[Unofficial Pi prototype](https://github.com/TomzxForks/openchamber/pull/4)

## Zed and Delta

- **Zed editor.** Under **Agent Settings → External Agents → Add Custom
  Agent**, set the command to `packetcode` or the absolute executable path and
  its argument list to `["acp"]`. Zed documents custom ACP subprocesses. See the
  [disposable Zed check](#disposable-zed-check) below.
  [Zed custom-agent setup](https://zed.dev/docs/ai/external-agents#custom-agents)
- **Delta desktop terminal.** Type `@!`, choose an attached project, and run
  `packetcode` in that checkout. Delta documents a local shell on Windows,
  macOS, and Linux. Chat and approvals would appear in the Packetcode terminal
  UI. The Packetcode TUI has yet to be tested in Delta's terminal.
  [Delta terminals](https://delta.dev/docs/agents/terminals)
- **Delta native agent.** Delta requires ACP **v2** and reviews integrations
  before enabling them. Its documented external agents are Claude Agent and
  Codex. Codex arrived in Delta 0.33.0 on December 16. Delta currently excludes
  custom ACP commands. A native Packetcode integration would require ACP v2
  support alongside v1 and coordination with the Delta team. ACP v2 changes
  prompt completion, streamed updates, and session replay, so changing the
  version number alone would be insufficient.
  [Delta external-agent limits](https://delta.dev/docs/agents/claude-agent) ·
  [Delta integration policy](https://delta.dev/blog/claude-agent-in-delta#bring-your-agent-to-delta-with-acp) ·
  [Delta release notes](https://delta.dev/docs/whats-in-the-latest) ·
  [ACP v2 migration guide](https://agentclientprotocol.com/protocol/v2/migration)
- **Delta CLI plugin.** A separate path would keep Packetcode running in its
  own process while a plugin sends conversation updates and optionally syncs
  worktrees to a Delta thread. The CLI accepts sequenced ACP v2-shaped records,
  so a plugin could map Packetcode events without changing its public ACP
  server. Delta documents Claude Code and Pi examples. This path is for
  collaboration and review. A native Packetcode entry in Delta's agent picker
  would still require the integration above.
  [Delta plugin guide](https://delta.dev/docs/cli/build-a-plugin) ·
  [Claude Code plugin](https://delta.dev/docs/cli/claude-code) ·
  [Pi extension](https://delta.dev/docs/cli/pi)

## Standalone browser concept

`packetcode web` was the proposed CLI command. It would run from one local
checkout, with the same executable serving a browser UI on localhost. A small
Go host would own the `packetcode acp` process and relay prompts, live updates,
and permission responses. The UI described in the discussion had a saved
session list, streaming chat with approve, deny, and stop controls, and a Git
changes pane. Packetcode's existing Git reader covers staged, unstaged, and
untracked files. That pane would show the checkout's changes, including user
edits. [Git change reader](../../internal/git/changes.go)

A browser refresh could reconnect to an active turn while the Go host and ACP
process are running. After host shutdown, a client could reopen the saved
history. Supporting terminal-to-browser handoff safely would require one active
writer per saved session. Reconnect and approval behavior would need explicit
handling when tabs disconnect. Packetcode's current process-lifetime execution
model would still apply. Rich Packet Computers and workflow views would require
additional API work. [Session storage](../../internal/session/session.go) ·
[Packet Computers and process lifetime](../packet-computers.md)

The proposed interface overlaps with PacketBench's workspace. Its distinct
use case would be a browser-only view of Packetcode sessions or Packetcode's
own workflows. There is no `web` subcommand in the current CLI.
[Registered commands](../../cmd/packetcode/usage.go)

## Verification

`go test ./internal/acp ./internal/git -count=1` and
`go test ./cmd/packetcode -run ACP -count=1` passed. The tests cover permission
requests, turn cancellation, saved-session replay, changed-file enumeration,
and diff previews. The integration findings above come from the source and
linked documentation. Live PacketCode sessions in OpenChamber and Delta remain unverified.

### Disposable Zed check

On December 31, 2026, Zed 1.33.0 on Apple silicon ran a local PacketCode
ACP child from the v0.10.0 candidate. We used the [custom agent format](https://zed.dev/docs/ai/external-agents#custom-agents)
and an isolated [user data directory](https://zed.dev/docs/reference/cli).
Read [ACP input ownership](../audit/acp-stdio-2026-12-17.md) first.
The script supplies only a disposable Git repository, PacketCode home,
private child process and loopback model. It needs no account or provider key.

```sh
python3 scripts/zed-smoke.py /Applications/Zed.app/Contents/MacOS/zed
```

1. Open the agent panel and use **+ → PacketCode Local**. Trust only the
   disposable demo folder. Send `SMOKE_WRITE` and select **Allow once**.
   The editor displayed the pending write and the 16-byte file appeared.
2. Send `SMOKE_REJECT` and select **Reject**. The reply showed the rejection.
   The runner checked that only the approved file was created.
3. Send `SMOKE_WAIT`. Click Stop after `SMOKE_WAITING` appears. The local
   provider reported `SMOKE_CANCELLED`. The runner now checks the provider
   log after Zed exits. A timeout or missing cancellation fails the check.
4. Open the threads sidebar, start a new chat, then reopen `SMOKE_WRITE`.
   Both tool results were visible. The saved PacketCode session contained
   the approval result, denial and cancelled user prompt. Quit the editor
   to check the files and remove the temporary workspace.

Two display limitations were visible. The collapsed approval showed the
tool name without the path, and Zed retained partial text from the cancelled
turn that was absent from the saved PacketCode transcript. This exercise
covered reopening from the sidebar in the same editor process.
