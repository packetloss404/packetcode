# Slash Commands

Slash commands are parsed and handled locally before a prompt reaches the model. Type `/` for completion or `/help` for the runtime-generated key/command reference.

## Providers and Models

| Command | Action |
| --- | --- |
| `/provider` / `/providers` | Open provider picker. |
| `/provider <slug>` | Switch provider. |
| `/provider add [slug]` | Open provider picker/key entry. |
| `/model` / `/models` | Open model picker. Use Ctrl+O on a model for per-chat options. |
| `/model [--session] [id]` | Change the model for this chat or save a default. |
| `/reasoning [off\|concise\|detailed]` | Choose summary detail where supported. |
| `/verbose [on\|off]` | Show detailed tool output and legacy traces. |
| `/effort [level]` | Show or set a model's reasoning effort; `default` resets it. |

## Sessions and Foreground Work

| Command | Action |
| --- | --- |
| `/btw <question>` or `/btw --cancel` | Ask or cancel a separate tool-free question. |
| `/fork [--worktree] [id]` | Copy a conversation, optionally in a new local checkout. |
| `/goal [--turns N] [--tokens N] <objective> [--done-when <criteria>]` | Start a bounded task. Use `/goal status` and `/goal stop`. |
| `/shell [list\|status <id>\|output <id> [offset]\|stop <id> --yes]` | Inspect or stop a local shell job. |
| `/worktree [list\|apply\|merge\|cleanup] [id] [--yes]` | Preview a local operation and confirm within five minutes. |
| `/steer <correction>` | Guide the next request in an active turn. |
| `/diff [--staged\|--unstaged\|--untracked]` | Inspect local changes. |
| `/review [--staged\|--include-untracked] [--include-nits]` | Run the read-only review workflow. |
| `/rewind` | Preview checkpoints and choose what to restore. |
| `/stats [days]` | Show up to 90 days of local usage. |
| `/limits [budget <USD\|off> [percent]]` | Show provider reports and configure local warnings. |
| `/new` | Start a fresh chat in the same workspace. |
| `/resume [id\|--legacy]` | Search this workspace, explicitly browse unbound local history or open a saved ID. |
| `/instructions [review [dir]\|allow <code>\|refresh\|off]` | Inspect and approve the exact local AGENTS.md chain for this chat. |
| `/sessions` | List sessions. |
| `/sessions resume <id>` | Resume by full ID or unique prefix. |
| `/sessions rename <name>` | Rename current session. |
| `/sessions delete <id> --yes` | Delete a session. |
| `/map [token-budget]` | Show a local map of ranked paths and symbols. Defaults to 2048, with a range of 128–8192. |
| `/image [path]` | List staged images or stage a local PNG or JPEG. |
| `/image drop <n>`, `/image clear` | Remove one image or discard the draft. |
| `/image send <prompt>` | Send the images to the selected vision model for one turn. |
| `/queue`, `/queue list [page]` | List 20 prompts per page with one-based positions. |
| `/queue pause` | Hold pending prompts after the current turn. |
| `/queue edit <n> [new text]` | Replace the text directly or pause and prefill the edit command. |
| `/queue move <from> <to>` | Move a draft to a new position. |
| `/queue take <n>` | Put the original draft in the input and pause remaining entries. |
| `/queue drop <n>` | Drop one queued prompt. |
| `/queue resume` | Continue a paused queue while idle. |
| `/queue clear` | Clear queued prompts. |
| `/answer` | List questions with source, ID and choices. |
| `/answer <id> <text>`, `/answer <id> --choice N`, `/answer <id> --skip` | Reply to one requesting agent or stop that request. |
| `/context` | Show estimated context by category and the latest recorded request counts. |
| `/compact [--preview] [--keep N]` | Preview the retained tail locally or request a summary. |
| `/compact --restore` | Restore the last saved pre-compaction transcript, keeping subsequent turns. |
| `/undo` | Restore the latest file backup. |
| `/cost` / `/cost reset --yes` | Show/reset API cost totals. |
| `/cost receipts [n]` | Inspect the latest 1–128 request estimates. Defaults to ten. |
| `/cost catalog` / `/cost refresh` | Inspect local metadata or explicitly fetch a process-local update from models.dev. |
| `/transcript` | Open the saved transcript. |
| `/clear` | Clear visible output only. |

