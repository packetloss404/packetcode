# Configuration

packetcode reads `~/.packetcode/config.toml`. The file is written atomically with user-only permissions.

Set `PACKETCODE_HOME` to an absolute directory to relocate the complete
PacketCode data home, including configuration, sessions, background-job state,
worktrees, commands, themes, logs, and cost tallies. It is a PacketCode-specific
data override and does not replace the process `HOME`.

```powershell
$env:PACKETCODE_HOME = "D:\PacketCodeData"
packetcode doctor --json
```

`doctor` reports both `effective_home` and `home_source`, so launchers can verify
that the requested isolation is actually active.

## Full Example

```toml
[default]
provider = "codex"
model = "gpt-6.3-astra"

[providers.codex]
default_model = "gpt-6.3-astra"
reasoning_effort = "high" # optional; low, medium, high, xhigh, max, or ultra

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

# Optional. Set PACKETCODE_SUBQ_API_KEY separately.
[providers.subq]
default_model = "subq-savant-1.5" # v0.10.0 default. Use "subq-savant-1.4" if your key lacks 1.5 access.
reasoning_effort = "high" # low, high or max

[providers.grok]
api_key = "xai-..."
default_model = "grok-4.5"

[providers.mistral]
api_key = "..."
default_model = "mistral-large-latest"

[providers.ollama]
host = "http://localhost:11434"
default_model = "qwen2.5-coder:14b"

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

[behavior]
trust_mode = false
auto_compact_threshold = 80
native_token_count = false
auto_lsp = false
post_edit_diagnostics_disabled = false
monthly_budget_usd = 0.0
budget_warning_percent = 80
max_input_rows = 10
background_max_concurrent = 4
background_max_depth = 2
background_max_total = 32
background_default_provider = ""
background_default_model = ""
background_token_budget = 0
workflow_token_budget = 0
provider_max_retries = 3
provider_stall_timeout = 60
backup_retention_days = 14
backup_prune_disabled = false
backup_max_bytes = 134217728

[packet_computers]
enabled = true # set false to disable registry loading, SSH, and remote placement

[acp]
enabled = true # set false to reject the optional local stdio ACP server

[sugar]
# enabled = true                     # absent = auto; false = hard off
cache_mode = "auto"                 # auto or off
cache_retention = "provider_default" # provider_default, 5m, 30m, or 1h
privacy = "standard"                # standard or zdr_required

[conduit]
shadow_enabled = false # explicit opt-in; never changes the live model
timeout_ms = 1500
capsule_max_bytes = 8192

[sandbox]
profile = "off" # optional local Linux shell isolation

[permissions]
profile = "review"

[permissions.profiles.review]
default = "ask"
read_file = "allow"
search_codebase = "allow"
list_directory = "allow"
list_symbols = "allow"
find_definition = "allow"
find_references = "allow"
get_diagnostics = "allow"
write_file = "ask"
patch_file = "ask"
execute_command = "ask"
spawn_agent = "ask"
mcp = "ask"

[[permissions.rules]]
tool = "execute_command"
action = "deny"
command_prefix = ["rm", "-rf"]
reason = "refuse broad recursive deletes"

[statusline]
command = ""
timeout_sec = 2

[mcp.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"]
enabled = true
timeout_sec = 10
```

## Sections

`[default]` selects the provider/model used at startup.

`[providers.<slug>]` stores API keys, saved default models, the Ollama host, and custom OpenAI-compatible endpoint settings. `codex` reuses the Codex CLI OAuth store and `ollama` is keyless; hosted API providers require their own API key. `PACKETCODE_OLLAMA_HOST` overrides `[providers.ollama].host` at runtime. Custom providers use `type = "openai_compatible"`, `base_url`, optional `api_key_env`, optional `api_key_required = false` for keyless local endpoints, optional `headers`, and optional `[[providers.<slug>.models]]` fallback metadata.

`[behavior]` controls trust mode, input height, automatic compaction, provider resilience, and background/workflow limits. Context occupancy includes the system prompt, transcript, tool schemas, and pending input estimate; compaction runs automatically before an over-threshold turn when enough history exists.

`[packet_computers]` gates the optional computer registry and all remote
placement. It defaults to enabled for compatibility. Set `enabled = false` or
`PACKETCODE_PACKET_COMPUTERS_ENABLED=false` for standalone local PacketCode.
When disabled, normal local sessions, jobs, and workflows still work, while
`--computer`, `/computers`, and `--computer` placement on `/spawn` or
`/workflows` fail closed. PacketCode does not load or create the computer
registry, start SSH, or perform remote-computer network work in this mode.

