# packetcode — Terminal Cheat Sheet

## Start from your shell

```text
packetcode                                      # configured default
packetcode --provider codex                     # Codex/ChatGPT login
packetcode --provider codex --model gpt-6.3-astra
packetcode --provider ollama                    # local Ollama, no key
packetcode --resume <session-id>
packetcode --continue
packetcode --permission-mode auto               # also: ask, accept-edits, read-only, bypass
packetcode --trust                              # bypass (deny rules still apply)
packetcode doctor --check providers             # also: permissions, mcp
packetcode doctor --json
packetcode run --permission-mode read-only --json "summarize this repository"
packetcode skills list                          # manage Agent Skills
packetcode acp                                  # local stdio protocol server
packetcode sugar login                          # optional Sugar integration
```

Headless form: `packetcode run [--provider NAME] [--model MODEL]
[--permission-mode MODE] [--resume ID | --continue] [--json | --jsonl] <prompt...>`. Approval-required
runs exit 3; cancellation exits 130. Plain stdout is the final response only.
Choose `--jsonl` for [progress and a terminal result](manual.md#json-lines-progress).

## Type these in packetcode

| Intent | Command / example |
| --- | --- |
| Provider and model | `/provider`, `/provider codex`, `/provider add <slug>`, `/model`, `/model gpt-6.3-astra` |
| Model options | In `/model` press `Ctrl+O` on a model to set reasoning or output limits for this chat. Choose **inherit** to reset. |
| Codex reasoning | `/effort`, `/effort high`, `/effort max`, `/effort default` |
| Permissions | `/permissions`, `/permissions profiles`, `/permissions profile auto`, `/permissions reset`, `/plan on`, `/trust on` |
| Check a command | `/permissions explain execute_command git status`. Page through approvals with `PgUp`/`PgDn`, `Home` or `End`. |
| Include a file | `Review @internal/app/app.go and fix the focus bug` (`@` opens completion) |
| Read-only agent | `/spawn audit the current diff` |
| Chosen agent model | `/spawn --provider codex --model gpt-6.3-astra audit auth` |
| Isolated write agent | `/spawn --write fix the focused tests` |
| Agent control | `/agents`, `/agents <id>`, `/jobs [id]`, `/jobs resubmit [id]`, `/cancel <id|all>` |
| Follow a running agent | Select the job in `/agents` and press `f`. Use `/` to search, `n` or `N` to move and `G` to catch up. |
| Computers | `/computers`, `/computers ssh ...`, then `packetcode --computer <name>` |
| Workflow | `/workflows validate <name>`, `/workflows run review target=staged`, `/workflows run review target=unstaged`, `/workflows run --computer prod review`, `/workflows list`, `/workflows stop all` |
| Staged workflow | `/workflows confirm <id> <stage-number>`, `/workflows recover <id> <code>` when offered |
| Repeat work | `/loop Continue until complete`, `/loop 10m /workflows run review`, `/loop list`, `/loop stop all` |
| Review and recovery | `/diff`, `/review`, `/rewind`, `/fork`, `/fork --worktree` |
| Active turn | `/steer <correction>`, `/btw <question>`, `/goal status`, `/goal stop` |
| Model and display | `/model --session`, `/reasoning concise`, `/verbose on` |
| Usage | `/stats 7`, `/limits`, `/limits budget 25 80` |
| Local shells | `/shell`, `/shell output <id>`, `/shell stop <id> --yes` |
| Worktrees | `/worktree list`, `/worktree apply <id>`, `/worktree merge <id>`, `/worktree cleanup <id>`. Repeat with `--yes` after preview. |
| Pending prompts | `/queue`, `/queue pause`, `/queue edit 1`, `/queue move 2 1`, `/queue take 2`, `/queue drop 1`, `/queue resume`, `/queue clear` |
| Questions | `/answer`, `/answer q1 <text>`, `/answer q1 --choice 2`, `/answer q1 --skip` |
| Images | `/image screenshots/login.png`, `/image`, `/image drop 1`, `/image send <prompt>`, `/image clear` |
| Repository map | `/map`, `/map 4096` |
| Web research | Enable `web_search` with `PACKETCODE_BRAVE_SEARCH_API_KEY`, then ask for source links. |
| Plan review | `/plan review`, `/plan revise <feedback>`, `/plan approve <revision>`, `/plan off`, `/plan implement` |
| Local checks | `/plan verify <command>`, `/plan verify --run <code>`, `/plan review` |
| Sessions | `/new`, `/resume`, `/resume --legacy`, `/sessions`, `/sessions resume <id>`, `/sessions rename <name>` |
| Project guidance | `/instructions review [dir]`, `/instructions allow <code>`, `/instructions refresh`, `/instructions off` |
| Context | `/context`, `/compact --preview`, `/compact --keep 10`, `/compact --restore` |
| Cost estimates | `/cost`, `/cost receipts 5`, `/cost catalog`, `/cost refresh` |
| Reset and recovery | `/cost reset --yes`, `/undo`, `/transcript` |
| Ollama | `/ollama status`, `/ollama models`, `/ollama ps`, `/ollama pull <model>`, `/ollama cancel`, `/ollama remove <model>` to preview |
| MCP | `/mcp`, `/mcp status <name>`, `/mcp tools <name>`, `/mcp logs <name>` (stdio only), `/mcp restart <name>` |
| MCP context | `/mcp select`, `/mcp select <alias> ...`, `/mcp budget 1200`. Restore with `/mcp select all` and `/mcp budget off`. |
| LM Studio | Enable `lmstudio = true` under `[discovery]`, restart, then use `/provider lmstudio` and `/model`. |
| Literal slash | `//not-a-command` sends `/not-a-command` as the prompt |

## Keys worth remembering

`Enter` send · `\` then `Enter` newline everywhere · `Ctrl+J` newline except when completion is open (moves down) · `Alt+Enter` newline when Alt is distinct · `Shift+Tab` cycle Manual → Accept Edits → Auto → Plan · `Ctrl+P` provider · `/model` model picker (`Alt+M` when Alt is distinct) · `Left` on an empty prompt agents · `Ctrl+C` cancel/clear draft/quit when empty · `Ctrl+D` quit when empty · `Ctrl+L` or `/clear` clear visible output, keep session · `/help` everything else

Write agents work in separate local or remote git worktrees; their changes are not merged automatically. Use `/spawn --computer <name> ...` from a local session; remote sessions inherit their computer. Completed agent results stay out of foreground context until you inject/collect them.
