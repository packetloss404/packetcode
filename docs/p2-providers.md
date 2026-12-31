# Preview local changes and verify providers

## Review a configuration draft

Before replacing your configuration, save the proposed **complete** TOML
file to a private location. Run `packetcode config diff /path/to/draft.toml`.
The command compares the draft with `config.toml` in the current PacketCode
home. A missing saved file counts as empty. Both files must fit in 2 MiB each.

The preview lists added, changed and removed fields. A line such as
`changed providers.#2.api_key` refers to the second name in the sorted union
of the two files' provider names. Custom names and all values stay hidden.
Arrays, header maps and environment maps are compared as units. Unknown
fields are labelled `<unknown>`. Comments and whitespace are ignored.

This compares stored settings offline. It never saves the draft, applies
environment variables, contacts a provider or displays raw parser errors.
Use `packetcode doctor` to check the effective configuration after saving.

## Preview a provider switch

Use `/provider preview <slug> [model]` with a registered provider. Omit the
model to inspect the same local default as `/provider <slug>`. With a cold
catalog and no default, supply a model ID. The preview never selects,
validates online, saves or sends a request. It cannot confirm account access.

The estimate includes system instructions, normalized history, projected
tool results, replayable reasoning and the offered tool schemas. It excludes
the next prompt and its attachments. The preview reports how many reasoning
blocks were eligible for the destination and which default fields differ
from the current settings. It never prints reasoning or tool results.
Changing the model, refreshing metadata, editing the transcript or changing
tools can change those counts before the next request.

## First generation and native counts

OpenRouter loads its catalog before choosing a context window or offering
tools for the first chat request. This happens even without opening the
picker or enabling native counts. On unavailable metadata the adapter
uses its 128,000-token fallback, withholds unconfirmed tools and backs
off before retrying. A preview stays offline and labels uncertainty.

With `[behavior] native_token_count = true`, interactive tool follow-ups
eligible for compaction also use the existing native count routes (hosted
OpenAI Responses, Gemini and Anthropic Messages). The count covers the
projected messages, ephemeral content and tool definitions. It informs the
compaction decision only. It costs another round trip, limited to three
seconds. Failure or a changed projection falls back to estimation. No new
count endpoint is assumed for an OpenAI-compatible provider.

## Authorized Savant verification

The default tests use local fixtures. For a separately authorized paid
test account, set `PACKETCODE_SUBQ_API_KEY` privately in the environment.
The command below **sends two paid requests** with synthetic history,
a recorded tool result and a repeated prefix. It reports time to first
delta, usage, cached input and estimated USD, and fails if cache reuse or
the expected result cannot be confirmed. No real tool runs.

```sh
SUBQ_VERIFY_PAID=1 SUBQ_PROBE_LINES=1000 go test -count=1 -v ./internal/provider/subq -run '^TestLiveSubQPaidUsage$'
```

Calibrate line count using the returned input tokens before separately
authorizing a near-window run. Allow for reply tokens and the total cost
of both requests. Compare the two estimates to an isolated, redacted
billing receipt for the same account and interval. A cache miss is
inconclusive about general cache support. Estimates alone cannot verify
billing. Live verification remains pending.
