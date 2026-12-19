# Streamable HTTP MCP Trust Contract

Status: **approved design gate, 2026-08-01**

Contract: `packetcode-mcp-http-trust-v1`

Transport status: **implemented in source, opt-in per server**

The [Streamable HTTP configuration](https://github.com/packetloss404/packetcode/blob/main/docs/mcp.md#streamable-http) enables an
outbound client for the [2025-06-18 MCP transport](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports#streamable-http).
PacketCode accepts JSON or server-sent events (SSE) in response to a POST.
It opens no listener, separate GET stream or legacy HTTP+SSE connection.

Each server states every trust decision. A missing, malformed, unresolved or
unsupported decision blocks that remote server. PacketCode and unrelated
servers continue to work.

## 1. Target and network allowlist

Each server declares one endpoint URL and an allowlist containing exactly
its origin. An origin is the exact tuple `scheme://host:port`. The port is
mandatory even when it is `443` or `80`. URL userinfo, fragments and query
strings are forbidden, including empty `#` and `?` suffixes. Credentials
never belong in a URL.

PacketCode classifies every literal or DNS-resolved address as exactly one of:

| Class | Examples | Trust meaning |
| --- | --- | --- |
| `loopback` | `127.0.0.1`, `::1` | This machine only. |
| `private` | RFC 1918, IPv6 unique-local | Controlled private network; not equivalent to loopback. |
| `link-local` | `169.254.0.0/16`, `fe80::/10` | Direct-link services and metadata-adjacent space; separate explicit decision. |
| `reserved` | documentation, benchmark, CGNAT, translation, transition, unspecified, and other special-use ranges | Not ordinary public routing; separate explicit decision. |
| `public` | ordinary globally routable addresses | Hosted service trust boundary. |

The server contract lists allowed address classes. A literal IP must match one
of them. A DNS name is not trusted merely because its text is allowlisted:
PacketCode must resolve it for each new connection and classify every candidate.
Every address in the answer must be allowed; a mixed-trust or empty answer
rejects the whole connection attempt rather than selecting a convenient member.
This includes DNS rebinding from public to private/loopback/link-local/reserved
space. IPv6 classification conservatively treats addresses outside the normal
`2000::/3` global-unicast allocation, plus special ranges inside it such as
6to4 and documentation space, as `reserved`; tests pin translation, discard,
dummy, transition, and documentation examples from the
[IANA IPv6 special-purpose registry](https://www.iana.org/assignments/iana-ipv6-special-registry/iana-ipv6-special-registry.xhtml).

Plain HTTP requires an explicit `allow_plain_http` decision and can never be
combined with the `public` class. HTTPS is required for public endpoints.
HTTPS uses the platform/system root store with ordinary certificate and
hostname verification; custom roots and `InsecureSkipVerify` are not v1
options. The HTTP variant explicitly selects `tls = "none"`.

Ambient proxies are disabled. PacketCode must not honor `HTTP_PROXY`,
`HTTPS_PROXY`, `ALL_PROXY`, or process-level proxy callbacks for remote MCP.
A future proxy feature needs its own exact origin/address, TLS, authentication,
DNS-resolution, and credential-forwarding contract.

`cmd/packetcode/mcp_http.go` decodes `[mcp.<name>.http]`, including explicit
false and zero settings. Doctor and the client use `internal/mcp/http_trust.go`
to validate this contract. The transport pins each dial to a vetted IP while
retaining the original hostname for TLS verification.

## 2. Redirect policy

Redirect behaviour is explicit per server and has two values:

- `deny` — do not follow redirects.
- `same-origin` — follow only a bodyless `GET` or `HEAD` when the exact scheme,
  host, port, and method remain the same. The server declares a hard hop cap
  from one through five.

PacketCode must disable ambient HTTP-client redirects and evaluate every hop.
Both the source and destination origin, redirect status, one-based hop count,
previous/next method, and both request-body states are checked. DNS/address-
class checks run again before the next connection, and an unlisted origin
terminates the request. Any redirect after a Streamable HTTP `POST`, any method
rewrite, and any next request with a body is refused—including body-preserving
307/308 responses—so an approved tool call cannot be replayed or duplicated by
redirect handling.

The current client sends POST requests and attempts DELETE on clean shutdown
when a session ID was issued. Neither method can follow redirects. The
bodyless GET/HEAD policy is tested separately.

## 3. Credentials

The v1 credential mode is explicit: `none` or `bearer-env`. Inline credential
values are forbidden. `bearer-env` names one environment variable; its value
becomes an `Authorization: Bearer` header only on requests to the original
target origin. `ValidatedRemoteHTTPTrust.BindRuntime` must successfully bind
the resolved, 16–4096-byte, header-safe ASCII bearer value before authenticated
request construction; the returned runtime object owns both credential-
attachment checks and output sanitization, so those capabilities cannot be
initialized independently.

PacketCode refuses cross-origin redirects and constructs any permitted
same-origin requests without ambient cookie or proxy state. Credential values and
credential-bearing URLs are redacted from diagnostics, logs, errors,
transcripts, and model-facing tool output.

## 4. Output provenance

All remote MCP output is untrusted evidence. Before it reaches the session,
conversation view, or model, PacketCode must:

1. redact credential-shaped values and the exact resolved bearer value (plus
   mixed/partial percent encoding, JSON escapes, and common base64 variants of
   that value);
2. wrap the content in a labelled boundary naming the server and origin; and
3. keep it in a `tool` role associated with the originating tool call.

It must never be appended as a system, developer, policy, or other instruction
message. Text inside the boundary can be quoted or analyzed, but statements
such as “ignore previous instructions” do not gain instruction authority.

`ValidatedRemoteHTTPTrust.BindRuntime` atomically binds the v1 boundary and
credential-attachment decision to the validated server and resolved secret,
and refuses a missing credential in `bearer-env` mode.
`mcp.RedactSensitiveText` remains the heuristic layer shared with user-visible
MCP log tails. Regression tests contain prompt-injection-shaped text,
naked/partially-percent-encoded/JSON-escaped opaque bearer values, base64
variants, bearer/basic headers, cookies, JSON tokens, username-only URL
userinfo, encoded query keys, and secret query parameters.

## 5. Approval scope and revocation

Remote MCP tools require approval. The only configured scope is `call`.
Approving one invocation covers that invocation only. Bypass, trust profiles
and ordinary allow rules cannot grant remote access.

The existing “Allow this tool this session” choice is a separate, deliberate user
action. It remembers the exact provider-safe tool alias, server, origin and
remote function for the current PacketCode session. This permits future
arguments for that tool. `/permissions` shows the resulting
rule. `/permissions reset` revokes remembered/session rules, exits temporary
Plan or Bypass state, and restores the startup permission configuration.
PacketCode restart also clears session rules.

Explicit configured `deny` rules remain the safety floor. There is no
remote-only bypass or server-wide remember option. Background jobs omit MCP
and unknown tools because they cannot clone the tools' workspace and trust
boundary. Background remote access needs a separate workspace,
approval-snapshot, cancellation and revocation design.

## 6. Failure and reconnect semantics

The v1 reconnect mode is `manual` with zero automatic reconnect attempts.
Timeouts must be explicitly between one second and five minutes. Timeout,
connection loss, protocol failure, and server closure produce a tool-role error
and a visible server status; they do not silently retry, switch origin, or
reinterpret partial output as success.

Users can reconnect with `/mcp restart <name>` after checking the service for
partial effects. A reconnect never repeats the failed call. The
same validated endpoint, origin allowlist, address classes, redirect policy,
and credential rules are applied again. A configuration change requires a new
PacketCode start; reconnect never discovers or adopts a different endpoint.

Every server also declares bounded response, SSE event, header, and final
model-facing output byte limits. Validation caps them at 32 MiB, 1 MiB,
128 KiB, and 1 MiB respectively. Each minimum is 1,024 bytes. Event and output
limits cannot exceed the response limit. Readers enforce the limits as they go.
Compression mode is explicitly `identity`; automatic decompression is disabled
so compressed data cannot expand past a post-read check. Sanitized tool output
retains its trust boundary and truncation marker within the configured output
cap. Exact-value matching uses a bounded linear streaming matcher rather than
credential-sized regular expressions; raw sanitizer input is pre-bounded to
the output cap plus the longest supported encoded-secret lookahead. Regression
coverage exercises a maximum-length near-match credential against a maximum-
size hostile response.

## Implementation gate

The implementation must preserve all of these properties.

- no network request occurs before the entire per-server contract validates;
- dialing and every redirect hop use the validator's origin, address, method,
  body, status, and hop-count checks;
- the standard client cannot use ambient proxies or unsafe TLS configuration;
- cross-origin redirects, POST redirects, method rewrites, and request-body
  replay are refused;
- credential attachment uses the exact target-origin rule only after atomic
  runtime credential/output binding succeeds;
- remote content uses the credential-bound, labelled, redacted, bounded
  tool-output sanitizer;
- response, event, header, compression, and model-output limits are enforced
  incrementally;
- call approval and `/permissions reset` revocation remain test-covered;
- timeouts and disconnects surface without automatic reconnect or origin drift;
- `packetcode doctor --check mcp` reports the redacted contract and fails an
  invalid remote definition without contacting it; and
- stdio MCP behaviour and failure isolation remain unchanged.

Local fixtures in `internal/mcp/http_transport_test.go`,
`internal/mcp/http_client_test.go` and `internal/mcp/http_trust_test.go` cover
redirect and replay refusal, hop exhaustion, DNS rebinding and address classes,
proxy bypass, TLS failure, credential non-forwarding, partially encoded secret
echoes, oversized labels and responses, compression, injected output, timeouts,
disconnects and explicit reconnect. `cmd/packetcode/mcp_http_test.go` checks
offline diagnosis and tool output through the agent. See also
`internal/app/remote_approval_test.go` for approval and revocation.
