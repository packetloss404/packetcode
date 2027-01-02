# SubQ Savant provider research and PacketBench handoff

Initially checked 2026-12-14 for PacketCode. Model, pricing, streaming and
quota details were rechecked on 2027-01-02 for Savant 1.5.
"Documented" describes the vendor contract. "Tested" below refers to synthetic
data over loopback HTTP. No SubQ account, production traffic, private prompts
or billing records were used.

The 2026-12-15 remediation below used the local contract and synthetic
fixtures only. It did not refresh the vendor sources.

## Decision

Use the direct, versioned Savant model through Chat Completions. PacketCode
already owns the conversation, permission checks, tools, and local session
files. Responses offers server-side conversation state and hosted search that
this integration does not need. The public preview opened on December 2.
Keep the normal provider label **SubQ** and leave first-run selection and
existing defaults alone.

| Item | Direct API contract and PacketCode choice |
| --- | --- |
| Provider | `subq` with `PACKETCODE_SUBQ_API_KEY` or the ordinary saved key. Send bearer authentication to `https://api.subq.ai/v1`. |
| Catalog | `GET /models` returns a key-scoped list under `data`. The documented objects have IDs and descriptive fields. They do not promise chat or tool capability flags. |
| Models | Pin `subq-savant-1.5`. Accept `subq-savant-1.4` when selected and `subq-savant-latest` as a moving alias. Snap 1.3 and its alias use Decisions. The older `subq-preview` and `subq-1p2-medium` IDs retired November 25. |
| Chat | `POST /chat/completions` with the full message list, optional function definitions and `stream: true`. Savant also supports `POST /responses`. This adapter handles text and functions only. |
| Context | 4,000,000 shared tokens for input, reasoning and answer. The API rejects input plus an excessive output reservation with HTTP 400 and `context_length_exceeded`. |
| Generation | Omit temperature (fixed at 1) and the output cap. For a deliberate cap use `max_tokens`, with room for reasoning. SubQ recommends over 16,000 or omission. `max_completion_tokens` is the wrong field. |
| Effort | Top-level `reasoning_effort` accepts `low`, `high` (default) or `max`. Reasoning cannot be disabled. PacketCode resets to high on `/effort default`. |

