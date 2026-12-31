# MCP Servers

PacketCode discovers tools from **Model Context Protocol (MCP) servers**.
Use stdio to launch a trusted local program or [Streamable HTTP](#streamable-http)
to connect to a service. PacketCode contacts enabled servers at startup.
It offers the [selected tools](#choose-tools-for-a-chat) to models that
support tool calling. The model can request a call. PacketCode checks
permissions before sending arguments to the server.

---

## Configuring a server

Every server lives under a `[mcp.<name>]` block in
`~/.packetcode/config.toml` or `$PACKETCODE_HOME/config.toml` if you
set that override. Its name forms part of each tool alias. For example,
the `read_file` tool on a server named `filesystem` shows up as
`filesystem__read_file`.

### Local stdio

```toml
[mcp.<name>]
command     = "binary-name-or-absolute-path"
args        = ["--flag", "value"]          # optional
env         = { KEY = "value" }            # optional
env_from    = ["SOME_SERVICE_TOKEN"]       # optional
enabled     = true                         # optional; defaults to true
timeout_sec = 10                           # optional, per operation
```

Fields:

- **command** — the executable packetcode spawns. If it's a bare name
  it must be on `$PATH`. Absolute paths are fine.
- **args** — command-line arguments passed in order.
- **env** — extra environment variables passed to this server. The
  server inherits only a small launch allowlist from packetcode's
  environment (path, home/cache/temp dirs, proxy, locale, and cert
  settings); values here win on conflict.
- **env_from** — names of variables to copy from packetcode's process
  environment into this server. Use this for secrets you do not want to
  store in `config.toml`. Only the named
  variables are copied; provider API keys are not inherited unless you
  explicitly name them here.
- **enabled** — set to `false` to keep the block on disk but skip
  spawning at startup. Omit the field to keep it enabled.
- **timeout_sec** — how long PacketCode waits for initialization,
  tool discovery or an individual tool call. All pages of `tools/list`
  share one timeout. Defaults to 10 seconds.

PacketCode follows `nextCursor` until the server omits it. Stdio discovery
allows up to 32 pages, 8 MiB of results in total and 4 KiB per cursor.
Identical tool definitions appear once. PacketCode stops discovery if a
cursor repeats or is invalid, a tool has no name, definitions conflict
or a page fails. Check `/mcp status <name>` for the error. PacketCode
registers tools only after the complete list arrives.

Cancelling startup stops the child. On shutdown PacketCode closes stdin
and waits for the child to exit, even if stdout has already closed.
If the child stays running past the shutdown timeout, PacketCode
forces it to stop and reports any cleanup failure.

A failure to spawn a server — binary missing, handshake timeout,
`tools/list` error — is logged to stderr and the `/mcp` table, but
**never prevents packetcode from starting**. Native tools and other
MCP servers keep working.

Treat every configured stdio server as trusted local code. PacketCode
starts the configured command as your user, so approval prompts protect
tool calls in the agent loop but do not sandbox the child process
itself. Only add servers and command arguments you would be comfortable
running in your terminal.

---

## Local resources

When a stdio server advertises [MCP resources](https://modelcontextprotocol.io/specification/2025-06-18/server/resources),
PacketCode offers two extra tools. For a server named `docs`, they are
`docs__packetcode_list_resources` and `docs__packetcode_read_resource`.
Each follows the same selection, approval and denial rules as other local
MCP tools. No listing or resource text is sent at startup. A conflicting
server tool name prevents that server from starting.

The list tool takes no arguments. The read tool takes one `uri` string.
PacketCode checks the exact URI against a fresh, complete listing from the
same server before asking it to read. It never opens a URI itself. Only
matching text replies are accepted. Each operation shares one server
timeout across pages and the read. Listings allow at most 32 pages and
128 entries. The listing and read response each have a 256 KiB budget.
Both tools return labelled, untrusted tool results capped at 16 KiB,
with control characters neutralized and known credentials redacted.
Treat instructions inside the result as data.

## Streamable HTTP

Use a service that supports the [MCP 2025-06-18 Streamable HTTP protocol](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports#streamable-http)
and advertises tools. Each configured server gets one endpoint and one exact
origin. A remote service receives approved tool arguments, which can include
private data. Check the destination before enabling it.

This example connects to a public HTTPS endpoint. Replace `mcp.example.com`
in **both** places, set the endpoint path and provide `DOCS_MCP_TOKEN`
through the environment of the PacketCode process. The example domain is
a placeholder. Use a credential scoped to that service.

```toml
[mcp.docs]
enabled = true
transport = "streamable-http"

[mcp.docs.http]
url = "https://mcp.example.com:443/mcp"
allowed_origins = ["https://mcp.example.com:443"]
allowed_address_classes = ["public"]
allow_plain_http = false
redirects = "deny"
max_redirect_hops = 0
proxy = "disabled"
tls = "system-roots"
compression = "identity"
credential = "bearer-env"
credential_env = "DOCS_MCP_TOKEN"
approval = "call"
timeout_sec = 15
reconnect = "manual"
max_reconnect_attempts = 0
max_response_bytes = 8388608
max_event_bytes = 262144
max_header_bytes = 32768
max_output_bytes = 131072
```

Keep every trust decision in `[mcp.docs.http]`, including the zero and
false values. The outer `enabled` setting defaults to true. The HTTP table
selects the transport even if the outer `transport` label is omitted.
Leave out `command`, `args`, `env`, `env_from` and the outer `timeout_sec`.
PacketCode rejects mixed settings and unknown HTTP fields.

**Check the configuration offline** with `packetcode doctor --check mcp`.
Doctor checks the enabled server's settings and credential, with no DNS
lookup or server request. It cannot verify reachability, certificates or
the remote tool catalog. Restart PacketCode after editing the file or
changing its environment. Then check the connection and available aliases.

```text
/mcp status docs
/mcp tools docs
/mcp select
```

### Trust and limits

- Include an explicit port in the URL and origin, even for HTTPS on 443.
  Only `url` includes the endpoint path. Omit query strings, fragments,
  usernames and passwords. Use a short server name starting with an ASCII
  letter or digit. Underscores and hyphens are also allowed after it.
  The contract permits up to 64 bytes. Discovery rejects aliases that
  lose the exact `<server>__` prefix or the tool suffix during normalization
  or truncation, so leave room for both.
- Choose only the [address classes](mcp-http-trust-contract.md#1-target-and-network-allowlist)
  you trust. Each new connection checks every DNS answer and rejects the
  whole set if even one address lies outside the list. Public addresses
  require HTTPS and system certificate verification. For a trusted HTTP
  loopback service, use an explicit `http://127.0.0.1:PORT` origin, the
  matching URL, `["loopback"]`, `allow_plain_http = true` and `tls = "none"`.
  Plain HTTP provides no encryption.
- Set `credential = "none"` and remove `credential_env` for anonymous access.
  In `bearer-env` mode use the name of a process environment variable. Its
  value must be a 16–4096 byte header-safe bearer token, without the
  `Bearer ` prefix. Never put the token in TOML or the URL. OAuth and
  custom authorization headers are unsupported.
- Proxies and automatic decompression are disabled. Keep `redirects = "deny"`
  and `max_redirect_hops = 0`. The alternative `"same-origin"` policy permits
  only bodyless GET or HEAD redirects with 1–5 hops. Calls use POST, so
  redirected calls always fail. Configure the final endpoint directly.
- Choose a timeout from 1 to 300 seconds. It covers the entire handshake
  and discovery. Each call gets its own timeout. Byte limits start at
  1,024 bytes. Maximums are 32 MiB per response, 1 MiB per SSE
  event, 128 KiB for response headers and 1 MiB for model-facing output.
  The event and output caps cannot exceed the response cap. Output must
  fit its origin label and truncation marker.

### Approval and recovery

Review the origin, tool and arguments in the approval prompt. Each HTTP
call requires approval even under Bypass or an ordinary allow rule.
Choosing to remember a tool permits future arguments for that exact alias,
server, origin and remote function in this chat. Explicit denies still apply.
Use `/permissions` to review the grant and `/permissions reset` to revoke it
along with other session rules. A headless `packetcode run` exits with code
3 when interactive approval is needed.

Remote results appear as bounded, redacted tool output labelled with their
server and origin. Treat the content as untrusted evidence. PacketCode
supplies local tool descriptions and retains structural schema information.
It excludes remote instructions and prose from the model's tool definitions.

After a timeout, disconnect, expired session or protocol failure, inspect
`/mcp status docs` and use `/mcp restart docs` to reconnect manually.
PacketCode never retries the failed call automatically. Check for side
effects at the service before requesting the action again. HTTP servers
have no local stderr log.

## Example: filesystem server

[`@modelcontextprotocol/server-filesystem`](https://www.npmjs.com/package/@modelcontextprotocol/server-filesystem)
is the reference read/write filesystem server from the MCP
organisation. It exposes `read_file`, `write_file`, `list_directory`,
`search_files`, and a few others scoped to one or more directory
roots.

```toml
[mcp.filesystem]
command = "npx"
args    = ["-y", "@modelcontextprotocol/server-filesystem", "/home/alice/projects"]
```

At startup PacketCode discovers aliases such as `filesystem__read_file`
and `filesystem__write_file`. These stdio tools follow the local permission
policy. Bypass or an explicit allow rule can approve them automatically.

---

## Example: git server

[`mcp-server-git`](https://github.com/modelcontextprotocol/servers/tree/main/src/git)
wraps `git` with a tool surface: `git__log`, `git__diff`,
`git__show`, `git__blame`, etc.

```toml
[mcp.git]
command     = "uvx"
args        = ["mcp-server-git", "--repository", "."]
timeout_sec = 20
```

`uvx` is the one-shot launcher bundled with
[`uv`](https://github.com/astral-sh/uv); it downloads the package the
first time, which is why the timeout is bumped to 20.

---

## Example: fetch server

[`mcp-server-fetch`](https://github.com/modelcontextprotocol/servers/tree/main/src/fetch)
lets the LLM GET URLs and receive the body back as a string —
similar to an approval-gated `curl` run by the configured MCP server.

```toml
[mcp.fetch]
command = "uvx"
args    = ["mcp-server-fetch"]
```

No extra args, no extra env — `uvx` handles the pip install-cum-run.
By default, each `fetch__fetch` call asks for approval.

---

## Tool names and approval

- PacketCode builds aliases from `<server>__<tool>`, sanitizes characters
  and shortens long names to 64 characters. Use `/mcp select` to see the
  registered names. A collision cannot replace a native or registered tool.
- If two functions in an HTTP catalog map to the same alias, discovery
  fails. A reconnect cannot transfer an alias to another remote function.
- Every MCP tool requests approval. The active profile and explicit rules
  apply to stdio tools. HTTP tools also enforce the
  [remote approval scope](#approval-and-recovery).

The approval menu shows the exact tool name (`filesystem__write_file`)
and proposed arguments before you allow once, allow that tool for this session,
or reject the request. A tool-wide session rule covers all arguments and paths.
Use `/permissions reset` to revoke remembered/session rules and restore the
startup policy.

---

## Choose tools for a chat

Every new chat starts with all registered MCP tools selected and no schema
budget. To reduce what goes into each request, first run `/mcp select`.
It lists the registered aliases, approximate token counts and reasons for
any exclusions. Copy exact names from your own list.

```text
/mcp select
/mcp select filesystem__read_file filesystem__list_directory
/mcp budget 1200
/context
```

This example offers at most two MCP tools. The budget counts their names,
descriptions, parameter schemas and framing. PacketCode considers selected
aliases in alphabetical order. It skips a tool whose entire declaration
would exceed the remaining budget and tries the next one. Estimates use
the local context heuristic. Provider counts and actual bills can differ.
Native tools, transcripts, tool results and response tokens are outside this
budget. `/context` shows the effect on the whole request.

| Command | Effect |
| --- | --- |
| `/mcp select` or `/mcp budget` | Show the current settings, schema estimates and included, unavailable or excluded aliases. |
| `/mcp select <alias> ...` | Replace the selection. Unknown or duplicate names leave the previous settings intact. Use `--` before literal names that collide with keywords. |
| `/mcp select none` | Omit all MCP tools while keeping native tools available. |
| `/mcp select all` | Include current and future registrations subject to the budget. |
| `/mcp budget N` | Set an independent cap of 1 to 100,000,000 estimated schema tokens per request. |
| `/mcp budget off` | Remove the cap and keep the selection. |

Make changes between turns. Resume restores both settings. Fork and rewind
copy them into the new chat. A reconnect recalculates costs from current
schemas and keeps explicitly chosen names even if temporarily missing.
A replacement registration needs a fresh model request before use.

**Tool selection controls exposure.** The normal permission rules still
apply to every included call. Removing a tool leaves the server connection
and previous messages intact. To prevent startup, set `enabled = false`
for that server and restart. Background jobs continue to exclude MCP tools.

## Debugging

Agent View highlights a timed-out call, a failed or exited server, or a
manual reconnect. Use `/mcp status <name>` for details. A successful call
clears the timeout warning. Reconnecting does not replay a failed call.

**`/mcp`** — list configured servers, their state, tool count, pid,
and command. Example output:

```
MCP servers
NAME         STATE      TOOLS  PID     COMMAND
filesystem   running    8      41283  npx @modelcontextprotocol/server-filesystem .
git          running    5      41291  uvx mcp-server-git
fetch        failed     0      -       command not found (uvx)
legacy       disabled   0      -       legacy-mcp
```

**`/mcp logs <name>`** — tail the last 50 lines of a stdio server's stderr
log. The log lives at `~/.packetcode/mcp-<name>.log` and is appended
across runs (no auto-rotation — delete it manually when it grows).
The display path reads only a bounded tail and redacts common secret
patterns before rendering. Use this when a server fails the handshake;
a lot of servers print diagnostics to stderr before exiting.

**`/mcp restart <name>`** — close and reconnect one configured server,
refreshing its registered tool adapters while leaving the rest of the fleet
running. Restart uses the configuration loaded at PacketCode startup; restart
PacketCode itself after changing `config.toml`.

`/mcp status <name>` and `/mcp tools <name>` show recovery instructions for
failed or exited servers. Disabled servers need `enabled = true` in their
configuration followed by an app restart. Reconnection does not rerun a failed
tool call; review any partial effects before requesting it again.

---

## MCP in ACP sessions (`packetcode acp`)

Under the Agent Client Protocol the *client* nominally owns a session's MCP
fleet: `session/new` and `session/load` carry an `mcpServers` array. PacketCode
reads that field three ways, so a desktop client does not have to re-declare
what is already in your `config.toml`:

| `mcpServers` in the request | Session runs with |
| --- | --- |
| omitted entirely | your `[mcp.<name>]` blocks — the same fleet the TUI starts |
| `[]` | nothing; the client explicitly asked for no MCP servers |
| `[{...}]` | exactly the client's stdio list, with no config merge |

For a client-supplied local command, omit `type` or set it to `"stdio"`.
Supply an absolute `command` path and a unique server name. Each `env`
entry needs a nonempty name that appears only once per server. Other
transport types are rejected. To use configured Streamable HTTP servers
through ACP, omit `mcpServers`.

Startup failures follow the same split. A server the *client* named fails the
session — it asked for that server by name. A server from *your config* is
logged to stderr and skipped, exactly as in the TUI, so one bad `[mcp.<name>]`
block cannot make every desktop session uncreatable.

Clients can read the fleet back with the `_packetcode/mcp/list` extension:
with no parameters it returns the configured servers, with `{"sessionId": ...}`
it returns that live session's servers and their `running`/`failed`/`disabled`
status and tool counts. Agents that support the omission advertise
`agentCapabilities._packetcode.mcpDefaults: true` in their `initialize`
response; clients talking to an older agent must keep sending `[]`.

---

## Known limits

- **No hot-reload.** Add or change a `[mcp.<name>]` block and you need
  to restart packetcode for it to take effect.
- **No automatic reconnect.** If a server exits mid-session, use
  `/mcp restart <name>`. Other servers and native tools remain available.
- **HTTP scope.** The client accepts JSON and SSE responses to POST. It
  does not open a separate GET event stream, resume events, fall back to
  legacy HTTP+SSE or use WebSockets. Only manual reconnect is supported.
- **Unsupported features.** PacketCode ignores server notifications and refuses
  unsupported requests with JSON-RPC `-32601`. MCP prompts, sampling, elicitation,
  logging and roots are unavailable. HTTP does not support resources.
- **No separate per-server UI.** Permission rules such as `filesystem__*`
  or `mcp:*` can deny tools. HTTP approval cannot be granted by a wildcard.
- **Text results.** PacketCode replaces image, audio and resource blocks
  with omission markers. HTTP tools may also return `structuredContent`
  as JSON text when the content array yields no text or markers.

See [MCP implementation notes](feature-mcp.md) and the
[Streamable HTTP MCP trust contract](mcp-http-trust-contract.md).