`[acp]` gates the optional Agent Client Protocol stdio server. It defaults to
enabled for compatibility but starts only for an explicit `packetcode acp`
invocation; ordinary PacketCode startup never initializes it. Set
`enabled = false` or `PACKETCODE_ACP_ENABLED=false` to make that command exit
before protocol, provider, session, or MCP initialization.

`[sugar]` gates the optional built-in Sugar provider and controls its private
cache-affinity envelope. `enabled` is tri-state: when absent, a fresh non-Sugar
install is auto-inactive, while an existing configured/default Sugar provider
stays active for compatibility. `packetcode sugar login` explicitly activates
Sugar unless it has been hard-disabled. Set `enabled = false` or
`PACKETCODE_SUGAR_ENABLED=false` to remove Sugar from
provider registration and block `packetcode sugar login`. Disabled Sugar also
suppresses its cache metadata and forces the subordinate Conduit shadow runtime
off. The client defaults are `auto`, `provider_default`, and `standard`. A Sugar
workspace may enforce stricter retention or privacy server-side; Packetcode's
settings cannot weaken that policy. Environment variables override TOML:

- `PACKETCODE_SUGAR_ENABLED`
- `PACKETCODE_SUGAR_CACHE_MODE`
- `PACKETCODE_SUGAR_CACHE_RETENTION`
- `PACKETCODE_SUGAR_PRIVACY`

The three `*_ENABLED` environment overrides affect only the current process;
an unrelated configuration save does not copy them into `config.toml`.

`[conduit]` controls the optional Conduit shadow governor. It is off by
default. `PACKETCODE_CONDUIT_SHADOW=true|false` overrides only
`shadow_enabled`; timeout and capsule limits remain explicit TOML settings.
It cannot override a disabled `[sugar]` parent gate.
When enabled, Packetcode starts one shadow run only for an active Sugar
`sugar/conduit` turn, reports ordered coarse outcomes, and records Continue
recommendations as local telemetry. Recommendations never switch the live
provider/model or alter a chat request. Missing or unavailable shadow endpoints
make the hooks inert while normal chat continues.

The specialist capsule is stored only in the local session JSON and capped by
`capsule_max_bytes` (2,048–65,536). It contains a redacted task summary,
constraints, normalized relative paths and bounded patch/gate evidence for a
future explicit local handoff. It never enters Conduit runtime event JSON and
contains no full transcript, tool arguments, absolute paths, or environment.

Feature gates do not delete existing configuration, credentials, computer
registries, sessions, or other state. Re-enabling restores access. PacketCode
has no runtime dependency on PacketADE or Syndicate; it operates independently
with every optional integration disabled.

Advanced custom-provider compatibility: explicitly disabling built-in Sugar
also frees the `sugar` slug for a `[providers.sugar] type =
"openai_compatible"` endpoint. That custom endpoint follows its own
`api_key_required` setting and never enables Sugar cache or Conduit behavior.

Background-agent settings affect both `/spawn` and the `spawn_agent` tool:

- `background_max_concurrent` limits how many jobs can run at once; extra jobs stay queued.
- `background_max_depth` limits nested `spawn_agent` calls.
- `background_max_total` caps jobs created during one packetcode run.
- `background_default_provider` and `background_default_model` override the foreground provider/model for jobs when set; empty values inherit the active provider/model.
- `background_token_budget` stops each background job at a completed provider/tool boundary after its cumulative input+output usage reaches the limit; `0` disables it.
- `workflow_token_budget` stops a workflow from starting later steps after completed child usage reaches the aggregate boundary; an already-running parallel fan-out may finish above it. `0` disables it.

Provider resilience settings:

- `provider_max_retries` — how many times to retry a failed provider request (default 3).
- `provider_stall_timeout` — abort a provider stream that goes silent for this many seconds (default 60).

Undo backup retention:

- `auto_lsp` enables automatic local post-edit type checks only where
  `lsp_diagnostics` is already allowed. It defaults to false. Setting
  `post_edit_diagnostics_disabled` to true disables both the fast Go
  post-edit check and automatic language-server runs. Explicit diagnostics
  remain available. See [language servers](code-intelligence.md).
