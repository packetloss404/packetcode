# Providers And Models

packetcode supports these provider slugs:

| Slug | Needs key | Notes |
| --- | --- | --- |
| `sugar` | Yes | Uses the private Sugar service. Lists Conduit and every directly selectable Sugar model live from the authenticated API. |
| `openai` | Yes | Uses the OpenAI API. |
| `codex` | No | Uses an OpenAI Codex ChatGPT subscription via `~/.codex/auth.json`. See [Codex subscription](#codex-subscription). |
| `anthropic` | Yes | Uses the Anthropic Claude Messages API with an API key. |
| `gemini` | Yes | Uses the Google Gemini API; it does not reuse Gemini CLI authentication. |
| `minimax` | Yes | Uses MiniMax's OpenAI-compatible API surface. |
| `deepseek` | Yes | Uses DeepSeek's OpenAI-compatible API (`api.deepseek.com`). |
| `subq` | Yes | [SubQ Savant](#subq-savant) via Chat Completions. |
| `grok` | Yes | Uses xAI's OpenAI-compatible API (`api.x.ai`) with an xAI API key. |
| `mistral` | Yes | Uses Mistral AI's OpenAI-compatible API (`api.mistral.ai`). |
| `openrouter` | Yes | Lists models and pricing from OpenRouter. |
| `ollama` | No | Uses a reachable Ollama server. |
| `lmstudio` | No | [Opt-in LM Studio discovery](#lm-studio) of loaded local models. |
| custom slug | Optional | Uses a user-configured OpenAI-compatible `/v1` endpoint. |

Models with tool support can request [language server diagnostics and navigation](code-intelligence.md#language-servers)
in a local foreground session. The server runs locally under the tool
permission policy. As with other tools, its results can enter model context.

`/limits` reads the last supported foreground response for the selected
provider and model. The shared HTTP and Savant transports recognize numeric
`X-RateLimit-Limit-*` and `X-RateLimit-Remaining-*` values for requests
and tokens. Timed resets accept a duration or an HTTP date. Unsupported
headers show as unreported. The command makes no provider request and
cannot determine an account balance. [Local budgets and usage history](manual.md#cost)
depend on recorded usage and available prices.

## Reasoning history when switching models

Switching providers keeps the conversation, including visible answers
and tool results. Packetcode stores reasoning separately. The built-in
MiniMax adapter can send earlier `<think>` blocks back to the same
[supported M2 or M3 model](../internal/provider/minimax/pricing.go) on
the same endpoint. Switching away leaves those blocks in the saved chat.
Switching back can restore them, including after a restart.

Provider summaries, SubQ reasoning and older reasoning with no recorded
origin stay out of subsequent model requests. The `/reasoning` and
`/verbose` display settings have no effect on replay.

## LM Studio

Start the local server and load a text model in LM Studio. Enable discovery
in `~/.packetcode/config.toml`, then restart PacketCode.

```toml
[discovery]
lmstudio = true
```

Run `packetcode --provider lmstudio` or select `/provider lmstudio` in the
TUI. Open `/model` to refresh the list. Use the loaded [instance ID](https://lmstudio.ai/docs/cli/local-models/load)
with `--model`, including an identifier you assigned at load time. With no
saved choice PacketCode uses the first loaded text instance in ID order.
An explicit interactive provider switch can replace an unloaded preference
with that first instance and tells you when it does. An explicit model ID
or restored session that names an unavailable instance fails. Load it or
specify a loaded ID before retrying.

Discovery is off by default. It reads [LM Studio's native model list](https://lmstudio.ai/docs/developer/rest/list)
at `http://127.0.0.1:1234/api/v1/models`. Each probe allows 750 ms, 32 KiB of
response headers and a 1 MiB body. It ignores proxies, refuses redirects and
sends no credentials. Setup, the interactive runtime and ACP model listings
can probe when enabled. Headless runs probe only when using LM Studio.
`packetcode doctor --check providers` inspects configuration offline.

PacketCode checks the loaded instance again before sending chat to
`/v1/chat/completions`. It uses the loaded context length. Only an explicit
`capabilities.trained_for_tool_use = true` enables tools. This flag reports
training. Actual [tool call](https://lmstudio.ai/docs/developer/openai-compat/tools)
reliability depends on the model and its template.
The probe never sends a test prompt or requests a model load. A separate
unload can still race with the subsequent chat request.

Enable this only if you trust the process listening on that port. Once you
select LM Studio, it receives the model request, including chat and tool
context. Discovery treats local inference as zero API cost. For another
host, port or authentication requirement, configure a [custom endpoint](#custom-openai-compatible-providers).
An existing `lmstudio` gateway takes precedence. Use only `default_model`
under `[providers.lmstudio]` for a discovered instance.

## Model metadata and pricing

OpenAI, Anthropic, Gemini, Grok, Mistral, MiniMax and DeepSeek use exact
provider and model IDs to look up metadata. The binary includes a trimmed
[models.dev catalog](https://models.dev/) dated 2026-12-16. It contains
116 text-output entries. It never adds a model to your account, changes
endpoints or grants tool or image access. Provider discovery still determines
availability. A reported provider limit caps any configured context window.

`/cost catalog` and `packetcode doctor --check providers` inspect local data.
Only `/cost refresh` sends a public GET to
[models.dev/api.json](https://models.dev/api.json). It sends no provider
key, configured model list, prompt or workspace data. Requests time out
after 15 seconds. Redirects, invalid catalogs and responses over 16 MiB
leave the previous metadata in place. Reopen `/model` to see changes.
Restarting discards the refresh.

For each new receipt, PacketCode checks [configured flat rates](configuration.md#native-model-overrides)
first, then refreshed data, the embedded snapshot and finally adapter rates.
Other providers keep their own catalogs. Custom endpoints keep their own
prices even when their slug matches a native provider.

`/cost receipts` shows the source and USD per million tokens used for each
estimate. Cache reads and writes come out of the input total. Reasoning is
part of output. The whole request uses the tier selected by total input
including cached tokens. Individual requests in a tool loop can use different
tiers. When the catalog lacks cache rates, PacketCode uses the adapter's
cache multipliers or a fallback estimate of 10% for reads and 100% for writes.

- For [MiniMax M3 standard pricing](https://platform.minimax.io/docs/pricing/overview),
  the December 16 snapshot uses $0.30 input, $1.20 output and $0.06 for
  [cached reads](https://platform.minimax.io/docs/api-reference/text-prompt-caching.md)
  through 512,000 input tokens. Above that boundary the rates are $0.60,
  $2.40 and $0.12 respectively. Priority pricing can differ.
- [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing)
  depends on the applicable tariff. PacketCode uses an off-peak estimate.
  [Cache hit and miss counts](https://api-docs.deepseek.com/guides/kv_cache)
  alone cannot establish the billed amount.
- A missing rate leaves the subtotal labeled `unpriced`. Codex subscription
  and Sugar billing are handled outside this estimate. The Ollama adapter
  assumes zero local API cost. Verify invoices separately for hosted
  endpoints, discounts, promotions and service tiers.

## Image input

The interactive [screenshot commands](manual.md#share-a-screenshot) require
both verified model support and an adapter that can transmit images. A
compatible base URL or a model name containing “vision” is insufficient.

| Provider | How PacketCode checks support |
| --- | --- |
| Codex | The account's `models_cache.json` must list `image` in `input_modalities`. The offline fallback alone cannot authorize images. |
| OpenAI | Selected exact model IDs with documented [image inputs](https://developers.openai.com/api/docs/guides/images-vision) on the Chat Completions or Responses transport. |
| Anthropic | The model catalog's image capability, with known [Claude vision](https://platform.claude.com/docs/en/build-with-claude/vision) IDs when the capability is absent. |
| Gemini | Selected exact IDs that accept [inline images](https://ai.google.dev/gemini-api/docs/image-understanding). |

Unsupported models refuse staging. The app checks the destination again
before generation and follow-ups. Token counting uses the same image
blocks when supported. The local estimate uses pixel dimensions and
framing. Provider usage receipts determine billed tokens. Staging strips
file metadata and re-encodes JPEGs, which can change quality or orientation.
Images are excluded from session JSON, forks and Conduit shadow requests.

### Optional search credential

`PACKETCODE_BRAVE_SEARCH_API_KEY` enables the foreground `web_search` tool.
It follows the existing environment and [dotenv lookup](#env-files) order.
The key is independent of model providers. Install it only where queries
are allowed to leave the machine. See [how to search](manual.md#search-the-web).

## Generation reliability

PacketCode checks the complete tool batch before proposing any call. A
partial stream or a provider error can still incur charges. PacketCode
records valid terminal usage even when the provider truncates the reply.
It marks missing usage as unconfirmed. Budgeted jobs and workflows stop
before another generation if a receipt is missing.

The shared generation transport retries a failed dial or an explicit
rate-limit or overload rejection within `provider_max_retries`. A dropped
connection after sending, a gateway timeout or a server error can mean
the provider already processed the request. Check provider activity before
retrying manually. The client does not follow generation redirects.

## Anthropic output limits

The native Anthropic provider uses advertised model limits when available,
then the local catalog. The output fallback for an unknown model is 8,192
tokens. PacketCode also caps output at the estimated space remaining after
the input, including system text, tools and history. The estimate can differ
from the provider's token count. A truncated reply fails without running
partial calls, and the error reports the requested ceiling.

For a smaller per-request ceiling, set a positive integer in the user config.
Omit the setting or use zero for the model default.

```toml
[providers.anthropic]
max_tokens = 32000
```

## Native input token counts

Set `native_token_count = true` under `[behavior]` in your user config to
let the interactive terminal check the next request before automatic
compaction. The default is `false`. Enabling it sends an additional copy
of the pending input to the active provider, including system instructions,
model-facing history, expanded file mentions and tool definitions.

| Active route | Count request | Result |
| --- | --- | --- |
| [Anthropic Messages](https://platform.claude.com/docs/en/build-with-claude/token-counting) | `POST /v1/messages/count_tokens` | `input_tokens` |
| [Gemini](https://aistudio.google.com/api-reference/tokens/count-tokens) | `POST /v1beta/models/{model}:countTokens` with `generateContentRequest` | `totalTokens` |
| [OpenAI Responses](https://developers.openai.com/api/reference/resources/responses/subresources/input_tokens/methods/count) with an API key | `POST /v1/responses/input_tokens` | `input_tokens` |

OpenAI Chat Completions, Codex subscriptions, custom endpoints and other
providers keep the local estimate. Switching models also switches the check.
The count is advisory and may differ from generation usage. PacketCode
does not record it as a completion, charge it to a job budget or update the
cost tally. See [context accounting](testing.md#context-token-accounting)
for the offline checks.

## SubQ Savant

In PacketCode v0.8.0 or later, set `PACKETCODE_SUBQ_API_KEY` in the
environment or your private PacketCode `.env` file. You can also use
`/provider add subq` to validate and save a key. The built-in provider uses
`https://api.subq.ai/v1`. No SubQ credentials are required for other providers.

```sh
packetcode --provider subq
packetcode run --provider subq --model subq-savant-1.5 "Describe this project"
```

The first command selects SubQ for that launch. In the TUI, `/provider subq`
switches and saves the selection. Use `/model` for the discovered catalog or
`/model subq-savant-latest` for the moving alias. Snap is a Decisions model
and cannot run an agent.

Starting with v0.10.0 the built-in SubQ default and offline fallback are
`subq-savant-1.5`. Earlier versions default to `subq-savant-1.4`.
[Availability depends on your key](https://docs.subq.ai/using-the-api/models/).
If your key lacks 1.5 access, choose `/model subq-savant-1.4` or pass
`--model subq-savant-1.4`. Existing pins and saved chats keep their chosen ID
even if discovery is unavailable. When discovery succeeds the picker lists
only supported models returned for the key. A fallback label means discovery
returned an empty catalog or was unavailable. Press `Ctrl+R` in the picker
to refresh. A rejected key still raises an error.

Use `/effort low`, `/effort high` or `/effort max`. Reset with
`/effort default` to use high. Reasoning is always enabled. A change applies
to the next foreground request. Background jobs keep the provider, model
and effort they had when queued, including on tool follow-ups.

The four-million-token window includes input, reasoning and answer.
PacketCode estimates the next serialized request locally, including schemas
and projected tool results. It leaves the output cap unset. The TUI can
summarize older messages at the configured threshold (80% by default).
The same fit check applies to summaries and every tool continuation. If
the estimate exceeds the window, reduce the input or compact older history.
Inspect completed tool results before repeating a task. Long prompts can
take longer than 60 seconds to start. If the service is healthy but quiet,
adjust `[behavior].provider_stall_timeout` in seconds. That setting applies
to every provider. Use `packetcode doctor` to check local configuration
and credential origin. A cached model list does not prove API access.

PacketCode sends the conversation and tool results to this hosted service
and derives an opaque cache key per session. Costs use standard rates
with discounted cached input. Promotions and account terms may differ.
An interrupted request may still incur costs. When delivery or usage is
uncertain, check provider activity before retrying. PacketCode flags
unconfirmed requests in the session, CLI and job summary. A token budget
blocks further generation with unresolved usage. Valid receipts count
even when a summary reaches its length limit or a tool batch fails validation.
Review [SubQ retention](https://docs.subq.ai/using-the-api/data-retention/)
before sending sensitive data. See the [integration notes](research/subq-provider.md)
for sources, limitations and offline test coverage.

An existing `[providers.subq]` with `type = "openai_compatible"` (or
`"openai-compatible"`) keeps its custom URL, headers, models and key policy.
To use both, assign your custom endpoint a separate slug and credential
variable before adding the hosted key.

## Codex Subscription

The `codex` provider lets you drive packetcode with a **ChatGPT plan that
includes Codex** instead of a per-token API key. It
does not implement its own login — it reuses the OAuth credentials the official
[Codex CLI](https://github.com/openai/codex) writes when you sign in.

**Setup**

1. Install the Codex CLI and run `codex login`, choosing **Sign in with
   ChatGPT** (not the API-key option). This writes OAuth tokens to
   `~/.codex/auth.json`.
2. In packetcode, switch with `/provider codex`, or launch with
   `packetcode --provider codex`.

That's it — there is no key to paste. The provider row shows `ChatGPT login`
in the picker, and `packetcode doctor` reports the credential source as the
`auth.json` path.

**How it works**

- packetcode reads the access token, refresh token, and account id from
  `~/.codex/auth.json` on every request, so it stays in sync with the Codex CLI.
- When the access token expires, packetcode exchanges the refresh token for a
  new one against the OpenAI OAuth endpoint and writes the result back to
  `auth.json` (preserving the file's other fields).
- Requests go to the ChatGPT backend's **Responses API**, not the standard
  `/chat/completions` endpoint.
- The model list is read from the Codex CLI's `models_cache.json` (next to
  `auth.json`), so packetcode's model picker stays in sync with whatever your
  account can use — e.g. `gpt-6.3-astra` (default), `gpt-6.2-sol`,
  `gpt-6.1-terra`. Each model is sent its Codex-default reasoning effort. If
  the cache is missing, a built-in fallback list is used.
- Models the backend hides ahead of retirement (such as `gpt-5.6-sol`, which
  retires on 2026-12-23) leave the picker but keep working if you already use
  them. Both `/model <id>` and `/spawn --provider codex --model <id>` accept
  IDs that Codex still recognizes. Background jobs show retirement and
  reasoning effort warnings for their own model, even when the foreground
  uses another provider.
- `/effort` shows the active model's advertised reasoning levels;
  `/effort high` (or `max`/`ultra` when offered) changes and persists the
  level, while `/effort default` returns to the model's catalog default.
- `/reasoning concise` and `/reasoning detailed` display explicit Responses
  summary events when supplied. Off is the default. This is a local display
  choice and leaves the reasoning request and context replay unchanged.
  Raw reasoning deltas never substitute for a missing summary.
- PacketCode labels Codex receipts `subscription` and leaves the token cost
  unpriced. Your ChatGPT plan's usage limits still apply.

**Notes and limits**

- Requires the Codex CLI login; if `auth.json` is missing or holds only an
  `OPENAI_API_KEY` (API-key mode), packetcode explains what to do. For per-token
  API billing, use the `openai` provider instead.
- Non-standard `CODEX_HOME` layouts are honored (the same env var the Codex CLI
  uses). You can also point at a specific file with `host` under
  `[providers.codex]` in `~/.packetcode/config.toml`.
- Codex reasoning visibility is model-dependent. Models that emit a summary are
  rendered live; models that return only opaque encrypted reasoning remain
  display-silent. packetcode never attempts to expose raw chain-of-thought.

## Subscription and CLI Logins

Only the `codex` provider currently has a supported keyless subscription path,
through the official Codex CLI OAuth store.

The built-in `anthropic`, `gemini`, and `grok` providers use their documented
developer APIs and require API credentials. packetcode does not copy consumer
Claude, Gemini CLI, or Grok website/app subscription credentials. A consumer
CLI becoming unavailable does not remove the corresponding developer API
provider; configure an API key or choose another provider.

## Configure Keys

### Sugar

Sugar is a built-in provider. Connect it with member-approved device sign-in:

```text
packetcode sugar login
```

The first sign-in on a machine asks which Sugar service to use, offering the
hosted deployment as the default, then remembers the answer; `--server
https://your-sugar-service.example` answers it up front. The key is named after
the machine's hostname unless `--name your-name` overrides it.

Packetcode requests a short-lived device code, opens Sugar's approval page, and polls only at the interval Sugar returns. After the signed-in member confirms the code and device name, Sugar atomically issues a revocable API key owned by that member. Packetcode validates the key, saves the service URL, and pulls the current model catalog from Sugar's authenticated `/models` endpoint. The default model is `sugar/conduit`, which lets Conduit pick the stable model for each task. Use `--no-browser` to open the printed HTTPS URL yourself.

Open `/model` at any time to pin a live direct lane such as `sugar/kimi`, `sugar/glm`, `sugar/deepseek`, or `sugar/minimax`. The list comes from Sugar on startup, so newly supplied models appear without a Packetcode release.

For a key that was issued elsewhere, set `PACKETCODE_SUGAR_API_KEY`. Override the saved service URL for one machine with `PACKETCODE_SUGAR_BASE_URL`.

```toml
[default]
provider = "sugar"
model = "sugar/conduit"

[providers.sugar]
api_key = "sgr_..."
base_url = "https://your-sugar-service.up.railway.app/api/v1"
default_model = "sugar/conduit"
```

Sugar meters upstream Runpod usage. PacketCode labels those receipts `service` and leaves the local estimate unpriced.

## Configure Other Provider Keys

First run configures one provider. To add or update another provider later:

1. Open the provider picker with `Ctrl+P` or `/provider`.
2. Focus the provider row.
3. Press `Ctrl+A`.
4. Paste the API key.

The key is validated, saved to `~/.packetcode/config.toml`, and the picker reopens with the row marked `key present`.

`/provider add` opens that same picker. `/provider add <slug>` opens the same key prompt directly for a provider slug.

You can also set keys with environment variables:

```text
PACKETCODE_OPENAI_API_KEY
PACKETCODE_SUGAR_API_KEY
PACKETCODE_ANTHROPIC_API_KEY
PACKETCODE_GEMINI_API_KEY
PACKETCODE_MINIMAX_API_KEY
PACKETCODE_DEEPSEEK_API_KEY
PACKETCODE_SUBQ_API_KEY
PACKETCODE_GROK_API_KEY
PACKETCODE_MISTRAL_API_KEY
PACKETCODE_OPENROUTER_API_KEY
PACKETCODE_MY_PROVIDER_API_KEY
```

Custom provider slugs are normalized to `PACKETCODE_<SLUG>_API_KEY`, with
non-alphanumeric characters converted to `_`; set `api_key_env` in that
provider's config block to use a different variable name.

## `.env` files

The same variable names can go in a `.env` file, which is usually the easiest
option: it survives across shells and reboots without going in `config.toml`,
and it is the file you already gitignore.

Two are read, both optional:

| File | Applies to |
| --- | --- |
| `~/.packetcode/.env` | every project |
| `<project>/.env` | that project only |

```dotenv
# ~/.packetcode/.env
PACKETCODE_OPENAI_API_KEY=sk-...
PACKETCODE_ANTHROPIC_API_KEY=sk-ant-...

# Quotes are optional and stripped as a matched pair.
PACKETCODE_GROK_API_KEY="xai-..."

# `export ` is accepted, so a file you also source in a shell works as-is.
export PACKETCODE_MISTRAL_API_KEY=...
```

Blank lines and `#` comments are ignored. A trailing `# comment` after an
unquoted value is stripped, so quote any value that genuinely contains ` #`.
Escape sequences are **not** interpreted — an API key is an opaque token, and
turning a backslash in one into something else would corrupt it.

### Precedence

Strongest first:

1. A real environment variable in the shell you launched from
2. `<project>/.env`
3. `~/.packetcode/.env`
4. `api_key` in `~/.packetcode/config.toml`

A real environment variable wins because it is the one you set deliberately for
this run; a stale `.env` silently overriding an exported key is the failure mode
that makes dotenv loading frustrating. A project `.env` beats the user one
because that is what a project file is for.

`/provider` shows which of these answered — a row reads `key from .env`,
`key from PACKETCODE_OPENAI_API_KEY`, or `key present` for `config.toml`.
`packetcode doctor` reports the same as `dotenv:<path>`, `env:<NAME>`, or
`config:<path>`. Neither ever prints the key.

### What `.env` does not do

Values are **not** exported into the environment of anything packetcode runs.
Hooks, MCP servers, and every shell command the model executes see the
environment packetcode was launched with, unchanged. A file that exists to hold
API keys is the last thing an arbitrary subprocess should inherit, so `.env` is
consulted where keys are resolved and nowhere else. If you want a variable
visible to a subprocess, export it in your shell — that is what the first
precedence tier is for.

A `.env` that cannot be read is reported on stderr at startup rather than
ignored: a key you put in a file and that did nothing is worth one line.

Add `.env` to your `.gitignore`. packetcode never writes one; `Ctrl+A` in the
provider picker writes to `config.toml`. If an environment variable or `.env`
already supplies the key, the saved key is a fallback. The picker reports
which source remains active. First-run setup can use an inherited key
without copying it into `config.toml`.

## Switch Providers

| Action | Command |
| --- | --- |
| Open provider picker | `Ctrl+P` or `/provider` |
| Add/update provider key | `Ctrl+P` then `Ctrl+A`, `/provider add`, or `/provider add <slug>` |
| Switch directly | `/provider <slug>` |
| Open model picker | `/model`; `Alt+M` when Alt is reported distinctly |
| Switch model directly | `/model <id>` |

The picker uses the saved model for the selected provider. If there is no
saved model, it uses the first available catalog entry. A successful switch
updates the current session and the default for the next launch. Changing
the model or `/effort` leaves unrelated command-line overrides temporary.

The model picker shows cached entries while refreshing. Type an exact ID
to highlight it, use `Ctrl+P` or `Ctrl+N` to move, and press `Enter` to
switch. `Ctrl+R` refreshes the list. A direct switch that needs discovery
can be cancelled with `Esc`. Check `/queue` before resuming paused prompts.

### Per-chat model options

Highlight a model in `/model` and press `Ctrl+O`. Select a setting with
`Enter` or return with `Esc`. The setting is scoped to this chat, provider
and model for the running process. It applies to foreground generations
and tool follow-ups without changing the provider default or queued jobs.
Choose **inherit** to clear an override.

| Adapter | Available settings |
| --- | --- |
| Codex | Reasoning levels advertised for that model. |
| SubQ | Reasoning level and `max_tokens` presets starting at 16,384. Reasoning and visible output share the reservation. |
| Anthropic | `max_tokens` within the model limit and configured ceiling. |
| Ollama | `num_predict` when a context limit is known. Automatic context sizing makes room for the requested reply up to the model limit. |

`/effort` shows the effective level. Setting it explicitly replaces the
current chat's reasoning override for that model and saves the provider
preference. A catalog capability flag alone does not authorize sending
extra parameters. For example, Sugar's account output cap remains informational.

At startup, Codex can use the first visible entry in its local catalog.
Interactive Ollama sessions can discover installed models when no model
is configured. For headless Ollama runs, pass `--model` or set
`[providers.ollama].default_model`.

### Managing Ollama models

`/ollama pull <model>` follows the [streamed pull](https://docs.ollama.com/api/pull)
one layer at a time. PacketCode allows one pull at a time, with a 30-minute
timeout. Use `/ollama cancel` to close the request. Other clients can
share a download. A broken stream leaves the installation unconfirmed.
Check `/ollama models` on the configured host.

`/ollama remove <model>` previews an installed tag. Check the host, name,
size and digest before repeating it with `--yes` in the same chat within
five minutes. PacketCode rechecks the tag, active model and running jobs
before [deleting the model](https://docs.ollama.com/api/delete). The
daemon deletes by name, so avoid concurrent changes from other clients.
Removing a tag affects the whole host and leaves saved defaults untouched.

## Config Example

```toml
[default]
provider = "sugar"
model = "sugar/conduit"

[providers.sugar]
api_key = "sgr_..."
base_url = "https://your-sugar-service.up.railway.app/api/v1"
default_model = "sugar/conduit"

[providers.openai]
api_key = "sk-..."
default_model = "gpt-5.6-sol"

[providers.anthropic]
api_key = "sk-ant-..."
default_model = "claude-opus-4-8"

[providers.gemini]
api_key = "AI..."
default_model = "gemini-2.5-pro"

[providers.minimax]
api_key = "sk-..."
default_model = "MiniMax-M3"

[providers.deepseek]
api_key = "sk-..."
default_model = "deepseek-chat"

[providers.subq]
default_model = "subq-savant-1.5"
reasoning_effort = "high"

[providers.grok]
api_key = "xai-..."
default_model = "grok-4.5"

[providers.mistral]
api_key = "..."
default_model = "mistral-large-latest"

[providers.ollama]
host = "http://localhost:11434"
default_model = "qwen2.5-coder:14b"
# Optional tuning — all default to packetcode's smart values, so a stock
# local install needs none of these:
# num_ctx = 65536        # fixed context window; omit to auto-size per request (capped to the model's max)
# keep_alive = "30m"     # how long the model stays loaded; "-1" pins it, "0" unloads immediately
# temperature = 0.2      # omit to use the model's own default
```

A stock local Ollama needs zero configuration — packetcode auto-sizes the context window to each prompt (capped to the model's real maximum, read from `/api/show`), keeps the model loaded for 30 minutes to avoid reload latency, and detects per-model tool support automatically. The tuning keys above are only for overriding those defaults.

The context meter, model catalog, and automatic compaction use the configured
`num_ctx`, capped to the model's supported maximum. With automatic sizing, they
use the largest window PacketCode can grow to (up to 131,072 tokens), rather
than each request's smaller allocation or the model's larger advertised limit.
For example, `num_ctx = 65536` on a 262,144-token model reports a 65,536-token
window and uses that window when deciding when to compact.

`host` is only used for Ollama. If omitted, packetcode defaults to `http://localhost:11434`. A bare host like `ollama.internal` is normalized to `http://ollama.internal:11434`. You can also set `PACKETCODE_OLLAMA_HOST` to override the saved host for one machine.

## Custom OpenAI-Compatible Providers

Any service that implements OpenAI-compatible `/models` and
`/chat/completions` endpoints can be added as a provider:

```toml
[providers.localai]
type = "openai_compatible"
display_name = "LocalAI"
base_url = "http://localhost:8080/v1"
default_model = "coder-large"
api_key_required = false

[[providers.localai.models]]
id = "coder-large"
context_window = 32768
supports_tools = true
```

For hosted gateways, keep `api_key_required` omitted or set it to `true` and
store the key in config or an env var:

```toml
[providers.acme]
type = "openai_compatible"
display_name = "Acme Gateway"
base_url = "https://llm.acme.example/v1"
api_key_env = "ACME_LLM_TOKEN"
default_model = "acme-coder"
headers = { "X-Workspace" = "packetcode" }
```

Static `models` entries are used as a fallback when `/models` is unavailable
or incomplete. Unknown custom model rates leave receipts unpriced. Context
defaults to 128k tokens unless configured.