Sources checked 2026-12-14 include the [model catalog](https://docs.subq.ai/using-the-api/models/),
[release notes](https://docs.subq.ai/using-the-api/release-notes/),
[authenticated Models API](https://docs.subq.ai/endpoints/models-api/),
[endpoint comparison](https://docs.subq.ai/using-the-api/generate-text/),
[Chat Completions reference](https://docs.subq.ai/endpoints/chat-completions-api/)
and [coding agent guide](https://docs.subq.ai/cookbook/coding-agents/).

## Fit with PacketCode

| Existing path | Reuse or difference |
| --- | --- |
| DeepSeek | Reuse the thin provider wrapper, key check, authenticated discovery and curated fallback. SubQ requires an explicit eligibility list because the catalog also contains Decisions models. |
| MiniMax | Its inline thinking parser and reasoning replay serve its own wire format. Savant returns a separate reasoning field. Keep it out of answer text and subsequent assistant messages. |
| Custom | Preserve the existing `type = "openai_compatible"` or `"openai-compatible"` configuration named `subq`, including base URL, key policy, headers, custom models and prices. Never redirect its key to SubQ. |
| OpenAI-compatible | Share bearer headers, tool serialization, stream cancellation, model parsing and cost plumbing. Native Savant owns dispatch retries, fit checks and terminal validation. Custom clients retain their existing retry and termination rules. |

On 2027-01-02 the [model table](https://docs.subq.ai/using-the-api/models/)
listed Savant 1.5 as early access with the same shared window, effort
choices and function calling as 1.4. The [Models API](https://docs.subq.ai/endpoints/models-api/)
reports availability by key. Filter and deduplicate the returned IDs in
the order 1.5, 1.4, latest. Accept explicit IDs locally on startup and
resume without requiring a live catalog. The server decides actual access.

An offline, unavailable or empty catalog shows a labeled 1.5 fallback.
A successful refresh clears the notice. Discovery leaves the active model
unchanged. An explicit authentication or authorization rejection is surfaced. A
nonempty list containing only incompatible IDs does not establish access
to Savant. An alias can move to a model with different capabilities or rates.
Review the catalog before extending the allowlist.

## Streaming, tools and compatibility

- Read SSE `data:` records. A partial stream may close silently. Even if a
  finish reason or usage arrived, a missing `[DONE]` is an error. Do not run
  tools or commit an assistant reply from a truncated turn. A successful
  HTTP status alone cannot establish success.
- The [Chat Completions reference](https://docs.subq.ai/endpoints/chat-completions-api/)
  checked 2027-01-02 describes `delta.reasoning` as an opaque encrypted
  `rt1.` value. Keep it out of answer text and benchmark logs. Count
  reasoning from usage. PacketCode currently omits reasoning on Savant
  follow-ups. Before supporting the vendor's optional continuity mechanism,
  verify opaque handling, original model and endpoint binding, and input
  accounting. The string length does not measure its token cost.
- Use nested function definitions. Tool choice defaults to auto. The other
  supported choice is none. A required call or forced function is unsupported.
  Strict schemas require additional constraints. The existing tools use the
  ordinary schema path. Validate arguments locally and enforce permissions.
- Group `delta.tool_calls` by explicit index from zero. Append name and
  argument fragments independently. An ID may arrive late or repeat
  unchanged. Require contiguous indices, unique nonblank IDs, an offered
  function and an explicit JSON object for every call before exposing
  any of them. Validate the whole batch, then process in index order
  with normal approvals. Replay visible preambles and assistant
  `tool_calls`, then a `tool` result with the
  corresponding `tool_call_id` and string content for each. Include the
  definitions again. Exclude reasoning even on reload.
- Accept one choice (zero, implicit when omitted), one matching `stop`
  or `tool_calls` finish, and a nonblank answer or complete calls. Permit
  usage-only records after finish. Require `[DONE]`. Local limits are
  one data line per SSE event, under 8 MiB per line, 1,024 calls and
  4 MiB combined name, ID and argument fragments. Reject multiline data.
  A key echoed in a call invalidates the batch. Never execute rewritten input.
- PacketCode requests `stream_options.include_usage` using its existing
  compatibility layer. The vendor documents usage and SSE termination but
  its request table does not explicitly promise that option or a final usage
  chunk. Only a structured pre-stream 400 with `error.code` equal to
  `unsupported_parameter` and `error.param` equal to `stream_options` or
  `stream_options.include_usage` allows one resend without the option.
  Preserve every other field. Re-probe every independent request, with no
  negative cache. Preserve missing usage as unknown.

See [function calling](https://docs.subq.ai/using-the-api/function-calling/)
and [Chat Completions](https://docs.subq.ai/endpoints/chat-completions-api/).

## Pricing, caching and context accounting

On 2027-01-02 the [standard rate card](https://subq.ai/) showed $0.10 fresh
text input, $0.01 cached input and $0.50 output per million tokens. The
[model table](https://docs.subq.ai/using-the-api/models/) showed the same
discounted rates for 1.4 and 1.5. Its December 27 promotion date differed
from the January 3 date on the rate card. Use standard estimates for both
versions and verify discounts against actual invoices. No length surcharge
is documented.

Use a stable, opaque `prompt_cache_key` for one session. PacketCode hashes
its local session ID with a provider-specific prefix. The body key takes
precedence over the interchangeable `x-session-id` header. Reuse an identical
prefix and stable tool ordering. Cache hits and retention time are not guaranteed.
Never send Sugar's cache hints or private routing information to SubQ.

Let P be `prompt_tokens`, C be `prompt_tokens_details.cached_tokens`,
O be `completion_tokens`, and R be `completion_tokens_details.reasoning_tokens`.
C is contained in P and R in O. Live occupancy is the latest P + O.
Cumulative usage sums each completed request, including tool continuations.
Estimated dollars are `((P - C) * 0.10 + C * 0.01 + O * 0.50) / 1_000_000`.
A length stop may be entirely reasoning and still bill output. Keep any
reported usage while failing the turn. Automatic compaction uses PacketCode's
usual configurable threshold (80% by default), independent of the 4M ceiling.

Only a final receipt can update billed counters. P and O must be nonnegative
integers, P + O at most 4,000,000, C at most P and R at most O. Check
`total_tokens` when present. Repeated equal receipts count once. Conflicts,
invalid counts and EOF before the marker leave usage unconfirmed. A measured
zero is valid. The session keeps recent samples, cumulative totals and an
unconfirmed request count. The tally assigns each delta to its original
provider and model. Save errors surface even on a failed turn. Session and
ledger writes are independent and may need reconciliation after disk failure.

Before dispatch, count the serialized model-facing request at one token
per three ASCII bytes and one per two non-ASCII bytes, rounding up once.
Include system instructions, framing, schemas and results. Reserve explicit
`max_tokens` only when provided. Omission leaves actual output headroom
unknown. This heuristic may overestimate escaped data or underestimate dense
tokens. Recompute after each tool result and for summaries. Never use prior
reasoning occupancy to decide what the next prompt contains. The TUI tries
one automatic summary per pending input and keeps tool groups together.
Existing TUI file mentions mark truncation at 256 KiB per file. Long tool
results retain their full local content and a stable head/tail projection
(64 KiB default, configurable from 16 KiB to 1 MiB). The admission check
does no further truncation. See the [large-input measurements](../testing.md#subq-savant-remediation).

## Operations, latency and privacy

The [rate limit table](https://docs.subq.ai/using-the-api/rate-limits/)
checked 2027-01-02 pools Savant versions and keys across an organization.
The Start tier lists 500 requests, 10M input and 1M output tokens per minute,
with 20 concurrent requests and 10M concurrent input tokens. Admission
uses estimates. Check your tier in the console. Both quota pressure and
backend load can return 429. A single oversized request can exceed its tier
without a `Retry-After` header. Retry only unsent dial failures and explicit 429 or
529 rejections without quota or billing exhaustion. Use cancellable jittered
backoff and cap retry hints at the smaller of the configured maximum and
eight seconds. The configured attempt limit, capped at three, includes
compatibility resends. Native requests negotiate HTTP/2 or HTTP/1.1, refuse
redirects, and send a non-rewindable generation POST body. A loopback test
covers an HTTP/2 peer refusing the stream after receiving the POST. Treat a
post-write disconnect, ambiguous timeout, generic 5xx or partial stream as
unsafe to repeat.
Cache affinity offers no protection against duplicate generation.

The [December 2 launch report](https://subq.ai/introducing-subq-savant) puts
first-token latency at 10.28 seconds for 1M tokens and 45 seconds for 4M.
These are vendor measurements. A [December 3 independent agent run](https://github.com/jcarlosrodicio/savant-agent-bench)
reported variable latency, occasional long silent connections, and inconsistent
reasoning visibility and effort handling. Its prompts varied. Prefer today's
documented effort values over inferring a new contract from that run.
Use cancellation and an inactivity deadline, including before headers.
PacketCode defaults to 60 seconds between progress events. Consider a longer
`[behavior].provider_stall_timeout` for long prefills. A smaller explicit
caller deadline still wins. No latency distribution was measured here.

The [retention policy](https://docs.subq.ai/using-the-api/data-retention/)
describes deletion of normal chat inputs and outputs within 60 days,
subject to legal and investigation exceptions. Organization owners can
enable zero data retention with a payment method on file. Service accounting
metadata persists. Saved Responses history and files have separate lifecycles.
This integration neither uploads files nor enables zero retention for you.
Selecting a hosted model can send prompt text and tool results off machine.

## PacketBench handoff

Reproduce the offline checks with the [focused commands](../testing.md#subq-savant-remediation).
The optional `TestLiveSubQCatalog` requires both `SUBQ_LIVE=1` and
`PACKETCODE_SUBQ_API_KEY`. It only requests the authenticated model list.
It does not generate text or submit project files. It was left disabled here.

1. Add a Rust provider descriptor for direct SubQ. Store the versioned ID,
   optional alias, 4M window, chat and tool capability, supported efforts,
   rate-card date, and estimated prices. Use a PacketBench-owned credential
   source. Do not reuse PacketCode keys or its config files. Join discovery
   IDs to reviewed capabilities and keep Snap out of generation benchmarks.
2. Reuse the Rust OpenAI-compatible Chat Completions transport if present.
   Use typed Serde request/response structures, `reqwest` streaming and an SSE
   decoder that handles split UTF-8, CRLF and fragmented records. Preserve
   optional fields. Use Tokio cancellation and a resettable idle timer.
   Disable automatic redirects and transparent POST retries. Follow the
   bounded pre-stream policy above. Keep uncertain delivery distinct from a
   confirmed rejection. Never automatically reissue an incomplete sample.
3. Maintain a per-choice map keyed by tool index. Execute the complete
   batch under the harness policy, return results by ID and cap rounds.
   Record first byte, first reasoning event, first visible text, tool latency
   and wall time separately. Do not assume visible reasoning is available.
4. Keep inclusive P and O totals and optional C and R subsets. Track the
   effective model ID and price source. Separate cold and warm trials, use
   a distinct cache key per trial and preserve it across that trial's turns.
   Record missing counters explicitly. Gate concurrency by estimated tokens
   as well as request count.
5. Port the sanitized [request and price vectors](../../internal/provider/subq/testdata/savant-v1.json),
   [interleaved SSE](../../internal/provider/subq/testdata/savant-tools-v1.sse)
   and [multi-turn cases](../../internal/agent/subq_remediation_test.go). Recheck malformed
   frames, 401/403, 429, cancellation, stalls, lost termination, cache isolation
   and occupancy near the limit. The 4M boundary test uses reported token counts,
   not a real four-million-token prompt.

**Readiness.** PacketBench can start the offline adapter and contract tests.
Before publishing performance or cost comparisons, run separately approved
probes with synthetic nonprivate data to confirm live catalog visibility,
stream usage delivery, reasoning visibility, tool replay, quota enforcement,
cache behavior, actual billing and latency near 4M. No PacketBench changes or
live provider calls were made here.