Failure or cancellation pauses unsent prompts. New prompts join the paused
queue. `/queue clear` or dropping the last entry clears the pause. Drafts
stay in memory until exit and belong to their chat. Automatic loop, goal and
plan entries cannot be edited, moved or reclaimed. Deferred image sends
have the same protection and expire on cancellation or a chat switch. Use
`/queue`, `/answer`, `/plan`, `/map` and `/image` directly. Loops cannot run
those commands.

## Agents and Orchestration

| Command | Action |
| --- | --- |
| `/spawn [--computer C] [--provider P] [--model M] [--write] <prompt>` | Start a local or Packet Computer background job. |
| `/agents [id]` | Open Agent View or a transcript. |
| `/jobs [id]` | List jobs or open a transcript. |
| `/jobs resubmit [id]` | List eligible recovered jobs or start one new run using its full ID. The original is not resumed. |
| `/cancel <id\|all>` | Cancel jobs. |
| `/computers` | List registered Packet Computers. |
| `/computers status <name>` | Show one computer's stored record. |
| `/computers register <name> <root>` | Register a local computer record. |
| `/computers ssh <name> <user@host> <root> --fingerprint <SHA256:...>` | Register a pinned SSH computer for `packetcode --computer <name>`. |
| `/computers remove <name> --yes` | Remove a computer record. |
| `/workflows` | Open Workflow View. |
| `/workflows run [--computer C] <name> [key=value...]` | Start a local or Packet Computer workflow. |
| `/workflows validate <name>` | Validate schema and templates without starting agents. |
| `/workflows confirm <id> <stage-number>` | Authorize one pending workflow stage. |
| `/workflows recover <id> <code>` | Authorize an offered retry in the originating chat. |
| `/workflows list` | List definitions/runs. |
| `/workflows stop [id\|all]` | Cancel workflows. |
| `/loop [interval] <prompt\|/command>` | Start a repeating loop. |
| `/loop list` / `/loop stop [id\|all]` | Manage loops. |

## Permissions, Local Models, and Extensions

| Command | Action |
| --- | --- |
| `/plan [on\|off]` | Toggle read-only planning. |
| `/plan review`, `/plan revise <feedback>` | Inspect the current draft and local results or request a replacement. |
| `/plan approve <revision>`, `/plan implement` | Record approval. After leaving plan mode, start a turn under the current policy. |
| `/plan verify <command>`, `/plan verify --run <code>` | Preview a local shell check and confirm it within two minutes. |
| `/trust [on\|off]` | Show/set Bypass Permissions. |
| `/permissions` | Show current policy. |
| `/permissions explain <tool>` / `/permissions explain execute_command <command>` | Check tool or literal shell policy without running a command. |
| `/permissions profile <name>` | Change session profile. |
| `/permissions rule <tool> <ask\|allow\|deny>` | Add session rule. |
| `/permissions reset` | Revoke session rules and restore startup policy. |
| `/ollama [status\|models\|ps\|pull <model>\|cancel]` | Inspect Ollama or start and stop a download. |
| `/ollama remove <model> [--yes]` | Preview removal, then confirm in the same chat within five minutes. |
| `/mcp` | List MCP servers. |
| `/mcp status <name>` | Show health/config. |
| `/mcp tools <name>` | Show callable aliases. |
| `/mcp select [all\|none\|<alias> ...]` | Inspect aliases or replace this session's selection. |
| `/mcp budget [N\|off]` | Inspect or limit estimated schema tokens for MCP tools. |
| `/mcp logs <name>` | Show the redacted stderr tail for stdio servers. |
| `/mcp restart <name>` | Reconnect one stdio or Streamable HTTP server with startup settings. |
| `/statusline [refresh]` | Inspect/refresh statusline. |
| `/help` | Show runtime help. |
| `/exit` / `/quit` | Exit. |

## Custom Prompt Commands

Markdown commands load from `~/.packetcode/commands/*.md` and `.packetcode/commands/*.md`; project commands win. Optional frontmatter supplies `description`, and `$ARGUMENTS` expands to the text after the command.

Built-ins cannot be shadowed. A custom command expands into a normal prompt and
queues if a turn is active or the foreground queue is paused.
