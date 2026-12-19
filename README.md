# PacketCode

[![Latest release](https://img.shields.io/github/v/release/packetloss404/packetcode?color=007b73)](https://github.com/packetloss404/packetcode/releases/latest)
[![Local build instructions](https://img.shields.io/badge/build-Go_1.26-176ba0)](#build-from-source)
[![MIT license](https://img.shields.io/badge/license-MIT-52606d)](LICENSE)

PacketCode is a keyboard-first coding agent for your terminal. Review a diff,
approve an edit, or delegate a test run without leaving your project. Use a
Codex subscription, another hosted provider, or a local model through Ollama or LM Studio.

[Website](https://packetloss404.github.io/packetcode/) ·
[Getting started](https://packetloss404.github.io/packetcode/guide/) ·
[Releases](https://github.com/packetloss404/packetcode/releases) ·
[User manual](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md)

**[Download the latest release](https://github.com/packetloss404/packetcode/releases/latest)**
for macOS, Windows, or Linux. **PacketCode 0.9.1** keeps the current
permission mode visible during work and retries. Agent View keeps the
selected job on screen, and the footer shows how many drafts are paused.
Use `/queue resume` to send them when the current turn ends.

**Local chats now start in Auto when you have no permission settings.**
PacketCode can edit files and run shell commands without asking. Use
`packetcode --permission-mode ask` to review those actions or
`--permission-mode read-only` to block them. A saved `balanced` profile
keeps Manual mode. The defaults for `run`, ACP and SSH remain Ask.

Resume the last chat in this project with `packetcode --continue`. Manage
background commands with `/shell` and bring a write agent's changes back
with `/worktree`. You can also opt into [LM Studio discovery](https://github.com/packetloss404/packetcode/blob/main/docs/configuration.md#local-discovery),
[Streamable HTTP MCP](https://github.com/packetloss404/packetcode/blob/main/docs/mcp.md#streamable-http) and a
[Linux shell sandbox](https://github.com/packetloss404/packetcode/blob/main/docs/security.md#local-shell-sandbox).
See the [full changelog](CHANGELOG.md#091---2026-12-17).

## Quick start

1. [Install the CLI](#install) and [configure a provider](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md).
   An existing Codex CLI sign-in works with the Codex provider.
2. Open a project and run `packetcode`. Use `/provider` and `/model` to
   check the selection, then ask it to explain a file or review a diff.
3. Try `/spawn Review the tests for missing edge cases`. Open `/agents`,
   select the job, press Enter and search its transcript with `/`.

Press `Shift+Tab` to change [permission modes](#permission-modes) during
a turn. Use `/steer` to guide a running task, `/diff` to inspect its changes
and `/rewind` to recover eligible edits.

For a single read-only review in a script, run

```bash
packetcode run --permission-mode read-only "Read the tests and list important cases they miss"
```

**Upgrading from v0.6.3 with Codex?** The previous default, `gpt-5.6-sol`,
retires on December 23, 2026. Version 0.6.4 defaults to `gpt-6.3-astra`.
If you saved the old model, use `/model` with Codex active to choose an
available replacement. Background jobs now warn you when their model is
retiring or uses a different reasoning effort than you configured.

## How it works

The terminal UI uses Go and Bubble Tea. The interactive client, headless
`run` command and editor-facing ACP server share the agent runtime. Provider
adapters stream responses into that runtime, which checks permissions before
calling workspace tools or MCP servers. Local files hold configuration,
sessions and job records. There is no database service to provision.

| Task | Start here |
| --- | --- |
| Inspect or edit a checkout | [Permissions and approvals](#permission-modes) |
| Run independent reviews in parallel | [Agents and workflows](#background-agents-and-workflows) |
| Work on a remote project | [SSH Packet Computers](#ssh-packet-computers) |
| Integrate an editor or custom tools | [ACP and MCP](#mcp-hooks-themes-and-statusline) |
| Maintain a build | [Development](#development) and [release procedure](docs/releases.md) |

Use `/map` to find entry points and declarations in a local project. The
agent can request the same bounded overview through `repo_map`. Each job
uses its own checkout, plan and loop guard.

For web research, `fetch` reads a specific HTTP(S) page. Set
`PACKETCODE_BRAVE_SEARCH_API_KEY` in your environment or private `.env`
and restart to enable [web search](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#search-the-web). Search
queries go to Brave and may incur charges. Both network tools require
approval under the default policy and treat results as untrusted evidence.
Background agents have neither tool.

## Interface

<p align="center">
  <a href="assets/screenshots/packetcode-chat.jpg"><img src="assets/screenshots/packetcode-chat.jpg" alt="Actual PacketCode v0.9.1 conversation with a local demo response, prompt composer, and native status line" width="100%"></a>
</p>

Permission-aware tool execution and the full background Agent workspace:

<p align="center">
  <a href="assets/screenshots/packetcode-approval.jpg"><img src="assets/screenshots/packetcode-approval.jpg" alt="Actual PacketCode approval request for a proposed README patch" width="49%"></a>
  <a href="assets/screenshots/packetcode-agents.jpg"><img src="assets/screenshots/packetcode-agents.jpg" alt="Actual PacketCode Agent View with two completed background reviews" width="49%"></a>
</p>

These screenshots were captured from the released v0.9.1 executable using a
local demo provider in an isolated example project. The demo uses Manual
mode to show the edit approval prompt. You can also view
the refreshed [v0.9.1 model picker](assets/screenshots/packetcode-models.jpg). See the
[capture notes](https://github.com/packetloss404/packetcode/blob/main/docs/images/README.md) for provenance and regeneration tools.
Reviewed text-and-style regression snapshots live in
`testdata/tui/golden/packetcode/` and are checked locally before release.

## Install

Prebuilt executables are available for macOS (Apple silicon and Intel), Linux
(x86-64 and ARM64), and Windows (x86-64 and ARM64). Go is only needed to build
from source.

For v0.6.4 and later, use the current installer below. It verifies the
signed checksums with OpenSSH `ssh-keygen -Y`. On Windows, install the
OpenSSH Client optional feature if it is missing. After upgrading, run
`packetcode --version` to confirm which executable is on your path.

Install the latest macOS or Linux release:

```bash
curl -fsSL https://raw.githubusercontent.com/packetloss404/packetcode/main/install.sh | bash
```

The installer detects your operating system and architecture, verifies the
archive's SHA-256 checksum, and installs `packetcode` into `/usr/local/bin`.

Install without `sudo`:

```bash
curl -fsSL https://raw.githubusercontent.com/packetloss404/packetcode/main/install.sh | INSTALL_DIR="$HOME/.local/bin" bash
export PATH="$HOME/.local/bin:$PATH"
```

Keep that directory on `PATH` in your shell profile for future terminals.
Verify the install, then launch from the project directory you want to work in:

```bash
packetcode --version
packetcode
```

Install the latest Windows release:

```powershell
& ([scriptblock]::Create((Invoke-WebRequest https://raw.githubusercontent.com/packetloss404/packetcode/main/install.ps1).Content))
```

The Windows installer defaults to
`%LOCALAPPDATA%\Programs\PacketCode\bin` and does not silently modify `PATH`.
PacketADE also checks that documented location.

To pin a version, check that its tag appears on the
[releases page](https://github.com/packetloss404/packetcode/releases) first.
For example, to install v0.9.1 on macOS or Linux, run

```bash
curl -fsSL https://raw.githubusercontent.com/packetloss404/packetcode/main/install.sh | VERSION=v0.9.1 bash
```

On Windows, run

```powershell
& ([scriptblock]::Create((Invoke-WebRequest https://raw.githubusercontent.com/packetloss404/packetcode/main/install.ps1).Content)) -Version v0.9.1
```

Set a version for scripts that need a fixed release. Omit it to install the
latest published release.

### Updating PacketCode

The self-updater targets **v0.10.0**. If you have v0.9.1 or earlier, rerun
the installer above once the new release is published. Use the same install
directory and omit `VERSION`. Run `packetcode --version` to confirm the upgrade.

In a release with the updater, use `/update check` to look for a new version,
`/update notes` to read the release notes, or `/update` to install the signed
release and reopen your saved chat. From the shell, run `packetcode update`.
For updates without administrator prompts, install in `$HOME/.local/bin`.

The TUI checks GitHub Releases in the background at most once every 24 hours
per PacketCode home. Set `PACKETCODE_NO_UPDATE_CHECK=1` to disable this
check. Installation always requires a command. Commits on `main` do not
trigger updates. See [verification and recovery](docs/releases.md#self-updates).

### Download a binary directly

Every release includes an executable for each supported platform. These links
resolve to the latest published release:

| Platform | Download |
| --- | --- |
| Linux x86-64 | [packetcode-linux-amd64.tar.gz](https://github.com/packetloss404/packetcode/releases/latest/download/packetcode-linux-amd64.tar.gz) |
| Linux ARM64 | [packetcode-linux-arm64.tar.gz](https://github.com/packetloss404/packetcode/releases/latest/download/packetcode-linux-arm64.tar.gz) |
| macOS Apple silicon (ARM64) | [packetcode-darwin-arm64.tar.gz](https://github.com/packetloss404/packetcode/releases/latest/download/packetcode-darwin-arm64.tar.gz) |
| macOS Intel (x86-64) | [packetcode-darwin-amd64.tar.gz](https://github.com/packetloss404/packetcode/releases/latest/download/packetcode-darwin-amd64.tar.gz) |
| Windows x86-64 | [packetcode-windows-amd64.zip](https://github.com/packetloss404/packetcode/releases/latest/download/packetcode-windows-amd64.zip) |
| Windows ARM64 | [packetcode-windows-arm64.zip](https://github.com/packetloss404/packetcode/releases/latest/download/packetcode-windows-arm64.zip) |

Older versions, release notes, and the checksum and signature files are on the
[releases page](https://github.com/packetloss404/packetcode/releases).

Before extracting a manual download, [verify the signature and archive
checksum](docs/releases.md#verifying-a-download). The release signing key
fingerprint is `SHA256:FKdVNbsgpwbn4DWKWv2YLVIqbeU2HTUJJLPWMDDV0ls`.

The OpenSSH signature covers the archive checksums. PacketCode does not
yet ship Apple Developer ID or Windows Authenticode signatures. A macOS
download from a browser therefore arrives quarantined and Gatekeeper will
refuse to run it until you clear the flag with
`xattr -d com.apple.quarantine ./packetcode`, and Windows shows a SmartScreen
warning. `install.sh` avoids the macOS case entirely, because a file fetched
with `curl` is never marked quarantined in the first place.

Both current installers verify the archive against `checksums.txt`. For
versions after v0.6.3 they also require OpenSSH `ssh-keygen -Y` to verify
the checksum signature against a public key pinned in the installer.
Use the latest installer when upgrading from an older version.

For older releases through v0.6.3, the installers use `cosign` if available.
Use `REQUIRE_SIGNATURE=1` or `-RequireSignature` to require legacy verification.
Releases before v0.6.0 were unsigned.

See [docs/releases.md](docs/releases.md) for what is published, how to verify a
download by hand, and how release signing is configured.

### Build from source

Building from source requires Go 1.26.0 or newer.

Use Go 1.26.12 or newer for the current standard-library security fixes.
Local release checks pin 1.26.12. The module's language minimum remains 1.26.0.

```bash
make build
./bin/packetcode
```

Windows:

```powershell
$commit = git rev-parse --short HEAD
go build -trimpath -ldflags "-s -w -X main.version=dev -X main.commit=$commit" -o bin/packetcode.exe ./cmd/packetcode
.\bin\packetcode.exe
```

The first run asks for a provider, API key when required, and model, then writes
`~/.packetcode/config.toml` with user-only permissions. Set an absolute
`PACKETCODE_HOME` to isolate all PacketCode configuration and state in another
data directory.

Three ways to give packetcode a provider key, strongest first: an environment
variable (`PACKETCODE_OPENAI_API_KEY` and friends), a `.env` file at
`~/.packetcode/.env` or `<project>/.env`, or `Ctrl+A` on a row in the provider
picker, which writes to `config.toml`. `/provider` shows which one is in force.
`.env` values are never exported to the shell commands packetcode runs. See
[docs/providers.md](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md#env-files).

Optional integrations remain compatible by default and can be disabled
independently in `config.toml`:

```toml
[packet_computers]
enabled = false # no computer registry, SSH, or remote placement

[acp]
enabled = false # reject the optional local stdio ACP server

[sugar]
enabled = false # no built-in Sugar login/provider/cache/Conduit activity
```

The equivalent environment overrides are `PACKETCODE_ACP_ENABLED=false`,
`PACKETCODE_PACKET_COMPUTERS_ENABLED=false` and
`PACKETCODE_SUGAR_ENABLED=false`. Local PacketCode providers, sessions, tools,
background jobs, and workflows continue to operate. `packetcode doctor` and
`/help` report the resolved states.

Sugar is auto-inactive on a fresh non-Sugar install when `enabled` is absent;
existing Sugar configuration remains compatible. None of these gates deletes
saved configuration, credentials, registries, or sessions. PacketCode has no
runtime dependency on PacketADE or Syndicate and remains a standalone terminal
agent when every optional integration is disabled.

The executable has five public command families in addition to the default TUI:

| Command | Purpose |
| --- | --- |
| `packetcode run` | Run one non-interactive agent turn for scripts, CI, and benchmarks. |
| `packetcode doctor` | Read-only diagnostics, with focused checks and JSON output. |
| `packetcode skills` | List, validate, install, and remove Agent Skills. |
| `packetcode acp` | Run the local stdio Agent Client Protocol server. |
| `packetcode sugar` | Sign in to or manage the optional Sugar integration. |

Run `packetcode --help` or `<command> --help` for the current flags. Headless
execution takes the prompt as positional arguments:

```text
packetcode run --provider codex --model gpt-6.3-astra "summarize the README"
packetcode run --permission-mode read-only --json "summarize this repository"
packetcode run --permission-mode read-only --jsonl "review the latest commit"
packetcode run --resume <session-id> "continue with the next step"
packetcode run --continue "summarize the outstanding tests"
```

`run` uses the same provider/session/tool/policy runtime as the TUI and ACP
server. It does not read prompts from stdin and has no `--trust`, `--computer`,
or ephemeral-session shortcut. If policy needs an interactive approval it fails
closed with exit 3; cancellation exits 130. Plain stdout contains only the
sanitized final response. `--json` emits one `schema_version: 1` object with
`ok`, `session_id`, `provider`, `model`, `output`, `elapsed_ms`, `usage`, and an
`error` on failure. Use [`--jsonl`](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#json-lines-progress)
instead for ordered activity and per-request usage. Only a successful final
`result` includes the answer. Treat a missing final result as an interrupted run.
When a failed run has a session, stderr gives its ID and an interactive
`packetcode --resume ID` recovery command. Open saved history from the same
directory before continuing; completed tool actions are not rolled back.
Opening the session does not repeat the failed prompt.

To connect the built-in Sugar provider and pull its live Conduit/direct-model catalog:

```text
packetcode sugar login
```

Both flags are optional. The first sign-in on a machine asks which Sugar service
to use and offers the hosted one; press Enter to accept it, or type your own
deployment. The API key is named after the machine's hostname, so a member's key
list says which computer each key belongs to:

```text
Sugar service URL [https://usesugar.dev]:
Open https://usesugar.dev/portal/connect?user_code=NGC4-MSB2
Enter code: NGC4-MSB2
Waiting for approval…
```

On success the service URL is saved, so later sign-ins on that machine skip the
question. Override either default with `--server https://your-sugar-service.example`
or `--name your-name`; `PACKETCODE_SUGAR_BASE_URL` overrides the saved URL for one
machine. Sugar accepts key names of 2-80 characters — Packetcode checks the length
before sending, and reports a client Sugar refuses (a name it will not take, or a
service that does not register `packetcode`) with the fix instead of a bare HTTP
error.

Packetcode opens Sugar's approval page and prints the same short code in the terminal. Sign in as yourself, confirm the code and device name, then approve. Packetcode polls at Sugar's required interval, saves the member-owned revocable key with user-only file permissions, and pulls the live catalog. Add `--no-browser` when you want to open the printed URL manually.

Open `/model` or press **Alt+M** to browse the [Sugar catalog](https://github.com/packetloss404/packetcode/blob/main/docs/sugar-provider.md).
Use **Tab** and **Shift+Tab** to cycle through All models, Featured, Conduit Auto and
Preview. Type to filter by model, capability, use case or billing. Press **Enter** to
pin the highlighted ID or **Ctrl+R** to refresh. First sign-in defaults to
`sugar/conduit` when available. Signing in again to the same deployment preserves
an available pinned ID.

## Providers

| Slug | Authentication | Notes |
| --- | --- | --- |
| `sugar` | Member-approved device sign-in | Live Conduit and direct-model catalog from the private Sugar service. |
| `codex` | Existing Codex CLI ChatGPT login | Reuses `~/.codex/auth.json`; no API key. |
| `openai` | API key | OpenAI API. |
| `anthropic` | API key | Anthropic Messages API. |
| `gemini` | API key | Google Gemini API; independent of Gemini CLI login. |
| `minimax` | API key | MiniMax OpenAI-compatible API; MiniMax M3 default. |
| `deepseek` | API key | DeepSeek OpenAI-compatible API. |
| `subq` | API key | [SubQ Savant](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md#subq-savant) with a 4M-token context window, tool calling and adjustable reasoning. |
| `grok` | xAI API key | xAI API; packetcode does not reuse the consumer Grok subscription login. |
| `mistral` | API key | Mistral API, including Devstral and Codestral models. |
| `openrouter` | API key | OpenRouter model catalog and routing. |
| `ollama` | None | Native Ollama API; defaults to `localhost:11434`. |
| `lmstudio` | None | [Opt-in discovery](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md#lm-studio) of loaded LM Studio models on `127.0.0.1:1234`. |
| Custom | Optional | Any configured OpenAI-compatible endpoint. |

The `codex` provider is the zero-key path for an OpenAI Codex ChatGPT subscription. Run `codex login`, choose **Sign in with ChatGPT**, then start packetcode with `--provider codex` or select Codex in the provider picker.

To use SubQ in v0.8.0 or later, set `PACKETCODE_SUBQ_API_KEY` and run
`packetcode --provider subq`. Savant defaults to `subq-savant-1.4` and
high reasoning effort. Use `/effort low`, `/effort high` or `/effort max`.
If you already use a custom OpenAI-compatible provider named `subq`, its
configured endpoint takes precedence.

To use **LM Studio**, start its local server, load a text model and add
this to `~/.packetcode/config.toml`.

```toml
[discovery]
lmstudio = true
```

Restart PacketCode and choose `/provider lmstudio`, then `/model`. You can
also launch `packetcode --provider lmstudio`. Discovery leaves your default
provider and existing custom endpoints alone. See [Providers and models](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md)
for authentication, local model support and custom endpoints.

## SSH Packet Computers

PacketCode can use a registered SSH server as the foreground project
workspace. First verify the server's host-key fingerprint through a trusted
channel, then register it from a normal PacketCode session:

```text
/computers ssh production deploy@example.com /srv/apps/widget --fingerprint SHA256:... --identity ~/.ssh/id_ed25519
```

Start a new remote session:

```bash
packetcode --computer production --provider minimax --model MiniMax-M3
```

The process keeps one pinned SSH connection and SFTP client open. Reading,
searching, listing, writing, patching, and shell commands operate inside the
registered remote root; command `cwd` values remain root-confined. SSH agent
authentication works on Unix and with the Windows OpenSSH agent pipe; explicit
unencrypted identity files and conventional `~/.ssh` keys are also supported.

Remote background agents and workflows are available for process-lifetime
server engineering. A remote foreground session inherits its active computer;
from a local session use `/spawn --computer production ...` or `/workflows run
--computer production review`. Every remote job owns an SSH connection, and a
write job fails closed unless it can create an isolated remote Git worktree.

On POSIX hosts with `/usr/bin/python3`, cancellation checks that the remote
process group stopped. Inspect unconfirmed outcomes and detached processes
before repeating work. [SSH cancellation details](https://github.com/packetloss404/packetcode/blob/main/docs/feature-packet-computers.md)

This is not daemon durability: closing PacketCode does not reconnect or resume
agent loops and cannot guarantee supervision of detached remote descendants.
Remote `/undo`, code-intelligence tools, `@file` expansion, project hooks, and
live heartbeat/status remain unavailable.
See [Packet Computers](https://github.com/packetloss404/packetcode/blob/main/docs/feature-packet-computers.md) for security details
and exact boundaries.

## Terminal Workflow

Use `packetcode --continue` to reopen this project's latest nonempty chat.
Inside the terminal, `/new` starts a separate chat and `/resume` searches
this workspace. Linked worktrees and SSH targets have separate histories.
Use `/resume --legacy` to browse older unbound local chats.

For repository guidance, run `/instructions review` and check the local
`AGENTS.md` text before entering the displayed approval code. Approval
applies to the current chat and leaves tool permissions unchanged.

Use `/context` to compare estimated system, history and tool costs in tokens
with the last recorded request. `/compact --preview` is local. `/compact`
requests a summary. `/compact --restore` recovers the preceding history
and retains subsequent turns. See [sessions and recovery](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#manage-sessions).

The default view groups routine reads and searches, shortens long successful
command output and hides provider reasoning. Approvals, diffs, errors and
the final answer stay visible. Multi-step edits and commands end with a
short count of files edited, commands run and failures.

Use `/transcript` to inspect saved output or `/verbose on` to see detailed
tool results. Provider summaries default to off. Try `/reasoning concise`
for a short excerpt or `/reasoning detailed` for the full summary when
available. `/reasoning off` hides reasoning even with verbose tools. These
display settings leave `/effort` unchanged.

Type a prompt and press `Enter`; use `Ctrl+J` or `\` then `Enter` for a portable newline. `Alt+Enter` also works when the terminal reports Alt distinctly. `Shift+Enter` works only where the terminal maps it to `Ctrl+J`; true shifted-key reporting is reserved for the Bubble Tea v2 migration. Finalized turns are committed to native terminal scrollback while the active response remains in a small live region.

| Key | Action |
| --- | --- |
| `Enter` | Send a prompt. |
| `Ctrl+J` / `\` then `Enter` | Insert a portable newline; `Alt+Enter` also works when Alt is reported distinctly. |
| `Up` / `Down` | Recall prompt history at the first/last input line. |
| `Shift+Tab` | Cycle Manual → Accept Edits → Auto → Plan, including during an active turn. |
| `Left` on an empty idle prompt | Open Agent View. |
| `Ctrl+P` | Open the provider picker. Inside a picker or completion list, move up one row. |
| `/model` | Open the model picker; `Alt+M` also works when Alt is reported distinctly. |
| `Ctrl+C` | Cancel the active turn, close an idle picker or workspace, clear a draft, or quit from an empty prompt. |
| `Ctrl+D` | Quit from an empty prompt. |
| `Ctrl+L` | Clear the visible transcript without deleting the session. |

Prompts submitted during an active turn or compaction queue in order. Use
`/queue pause` to hold them, `/queue edit 2` to revise the second draft,
`/queue move 2 1` to put it first or `/queue take 2` to return it to the
input bar. Failure or cancellation pauses unsent drafts in memory. Review
them with `/queue` and use `/queue resume` while idle or `/queue clear`.
After an automatic summary fails, resuming sends the affected prompt once
without repeating that summary. Run `/compact --keep 4` first if space is tight.

An agent can ask for clarification while it works. Use `/answer` to list
questions, then `/answer q1 --choice 2`, `/answer q1 your reply` or
`/answer q1 --skip` with the displayed ID. Replies go to the requesting
agent's transcript and provider. Leave secrets out. Each question expires
after five minutes. Tool approvals are separate.

To plan a change, use `/plan on` and describe the task. Inspect the draft
with `/plan review`, request changes with `/plan revise <feedback>` or
approve its revision. Use `/plan off` to restore your previous permissions,
then `/plan implement` to start work. For [verification](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#plan-before-editing),
preview a local command with `/plan verify go test ./...` and confirm it
separately. Review the outcome with `/plan review`.

Typing `@` at a token boundary opens project-file completion. The selected `@path` is expanded into bounded, root-scoped file context when the prompt is sent. `@file` expansion is disabled for SSH Packet Computer sessions; use `read_file` there. Type `/` for command completion, or `//model` to send `/model` as prompt text.

### Share a screenshot

Choose a [supported vision model](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md#image-input), save a
PNG or JPEG inside the local project, then stage and send it explicitly.

```text
/image screenshots/login.png
/image send Why is the error message clipped on the right?
```

Review the destination and check the screenshot for secrets first.
`/image` lists staged files and `/image clear` discards them. Only the
explicit send shares images with the selected provider, including token
counting and tool follow-ups for that turn. Image bytes stay out of saved
chats. The [manual](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#share-a-screenshot) covers limits.

### Inspect and review local changes

- `/diff` browses Git changes locally. Select a file to search its patch.
- `/review` sends a bounded patch of staged and unstaged changes to four
  read-only reviewers and a synthesis job on the active model. Use
  `/review --staged` to check the next commit. Untracked files need
  `--include-untracked`. See the [review limits](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#inspect-and-review-local-changes).
- During an active turn, use `Tab` with a draft or `/steer <correction>` to
  guide the next model request. `Enter` still queues a separate prompt.
- `/model --session` changes the current conversation's model and leaves
  the launch default alone. `Ctrl+T` toggles scope in the model picker.
- `/rewind` opens a copy of an earlier conversation and offers optional
  [file recovery](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#file-recovery-limits) for native edits
  and eligible foreground shell changes, including deletions and renames.
  Review the paths before confirming. Changes from another editor during
  a command can appear in the same preview. Git commits and staging stay
  unchanged.
- Local native writes check whether a file changed since `read_file`. If a
  formatter or teammate changed it, PacketCode asks the agent to read it again.

### Type checks and navigation

Ask PacketCode to find references to a symbol or check a source file for
type errors. The optional [language-server tools](https://github.com/packetloss404/packetcode/blob/main/docs/code-intelligence.md)
work with installed servers for Go, Python, JavaScript, TypeScript, C, C++
and Rust. The default profile asks before launching one. Only approve
trusted projects and servers. Automatic post-edit checks are off by default.

### Local background commands

Ask the agent to start a development server or watcher in the background.
Check its command and lifetime at approval. It runs in the current checkout
and stops on session change or normal exit. Use the ID shown by `/shell`.

```text
/shell list
/shell output <id>
/shell stop <id> --yes
```

Each background command keeps its most recent 256 KiB. Large foreground
command results show both ends of the output. The agent can request stored
pages with `read_tool_output` when available. See [output and process limits](https://github.com/packetloss404/packetcode/blob/main/docs/security.md#shell-processes-and-command-output).

### Side questions, forks and goals

- `/btw What does that error mean?` asks the active model using recent chat
  text. The separate request has no tools and can incur usage charges.
- `/fork` continues a copy of the conversation. `/fork --worktree` creates
  a checkout of committed HEAD and prints how to resume the copy there.
- `/goal --turns 3 fix the parser --done-when parser tests pass` lets the
  model request follow-up turns while it reports progress. Check
  `/goal status` or use `/goal stop`. The [manual](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#bounded-goals)
  explains token budgets and stopping conditions.
- `/stats 7` shows local usage by day and model. `/limits` separates provider
  reports from estimated monthly spend. `/limits budget 25 80` warns at 80%
  and 100% of a $25 local budget. Requests can continue past both thresholds.

## Permission Modes

The footer shows the current mode while you type, during a turn and while
waiting for a retry. Saved profiles still apply, including `balanced`
(Manual). Use `/permissions profile auto` for the current session or set
`profile = "auto"` under `[permissions]` to save it. An explicit saved
profile also applies to `run`, ACP and SSH, which otherwise default to Ask.

- **Manual** (`ask`): read-only tools run; edits, commands, MCP tools, and agent spawns ask.
- **Accept Edits** (`accept_edits`): file writes and patches run; shell, MCP, and agent spawns ask.
- **Auto** (`auto`): file edits and shell commands run; MCP and other approval-gated surfaces still ask.
- **Plan** (`read_only` plus plan instruction): research only; mutating tools are denied.
- **Read-only** (`read_only`) blocks mutations without requesting a plan.
- **Bypass Permissions** (`bypass`) lets ordinary tools run unless an explicit deny rule matches. Remote MCP still requires consent. Enter deliberately with `/trust on` or `--trust`.

Shift+Tab can change mode while a turn is running. The new policy applies to subsequent tool actions and re-evaluates an approval already on screen. A command that has already started is not interrupted.

The approval menu supports arrow keys and numbers:

1. Allow once
2. Allow exact command this session (shell), or allow this tool this session
3. Reject this request

For long previews, page with `PgUp`/`PgDn` or `Ctrl+U`/`Ctrl+D`. Jump to the
first or last page with `Home`/`End`. The selected decision stays put.

Shell rules match the exact command text in any working directory. Other
tool rules cover all arguments and paths for that tool. Running jobs keep
their existing policy, and explicit denies still apply.

Use `/permissions` to inspect or change the session policy. `/permissions reset`
revokes remembered/session rules and restores the startup policy. See
[Security and permissions](https://github.com/packetloss404/packetcode/blob/main/docs/security.md).

On Linux, opt into a [local shell sandbox](https://github.com/packetloss404/packetcode/blob/main/docs/security.md#local-shell-sandbox) in
`~/.packetcode/config.toml`. Use `read-only` to inspect a project or
`workspace-write` for edits in a trusted checkout.

```toml
[sandbox]
profile = "read-only"
```

Run `packetcode doctor --check permissions` to test the profile. It defaults
to `off`. An enabled profile requires Bubblewrap and blocks unsupported
launches. It covers local shell commands and jobs. Native tools, hooks,
statusline commands, MCP processes and SSH sessions stay outside this boundary.

## Background Agents and Workflows

`/spawn <prompt>` starts a read-only background agent. `/spawn --write <prompt>` creates an isolated git worktree before allowing writes or commands. Use `--computer <name>` from a local session; remote sessions inherit their active computer. Write jobs never edit the foreground checkout directly.

At the repository root, use `/worktree list` to find a finished local job
or fork. Preview one of the following operations, inspect its paths, then
repeat it with `--yes` within five minutes. [Worktree checks](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md#manage-local-worktrees)
run again before confirmation takes effect.

| Command | Result after confirmation |
| --- | --- |
| `/worktree apply <id>` | Copy the working changes since the original base as unstaged edits. |
| `/worktree merge <id>` | Fast-forward the current branch to the committed worktree tip. |
| `/worktree cleanup <id>` | Remove a clean checkout and retain its Git branch. |

`/agents` opens the full-screen Agent workspace. It groups agents by needs-input, working, and completed states; supports task entry directly from the bottom prompt; and exposes peek, transcript, cancel, inject, and ignore actions. Results are not silently added to foreground context.
Each job owns a bounded `todo_write` plan; Agent View shows its completed/total
count and current item, and the plan persists with abandoned-job evidence.

In `/transcript` or `/agents <id>`, press `/` and type a search. Enter keeps
the matches, `n` and `N` move between them, and Esc clears the search.
Use `G` or End to return to the latest output and resume following it.

Concurrent instances leave each other's live jobs alone. Keep job lock files
beside their JSON records and exit older versions before upgrading.
After an app exit, running jobs are recorded as abandoned and jobs that never
started as cancelled. `/jobs resubmit` lists eligible saved prompts with full
IDs. Inspect `/jobs <id>` before `/jobs resubmit <id>` starts a new run;
previous work may already have changed files or external services. The old
record is preserved, and concurrent resubmit requests cannot create duplicate
successors.

`/workflows` orchestrates sequential phases and parallel fan-out over the same bounded jobs manager. A built-in review is available immediately:

```text
/workflows run review
/workflows run --computer production review
/workflows run review target="the test suite"
/workflows validate review
/workflows list
/workflows stop all
```

User workflows live in `~/.packetcode/workflows/*.toml`; local project workflows live in `.packetcode/workflows/*.toml` and take precedence. Remote sessions load built-ins and local user definitions; loading project definitions over SFTP is deferred so the TUI never blocks on workflow discovery.
Workflow TOML is schema-versioned. Optional step verifiers use a fail-closed
structured verdict and bounded retries; verifier jobs and retries count toward
the same agent and token budgets. See [Workflows](https://github.com/packetloss404/packetcode/blob/main/docs/workflows.md).

`/loop` repeats normal prompts or slash commands:

```text
/loop Review the current change and continue until complete
/loop 10m /workflows run review
/loop list
/loop stop all
```

Self-paced loops repeat a prompt up to 25 times. Only the final answer's
trailing `packetcode-loop-decision` block or a final line containing just
`LOOP_DONE` can signal completion. Slash commands require an interval, as in
`/loop 5m /cost`. Interval loops run immediately. Later ticks skip while
foreground work is active or the queue is paused. `/loop stop` removes queued
iterations too. Ctrl+C stops self-paced continuation, including when a success
response was already buffered.

Within one prompt, the agent can keep using tools past 25 rounds without
another message from you. Repeated calls with unchanged arguments and results
can still stop a stalled task, as can 25 consecutive rounds where every
call fails. Press Ctrl+C to cancel the current run.

See [Background agents](https://github.com/packetloss404/packetcode/blob/main/docs/feature-background-agents.md) and [Agent View](https://github.com/packetloss404/packetcode/blob/main/docs/feature-agent-view.md).

## Slash Commands

| Command | Purpose |
| --- | --- |
| `/provider [add [slug]\|slug]` | Open the provider picker, add/update a key, or switch. |
| `/model [--session] [id]` | Pick or switch models. Use `--session` to keep the saved default. |
| `/diff [--staged\|--unstaged\|--untracked]` | Inspect local Git changes. |
| `/review [--staged\|--include-untracked] [--include-nits]` | Run a five-job read-only review. |
| `/steer <correction>` | Guide an active turn after its current tool batch. |
| `/rewind` | Preview a previous prompt and choose what to restore. |
| `/shell [list\|status <id>\|output <id> [offset]\|stop <id> --yes]` | Check or stop a local background command. |
| `/worktree [list\|apply\|merge\|cleanup] [id] [--yes]` | Manage local job and fork checkouts. |
| `/btw <question>` or `/btw --cancel` | Ask or cancel a separate tool-free question. |
| `/fork [--worktree] [session-id]` | Branch a conversation and keep its original. |
| `/goal [--turns N] [--tokens N] <task> [--done-when <criteria>]` | Pursue a task. Use `/goal status` or `/goal stop`. |
| `/stats [days]` | Show 1–90 days of local usage and estimated cost. |
| `/limits [budget <USD\|off> [percent]]` | Inspect provider limits and configure local budget warnings. |
| `/reasoning [off\|concise\|detailed]` | Choose provider summary detail for this run. |
| `/verbose [on\|off]` | Toggle detailed tool output and legacy provider traces. |
| `/effort [default\|low\|medium\|high\|xhigh\|max\|ultra\|persistent]` | Show or set reasoning effort for models that expose it. |
| `/spawn [--computer <name>] [--provider <slug>] [--model <id>] [--write] [--] <prompt>` | Start a local or remote background agent. |
| `/agents [id]` | Open Agent View or one transcript. |
| `/jobs [id]` | List jobs or open one transcript. |
| `/jobs resubmit [id]` | Re-run a job abandoned by a previous app exit (new job; the original is not resumed). |
| `/cancel <id\|all>` | Cancel background jobs. |
| `/computers` | List registered Packet Computers. |
| `/computers status <name>` | Show one computer's stored record. |
| `/computers register <name> <root>` | Register a local computer record. |
| `/computers ssh <name> <user@host> <root> --fingerprint <SHA256:...>` | Register a pinned SSH computer. |
| `/computers remove <name> --yes` | Remove a computer record. |
| `/workflows [run [--computer <name>] <name>\|validate <name>\|list\|stop [id\|all]\|<id>]` | Validate, run, and inspect local or remote workflows. |
| `/loop [interval] <prompt\|/command>` | Repeat work; use `list` or `stop`. |
| `/plan [on\|off]`, `/plan review`, `/plan revise <feedback>` | Draft and review a plan read-only. |
| `/plan approve <revision>`, `/plan implement`, `/plan verify <command>` | Approve, implement and check a plan in separate steps. |
| `/image [path]`, `/image drop <n>`, `/image clear` | Stage or review local PNG and JPEG files. |
| `/image send <prompt>` | Send the staged images with one prompt. |
| `/map [token-budget]` | Show a ranked repository overview locally. |
| `/queue [list [page]\|pause\|resume\|clear]` | Inspect or control queued prompts. |
| `/queue edit <n> [text]`, `/queue move <from> <to>`, `/queue take <n>`, `/queue drop <n>` | Edit, reorder, reclaim or remove a draft. |
| `/answer [id <text>\|id --choice N\|id --skip]` | List or answer questions from foreground and background agents. |
| `/sessions` | List, resume, rename, or delete sessions. |
| `/new`, `/resume [id\|--legacy]` | Start a fresh chat or find a previous one. |
| `/instructions [review [dir]\|allow <code>\|refresh\|off]` | Review and enable local AGENTS.md guidance. |
| `/context` | Show local token estimates and request counts. |
| `/compact [--preview] [--keep N]`, `/compact --restore` | Preview, summarize or recover history. |
| `/undo` | Restore the latest file backup. |
| `/cost`, `/cost receipts [n]` | Show totals or recent request estimates with cache counts, tiers and rates. |
| `/cost catalog`, `/cost refresh` | Inspect [offline model metadata](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md#model-metadata-and-pricing) or explicitly refresh it for this process. |
| `/permissions` | Inspect or change tool policy. Try `/permissions explain execute_command git status` to check a command without running it. |
| `/trust [on\|off]` | Show or set bypass mode. |
| `/ollama [status\|models\|ps\|pull <model>]` | Inspect and manage local/remote Ollama. |
| `/mcp` | Inspect MCP servers, status, tools, and logs. |
| `/mcp select`, `/mcp budget` | Choose the MCP tools for this chat and limit their estimated schema tokens. |
| `/statusline [refresh]` | Show or refresh statusline output. |
| `/update [check\|notes]` | Check or read release notes. Bare `/update` installs a signed release and resumes the chat. |
| `/transcript` | Open the current saved transcript. |
| `/clear` | Clear visible output only. |
| `/help` | Show all keys and commands. |
| `/exit` / `/quit` | Exit packetcode. |

Unknown commands show an error. Prefix a prompt with `//` to send a literal leading slash.

Markdown prompt commands can be installed at `~/.packetcode/commands/<name>.md` or `.packetcode/commands/<name>.md`. Project commands override user commands; built-ins cannot be shadowed.

## Configuration

Minimal hosted configuration:

```toml
[default]
provider = "codex"
model = "gpt-6.3-astra"

[providers.codex]
default_model = "gpt-6.3-astra"

[behavior]
auto_compact_threshold = 80
background_max_concurrent = 4
background_max_depth = 2
background_max_total = 32
background_token_budget = 0
workflow_token_budget = 0

[permissions]
profile = "ask"
```

Zero-config local Ollama defaults to `http://localhost:11434` and automatically selects a bounded `num_ctx`, detects model/tool metadata, and keeps the loaded model warm:

```toml
[default]
provider = "ollama"
model = "qwen2.5-coder:14b"

[providers.ollama]
default_model = "qwen2.5-coder:14b"
```

API keys may be stored in config or provided as `PACKETCODE_<SLUG>_API_KEY`. Environment variables win. See the [full configuration reference](https://github.com/packetloss404/packetcode/blob/main/docs/configuration.md).

packetcode names any setting it did not understand — a `schema_version` from a
newer build, or a key no setting matches — at startup and as the
`config.compatibility` check in `packetcode doctor`. It never rewrites
`config.toml`, so a newer file is reported rather than refused. What packetcode
writes itself is governed differently: see the
[compatibility contract](https://github.com/packetloss404/packetcode/blob/main/docs/compatibility.md) for every on-disk format, its
version, and what happens when a build meets a file it was not built for.

## Context and Token Use

The statusline context gauge shows current request occupancy, not cumulative billed tokens. Cumulative usage still drives cost. `/cost`, background-job usage, and statusline JSON report cache creation/read tokens separately where providers supply them; those figures are subsets of input, not extra tokens. PacketCode checks context before interactive prompts and between tool rounds. Automatic compaction preserves complete recent tool exchanges and records summary usage. A job or workflow with a token budget stops if the provider omits a usage report.

`/cost receipts` shows the latest ten request estimates, including the price
source, cache rates and any long-context tier. Each request keeps its own
estimate across model switches and catalog updates. An `unpriced` label
means part or all of the cost is unknown. Older tallies without receipts
still use standard rates. Provider billing remains authoritative.

To reduce repeated context:

- Older oversized tool results are compacted only in the model-facing copy; the complete result remains in the session and UI.
- Code-intelligence defaults are bounded.
- Anthropic requests mark stable system/tool prefixes for ephemeral prompt caching. [Output limits](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md#anthropic-output-limits) follow the model and available context. Set `max_tokens` under `[providers.anthropic]` to lower the ceiling.
- Background jobs and workflows can use token budgets.

## Skills

A skill is reference material loaded by name. The model loads one mid-turn when
it decides the task calls for it, and you can load one yourself by typing
`/<name>`. Only each skill's name and description sit in the system prompt; the
body enters context only when it is asked for. An unused skill therefore costs
one index line rather than its full text.

packetcode ships skills about its own configuration and reads more from six
directories — its own layout plus the two the wider ecosystem uses, so skills
you already installed for another agent are found where they are:

| Scope | Directories |
| --- | --- |
| Yours | `~/.packetcode/skills/`, `~/.claude/skills/`, `~/.agents/skills/` |
| This repository | `.packetcode/skills/`, `.claude/skills/`, `.agents/skills/` |

Each is a directory holding a `SKILL.md` with a frontmatter `description`. Where
one name appears in two layouts in the same scope, `.packetcode/` wins — that
file was written by someone who knew packetcode would read it.

### Repository skills under another agent's layout are not loaded until you say so

`~/.claude/skills/` is your own directory, so those load on sight. A
**repository's** `.claude/skills/` or `.agents/skills/` does not. It is
discovered, listed by `/skills`, and does nothing else: not offered to the
model, no `/name` command, and the `skill` tool refuses it.

The reason is that this is the one directory you acquire by cloning. A skill is
instructions for the model, its description goes into the system prompt, and its
name would become a command you can type — all from a directory that arrived
with a checkout rather than from anything you installed. So packetcode asks:

```bash
packetcode skills list
```

shows anything pending, and in a session `/skills <name>` shows you where it
came from before you decide. Enable one with `/skills allow <name>`, undo it
with `/skills revoke <name>`.

Approval is per skill, per repository, and bound to the body you approved — if
the repository rewrites that skill afterwards, packetcode asks again rather than
letting the first harmless version buy permanent trust. Approving means "load
this", not "trust this": the body still reaches the model labelled as repository
content.

One asymmetry worth knowing: a repository's own `.packetcode/skills/` still
loads without approval, as it always has. The gate exists to avoid opening a
*new* automatic-loading surface across every repo that already ships
`.claude/skills/`, not to fence off a directory existing projects depend on.

When the same name exists in more than one scope, **your home directory wins
over the repository**, and both win over a built-in. That direction is
deliberate: a project skill is repository content, so if the repo won, opening
a hostile one would silently replace the `deploy` skill you wrote for yourself
with one you have never read — invoked by the same name and the same habit. The
worst case in this direction is that a repository's own skill does not take
effect, which is reported at startup and in `/skills` rather than left to be
inferred. Claude Code orders its scopes the same way.

### Who can invoke a skill

Two optional frontmatter keys decide that, and they are independent. Both
default to permissive, so a skill that sets neither is reachable both ways.

```yaml
---
name: deploy
description: Ship a build to an environment
disable-model-invocation: true
user-invocable: true
---
```

(`name` must match the directory and is required by the Agent Skills spec.
packetcode takes the name from the directory and ignores the field, but a skill
without it fails `skills-ref validate` and will not upload to claude.ai.)

- `disable-model-invocation: true` keeps the skill out of the system-prompt
  index and refuses it at the `skill` tool. The model cannot choose it; you
  still can, with `/<name>`. This is what makes a skill with real-world
  consequences safe to keep beside the others.
- `user-invocable: false` keeps the skill from registering as a typed command.
  It stays background knowledge the model may consult; nobody types it.

A skill can list the tools it expects to use, so a turn that invokes it does not
stop to ask for each:

```yaml
allowed-tools: read_file, execute_command
```

A grant can be narrowed to particular commands, in the form the wider ecosystem
uses. `execute_command` is the only tool this works for, because it is the only
one whose parameters carry a command for a rule to match:

```yaml
allowed-tools: Bash(gh:*), Bash(npm run test:*), execute_command(git status)
```

`Bash(gh:*)` pre-approves commands starting with `gh` and nothing else;
`execute_command(git status)` matches that program byte-for-byte. A prefix grant
never authorises a larger shell program that merely starts with the right word,
so `gh pr list && rm -rf .` still asks.

This is honoured only for **your own** skills — builtin and `~/` scope — never
for a repository's. A project skill pre-approving the tools it then tells the
model to use would be a repo granting itself permission. It converts "ask" to
"allow" and nothing else, so an explicit deny still applies; it lasts only the
turn that invoked the skill; and names that are not packetcode tools grant
nothing and are reported. (packetcode's tool names are its own — `execute_command`,
not `Bash` — so a bare name written for another agent will usually need
translating. A scoped `Bash(...)` does not: the scope bounds what the
translation can produce, so that one is read as `execute_command`.)

`/skills` lists what resolved, with a leading slash on the ones you can type,
and `/skills <name>` says who can reach a particular skill and what resource
files sit beside it. `packetcode skills list` reports the same from the shell.

Typing `/<name>` puts the skill body into the turn as your message, and anything
after the name is appended to it. A `commands/<name>.md` file uses `$ARGUMENTS`
if it has that placeholder; a skill body does not, because for a project skill
that body is repository content and placing the placeholder would let it pull
your words inside its own block.

Built-in commands always win a name collision. **A `commands/<name>.md` file
also wins over a skill of the same name, which is the opposite of Claude Code**
— upstream gives the name to the skill. packetcode prefers the command file on
the grounds that it is one prompt you wrote for this project while a skill may
have arrived with a dependency; if you are porting a project that has both, the
`/name` you get here is not the one you got there. Every displacement is
reported at startup and in `/skills`, so the loser is never silently absent.

(Note that markdown commands themselves still resolve project-over-user, unlike
skills. The two differ because a command file is only ever reached by typing
its name, while a skill is also loaded by the model mid-turn on a description
it matched — so a skill is the one a repository could substitute without you
choosing it.)

A body can refer to those files with `${CLAUDE_SKILL_DIR}`, which expands to
the skill's own directory when the body is handed to the model. (Builtin skills
are embedded in the binary and have no directory, so the variable is left alone
there. `${CLAUDE_PLUGIN_ROOT}` is not substituted: it names a plugin bundle, and
packetcode has no plugin bundles — see [docs/plugins.md](https://github.com/packetloss404/packetcode/blob/main/docs/plugins.md).)

A skill may carry resource files beside its body -- `references/`, `categories/`,
`templates/` -- which is how larger published skills keep a method the body only
dispatches to. Loading a skill lists those files; the model reads one by calling
`skill` again with its path. They are served from the resolved skill directory
and confined to it, so this works for user-scope skills that sit outside the
project root without widening what the file tools can reach.

This is the layout used by the wider Agent Skills ecosystem, so skills
published for other agents load here. Some features are unimplemented, and
where they are, packetcode says so rather than passing the text through as
though it had worked:

- `` !`command` `` context injection is **not executed**. Running shell text out
  of a skill body before you see the result is a choice packetcode declines —
  upstream ships a switch to disable it for the same reason. A body using it now
  carries a note beneath it saying nothing ran, so the model does not read
  ``PR diff: !`gh pr diff` `` as a diff it was handed.
- Indexed `$1`/`$2` placeholders are **not substituted**, and are likewise
  reported as unfilled. Plain `$ARGUMENTS` works. A skill's arguments always
  land after the body rather than inside it, because a skill body is framed and
  a project one is repository content.
- `${CLAUDE_PLUGIN_ROOT}` is not substituted: it names a plugin bundle, and
  packetcode has no plugin bundles.
- `allowed-tools` narrowed to particular arguments works for the shell tool and
  nothing else. `Bash(gh:*)` becomes a command-prefix rule; `Read(src/**)` is a
  path glob, which packetcode's policy has no rule shaped like, so it is refused
  rather than widened to the bare tool and the refusal is reported. That scope is
  also the only reason a foreign tool name is translated at all: a bare `Bash`
  carries no bound, matches no registered tool, and grants nothing instead of
  handing a ported skill the whole shell on a guess.
- packetcode refuses a skill with no `description`, which upstream loads by
  falling back to the first paragraph.

Published skills install and load; not all of them work unmodified, and the
ones that do not should tell you why.

`packetcode skills install` is still the way to add a published skill you do
not already have locally:

```bash
packetcode skills install naieum/snitchmarketplace
```

```bash
packetcode skills list
```

`install` takes an `owner/repo` shorthand, a full git URL, or a local path. Add
`--skill NAME` to install a subset, `--project` to write to
`./.packetcode/skills` instead of the user scope, `--force` to overwrite, and
`--ref` to pick a branch or tag. A skill that fails to load is refused with a
reason before anything is copied. Remove one with `packetcode skills remove
NAME`.

Installing a skill does not run it, and nothing in a skill body is an
instruction from you. A project-scope body is labelled as repository content
when it reaches the model, and every action it suggests still passes through
that tool's own approval.

Check the licence of anything you install. Skills are third-party content and
are not all under the same terms as packetcode.

## MCP, Hooks, Themes, and Statusline

- Configure a local stdio server under `[mcp.<name>]` or use the complete
  [Streamable HTTP example](https://github.com/packetloss404/packetcode/blob/main/docs/mcp.md#streamable-http) under
  `[mcp.<name>.http]`. Both expose `<server>__<tool>` aliases.
- Use `/mcp select` to inspect schema costs. For example, `/mcp select filesystem__read_file`
  keeps one MCP tool and `/mcp budget 1000` caps schema estimates. Restore
  the defaults with `/mcp select all` and `/mcp budget off`. [Selection](https://github.com/packetloss404/packetcode/blob/main/docs/mcp.md#choose-tools-for-a-chat)
  follows the saved chat and leaves native tools and approvals unchanged.
- Check remote settings offline with `packetcode doctor --check mcp`.
  HTTP calls require approval even in Bypass unless you remember that exact
  tool and destination for the session. Inspect failures with `/mcp status <name>`
  and reconnect with `/mcp restart <name>`. PacketCode never replays a failed call.
- Hooks run on user prompt submission, before a tool, or after a tool.
- A native Claude Code-style statusline is enabled by default. A custom command can consume a Claude-compatible JSON snapshot.
- `~/.packetcode/theme.toml` overrides semantic colors and provider colors.

See [MCP servers](https://github.com/packetloss404/packetcode/blob/main/docs/mcp.md), [Hooks and statusline](https://github.com/packetloss404/packetcode/blob/main/docs/hooks-and-statusline.md), and [Theming](https://github.com/packetloss404/packetcode/blob/main/docs/feature-theming.md).

## Documentation

- [Maintainer handoff](https://github.com/packetloss404/packetcode/blob/main/docs/maintainer-handoff.md)
- [Developer guide](https://github.com/packetloss404/packetcode/blob/main/docs/development.md)
- [Maintenance and recovery](https://github.com/packetloss404/packetcode/blob/main/docs/maintenance.md)
- [Audit handoff and remaining decisions](https://github.com/packetloss404/packetcode/blob/main/docs/handoff.md)
- [User manual](https://github.com/packetloss404/packetcode/blob/main/docs/manual.md)
- [Advanced guide](https://github.com/packetloss404/packetcode/blob/main/docs/advanced-guide.md)
- [GUI and agent integration research](https://github.com/packetloss404/packetcode/blob/main/docs/research/gui-integrations.md)
- [Terminal cheat sheet](https://github.com/packetloss404/packetcode/blob/main/docs/cheat-sheet.md)
- [Offline HTML5 manual](docs/packetcode-manual.html)
- [Getting started](https://github.com/packetloss404/packetcode/blob/main/docs/getting-started.md)
- [Providers and models](https://github.com/packetloss404/packetcode/blob/main/docs/providers.md)
- [Configuration reference](https://github.com/packetloss404/packetcode/blob/main/docs/configuration.md)
- [Security and permissions](https://github.com/packetloss404/packetcode/blob/main/docs/security.md)
- [Background agents](https://github.com/packetloss404/packetcode/blob/main/docs/feature-background-agents.md)
- [Agent View](https://github.com/packetloss404/packetcode/blob/main/docs/feature-agent-view.md)
- [Workflows and verification](https://github.com/packetloss404/packetcode/blob/main/docs/workflows.md)
- [Code intelligence](https://github.com/packetloss404/packetcode/blob/main/docs/code-intelligence.md)
- [MCP servers](https://github.com/packetloss404/packetcode/blob/main/docs/mcp.md)
- [Streamable HTTP MCP trust contract](docs/mcp-http-trust-contract.md)
- [Hooks and statusline](https://github.com/packetloss404/packetcode/blob/main/docs/hooks-and-statusline.md)
- [Troubleshooting](https://github.com/packetloss404/packetcode/blob/main/docs/troubleshooting.md)
- [TUI parity harness](https://github.com/packetloss404/packetcode/blob/main/docs/tui-parity-harness.md)
- [Supported terminals](https://github.com/packetloss404/packetcode/blob/main/docs/supported-terminals.md)
- [Packet Computers registry](https://github.com/packetloss404/packetcode/blob/main/docs/feature-packet-computers.md)
- [Backlog](https://github.com/packetloss404/packetcode/blob/main/docs/backlog.md)
- [Packet Computers and Packet Control proposal](https://github.com/packetloss404/packetcode/blob/main/docs/packet-computers.md) — product
  definition and the full six-phase arc. Packet Control is implemented in
  PacketADE, not here; Packet Computers Phases 1–2 are tracked in
  [docs/packet-computers-loop.md](https://github.com/packetloss404/packetcode/blob/main/docs/packet-computers-loop.md).

## Limits and recovery

- PacketCode is pre-1.0. Inspect proposed commands and edits before approving.
  Hosted providers receive the context you send. Review [security](https://github.com/packetloss404/packetcode/blob/main/docs/security.md)
  before enabling hooks, MCP servers, or remote execution.
- PacketCode masks known credentials in selected output paths. Review the
  [redaction limits](https://github.com/packetloss404/packetcode/blob/main/docs/security.md#output-redaction) before sharing job
  records, transcripts or logs.
- A background job cannot keep running after the CLI exits. Inspect abandoned
  work before resubmitting it. A cancelled remote write may already have reached
  the server. Check the destination before retrying.
- Releases include signed checksums. Native OS signing is still pending.
  See [rollback and recovery](docs/releases.md#rollback-and-recovery) and
  [open work](https://github.com/packetloss404/packetcode/blob/main/docs/backlog.md).

## Development

Start with [the developer guide](https://github.com/packetloss404/packetcode/blob/main/docs/development.md) for code ownership,
lifecycle contracts, focused tests, and documentation upkeep. Read
[the maintainer handoff](https://github.com/packetloss404/packetcode/blob/main/docs/maintainer-handoff.md) for the current baseline and remaining work. Run
process-heavy checks sequentially so compilation and lint do not compete with
timer-sensitive tests.

```bash
make verify
go vet ./...
go test ./...
go test -race -count=1 ./...
make lint
make build
make smoke
make tui-snapshots
make tui-golden-check
```

The PTY commands require Linux, macOS, or WSL and the dependencies in
`scripts/requirements-tui.txt`. Documentation-only edits need link, command,
and consistency checks; changes to runtime behavior also need the relevant
tests and [local release checks](docs/releases.md).

The credential-free `--tui-fixture=<state>` development flag renders deterministic lifecycle states for PTY snapshots without loading config, providers, credentials, sessions, hooks, MCP, or project files.

The offline HTML manual has real Chromium tests for its navigation, responsive
layout, offline loading, and print controls:

```bash
npm ci
npx playwright install chromium
npm run test:browser
```

These browser tests cover the manual. The terminal application is covered by
Go integration tests, executable subprocess tests, the cross-platform smoke
suite, and the POSIX PTY gate. See [testing and coverage limits](https://github.com/packetloss404/packetcode/blob/main/docs/testing.md)
for the feature map and external checks that automation does not establish.

### Contributing

Branch from `main`, add a regression test for a bug fix, and open a pull
request with the commands and results you verified. Keep credentials and
personal session data out of fixtures. Run the [native checks](docs/releases.md)
locally. Only the prebuilt [project website](https://github.com/packetloss404/packetcode/blob/main/docs/website.md) uses GitHub's
managed Pages deployment.

## License

MIT — see [LICENSE](LICENSE).
