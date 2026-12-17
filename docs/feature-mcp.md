# MCP Implementation Notes

See [MCP servers](mcp.md) for configuration and troubleshooting. Both transports
expose tools through the same manager, registry and permission checks. A
configured server that fails at startup leaves native tools and other servers
available. An ACP client that explicitly requests a stdio server requires it
to start successfully.

## Discovery and lifecycle

1. `initialize` negotiates the protocol and capabilities.
2. `notifications/initialized` completes the handshake.
3. `tools/list` supplies the tool catalog. Provider-safe aliases take the form
   `<sanitized-server>__<sanitized-tool>`.
4. The agent sends an approved `tools/call` to the original function.
   `/mcp select` and `/mcp budget` govern which declarations reach the model.
   Background jobs exclude MCP tools.

`/mcp restart <name>` replaces one client and its adapters from the startup
configuration. It does not replay the last call or reload the file. A server
admits only one restart at a time. Start and restart participate in manager
shutdown so a late replacement cannot be published. Disabled servers require
a configuration edit and a PacketCode restart.

## Local stdio

Each trusted child process receives a small launch-environment allowlist plus
explicit `env` and named `env_from` variables. It runs with the user's
privileges. The protocol uses one JSON-RPC 2.0 object per UTF-8 line. The
client handles notifications, out-of-order responses, signed `int64` IDs,
timeouts, cancellation, EOF and exit. Cancellation bounds blocked writes and
aborts partial transports. Construct test wrappers before client goroutines
start. Live pipe fields are immutable.

The permission profile and tool rules govern calls. `/mcp logs <name>` shows
a bounded, redacted tail of `~/.packetcode/mcp-<name>.log`. See
`internal/mcp/manager_lifecycle_test.go`, `internal/mcp/write_cancellation_test.go`
and `internal/app/recovery_guidance_test.go`.

## Streamable HTTP

The [trust contract](mcp-http-trust-contract.md) applies before any network
access. `cmd/packetcode/mcp_http.go` decodes the HTTP table. Doctor and the
client share `ValidateRemoteHTTPTrust` and `BindRuntime`. Credential checks
and output filtering bind to the same server and origin. Each HTTP/1.1
connection verifies every DNS answer and dials a vetted numeric address.
The original hostname remains in the request and TLS verification. Ambient
proxies, cookies, compression and automatic retries are disabled.

`internal/mcp/http_transport.go` and `http_transport_rpc.go` implement the
[2025-06-18 transport](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports#streamable-http).
A POST carries one JSON-RPC message. Notifications and client replies require
an empty HTTP 202. A request expects HTTP 200 and a matching response ID in
JSON or a complete SSE event. An SSE response permits up to 16 interleaved
server requests. PacketCode answers `ping`, returns `-32601` for unsupported
requests and ignores server notifications. It sends the negotiated protocol
version and any assigned session ID on subsequent requests. Clean shutdown
attempts DELETE for an assigned session. Transport failure aborts the session
without retry or cleanup traffic. An expired session requires manual restart.

`internal/mcp/http_client.go` and `http_client_json.go` require the tools
capability and the supported protocol version. A single timeout covers
handshake and discovery. Each tool call has its own deadline. Discovery
limits the combined list results to `max_response_bytes`, 32 pages and
1,024 tools. Repeated cursors, duplicate JSON keys and colliding aliases
fail discovery. The manager prevents a reconnect from reassigning a remote
alias to a different server, origin or function.

Remote descriptions are generated locally. Only structural schema fields
(`type`, `properties`, `required`, `items` and `additionalProperties`) survive
projection. The root must be an object and the projected schema must fit in
256 KiB per tool. Dropping prose, examples, enums and references can leave
the model without some argument constraints.

Each call requires approval even under Bypass or an ordinary allow rule.
A deliberate session grant binds the alias, server, origin and original
function, and covers all arguments. Denies still apply. `/permissions reset`
revokes the grant. The client joins text before filtering, marks omitted
non-text blocks and uses JSON from `structuredContent` if the content array
yields no text or markers. It redacts credentials and the session ID,
labels the result as untrusted with its server and origin, and keeps the
bounded result in the tool role. Remote servers have no local stderr log.

## Scope and tests

There is no separate GET event stream, event resumption, legacy HTTP+SSE
fallback, OAuth or WebSocket transport. MCP prompts, resources, sampling,
elicitation and roots are outside the tools-only client. ACP can inherit
configured servers. Client-provided definitions remain stdio-only.

The local HTTP fixtures live in `internal/mcp/http_*_test.go`.
`cmd/packetcode/mcp_http_test.go` covers offline diagnostics and the
tool-result path through a mock provider. `internal/app/remote_approval_test.go`
covers the destination shown at approval, remembered grants and revocation.
