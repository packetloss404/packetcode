# Hooks And Statusline

Hooks and the custom statusline run shell commands that you configure. On Windows they run through PowerShell; elsewhere they run through `sh -c`. Each command receives JSON on stdin and runs with the project root as its working directory.

## Statusline

```toml
[statusline]
command = "jq -r '\"\\(.provider.display_name) / \\(.model.id) / \\(.context_window.used_percentage)%\"'"
enabled = true
timeout_sec = 2
```

`enabled` is optional and defaults to true when `command` is set. If the command fails, times out, or prints nothing, packetcode falls back to the built-in status bar.

The built-in line looks like `[provider·model] 🟢 12% (12K/272K) | 📂 project | 🌿 branch | ◷ thinking 5s`. Configure `command` only to override it with your own script. Use `/cost` for the combined tally across chats and background jobs.

Statusline stdin:

```json
{
  "session_id": "...",
  "working_dir": "/path/to/project",
  "project": "packetcode",
  "git_branch": "main",
  "provider": { "slug": "openai", "display_name": "OpenAI" },
  "model": { "id": "gpt-5.6-sol" },
  "context_window": { "used": 33000, "max": 272000, "used_percentage": 12 },
  "cost": { "total_cost_usd": 0.42, "has_pricing": true },
  "jobs": { "active": 1 },
  "operation": { "active": true, "label": "thinking", "elapsed_seconds": 12, "queued_inputs": 1 },
  "duration_seconds": 360,
  "version": "v0.0.0"
}
```

Use `/statusline` to show the active output and `/statusline refresh` to force a rerender.

`context_window.used` measures current model-request occupancy and can drop after `/compact`. `cost.total_cost_usd` accumulates usage for the current session, including compaction. `cost.has_pricing` is present when the active model has a positive input or output rate.
When `cost.unpriced` is true, at least one receipt in this chat lacked a rate.
Display the session amount as a partial estimate, even after switching to a priced model.

### Claude Code compatibility

The stdin snapshot is a superset of Claude Code's statusline JSON, so a statusline script written for Claude Code works against packetcode unchanged. Alongside the packetcode-native fields above, packetcode also emits the Claude Code aliases:

- `cwd` — mirror of `working_dir`
- `model.display_name` — falls back to `model.id`
- `context_window.context_window_size` — mirror of `context_window.max`
- `context_window.current_usage.{input_tokens,cache_creation_input_tokens,cache_read_input_tokens}` — aliases for compatibility. packetcode reports current occupancy as `input_tokens` and the two cache fields as zero, so scripts that sum all three receive the same occupancy total.

Point `command` at your existing Claude Code statusline to reuse it verbatim:

```toml
[statusline]
command = "$HOME/.claude/statusline/statusline.sh"
```

packetcode ships a molded variant at `docs/statusline/statusline.sh` that keeps the Claude Code look and adds packetcode-native segments (provider, session cost, live operation). packetcode has no `rate_limits` field, so any Claude Code rate-limit segment is simply omitted.

## Hooks

Unix/macOS shell examples:

```toml
[[hooks.user_prompt_submit]]
command = "cat .packetcode-context 2>/dev/null || true"
timeout_sec = 2

[[hooks.pre_tool_use]]
matcher = "execute_command"
command = "python scripts/guard-command.py"
timeout_sec = 5

[[hooks.post_tool_use]]
matcher = "patch_file"
command = "gofmt -w $(git diff --name-only -- '*.go') 2>/dev/null || true"
timeout_sec = 10
```

PowerShell examples:

```toml
[[hooks.user_prompt_submit]]
command = "if (Test-Path .packetcode-context) { Get-Content .packetcode-context -Raw }"
timeout_sec = 2

[[hooks.post_tool_use]]
matcher = "patch_file"
command = "$files = git diff --name-only -- '*.go'; if ($files) { gofmt -w $files }"
timeout_sec = 10
```

Hook fields:

| Field | Meaning |
| --- | --- |
| `command` | Shell command to run. Required. |
| `matcher` | Tool name or [permission pattern](configuration.md) such as `*_file`, `search_*` or `mcp:*`. Empty or `*` matches all tools. |
| `enabled` | Optional; defaults to true. |
| `timeout_sec` | Optional; defaults to 10 seconds. |

Hook behavior:

- `user_prompt_submit` runs before the prompt is sent. Successful stdout is injected as extra context.
- `pre_tool_use` runs after permission checks and before approval or execution.
  If an approver changes the arguments, Packetcode checks permissions again
  and runs the matching hooks on the edited arguments. Both hook invocations
  use the same `tool_call_id`. Unchanged arguments run through the hooks
  once. A permission denial or a non-zero hook exit stops the tool and
  skips `post_tool_use`.
- `post_tool_use` runs after a tool returns. Successful stdout is appended to the tool result. Failures are reported in the appended hook output.

Prompt hook stdin:

```json
{
  "event": "UserPromptSubmit",
  "session_id": "...",
  "working_dir": "/path/to/project",
  "prompt": "user text"
}
```

Tool hook stdin:

```json
{
  "event": "PreToolUse",
  "session_id": "...",
  "working_dir": "/path/to/project",
  "tool_name": "execute_command",
  "tool_call_id": "...",
  "arguments": { "command": "go test ./..." }
}
```

`PostToolUse` payloads also include `result`:

```json
{
  "content": "tool output",
  "is_error": false,
  "metadata": {}
}
```

Stdout and stderr are capped at 64 KB per hook or statusline command.
PacketCode v0.9.0 and later mask known credentials on both output channels.
Hook errors show the hook's one-based position in its event list. Inspect the
matching configuration entry locally. Commands still run with your account's
access. See [output redaction](security.md#output-redaction) for limitations.