- `native_token_count` enables a separate preflight count on supported routes when history can be compacted. The default uses local estimates.
- `monthly_budget_usd` sets the local monthly budget. Zero disables alerts. `budget_warning_percent` sets the first threshold (default 80), and the app also warns at 100%. See [cost tracking](manual.md#cost).
- `backup_retention_days` controls how long inactive sessions' backups stay
  under `~/.packetcode/backups/`. The default is 14 days. Startup removes
  stale trees and always skips the starting session, even on resume.
  Negative values use the default and produce a doctor warning.
- `backup_prune_disabled` turns off startup age pruning. Deleting a
  session still removes that session's backups.
- `backup_max_bytes` sets the native undo budget per local session, including
  each background agent's own session. The default is 128 MiB. Zero uses
  that default. A negative value also produces a doctor warning. Existing
  `.bak` files from earlier runs still count even though the live undo
  stack resets on restart. If a write or patch would exceed the budget,
  PacketCode leaves the target and existing history intact. Undo recent
  edits if appropriate, start a new session or increase the cap. Creating
  a new file takes no snapshot bytes. This limit remains in force when age
  pruning is disabled. Git shell checkpoints have separate limits.

Write-capable background agents create git worktrees under `~/.packetcode/worktrees/<repo-key>/<job-id>` using branch `packetcode-job-<job-id>` and the current `HEAD` commit as the base. This state directory is internal; there is no config key for it yet. Read-only jobs do not create worktrees.

Background job snapshots under `~/.packetcode/jobs/` also persist compact artifact metadata. Artifact previews are bounded and intended for manifests, not raw log or diff storage.

`[permissions]` controls tool-call policy. `profile` can name a built-in profile (`balanced`/`ask`, `accept_edits`, `auto`, `read_only`, or `bypass`) or a custom `[permissions.profiles.<name>]` table.

Without permission settings the local TUI starts in Auto. Headless `run`,
ACP and SSH sessions start in Ask. A saved profile applies across clients.
Earlier configs with `profile = "balanced"` keep Manual mode. To choose
Auto for one local launch use `packetcode --permission-mode auto`. To
review edits and commands every time, save the following in `config.toml`.

```toml
[permissions]
profile = "ask"
```

The interactive `--permission-mode` flag overrides saved trust mode and
the selected profile for that launch. Profile denies and global tool rules
still apply. Use either `--trust` or `--permission-mode` in a single launch.

- `balanced` / `ask` allows read/search/list and prompts for writes, shell commands, background-agent spawns, and MCP tools.
- `accept_edits` auto-approves `write_file` and `patch_file`, but asks for `execute_command`, `spawn_agent`, and MCP tools.
- `auto` auto-approves file edits and shell commands, but still asks for MCP and other explicitly approval-gated tools.
- `read_only` allows read/search/list and denies everything else.
- `bypass` auto-approves ordinary tools subject to permission rules and remote MCP consent.

Shift+Tab cycles Ask → Accept Edits → Auto → Plan in the TUI, including during an active turn. Bypass is entered deliberately with `/trust on` or `--trust` and is not in the forward cycle.

Custom profile values are `ask`, `allow`, and `deny`. Use `default` as the fallback, exact tool names for native tools, and `mcp = "ask"` for all MCP aliases.

`[permissions.tools]` is still accepted as a backward-compatible inline rule table, but new config should prefer named profiles plus `[[permissions.rules]]`.

`[[permissions.rules]]` adds ordered policy rules. Explicit matching denies
take precedence. Among other matches, later rules win. The `read_only`
profile blocks mutations even when an allow or ask rule matches.

For `execute_command`, `command` matches the complete command text. With
`command_prefix`, an `allow` applies only to the literal start of a single
simple command. An `ask` or `deny` checks each recognized command in a
compound request. For example, `action = "ask"` with
`command_prefix = ["git", "status"]` prompts for `echo ready && git status`
even in Auto and Bypass. Scripts and expansions can also trigger review
when a match is uncertain. See [permission rules](security.md#rules).

For a partial text match, use `command_contains` (case-sensitive substring)
or `command_regex` (Go regular expression) on an `execute_command` rule.
These selectors inspect the submitted text, including quoted strings and
compound commands, before the shell expands it. Use one selector per rule.
An empty substring or regular expression is invalid. Partial matches can ask or deny. They cannot grant permission.
A matching deny still wins over a later allow.

```toml
[[permissions.rules]]
tool = "execute_command"
command_contains = "--force"
action = "ask"

[[permissions.rules]]
tool = "execute_command"
command_regex = '(?i)git\s+push\b'
action = "deny"
```

Tool names and tool hook matchers support `*` for zero or more characters
anywhere in an ordinary tool name. Use `mcp:*` for all MCP tools or
`mcp:<alias>` for one exact MCP alias.

`[statusline]` configures an optional shell command that replaces the native statusline, which is enabled by default even when `command` is empty. See [Hooks and statusline](hooks-and-statusline.md).

Use `[mcp.<name>]` with `command` for stdio or the full
[`[mcp.<name>.http]` example](mcp.md#streamable-http) for Streamable HTTP.
Do not mix the two. A URL alone is insufficient. Each HTTP entry sets its
origin and address allowlists, proxy, TLS, credential mode, limits, approval
and recovery policy. Set `enabled = false` in the parent `[mcp.<name>]`
table to disable startup. Check settings offline with
`packetcode doctor --check mcp` and restart PacketCode after changes.

## Local shell sandbox

To limit local shell commands, set `[sandbox].profile` and restart
PacketCode. The default is `off`. For example, to let commands read the
checkout while keeping their temporary files private, use this setting.

```toml
[sandbox]
profile = "read-only"
```

Choose `workspace-write` to let commands change project files. Both
profiles isolate the network and mount the project at `/workspace`. They
require Linux with unprivileged namespaces, `openat2` and a non-setuid
`/usr/bin/bwrap`. Use bubblewrap 0.11.1 or newer for `read-only` and
0.12.0 or newer for `workspace-write`. An unavailable profile blocks
shell execution. Run `packetcode doctor --check permissions` in the project
root to verify support.

`[permissions].profile = "read_only"` denies mutating tools.
`[sandbox].profile = "read-only"` restricts the filesystem seen by allowed
local shells. Native file tools, hooks, statusline commands and MCP servers
remain outside that boundary. Both shell profiles can read project secrets.
See [local shell sandbox limits](security.md#local-shell-sandbox).

## Local discovery

```toml
[discovery]
lmstudio = true
```

This optional setting enables discovery of loaded text models from the local
LM Studio server at `127.0.0.1:1234`. It defaults to false. Restart after
changing the setting. An explicit custom `lmstudio` provider retains its own
endpoint and key policy. See [LM Studio](providers.md#lm-studio) for model
selection, probe limits and authentication.

## Native model overrides

To limit a supported model's context window or disable tool calling, add a
model entry under its native provider. Use the exact ID from `/model`.

```toml
[[providers.minimax.models]]
id = "MiniMax-M3"
context_window = 250000
supports_tools = false
# Optional example contract rates in USD per million tokens
# input_per_1m = 0.50
# output_per_1m = 1.50
```

Each field is optional except the unique `id`. Omit both prices to keep
the catalog's context tiers. Supplying both positive prices replaces those
tiers with a single flat pair and uses the provider's cache multipliers.
A window of zero keeps the default. A positive value cannot exceed a limit
reported by discovery. Setting `supports_tools = true` cannot enable
unsupported tools. These overrides never add models to the picker or ACP.

See [supported native providers](providers.md#model-metadata-and-pricing).
Run `packetcode doctor --check providers` to find invalid entries. Custom
OpenAI-compatible endpoints still use their own model lists and display names.

## Custom Prompt Commands

Markdown prompt commands live in:

- `~/.packetcode/commands/<name>.md`
- `.packetcode/commands/<name>.md`

Project commands override user commands with the same name. Built-in slash commands cannot be shadowed.

```markdown
---
description: Review the selected code
---
Review this code and call out correctness risks:

$ARGUMENTS
```

## Workflows

Workflow files are separate from `config.toml`:

- User: `~/.packetcode/workflows/<name>.toml`
- Project: `.packetcode/workflows/<name>.toml`

Project definitions override user definitions, which override built-ins. See [Background agents](feature-background-agents.md#workflows) for the current schema.

## Themes

packetcode reads `~/.packetcode/theme.toml` when present. Presets live in `docs/themes/`.

```bash
cp docs/themes/high-contrast.toml ~/.packetcode/theme.toml
```

A missing theme file is ignored. A malformed theme logs one warning and packetcode keeps the built-in theme.
