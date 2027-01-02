# packetcode User Manual

packetcode is a keyboard-first coding agent that runs in your terminal. It keeps your conversation, tool approvals, provider and model controls, background agents, and saved sessions in one interface while leaving completed output in normal terminal scrollback.

This manual starts with the shortest path to a useful session, then introduces the more powerful features as you need them.

## 1. Install and Start

Prebuilt executables are available for macOS (Apple silicon and Intel), Linux
(x86-64 and ARM64), and Windows (x86-64 and ARM64). You do not need Go to run a
release download.

For releases after v0.6.3 both installers require OpenSSH with
`ssh-keygen -Y` support to verify the download. On Windows, install the
OpenSSH Client optional feature if it is missing.

### macOS or Linux release install

The installer detects your operating system and architecture, verifies the
archive checksum, and installs into `/usr/local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/packetloss404/packetcode/main/install.sh | bash
```

To install into your user path without `sudo`:

```bash
curl -fsSL https://raw.githubusercontent.com/packetloss404/packetcode/main/install.sh | INSTALL_DIR="$HOME/.local/bin" bash
export PATH="$HOME/.local/bin:$PATH"
```

Keep that directory on `PATH` in your shell profile for future terminals.
Verify and launch from your project directory:

```bash
packetcode --version
packetcode
```

### Windows release install

```powershell
& ([scriptblock]::Create((Invoke-WebRequest https://raw.githubusercontent.com/packetloss404/packetcode/main/install.ps1).Content))
& "$env:LOCALAPPDATA\Programs\PacketCode\bin\packetcode.exe" --version
& "$env:LOCALAPPDATA\Programs\PacketCode\bin\packetcode.exe"
```

The default install directory is `%LOCALAPPDATA%\Programs\PacketCode\bin`.
Add it to `PATH` to use `packetcode` without the full path in future terminals.
The [README](../README.md#download-a-binary-directly) lists all six downloads;
the [release guide](releases.md) explains checksum and signature verification.

### Update PacketCode

From v0.9.1 or earlier, rerun the installer once v0.10.0 is available.
Keep the original installation directory and omit the version pin.
Check `packetcode --version` and restart older windows to pick up the
shared file safeguards.

The TUI shows a short notice when a newer stable GitHub release is available.
Use `/update check` for a fresh check, `/update notes` to read the latest
notes, and `/update` to verify and install. Finish active tasks and resolve
queued prompts and attachments first. Esc cancels during download.
PacketCode restarts in the same terminal with the saved session ID.
It never resends the last prompt. If you type a draft while installing,
PacketCode keeps the draft and shows how to restart manually. It also stays
open if a restart would drop an ask or deny rule set during the session.
If the saved chat disappears, copy any needed text before closing. If a job
is marked `UNSAVED`, repair storage and run `/jobs retry`. This retries the
save without starting the job again.

`packetcode update`, `packetcode update check` and `packetcode update notes`
work in the shell. A shell update takes effect on the next launch.
Set `PACKETCODE_NO_UPDATE_CHECK=1` to disable the daily background check.
For system installs and rollback see [self-updates](releases.md#self-updates).

### Build from source

Building from source requires Go 1.26.0 or newer. Use Go 1.26.12 or newer for
the current standard-library security fixes. Local releases pin 1.26.12. The language minimum remains 1.26.0.

```bash
make build
./bin/packetcode
```

On Windows PowerShell:

```powershell
$commit = git rev-parse --short HEAD
go build -trimpath -ldflags "-s -w -X main.version=dev -X main.commit=$commit" -o bin/packetcode.exe ./cmd/packetcode
.\bin\packetcode.exe
```

Run packetcode from the project directory you want it to work in. If the directory belongs to a Git repository, packetcode uses the repository root as its working boundary.

### First-run setup

Run `packetcode` without options. If you have no default provider, setup opens.

1. Enter the number beside your provider.
2. Enter an API key if prompted. Setup validates the provider before listing models.
3. Enter a model number or exact model ID. You can also type part of a name to filter the list. Press `Enter` to choose the first visible model.

The `Saved. Active` line confirms the provider and model. Packetcode saves
them and any key you enter in `~/.packetcode/config.toml`. A key supplied by
the environment or `.env` stays outside that file. On POSIX systems the file
mode is `0600`. Windows protection follows the account's inherited ACLs.

For an OpenAI Codex-enabled ChatGPT plan, sign in with the official Codex CLI first:

```bash
codex login
packetcode --provider codex
```

Choose **Sign in with ChatGPT** during `codex login`. packetcode reuses `~/.codex/auth.json`; no API key is pasted into packetcode.

For a local Ollama model:

```bash
ollama serve
packetcode --provider ollama
```

### Startup options

```text
packetcode
packetcode --provider codex
packetcode --provider codex --model gpt-6.3-astra
packetcode --resume <session-id>
packetcode --permission-mode ask
packetcode --permission-mode accept-edits
packetcode --permission-mode auto
packetcode --permission-mode read-only
packetcode --trust
packetcode --version
packetcode doctor
packetcode doctor --json
packetcode run --permission-mode read-only --json "summarize this repository"
packetcode skills list
packetcode acp
packetcode sugar login
```

`--provider` and `--model` override the saved default for this launch. Choose `--resume ID` for a specific chat or `--continue` for the latest nonempty chat in the current workspace. `--trust` starts in Bypass Permissions mode, so use it only in a project you trust.

Run `packetcode` to open the TUI. The v0.9.1 release includes `run` for a
headless turn, `doctor` for diagnostics, `skills` for Agent Skills, `acp` for
the local stdio server and `sugar` for Sugar sign-in. The upcoming v0.10.0
adds `update` for signed updates, `trial` for comparing Go tests, `config diff`
for previewing configuration changes and `plugin` for local extension packs.
Run `packetcode --help` to see the commands available in your build.

### Headless execution

Use `run` from scripts, CI, benchmarks, or another agent:

```text
packetcode run [--provider NAME] [--model MODEL] [--permission-mode MODE] [--resume ID | --continue] [--json | --jsonl] <prompt...>
```

It shares provider, session, tool, policy, MCP, and compatibility setup with the
TUI and ACP paths. The prompt must be positional; stdin, `--trust`,
`--computer`, and an ephemeral-session mode are intentionally absent. If a tool
needs interactive approval, the run fails closed with exit 3 instead of
approving or hanging. Cancellation exits 130. Plain stdout is the sanitized
final response only. `--json` writes one `schema_version: 1` object containing
`ok`, session/provider/model identity, output, `elapsed_ms`, per-run
input/output/cache usage, and `error` on failure.

Failures after session creation include the session ID and an interactive
`packetcode --resume ID` recovery command on stderr. Open it from the same
directory to review saved history before continuing. Completed tool actions
are not rolled back, and recovery does not automatically repeat the prompt.
Approval-blocked runs need an interactive decision; changing to a broader
permission mode is not required to inspect the saved session.

### JSON Lines progress

```text
packetcode run --permission-mode read-only --jsonl "summarize this repository"
```

Choose either `--jsonl` for progress or `--json` for one document. With
`--jsonl`, parse stdout one UTF-8 JSON object per line. Keep stderr separate.
Every object has `schema_version` (1), `sequence` (starting at 1), `type` and
`elapsed_ms` since the start of this run. Ignore additional fields.

| Event | Meaning |
| --- | --- |
| `run.started` | The command accepted the arguments. |
| `session.started` | Setup succeeded. Records `session_id`, `provider` and `model`. |
| `response.started` | The model began a possible answer. This can recur after a tool call. |
| `tool.proposed`, `tool.approved`, `tool.rejected`, `tool.completed` | Match by `tool_index` within the run. The `tool` field shows an allowlisted name or `other`. Completion includes `ok`. |
| `usage` | One provider request. `usage` contains token counts and `quote`, when available, describes the local USD estimate. Check `quote.known` before treating the value as complete. |
| `usage.unconfirmed` | A request lacks a trustworthy final receipt. Its cost is unknown. |
| `result` | Final `ok`, `exit_code`, aggregate `usage` and available session identity. Only success includes `output`. Failure includes `error_kind` and a safe description in `error`. |

For totals use `result.usage` once. Adding the individual events again would
double count. Progress omits prompts, reasoning, raw tool inputs and results.
Treat a successful answer as potentially private. A missing `result` means
the stream is incomplete. Check the saved session before retrying.

Success exits 0. Setup or run failures exit 1 (`setup_failed`, `run_failed`,
`timeout` or `usage_unconfirmed`). An unavailable approval exits 3
(`approval_required`) and cancellation exits 130 (`canceled`). Invalid flags
exit 2 before the stream starts.

## 2. Your First Conversation

Type a request at the bottom prompt and press `Enter`:

```text
Explain how this project is structured.
```

packetcode can inspect the repository, search code, edit files, execute
commands, load skills, maintain a per-session todo list, and fetch bounded
HTTP(S) evidence. Fetched content is explicitly untrusted, blocks private and
loopback targets by default, and is capped by redirect, header, body, and time
limits. Actions run immediately, ask for approval, or are denied according to
the permission mode shown in the footer.

A good first editing request is specific about the outcome and verification:

```text
Add validation to the signup handler and run the focused tests.
```

Completed turns move into your terminal's normal scrollback. The small live area at the bottom is reserved for the current response, tool activity, prompt, context gauge, and permission mode.

### Everyday keys

| Key | Action |
| --- | --- |
| `Enter` | Send the prompt. |
| `Ctrl+J` or `\` then `Enter` | Insert a portable newline; `Alt+Enter` also works when Alt is reported distinctly. While completion is open, `Ctrl+J` moves its selection instead. |
| `\` then `Enter` | Portable newline fallback. |
| `Shift+Enter` | Insert a newline only when the terminal maps it to `Ctrl+J`; otherwise use a portable fallback. |
| `Up` / `Down` | Recall prompt history when the caret is on the first/last visual input row. |
| `Shift+Tab` | Cycle Manual → Accept Edits → Auto → Plan. |
| `Left` on an empty, idle prompt | Open Agent View. |
| `Ctrl+P` | Open the provider picker. Inside a picker or completion list, move up one row. |
| `/model` | Open the model picker; `Alt+M` also works when Alt is reported distinctly. |
| `Ctrl+C` | Cancel active work, close an idle picker or workspace, clear a draft, or quit from an empty prompt. |
| `Ctrl+D` | Quit from an empty prompt. |
| `Ctrl+L` | Clear visible output while keeping the saved session. |
| `Esc` | Clear transcript search or close the open view. In an approval prompt it selects **Reject this request**. |
| `/` in a transcript | Search across soft wraps without matching case. Enter keeps results, `n` or `N` moves between occurrences, and `G` or End follows the latest output. |

The input grows to multiple rows as needed. Its default maximum height is 10 rows and is configurable with `max_input_rows`.

### Coding output

During a turn, `Working…` indicates that the model is active. PacketCode
groups consecutive successful reads, searches, directory listings and symbol
lookups into one line such as `2 reads · 1 search`. Running commands show
the latest three lines. Long successful command results keep the beginning
and end. Review findings, diffs, approvals, diagnostics, failures and the
final answer remain visible.

After a multi-step turn, the recap counts distinct paths edited by the file
tools and commands run, including failed commands. Changes made inside a
shell command are outside the file count. A successful command only
indicates a successful exit.

- `/reasoning` shows the current provider summary setting. Summaries default
  to off. `/reasoning concise` displays up to 240 characters per response,
  followed by an ellipsis for longer summaries. `/reasoning detailed` shows
  the full provider summary. A model that supplies no summary stays quiet.
- `/verbose` toggles detailed tool results. For compatibility, it can show
  older providers' reasoning traces until you explicitly select a summary
  setting. Use `/reasoning off` with `/verbose on` for detailed tools alone.
- `/verbose off` restores the default. The choice lasts until PacketCode exits,
  including across `/clear` and `/resume`. It does not rewrite scrollback.
- `/transcript` opens saved messages and tool output for inspection.

This affects the display only. Model effort, context, billing and saved
session data are unchanged. Agent View shows activity without streaming
reasoning into the job list.

### Multiline prompts

Use `\` followed by `Enter` for a newline in every input state. `Ctrl+J` is convenient while completion is closed; `Alt+Enter` also works when the terminal reports Alt distinctly. For example:

```text
Review these areas:
- authentication
- error handling
- tests
```

`Shift+Enter` works only in terminals that map it to `Ctrl+J`. Bubble Tea v1 cannot safely distinguish a true `Shift+Enter` event from ordinary Enter, which is why the portable alternatives remain authoritative.

### File mentions with `@`

Type `@` at a token boundary to search project files. Continue typing to narrow the list, select a match, and send the prompt normally:

```text
Compare @internal/app/app.go with @internal/jobs/manager.go and explain the handoff.
```

When you send the prompt, Packetcode attaches a bounded excerpt of each
selected project file. It checks both the name you typed and the resolved
symlink target. A mention of `.env` or `.env.*` stays in the prompt as
text without the file contents. The exceptions are `.env.example`,
`.env.sample`, `.env.template` and `.env.dist`.

Completion skips protected names and paths the `@` syntax cannot represent,
such as names with spaces. Ask the agent to use `read_file` for a path
with spaces. Attaching the same large file repeatedly consumes context
each time.

### Share a screenshot

Save a screenshot or other PNG or JPEG inside the local project. Select
a [supported model](providers.md#image-input) marked `/image` in the model
picker. Wait for foreground work to
finish, stop loops and resolve queued prompts first.

```text
/image screenshots/before.png
/image screenshots/after fix.png
/image
/image send Compare the spacing and identify any regressions.
```

Each path is relative to the current project. Spaces are allowed. PacketCode
reads and re-encodes the pixels when staging. Later disk edits leave that
snapshot unchanged. Use `/image drop 2` to remove the second entry or
`/image clear` to discard the draft. Up to four files are allowed, each
at most 4096 pixels per side and 4 MiB on disk. Their re-encoded total must
fit within 4 MiB. Hidden paths, links and remote workspaces are excluded.

Check the listed provider and model before sending. Visible secrets in the
pixels remain visible to the provider. A plain prompt sends no images.
`/image send` shares the staged images for one turn, including any enabled
native token count and tool follow-ups. Provider charges can apply on each
request. Changing the destination requires restaging. Switching chats clears
the draft. The prompt and model replies are saved, including any text the
model reads aloud from the image. Image bytes stay out of saved sessions.
Reattach after cancellation or when the model needs the image again.

### Map a repository

Run `/map` for a local overview or `/map 4096` for a larger one. The
command shows ranked paths and declarations with line numbers without
sending them to a model. Press `Ctrl+C` to cancel. The agent can also call
`repo_map`, in which case its output goes into the model context.

The budget accepts 128–8192 units and defaults to 2048. PacketCode reserves
one token per UTF-8 byte, including the heading, as a conservative estimate.
The map samples source files and omits hidden, ignored, dependency and build
paths and symlinks. Git is required to apply ignore rules in a Git checkout
or a project containing `.gitignore`. Use `read_file` or `list_symbols` for
details. Remote targets have no repository map.

### Search the web

Set `PACKETCODE_BRAVE_SEARCH_API_KEY` in the environment or a private
PacketCode `.env` and restart. This optional key enables `web_search`
alongside `fetch`. Ask a normal question such as “Find the official Go
release notes for this version and cite the relevant section.”

The default permission profile asks before the query leaves your machine.
Check the destination and wording for private information. The read-only
profile denies search. Bypass and explicit allow rules can permit it
automatically. Brave receives the query and search settings and may charge
for the request. No result page is fetched automatically. Treat source
links and snippets as untrusted evidence.

The selected model and configured post-tool hooks can see the result.
PacketCode shows source URLs and keeps raw results only for current-turn
follow-ups. The search query and final answer, including citations, may
remain in the transcript. Background agents cannot search or fetch pages.

### Slash-command completion

Type `/` to open command completion. Use arrows, `Ctrl+N`/`Ctrl+P`, or `Ctrl+J`/`Ctrl+K` to move, `Tab` to accept, and `Esc` to dismiss the popup without losing what you typed.

To send a normal prompt that begins with a slash, start it with two slashes:

```text
//explain why this is not a command
```

The model receives `/explain why this is not a command` as ordinary prompt text.

### Queue another prompt while work is active

Submitting a prompt during an active turn or compaction queues it instead of interrupting the current work:

```text
/queue
/queue pause
/queue move 2 1
/queue edit 1
/queue edit 1 Include the Windows tests too
/queue take 2
/queue drop 2
/queue resume
/queue clear
```

Choose an operation using the numbers in `/queue`. Use `/queue list 2`
for the next 20 entries. Moving a prompt changes the numbering.

- `/queue pause` holds unsent prompts while the current turn finishes.
- `/queue edit 1` pauses the queue and fills the input with an edit command.
  Change the text after the number and press Enter to save. The original stays
  queued until then. Supply replacement text directly to edit in one step.
  For a skill or custom command, keep the same command name.
- `/queue take 2` removes the second prompt, puts the original text in the
  input bar and pauses any remaining entries. Edit or clear the draft there.
- You can drop automatic loop, goal and plan entries. They cannot be edited,
  reclaimed or moved. You cannot move other prompts across them.

Failure or cancellation pauses unsent drafts in memory. Cancelling a token
count keeps the prompt being counted. An interrupted agent turn might have
changed files, so PacketCode never replays it automatically. New prompts
join the paused queue. Use `/queue resume` when idle to continue or
`/queue clear` to discard the queue. Drafts expire when PacketCode exits.
After a failed automatic summary, resuming skips that summary once for the
affected prompt. To free space first, run `/compact --keep 4`.

### Answer an agent's question

An interactive agent can ask for clarification with `ask_user`. This also
works for read-only jobs. Each question shows its ID, source and up to eight
choices. List pending questions with `/answer`. For the displayed ID `q1`,
choose one of these replies.

```text
/answer q1 Keep the existing names
/answer q1 --choice 2
/answer q1 --skip
```

Text is literal, including `@file` references. Use `/answer q1 -- --keep 4`
for a reply starting with `--`. Replies stay out of Up/Down recall but the
requesting transcript, provider and configured post-tool hooks can see them.
Never include secrets. A reply grants no tool
permissions. Skipping or waiting five minutes ends the requesting turn or
job. Use `Ctrl+C` to cancel a foreground turn or `/cancel <id>` to stop a job.

### Steer an active turn

While PacketCode works, type a correction and press `Tab`. Completion still
takes priority when its popup is open, and `Tab` reviews a waiting approval
before it steers. You can also submit
`/steer use the existing helper and keep the public API unchanged`. Steering
uses literal text, including any `@` references, and runs the prompt hook.
The agent finishes the current response and tool batch before taking the
correction. A correction can trigger a follow-up request even if the last
response contained an answer. Use `Ctrl+C` to stop work that must not proceed.
Unapplied corrections are reported when the turn ends. Use Up to recall them.

On supported provider requests, the foreground indicator counts down to
the next automatic retry after throttling. A quota or billing rejection
stops retries. If the server supplies a valid `Retry-After`, a terminal
notice can show its suggested retry time in local time. This is separate
from the monetary estimate in `/cost`.

### Side questions and forks

Use `/btw What is a cache read?` during a turn or while idle. One separate,
potentially billable request goes to the active model with the literal
question and up to eight recent user or assistant text excerpts. The normal
prompt hook runs. PacketCode supplies no tools, tool results or reasoning,
and does not expand `@file` references in the question. The answer and its
usage appear separately. Neither becomes a message in the main session.
Cancel with `/btw --cancel`. The timeout is two minutes.

When idle, `/fork` creates and switches to an independent copy of the
current conversation. Supply a full session ID or unique eight-character
prefix to copy a saved chat instead. The copy starts with its own usage and
cache identity. Switching between a fork and another chat clears session
approvals and bypass mode. Configured rules and session denials still apply.

`/fork --worktree` leaves the current session active. It creates a local Git
branch from committed HEAD and prints the directory and `packetcode --resume`
command for the new chat. Run that command in the printed directory. The
fork is bound to it. Uncommitted files stay in the original checkout. This
option needs a writable local Git workspace. Remote chats remain bound to
their original Packet Computer and workspace.

### Bounded goals

```text
/goal --turns 3 --tokens 50000 fix the parser --done-when parser tests pass
/goal status
/goal stop
```

By default a goal gets up to five foreground turns, each of which may
include several tool calls. Supply a specific completion check after
`--done-when`. The default asks the model to finish and verify its work.
Normal tool approvals still apply. The model reports progress and requests
another turn or reports completion or a blocker. Check its evidence before
relying on a completion claim.

PacketCode stops on a repeated progress report, a missing or invalid
decision, failure, cancellation, queued user input or an exhausted budget.
`--tokens` counts reported input and output from this goal, including tool
follow-ups and compaction. The check occurs between requests, so the last
request can exceed the budget. Missing usage stops a token-budgeted goal.
Use `Ctrl+C` to cancel the foreground operation or `/goal stop` to end the
goal. Goal automation lasts only for the current run.

### Inspect and review local changes

Run `/diff` in a local Git worktree. Filter by path, open the selected
patch with Enter, search with `/`, return with Esc and refresh with
`Ctrl+R`. A partially staged file has two rows. Scope the list with
`--staged`, `--unstaged` or `--untracked`. It covers the whole worktree
even from a subdirectory. Previews are limited to 256 KiB per file.
Git clean filters, text conversion and external diff drivers are disabled,
so some generated or filtered files can differ from your usual Git view.
Rename pairs appear as deletion and addition. The viewer makes no model call.

`/review` runs four read-only jobs and a synthesis job using the active
provider and model. These jobs can incur provider charges. They receive
a filtered local patch or the reviewers' findings, and may use read-only
tools. The built-in shortcut always uses the bundled review. Use
`/workflows run review` to run a workflow override.

- `/review` covers staged and unstaged changes under the current project.
- `/review --staged` checks the index. `/review --include-untracked` adds
  new, non-ignored files to the default review. Choose one scope.
- Add `--include-nits` for minor findings. The default asks for actionable
  issues introduced by the patch, with file references.
- The patch budget is 28 KiB across up to 64 entries. PacketCode reports
  skipped entries, including protected dotenv files, binary files and
  changes that do not fit. Inspect sensitive changes before sending them.
  Filtering cannot identify every secret.
- The synthesis job receives up to 7 KiB per reviewer. For longer replies,
  it sees the beginning, a notice marking the gap and the end. The chat
  lists each shortened reply by job ID. Open `/jobs <id>` for the full text.
- Press Esc during preparation to cancel. Once launched, use
  `/workflows <id>` for progress or `/workflows stop <id>` to cancel.
  The final summary points to the synthesis transcript.

### Check changes before sending

- [Compare a full configuration draft](p2-providers.md#review-a-configuration-draft)
  with `packetcode config diff <draft.toml>` or inspect a chat destination
  using `/provider preview <slug> [model]`.
- [Patch Trial](patch-trial.md) compares the same named Go tests in two
  local commits. Inspect the preview before running code from either revision.
- [Session health and workflow receipts](p2-workflows.md) show competing
  writes, cost differences, failure history and pending work.

### Preview evidence or review a revision

Use a local project path without spaces. Search terms rank matching lines,
paths and tests. A preview is local and requires `read_file` permission.
Check the displayed source for sensitive content before sending it.

1. Try `/evidence preview internal/agent cancellation`. Inspect the numbered
   excerpts, omissions, digests and estimated excerpt tokens. Use a narrower
   scope if a file or line was cut off.
2. Type `/evidence ask <id> How does cancellation reach the caller?` with
   the displayed code. The reviewed block accompanies one prompt and its
   tool follow-ups. File mentions in the question are literal. The saved
   prompt records a note and the question. Replies and tool output can
   still quote the source.
3. PacketCode checks references such as `[E001:L12-L18]` against the ranges
   sent. A range match alone cannot validate a claim.

For a static review, use `/repo-review plan . cancellation` in a Git checkout.
Only regular tracked files matching the displayed HEAD commit qualify.
PacketCode accepts verified Git line-ending conversions on Windows. Edits
and unverified conversions stay excluded. The plan lists exclusions,
ranges, component assignments and the job count. `/repo-review run <id>` starts up to four jobs grouped by directory,
then a synthesis job with a range manifest and up to 7 KiB per component
reply. They have no workspace tools or submit hooks. They cannot reproduce
failures. Check hypotheses against a test before acting. The prompts, including
source excerpts, are saved in job history. After interruption, make a new
plan to recheck sources and permissions. Use `/workflows <id>`, `/jobs <id>`
and `/workflows stop <id>` for inspection and cancellation.

The latest preview replaces the previous one. Sending rechecks the workspace,
session, model, policy and source. Changed input requires a new preview.
Both commands select at most 16 excerpts and 16 KiB total from up to 1,024
files and 8 MiB scanned. The 256 KiB file limit, ignore rules, protected paths,
generated-file marker and binary checks can leave gaps. Provider requests
can incur charges. The preview estimate excludes the question, prior chat,
system and tool instructions, and synthesis. PacketCode checks the projected
request locally before generation. A missing model limit on OpenRouter or
Sugar requires a catalog refresh. Native token-count endpoints and shadow
requests are disabled for reviewed evidence.

## 3. Permission Modes and Approvals

Permission policy decides which tools may run and when to ask first.
You can also [isolate local shell commands on Linux](#local-shell-sandbox).
By default, approved commands run with your account's access.

Without permission settings, local chat starts in **Auto**. It can edit
files and run shell commands without asking. Start with
`packetcode --permission-mode ask` for Manual, or save `profile = "ask"`
under `[permissions]`. Existing `balanced` profiles stay in Manual. Explicit
profiles also apply to `run`, ACP and SSH, which otherwise default to Ask.
The footer stays visible during work and retries. Use `/permissions` to
inspect any tool rules that override the mode.

| Footer mode | Config profile | What happens |
| --- | --- | --- |
| Manual | `ask` | Reads and searches run; edits, commands, MCP calls, and model-initiated `spawn_agent` calls ask. |
| Accept Edits | `accept_edits` | File writes and patches run; commands, MCP calls, and model-initiated `spawn_agent` calls ask. |
| Auto | `auto` | File edits and shell commands run; MCP and other approval-gated tools still ask. |
| Plan | `read_only` | Research tools run; mutations are denied and the model is told to propose a plan. |
| Read-only | `read_only` | Mutations are denied without asking the model to plan. |
| Bypass Permissions | `bypass` | Permission rules and remote MCP consent still apply. |

Press `Shift+Tab` to cycle the first four modes. It also works during an active turn, and a newly selected policy can resolve an approval already on screen. It does not interrupt a command that has already started.

An explicit `/spawn` is a direct user command and does not ask for a second spawn approval. Tools called inside that job still follow its permission policy; write-capable jobs remain isolated in worktrees.

Bypass is intentionally outside that cycle. Enable or disable it explicitly:

```text
/trust
/trust on
/trust off
```

Or use `packetcode --trust` at startup. Explicit deny rules continue to apply in Bypass mode.
Enabling Bypass while Plan is active exits Plan atomically; `/trust off`
restores the pre-Bypass profile (the profile that preceded Plan in that case)
and preserves session rules added before or during Bypass. An explicit
`/permissions profile ...` choice also exits Plan.

### Local shell sandbox

To let shell commands inspect a Linux checkout without changing it, add
this block to `~/.packetcode/config.toml`.

```toml
[sandbox]
profile = "read-only"
```

Restart PacketCode after changing the setting. Run
`packetcode doctor --check permissions` from your project root to test
the sandbox, then use `/permissions` to see the selected profile.

- `off` is the default. The shell can use the host environment and network.
- `read-only` mounts the checkout at `/workspace` and allows temporary
  writes under a private `/tmp`.
- `workspace-write` also allows changes to project files. Existing
  top-level Git and PacketCode metadata are mounted read-only.

Both active profiles isolate the network. They require an unprivileged
Linux user, namespace support, `openat2` and `/usr/bin/bwrap`. Minimum
bubblewrap versions are 0.11.1 for read-only and 0.12.0 for workspace-write.
An unavailable profile blocks execution. These profiles cannot run shells
on Windows, macOS or SSH targets.

The setting applies to local foreground and background shell commands,
job shells and `/plan verify`. Bypass mode keeps the sandbox active.
Shell commands can still read project secrets. Native file tools, hooks,
language servers, MCP servers and statusline commands stay outside this
boundary. See [security and containment limits](security.md#local-shell-sandbox).

### Approval menu

When packetcode asks before a tool action, choose:

1. Allow once
2. Allow exact command this session (shell), or allow this tool this session
3. Reject this request

Arrow keys and `Enter` work, as do `1`/`2`/`3` and the legacy `Y`/`A`/`N` shortcuts.

The menu never opens over a message you are writing, so typed letters cannot
answer it. A line above the composer shows how many approvals are waiting.
Press `Tab` to review them with your draft kept. If a completion popup is
open, close it first. Once you send or clear the message, the menu opens by
itself after a short pause in typing. Work that needs the approval stays
paused until you answer.

Page through long previews with `PgUp`/`PgDn` or `Ctrl+U`/`Ctrl+D`. Use
`Home`/`End` to jump to the first or last page. Paging leaves the decision
unchanged. Below 12 columns or 5 rows, enlarge the terminal or reject with `Esc`.
Remembered shell approval matches exact command text in any working directory;
other remembered approvals cover all arguments and paths for that tool.
Running jobs keep their existing policy. Use `/permissions` to inspect rules
or `/permissions reset` to revoke all session rules. Explicit denies still apply.

Inspect or change the session policy with:

```text
/permissions
/permissions profiles
/permissions profile ask
/permissions profile accept-edits
/permissions profile auto
/permissions explain execute_command
/permissions explain execute_command git status && git diff -- "docs/manual.md"
/permissions rule execute_command ask
/permissions rule filesystem__* deny
/permissions reset
```

Include the exact command after `execute_command` to check shell rules,
including remembered text, quoted arguments and compound commands. The
check uses the current foreground policy. It neither runs the command nor
grants permission. Omit the command for a tool-level explanation.

An `ask` rule for the `git status` prefix also prompts for
`echo ready && git status` in Auto and Bypass. A prefix allowance
only covers one simple command. If PacketCode cannot tell whether a
restricted command is present, it can ask for confirmation. See the
[shell matching rules](security.md#rules) and the
[ACP input review](audit/acp-stdio-2026-12-17.md).

Session changes do not rewrite your saved configuration. `/permissions reset`
revokes remembered and manually added session rules, exits temporary Plan or
Bypass state, and restores the policy loaded at startup.

Explicit deny rules are safety floors. Among other matching rules, the later
rule wins. Plan mode adds its own read-only floor, so an allow or ask rule
cannot authorize a mutating tool until Plan is exited.

### Plan before editing

Start a read-only investigation and inspect the draft.

```text
/plan on
Plan the migration and identify every affected file.
/plan review
/plan revise Include a rollback step
/plan review
/plan approve <revision>
/plan off
/plan implement
```

Bare `/plan` toggles the mode. Finish or cancel the foreground turn first.
Use the revision ID shown by `/plan review`. Revising the plan requires a new
review and approval. Approving records your decision without changing tool
permissions or starting work. `/plan off` restores your previous permission
profile. Review it before starting implementation, especially after bypass.

To verify a change, enter a local command. Read the exact command and
directory in the preview, then substitute the displayed single-use code
within two minutes. Even test commands can change files.

```text
/plan verify go test ./...
/plan verify --run <code>
/plan review
```

Plan approval never confirms a shell command. Each check requires its own
confirmation and remains subject to deny rules and hooks. Checks run only
in a writable local workspace. A shell sandbox can still prevent a test
from writing files or fetching dependencies. `Ctrl+C` cancels a check. Review shows
the six most recent distinct commands, their exit status and up to 2 KiB
of sanitized output each. Exit zero means that command passed. A nonzero
exit means it failed. Missing, interrupted and stale results are unverified.
Recheck after outside changes. Switching chats or exiting clears the plan,
approval and check history. The chat transcript remains available.

## 4. Providers, Models, and Reasoning Effort

### Built-in providers

| Slug | Authentication |
| --- | --- |
| `codex` | Existing official Codex CLI ChatGPT login. |
| `openai` | OpenAI API key. |
| `anthropic` | Anthropic API key. |
| `gemini` | Google Gemini API key. |
| `minimax` | MiniMax API key. |
| `deepseek` | DeepSeek API key. |
| `subq` | SubQ API key for Savant chat and tools. |
| `grok` | xAI API key. |
| `mistral` | Mistral API key. |
| `openrouter` | OpenRouter API key. |
| `ollama` | No key; reachable Ollama server. |
| `lmstudio` | Optional [local discovery](#lm-studio) of loaded models without a key. |

Custom OpenAI-compatible providers can also be declared in the configuration file.

### Add or switch a provider

Open the searchable provider picker with `Ctrl+P` or `/provider`. Type to filter and press `Enter` to select a row. Use `Ctrl+P` and `Ctrl+N` to move up and down. Press `Ctrl+A` on a provider row to set or update its API key. If an environment variable or `.env` already supplies the key, a new key saved in `config.toml` serves as a fallback.

Direct forms are:

```text
/provider codex
/provider anthropic
/provider add
/provider add openai
/providers
```

`/providers` is an alias that opens the provider picker. Switching saves the provider and model in the current session for `/resume` and sets the default for future launches.

For hosted providers, environment variables override keys stored in the configuration file:

```text
PACKETCODE_OPENAI_API_KEY
PACKETCODE_ANTHROPIC_API_KEY
PACKETCODE_GEMINI_API_KEY
PACKETCODE_MINIMAX_API_KEY
PACKETCODE_DEEPSEEK_API_KEY
PACKETCODE_SUBQ_API_KEY
PACKETCODE_GROK_API_KEY
PACKETCODE_MISTRAL_API_KEY
PACKETCODE_OPENROUTER_API_KEY
```

Custom slugs default to `PACKETCODE_<NORMALIZED_SLUG>_API_KEY` unless `api_key_env` is configured.

### Switch models

Open the model picker portably with `/model` (`Alt+M` also works when Alt is reported distinctly), or switch directly:

```text
/model gpt-6.3-astra
/models
```

`/models` is an alias that opens the picker. Type an exact model ID to highlight it ahead of longer matches. `Ctrl+R` refreshes the catalog and keeps your selection if it is still available.

A direct switch may need to fetch the provider’s catalog. During lookup,
`Esc` or `Ctrl+C` cancels it and pauses queued drafts. Use `/queue` to
review them and `/queue resume` to continue.

Use `/model --session` to open the picker for this chat only, or
`/model --session <id>` to try a specific model. In the picker, `Ctrl+T`
toggles the selection scope. Session-only choices survive `/resume` and
leave the saved provider default unchanged. An ordinary `/model <id>`
saves the new default.

### Model options for this chat

In `/model` highlight a model and press `Ctrl+O`. Select an option with
`Enter` to return to the list. Changing an option leaves the active model
alone. To switch, press `Enter` on the model itself.

- Codex and SubQ offer the reasoning levels available for the highlighted
  model. `/effort` shows the effective setting. Setting a level with
  `/effort` clears that model's chat override and updates the provider setting.
- Anthropic, SubQ and Ollama offer output ceilings where supported. A ceiling
  applies to each response, including tool follow-ups. Context and configured
  limits still apply. Reasoning can use part of the output allowance.

Choose **inherit** to restore a provider setting. Options are specific to the
chat and model, stay in memory until exit and do not affect background jobs.

### SubQ Savant

Use `/provider add subq` or set `PACKETCODE_SUBQ_API_KEY`, then select
`/provider subq`. From v0.10.0 the default is `subq-savant-1.5` with a
shared 4M-token window. If your key lacks access, use `/model subq-savant-1.4`.
Saved chats and explicit model selections keep their model. The moving
alias `subq-savant-latest` is also accepted. An empty catalog shows 1.5
as a fallback.
Run `/effort` to inspect the level or choose `low`, `high` or `max`.
The default is high. Cached tokens count toward context and reasoning
counts toward output. See [SubQ setup and privacy](providers.md#subq-savant).

### Codex reasoning effort

For Codex models that advertise reasoning controls:

```text
/effort
/effort low
/effort medium
/effort high
/effort xhigh
/effort max
/effort ultra
/effort persistent
/effort default
```

Bare `/effort` shows the current and available levels. Only levels advertised for the active model are accepted. The selection is saved under `[providers.codex]`; `default` (or `auto`) restores the catalog default. Wait for the current turn to finish, or cancel it, before changing effort.

Codex receipts identify subscription billing. PacketCode cannot assign a dollar amount to those tokens. ChatGPT plan limits still apply.

## 5. Sessions, Context, Cost, and Recovery

PacketCode creates and saves a session automatically. The statusline context gauge shows how many tokens the latest request and reply occupied. Cached input counts once. If a completed request lacks a token count, PacketCode estimates the missing part locally. Estimates affect the gauge and compaction decisions. Only provider-reported usage contributes to costs and job token budgets.

For [context diagnostics](testing.md#context-token-accounting), the session file keeps up to 32 recent samples of counts and flags. These samples contain no prompt or reply text. The conversation itself remains in the session transcript.

### Manage sessions

Use `/new` for a fresh conversation in this workspace. Open `/resume` and
type a name, ID or model to search. Linked worktrees have separate histories.
SSH history is scoped to the registered machine, endpoint identity and root.
`/resume --legacy` shows older unbound local chats. Check their contents
before using them in the current project.

Changing chats clears temporary grants, bypass, project guidance, loop and
goal state, todos and shell output handles. Deny rules remain in force.
Queued manual prompts stay with the old chat in memory until exit. Use
`/queue` and `/queue resume` after returning. Deleting a chat drops its drafts.

```text
/sessions
/sessions resume <id-or-unique-prefix>
/sessions rename Fix authentication race
/sessions delete <id-or-prefix> --yes
```

The list is newest first. Resume and delete accept a full ID or unique eight-character prefix. Renaming changes the current session. Deletion is irreversible and refuses to proceed without `--yes`; deleting the active session creates a replacement session first.

Background transcripts belong to their workers. Use `/jobs` to inspect
them or `/fork <full-job-session-id>` for a snapshot in a verified matching
workspace. A chat's short resume ID ignores job suffixes. Use the full
session ID for deletion when a prefix also matches job records.

You can also resume directly at startup:

```bash
packetcode --resume <session-id>
packetcode --continue
packetcode run --continue "Summarize the outstanding tests"
```

`--continue` skips empty, background job and unbound histories. It stops with
an error if no eligible chat exists. Choose either `--continue` or `--resume`.

### What survives a restart

From the same project, run `packetcode --continue --permission-mode ask`.
The [offline restart test](../cmd/packetcode/interactive_e2e_test.go)
checks these behaviors across two launches.

| Before closing packetcode | When you continue the chat |
| --- | --- |
| Switch with `/provider <name>`. | The chat opens on the selected provider and model, with earlier messages and usage intact. |
| Choose **Allow this tool this session** for `write_file`. | Files you approved remain on disk. The next write asks again. Choose **Reject this request** to leave the file untouched. |
| Set `/mcp select` and `/mcp budget`. | The selections and budget still apply to tools the server makes available at startup. |
| Press `i` on a completed job in `/agents`. | The result appears once in the chat and the job still shows `injected`. Other completed jobs stay separate. |

### Review project guidance

In a local interactive chat, `/instructions` shows the applicable `AGENTS.md`
files. Use `/instructions review` to inspect the quoted, redacted text from
the project root through the launch directory. For a different subtree, use
`/instructions review internal/app`. More specific guidance applies within
its directory. The chain is limited to 32 KiB and 32 nested directories.
Symbolic links and non-regular files are refused.

Type `/instructions allow <code>` with the displayed one-time code to send
that guidance with foreground prompts in this chat. This grants no tool
permissions. `/trust` controls bypass separately. Use `/instructions refresh`
to recheck files or `/instructions off` to disable guidance. A changed chain
is disabled before the next turn and requires a fresh review. Background
jobs, SSH, headless runs and ACP do not inherit the approval.

### Compact long conversations

```text
/context
/compact --preview --keep 15
/compact
/compact --keep 15
/compact --restore
```

`/context` estimates system instructions, saved history and tool schemas
locally. The history estimate includes only [reasoning eligible for replay](providers.md#reasoning-history-when-switching-models)
on the selected MiniMax model and endpoint. Reasoning from other providers,
summaries and older reasoning without a recorded origin stay local.
Compare these with the last recorded request. Cached tokens and
reasoning are subsets of those counts. `/compact --preview` shows the actual
cut without a model call, including any complete tool groups crossing it.

Each successful compaction saves one recovery copy inside the session file.
`/compact --restore` replaces the summary with the prior messages and keeps
later turns. It sends no requests, runs no tools and preserves charges. Stop
active goals and loops first. Restoring consumes the copy. The next compaction
can replace it. If the original exceeds 64 MiB of JSON or 16 MiB compressed,
PacketCode skips the summary request and keeps the original. A later disk
write failure can still leave a charge for a completed request. Deleting
the session also deletes its recovery copy.

Compaction summarizes older history while keeping complete recent exchanges. The default is to preserve 10 recent messages. Automatic compaction checks the configured threshold before interactive prompts and between tool rounds. If the next request would fill the window, PacketCode can keep a shorter tail with the latest complete tool exchange. A provider stall or Ctrl+C can interrupt a summary. Active summaries have no fixed two-minute limit.

To use [provider-native input counts](providers.md#native-input-token-counts), set `native_token_count = true` in `[behavior]`. This is off by default because each eligible interactive turn sends the pending input to the active provider in an extra request. PacketCode waits up to three seconds, then uses its local estimate if the count is unavailable. Ctrl+C cancels the pending turn.

Complete session history remains persisted even when older oversized tool results are reduced in the model-facing copy.

### Clear versus delete

`/clear` and `Ctrl+L` clear visible output but keep the saved session. `/transcript` opens the current persisted transcript. Deleting a session is the only one of these operations that removes its saved history.

### Cost

```text
/cost
/cost receipts 5
/cost catalog
/cost refresh
/cost reset
/cost reset --yes
```

`/cost` shows cumulative tracked API usage, including separate cache
creation/read counts where a provider supplies them. Cache counts are subsets
of input tokens. Reasoning counts are included in output. Resetting requires
`--yes` and clears the tally, daily history and recent receipts for every
open window. Totals include other windows as of this window's last request.

`/cost receipts` shows the latest ten requests across chats, jobs and side
questions. Choose 1–128 with `/cost receipts N`. Each receipt records the
UTC time, session, provider, model, token counts, price source and available
rates. Older estimates stay in the totals when receipts expire. An
`unpriced` label means at least one rate was missing. The dollar figure
alongside that label covers only the known portion.

`/cost catalog` shows the embedded metadata date and any refresh time.
`/cost refresh` requests public data from models.dev for this process only.
Reopen `/model` after refreshing. Existing receipts keep their recorded
estimates. See [pricing limits and overrides](providers.md#model-metadata-and-pricing).

`/stats` shows the last seven UTC days. Use `/stats 30` for a longer view
(up to 90 days). Each row counts reported input and output once. The model
breakdown includes cached input and the price estimate at receipt time.
Undated totals remain in `/cost`. Days with missing receipts and models
without known rates are labeled. The daily history in `cost-tally.json`
stores numeric totals and model identifiers without prompts or responses.

`/limits` shows the most recent foreground report for the current provider
and model when the transport exposes request or token limits. An unreported
limit means PacketCode has no figure. Values can become stale. The separate
monthly estimate combines locally recorded usage across all providers for
the current UTC calendar month. Missing receipts and unknown prices can
make it incomplete.

`/limits budget 25 80` saves a monthly USD budget and warns at 80% and 100%.
The warning level defaults to 80 and accepts 1–100. Each level warns once
per month in the running app. Warnings are advisory and never stop requests.
Use `/limits budget off` to disable them. Equivalent settings in `config.toml`
are shown below.

```toml
[behavior]
monthly_budget_usd = 25.0
budget_warning_percent = 80
```

### Undo the last file edit

```text
/undo
```

The native `write_file` and `patch_file` tools keep local undo backups.
Each session has a 128 MiB backup budget by default. If an edit would exceed
it, PacketCode refuses the edit before writing and retains existing backups.
Use `/undo` when appropriate, start another chat or increase
`[behavior].backup_max_bytes`. Git checkpoints for shell changes have a
separate budget.

`/undo` restores the latest edit and refuses to overwrite a changed file.
After `read_file`, a local native edit checks the file again just before
replacement. If an editor or formatter changed it, ask PacketCode to read
the file again and reconsider the edit. This check does not cover SSH,
shell writes or a concurrent change after the final check.

Local native tools and code intelligence share workspace path checks.
File reads require regular files. Native writes reject a destination that
is itself a symlink. Shell commands have their own sandbox settings.

`search_codebase` returns up to 50 matches by default, with a maximum of
500 and a 4 MiB match-text budget. `list_directory` defaults to 500 entries
and allows up to 2,000. When a result is truncated, narrow the path or
pattern before treating it as complete.

### Rewind a conversation

Finish running work, stop loops and resolve any queued prompts. Run
`/rewind`, choose the user message to go back **before**, then choose
Cancel, Conversation only, or the offered file recovery option. Cancel
is selected initially. The earlier messages open in a new session.
The original chat and its usage remain available through `/resume`.
Changing chats never restores files again.

### File recovery limits

Check the path list before confirming. Recovery can remove new files.
PacketCode checks recorded contents and permissions and refuses conflicts.
Local native edits use the backup stack. For approved foreground shell
commands, PacketCode compares eligible files before and after execution
and saves changed originals in a private Git repository. This covers file
creation, edits, deletes and renames, including changes from a failed command.
Edits by another program during the command can appear in the same preview.

- Scans cover the current local Git project, up to 10,000 paths and 32 MiB
  of eligible data. Shell recovery skips ignored untracked files, sensitive
  filenames, recognized secrets, symlinks and other non-regular files.
- Private Git storage retains up to 32 batches and 128 MiB in the running
  session. Restore verification has a 32 MiB budget. Check for an incomplete
  coverage warning and inspect the listed files carefully.
- Git commits, staging, remote files, background jobs and external effects
  stay outside recovery. Shell capture is suspended while a background shell
  is active. Stop active work before rewinding. Resuming, restarting or
  using `/undo` invalidates earlier file checkpoints.

### Local language servers

Ask PacketCode to check a file for type errors or find a symbol's definition
or references. The optional `lsp_diagnostics` and `lsp_navigation` tools use an
installed server for Go, Python, JavaScript, TypeScript, C, C++ or Rust.
Only approve launches in trusted projects. The server can run build tools.
Missing servers leave the built-in Go syntax checks available. Automatic
checks default to off. See [code intelligence](code-intelligence.md) for
server names, permissions and `auto_lsp`.

### Background shell commands

Ask the agent to run a watcher, server or build in the background. Check
the command and lifetime at approval. The command runs locally in the
current checkout and can continue across turns. Use the shell ID shown by
`/shell` to inspect or stop it.

```text
/shell list
/shell status <id>
/shell output <id>
/shell output <id> 0
/shell stop <id> --yes
```

Output defaults to the latest 8 KiB. Request a byte offset to page through
the retained 256 KiB per job. Four commands can run at once. The session
keeps sixteen recent records. A requested timeout can be up to 24 hours.
Switching sessions or exiting normally stops managed shell jobs. SSH,
headless runs and background agents do not offer these shell controls.

`/shell stop` first reports a stop request. Check `/shell status <id>`
for the shell's exit and the separate process tree cleanup result. If
cleanup is unconfirmed, descendants may still be running. For a foreground
turn, `Ctrl+C` shows what PacketCode is waiting for. A cancelled turn
confirms that the local turn ended. A remote service may still be working.

A foreground command retains up to 256 KiB inline. Larger results keep the
beginning and end and, when available, a handle for `read_tool_output`.
The local store defaults to 64 MiB. If the full output could not be kept,
PacketCode marks the missing range. See [shell security](security.md#shell-processes-and-command-output).

### Manage local worktrees

Run PacketCode at the repository root. `/worktree list` shows IDs for
managed job checkouts and conversation forks. Inspect the source checkout,
finish any running work and use a clean destination for apply or merge.

| Command | What the preview covers |
| --- | --- |
| `/worktree apply <id>` | Copy changes since the checkout's original base into the current working tree as unstaged edits. Includes new nonignored files and the current contents of partially staged files. |
| `/worktree merge <id>` | Fast-forward the current branch to the committed tip of a clean checkout. Divergent branches require manual review. |
| `/worktree cleanup <id>` | Remove a clean checkout and keep the Git branch. Local changes, ignored files and hidden index flags prevent cleanup. Close other sessions using that checkout first. |

Review the paths and branch. To confirm, repeat the same command with
`--yes` within five minutes in the same chat. PacketCode verifies the
registration and rebuilds the preview. A changed preview requires fresh
confirmation. Apply and merge leave the source checkout available. Cleanup
removes the path a fork uses for resume. Keep that checkout while you need
to reopen the fork.

Use Git directly for conflicts, transfers larger than 100 paths or a 16 MiB
patch, protected paths, symlinks, submodule changes and remote worktrees.

## 6. Background Agents and Jobs

Background agents are useful for independent research, reviews, or isolated implementation. They have their own provider calls, transcript, usage, and result lifecycle.

### Start an agent

```text
/spawn inspect the authentication flow for race conditions
/spawn --provider gemini --model gemini-2.5-flash audit the API handlers
/spawn --write implement the focused test fix
/spawn --computer production inspect the deployed service
/spawn --computer production --write migrate the app
```

Flags must come before the prompt. Use `--` before a prompt that starts with a flag, as in `/spawn -- --verbose is missing from the help text`.

An explicit `--model` takes priority. Otherwise PacketCode uses a matching background default or the active model for that provider. When you name a different provider, PacketCode uses its saved model or its built-in default if available. If there is no matching default, pass `--model`.

A normal `/spawn` job is read-only and shares the selected project root. A remote foreground session inherits its active Packet Computer; from a local session, `--computer <name>` selects a registered SSH computer. Each remote job owns a separate SSH/SFTP connection so parallel agents do not serialize behind one shell.

`/spawn --write` requires a Git repository and creates a separate worktree and branch from the current `HEAD`, locally or on the selected Packet Computer:

```text
~/.packetcode/worktrees/<repo-key>/<job-id>
branch: packetcode-job-<job-id>
```

Uncommitted changes from the foreground checkout are not copied into that worktree. packetcode does not merge or delete completed worktrees automatically.

The resolved computer, endpoint/root identity, and working directory are frozen before a remote job is queued. Nested jobs inherit that target and cannot pivot to another computer. The computer's write and shell policy is a restrictive overlay on the session policy. If a remote worktree cannot be created, the job fails closed instead of editing the registered checkout.

Remote jobs are process-lifetime work, not a durable daemon service. Closing packetcode or losing SSH does not reconnect and continue an agent loop, and detached remote descendants may require operator cleanup. Saved job evidence can be inspected or explicitly resubmitted as a new run.

### Agent View

Open Agent View with `/agents` or Left Arrow from an empty, idle prompt. Open a particular transcript with `/agents <id>`.

Agent View starts in list mode. Press `n` to focus the task composer, type a prompt, and press `Enter` to spawn a read-only agent.

Each job has its own bounded `todo_write` plan. Its row shows completed/total
items and the current in-progress (or next pending) item; the list is persisted
with the job so an abandoned run still records what it was doing.

| Key | Action in Agent View |
| --- | --- |
| `n` | Focus the new-agent task composer. |
| `Up` / `Down`, `j` / `k` | Move between agents. |
| `p` | Peek at output. |
| `f` | Follow a running agent's filtered output. |
| `Enter` or `o` | Open the selected transcript. |
| `c` | Request cancellation and watch for the final status. |
| `i` | Inject a completed result into foreground context. |
| `a` | Open the selected job's question in chat and prefill its ID when the input is empty. |
| `x` or `d` | Ignore a completed result. |
| `Esc` | Clear a composer draft, return to the list, or return to chat. |

Following shows up to 24 recent messages and 16 KiB of assistant text
and tool names. It excludes reasoning, prompts, answers and tool payloads.
Scroll up to pause at an earlier point. Search keeps the selected match
through resizes and new output while the text is retained. Press `G` or
End to return to the latest output. Closing the view leaves the job running.

Following adds nothing to the foreground model's context. Inject useful
results, ignore ones you do not need, or let the foreground model explicitly
collect delegated results.

### Job commands

```text
/jobs
/jobs <id>
/jobs resubmit
/jobs resubmit <id>
/cancel <id>
/cancel all
```

`/jobs` prints a compact job table. `/jobs <id>` opens the ordinary job
transcript, which can include tool output beyond the bounded result summary.

Jobs persist under `~/.packetcode/jobs/`. After an interruption, a job that
was running with an unknown outcome shows as `abandoned`. A job still in
the queue shows as `cancelled`. Neither restarts automatically.

### Re-running abandoned jobs

`/jobs resubmit` lists jobs that a previous app exit abandoned; `/jobs resubmit <id>` re-runs one.

This starts a **new** job from the saved prompt, provider, and model.
The original job keeps its status, reason, artifacts, transcript, worktree
references, token counts and costs. Use `/jobs` to follow the links between
the two records.

A job can be resubmitted once. Jobs that finished normally are not eligible, and a saved prompt over 32 KiB is refused rather than truncated — a shortened prompt would start a different run than the one you asked to re-run.

### Agent limits

The default limits are four concurrent jobs, depth two, and 32 jobs during one packetcode run. Extra work waits in the queue. Parents lend their worker slot to other jobs while waiting for children. Token budgets stop jobs and workflows at request boundaries, including when usage is unconfirmed. These limits are configurable under `[behavior]`.

## 7. Workflows and Loops

### Multi-agent workflows

Workflows arrange sequential phases and parallel fan-out over the background job manager.

```text
/workflows
/workflows list
/workflows validate review
/workflows run review
/workflows run --computer production review
/workflows run review target="the staged diff"
/workflows <run-id>
/workflows confirm <run-id> <stage-number>
/workflows recover <run-id> <code>
/workflows stop <run-id>
/workflows stop all
```

`/workflow` is also accepted as an alias. Bare `/workflows` opens the run view. In that view, arrows or `j`/`k` move, `Enter`/`o` expands a row, `c` cancels the selected active run, and `Esc`/`q` returns to chat.

The [built-in review](workflows.md#built-in-review) shares the local
`/review` patch limits. It includes staged and unstaged changes by default.
Use `target=staged` or `target=unstaged` to select one side of the index.
All four reviewers receive the patch and any omission counts. A remote
review inspects files and reports that no Git diff is available.
Definitions named `review` in your project or home directory keep their
own behavior.

For a [pipeline](workflows.md#pipeline-stages) with `[[stages]]`, `run` previews the
target, inputs, phases, permissions and verification settings before
starting any jobs. Review the preview in the originating chat. Use the
displayed `confirm` command within five minutes to start one stage.
Each new stage needs its own confirmation. Tool approvals still apply.

Use `recover` only when offered. Its single-use code authorizes a retry
of the indicated read-only work or verifier within the remaining limits.
Completed writes stay untouched. Use `stop` to end the run. Closing the
app ends the opportunity to recover it. Definitions without stages keep
their original execution behavior.

Before exiting, check the status beside the **workflow name**. An agent
can show `completed` while a later phase is still running. After a restart,
use `/agents` to inspect the saved jobs from each phase. The workflow run
view only lists runs started in the current process.

After `/workflows stop`, the workflow waits up to five seconds in total for
its jobs and their descendants. If the run reports an unconfirmed exit, the listed
job may still be running. Check `/agents` before repeating the work.

A built-in `review` workflow is available immediately. User definitions live in `~/.packetcode/workflows/*.toml`; local project definitions live in `.packetcode/workflows/*.toml` and take precedence. Remote sessions load built-ins plus local user definitions; remote project workflow discovery is deferred so workflow loading does not block the TUI on SFTP.

`--computer <name>` routes the whole workflow run to one registered computer.
Check the computer and project root in the pipeline preview. If the target
changes or disappears, the run stops before queuing another job, including
a retry or verifier. Check the registration before starting a new run.

Each write-enabled workflow agent receives its own worktree. Later steps
receive summaries and cannot see another job's unmerged files, so keep one
cohesive mutation in one write step.

A compact custom example:

```toml
schema_version = 1
name = "focused-review"

[inputs]
target = "the current working tree"

[[phases]]
name = "analysis"

[[phases.steps]]
name = "review"
mode = "parallel"
bind = "review"
fan_out = ["correctness", "security", "performance"]
prompt = "Review {{.inputs.target}} for {{.item}}. Return concrete findings."

[[phases]]
name = "synthesis"

[[phases.steps]]
name = "synthesize"
mode = "single"
prompt = "Synthesize these findings:\n\n{{.steps.review}}"
```

Optional step fields include `provider`, `model`, `system_prompt`, and `allow_write`. Only workflows without stages may set `continue_on_error = true` on a phase.

Every workflow file must declare `schema_version = 1`. Validate a definition
before it spends tokens:

```text
/workflows validate focused-review
```

For a fail-closed verifier and up to two additional attempts, add this beneath
the step it verifies:

```toml
[phases.steps.verify]
prompt = "Check attempt {{.attempt}}. Candidate:\n{{.result}}"
provider = "codex"
model = "gpt-6.3-astra"
pass_contract = "packetcode-workflow-verdict-v1"

[phases.steps.retry]
max = 2
```

Missing or malformed verdicts fail; they never count as success. A step with
no verifier is shown as **unverified**, not passed. Every verifier, retry
and nested agent counts toward the workflow's agent and token budgets.
The step waits for nested agents even when their parent finishes first. See
[Workflows](workflows.md) for the complete schema and verdict contract.

### Repeating work with loops

Self-paced loops start another turn as soon as the previous one finishes:

```text
/loop Continue reviewing and fixing the focused tests until complete
```

The model is asked to emit a versioned `packetcode-loop-decision` JSON block
at the end of the final answer. A structured `continue` takes precedence.
The legacy `LOOP_DONE` signal must appear alone on the final nonblank line.
A self-paced loop stops after 25 iterations. Use an interval for slash
commands, for example `/loop 5m /cost`.

The scheduler counts repetitions of a prompt. Within a single prompt,
PacketCode continues past 25 tool rounds automatically. A round includes
all the calls requested in one model response. Approvals, cancellation and
token budgets still apply.

By default, six identical rounds in the last ten stop a stalled task.
PacketCode also stops if 25 consecutive rounds each repeat a round from the
preceding 25, even when several tools alternate. A new combination of tools,
executed arguments and results resets that count. Independently, 25 consecutive
rounds in which all calls fail or are denied stop the task. See the
[advanced guide](advanced-guide.md) for settings.

Interval loops run once immediately and then on the interval:

```text
/loop 10m /workflows run review
/loop 30s Check whether the service is healthy
```

The minimum interval is one second. Loop work is queued rather than overlapped with an active foreground turn.
Stopping a loop also removes its queued iterations. Interval ticks skip while
the foreground queue is paused, and Ctrl+C stops self-paced continuation.

Manage loops with:

```text
/loop list
/loop stop <loop-id>
/loop stop all
```

## 8. Local Models

### Ollama

Start the Ollama daemon, then launch or switch to the provider:

```bash
ollama serve
packetcode --provider ollama
```

Inside packetcode:

```text
/ollama status
/ollama models
/ollama ps
/ollama pull qwen2.5-coder:14b
/provider ollama
/model qwen2.5-coder:14b
```

Bare `/ollama` shows status. The status includes installed and loaded models, memory-aware recommendations, and recent generation speed when available. A pull can take a while and has a 30-minute command timeout.

During a pull, PacketCode displays the current phase and progress for each
layer. Use `/ollama cancel` to close the download request or press `Ctrl+C`
at an empty, idle prompt. A shared download may continue for another client.
Check `/ollama models` before retrying.

Use `/ollama remove <model>` to preview the host, tag, size and digest.
Removal affects other clients using the same host. Switch away from the
model and let jobs using it finish. To confirm, repeat the command with
`--yes` in the same chat within five minutes. Changed tags need a fresh
preview. Saved defaults are unchanged.

The default server is `http://localhost:11434`. Override it for a launch with `PACKETCODE_OLLAMA_HOST` or the standard `OLLAMA_HOST`, or save `host` under `[providers.ollama]`.

Without explicit tuning, packetcode auto-sizes context per request, caps it to model metadata, keeps the model loaded for 30 minutes, and detects tool support. Optional Ollama-only settings are `num_ctx`, `keep_alive`, and `temperature`.

If generation is slow, run `/ollama ps`. Partial GPU or CPU-only placement usually means the model/context is too large for available memory; choose a smaller model or reduce `num_ctx`.

### LM Studio

Start the local LM Studio server and load a text model. Add the following
to `~/.packetcode/config.toml` and restart PacketCode.

```toml
[discovery]
lmstudio = true
```

Choose `/provider lmstudio`, then `/model` to see loaded instance IDs,
their active context windows and reported tool support. Launch directly
with `packetcode --provider lmstudio`. The probe uses `127.0.0.1:1234`
without credentials and checks the instance again before sending chat.
Only enable it for a trusted local server. For other addresses or API keys,
see [LM Studio and custom providers](providers.md#lm-studio).

## 9. MCP Servers

MCP adds tools from local programs over stdio or services over Streamable
HTTP. For a remote service, copy the [complete HTTP example](mcp.md#streamable-http)
and fill in its endpoint, allowed origin (including port), address classes
and credential mode. Check the settings with `packetcode doctor --check mcp`
before starting PacketCode. Enabling a server permits startup and discovery.
Review each remote call's destination and arguments before approving it.
Remembering a remote tool grants it access with any arguments for this chat.
Revoke grants with `/permissions reset`. Local stdio servers can also offer
[resources](mcp.md#local-resources). HTTP resources, OAuth and MCP prompts
remain unsupported.

Add a local stdio server to `~/.packetcode/config.toml`.

```toml
[mcp.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"]
enabled = true
timeout_sec = 10
```

PacketCode waits for the [full stdio tool list](mcp.md#local-stdio) before
registering any tools from that server. All pages share one `timeout_sec`
limit. If discovery fails, check `/mcp status filesystem`.

Discovered tools are named `<server>__<tool>`, such as `filesystem__read_file`. MCP calls are approval-gated according to the active policy. The server process itself starts as your user and is not sandboxed, so configure only programs and arguments you trust.

Use `env_from` to pass selected secrets from packetcode's environment without writing them into TOML:

```toml
[mcp.example]
command = "example-mcp"
env_from = ["EXAMPLE_TOKEN"]
```

Inspect servers with:

```text
/mcp
/mcp status filesystem
/mcp tools filesystem
/mcp select
/mcp select filesystem__read_file
/mcp budget 1200
/mcp logs filesystem
```

`/mcp select` and `/mcp budget` list exact aliases, estimated schema costs
and exclusions. Select one or more names to replace the current selection.
The budget includes complete declarations in alias order and skips those
that do not fit. Native tools remain available. An included tool still needs
its normal permissions. Check `/context` to see the combined estimate.

`/mcp select none` hides MCP tools from future requests in this chat.
Use `/mcp select all` and `/mcp budget off` to restore both defaults.
Resume, fork and rewind preserve the settings. See [MCP tool selection](mcp.md#choose-tools-for-a-chat)
for reconnect behavior and limits.

Startup failures do not prevent packetcode from opening. Use
`/mcp restart <name>` to reconnect a crashed server with its startup configuration;
configuration changes still require a PacketCode restart. Stdio logs are stored as
`~/.packetcode/mcp-<name>.log`, and the in-app tail is bounded and redacts
common secret forms.

## 10. Configuration

The main file is `~/.packetcode/config.toml`. This example shows the most commonly useful settings:

```toml
[default]
provider = "codex"
model = "gpt-6.3-astra"

[providers.codex]
default_model = "gpt-6.3-astra"
reasoning_effort = "high"

[providers.ollama]
host = "http://localhost:11434"
default_model = "qwen2.5-coder:14b"

[behavior]
trust_mode = false
auto_compact_threshold = 80
native_token_count = false
max_input_rows = 10
provider_max_retries = 3
provider_stall_timeout = 60
background_max_concurrent = 4
background_max_depth = 2
background_max_total = 32
background_default_provider = ""
background_default_model = ""
background_token_budget = 0
workflow_token_budget = 0

[permissions]
profile = "ask"

[[permissions.rules]]
tool = "execute_command"
action = "deny"
command_prefix = ["rm", "-rf"]
reason = "refuse broad recursive deletes"
```

[Anthropic output limits](providers.md#anthropic-output-limits) follow the model and available context. Set `max_tokens` in `[providers.anthropic]` to reduce the ceiling.

Zero token budgets disable budget-based stopping. `provider_max_retries` is the total number of attempts, including the first. A generation with uncertain delivery is never automatically replayed. `provider_stall_timeout` aborts a provider stream after that many silent seconds.

### Custom OpenAI-compatible endpoint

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

For a hosted endpoint, leave `api_key_required` true or omitted, use HTTPS, and supply `api_key`, `api_key_env`, or the normalized `PACKETCODE_<SLUG>_API_KEY` variable. Static model entries are fallbacks when `/models` is absent or incomplete.

### Custom prompt commands

Place Markdown commands in:

```text
~/.packetcode/commands/<name>.md
.packetcode/commands/<name>.md
```

Project commands override user commands; built-ins cannot be replaced. The filename becomes the slash command. `$ARGUMENTS` in the body is replaced with text following the command.

Example `.packetcode/commands/review-api.md`:

```markdown
---
description: Review an API surface
---
Review $ARGUMENTS for correctness, compatibility, and security. Return concrete findings.
```

Run it as:

```text
/review-api internal/http
```

### Statusline, hooks, and theme

The native statusline works without configuration. A custom `[statusline]` command receives a JSON snapshot on stdin; `/statusline` shows its current output and `/statusline refresh` reruns it.

Hooks can run on user prompt submission, before a tool, or after a tool. Hooks and statusline commands execute as your user through PowerShell on Windows and `sh -c` elsewhere. Treat their configuration as executable code.

Place a theme override at `~/.packetcode/theme.toml`. A broken theme falls back to the built-in theme rather than blocking startup.

## 11. Troubleshooting

Ask the foreground agent to use the read-only `doctor` tool for a
[sanitized startup report](security.md#read-only-diagnostics). It can
check a section such as `providers` or `permissions` without changing
settings. Restart to refresh the snapshot. For current host checks run
the following locally.

```bash
packetcode doctor
packetcode doctor --json
```

Useful focused checks include:

```bash
packetcode doctor --check providers
packetcode doctor --check permissions
packetcode doctor --check project,state.worktrees
```

### Provider is not configured

Open `Ctrl+P`, select the provider, and press `Ctrl+A`, or use `/provider add <slug>`. Codex instead needs `codex login`; Ollama needs a reachable daemon.

### A model switch fails

Use `/model` and select the exact model ID available to the current account. Then run `packetcode doctor --check providers` if the request still fails.

### Codex login is rejected

Run `codex login` and choose ChatGPT sign-in, not API-key mode. The `codex` provider needs OAuth credentials in `~/.codex/auth.json`; use the `openai` provider for normal API-key billing.

### A tool was unexpectedly denied or allowed

Run `/permissions` and `/permissions explain <tool>`. Explicit session or
configuration rules override profile defaults. Use `/permissions reset` to
revoke session changes and restore the startup policy, or
`/permissions profile ask` to change only the active profile.

### A write-capable agent fails

`/spawn --write` needs a trusted Git repository and worktree support:

```bash
git status
git worktree list
packetcode doctor --check project,state.worktrees
```

The job fails closed rather than editing the foreground checkout.

### An MCP server fails

Check `/mcp status <name>`. For stdio, inspect `/mcp logs <name>`, `PATH`,
startup timeout and `env_from`. For HTTP, check `packetcode doctor --check mcp`
and confirm the endpoint is available. Inspect the service before retrying
a call with possible side effects. `/mcp restart <name>` reconnects without
replaying calls. Restart PacketCode after changing configuration.

### You cannot scroll

Completed output uses terminal-native scrollback. Use your terminal's scroll controls, Shift+PageUp, or tmux copy mode. `/transcript` opens the persisted conversation.

PacketCode keeps mouse tracking and alternate-screen mode disabled. The
validated geometry and platform matrix is documented in
[Supported terminals](supported-terminals.md).

### The context gauge grows quickly

Use `/compact`, avoid repeatedly mentioning large files, inspect large tool/MCP results, and set job/workflow token budgets. Remember that the gauge measures current request occupancy while `/cost` is cumulative.

### An unknown slash command appears

Type `/` or run `/help` for the runtime command list. Check custom command filenames and load errors. Use `//` when the leading slash is intended as prompt text.

## 12. Cancel, Exit, and Clean Up Safely

`Ctrl+C` is deliberately contextual:

- During a foreground turn, it requests cancellation.
- In an idle picker, key prompt or workspace, it closes the current view first.
- With text in the idle prompt, it clears the draft.
- At an empty idle prompt, it quits packetcode.

`Ctrl+D` quits from an empty prompt. `/exit` and `/quit` also exit. If a picker or full-screen workspace is open, use `Esc` to return to chat first.

When cancellation interrupts a local command, the result names the teardown
mechanism, whether the process tree was confirmed stopped, and any surviving
PIDs. POSIX process groups and Windows Job Objects supply that evidence.
On SSH hosts with `/usr/bin/python3`, PacketCode can verify that the remote
process group stopped. Detached processes can survive. Check the host after
an unconfirmed result, including on systems without that interpreter.

Background jobs are separate from foreground generation. Cancel them explicitly before exiting when you do not want them to continue during shutdown:

```text
/cancel all
/workflows stop all
/loop stop all
```

packetcode asks running jobs to stop during shutdown. Previously running jobs recover as abandoned. Queued jobs recover as cancelled. Write-agent worktrees remain available through `/worktree` or Git.

Before destructive or broad work, a safe rhythm is:

1. Start in Manual or Plan mode.
2. Inspect the proposed command or diff.
3. Keep the project under Git.
4. Use `/undo` for the latest native file edit and Git for durable rollback.
5. Reserve Bypass Permissions for repositories and instructions you trust.

## Command Reference

| Command | Purpose |
| --- | --- |
| `/provider [add [slug]\|slug]` | Open the picker, add/update a key, or switch provider. |
| `/providers` | Alias that opens the provider picker. |
| `/model [--session] [id]` | Select a model for this session or save a default. |
| `/diff [--staged\|--unstaged\|--untracked]` | Browse local changes. |
| `/review [--staged\|--include-untracked] [--include-nits]` | Review local changes with five read-only jobs. |
| `/steer <correction>` | Guide the active turn. |
| `/rewind` | Preview checkpoints and restore a conversation and optional files. |
| `/shell [list\|status <id>\|output <id> [offset]\|stop <id> --yes]` | Check local background commands. |
| `/worktree [list\|apply\|merge\|cleanup] [id] [--yes]` | Preview or confirm a managed local worktree operation. |
| `/models` | Alias that opens the model picker. |
| `/btw <question>` or `/btw --cancel` | Ask or cancel a separate tool-free question. |
| `/fork [--worktree] [session-id]` | Branch a conversation and keep its original. |
| `/goal [--turns N] [--tokens N] <task> [--done-when <criteria>]` | Pursue a task. Use `/goal status` or `/goal stop`. |
| `/stats [days]` | Show 1–90 days of local usage and estimated cost. |
| `/limits [budget <USD\|off> [percent]]` | Inspect provider limits and configure local budget warnings. |
| `/reasoning [off\|concise\|detailed]` | Choose provider summary detail for this run. |
| `/verbose [on\|off]` | Toggle detailed tool output and legacy provider traces. |
| `/effort [default\|low\|medium\|high\|xhigh\|max\|ultra\|persistent]` | Show or set supported reasoning effort. |
| `/spawn [--computer name] [--provider slug] [--model id] [--write] [--] <prompt>` | Start a local or Packet Computer background agent. |
| `/agents [id]` | Open Agent View or an agent transcript. |
| `/jobs [id]` | List jobs or open a job transcript. |
| `/cancel <id\|all>` | Cancel background work. |
| `/computers` | List registered Packet Computers. |
| `/computers status <name>` | Show a computer's stored record. |
| `/computers ssh <name> <user@host> <root> --fingerprint <SHA256:...>` | Register a pinned SSH computer. |
| `/workflows [run [--computer name] <name>\|validate <name>\|list\|stop [id\|all]\|<id>]` | Validate, run, or inspect local or remote workflows. |
| `/workflows confirm <id> <stage>`, `/workflows recover <id> <code>` | Confirm one stage or authorize an offered recovery. |
| `/loop [interval] <prompt\|/command>` | Repeat work; use `list` or `stop [id\|all]`. |
| `/image [path]`, `/image drop <n>`, `/image clear` | Stage, review or discard local images. |
| `/image send <prompt>` | Send staged images with a single prompt. |
| `/map [token-budget]` | Inspect local files and declarations within a budget. |
| `/queue [list [page]\|pause\|resume\|clear]` | Inspect or control queued prompts. |
| `/queue edit <n> [text]`, `/queue move <from> <to>`, `/queue take <n>`, `/queue drop <n>` | Edit, reorder, reclaim or drop a draft. |
| `/answer [id <text>\|id --choice N\|id --skip]` | List, answer or skip agent questions. |
| `/new`, `/resume [id\|--legacy]` | Start a chat or search saved sessions. |
| `/instructions [review [dir]\|allow <code>\|refresh\|off]` | Inspect or enable local project guidance. |
| `/sessions` | List sessions. |
| `/sessions resume <id>` | Resume by full ID or unique prefix. |
| `/sessions rename <name>` | Rename the current session. |
| `/sessions delete <id> --yes` | Irreversibly delete a session. |
| `/context` | Inspect the local breakdown and last recorded request. |
| `/compact [--preview] [--keep N]`, `/compact --restore` | Preview, summarize or recover history. |
| `/undo` | Restore the latest native file backup. |
| `/cost`, `/cost receipts [n]`, `/cost reset --yes` | Show totals, inspect individual estimates or clear the tally. |
| `/cost catalog`, `/cost refresh` | Check local metadata or fetch a temporary update. |
| `/plan [on\|off]`, `/plan review`, `/plan revise <feedback>` | Draft and review a plan read-only. |
| `/plan approve <revision>`, `/plan implement` | Record approval and start work separately. |
| `/plan verify <command>`, `/plan verify --run <code>` | Preview and separately confirm a local check. |
| `/permissions` | Inspect the active tool policy. |
| `/permissions profiles` | List permission profiles. |
| `/permissions profile <name>` | Change the session profile. |
| `/permissions explain <tool>`, `/permissions explain execute_command <command>` | Check the active policy without running a tool. |
| `/permissions rule <tool-or-pattern> <ask\|allow\|deny>` | Add a session rule. |
| `/permissions reset` | Revoke session rules and restore startup policy. |
| `/trust [on\|off]` | Show or set Bypass Permissions mode. |
| `/ollama [status\|models\|ps\|pull <model>\|cancel\|remove <model> [--yes]]` | Inspect or manage Ollama. |
| `/mcp` | List configured MCP servers. |
| `/mcp status <name>` | Show MCP server health. |
| `/mcp tools <name>` | List a server's tools. |
| `/mcp select [all\|none\|<alias> ...]` | Review or replace this chat's MCP tool selection. |
| `/mcp budget [N\|off]` | Inspect or change the MCP schema token budget. |
| `/mcp logs <name>` | Show a bounded stdio stderr tail. |
| `/mcp restart <name>` | Reconnect one server with startup configuration. |
| `/statusline [refresh]` | Show or refresh statusline output. |
| `/update [check\|notes]` | Check the latest release or read its notes. Bare `/update` installs it and resumes the chat. |
| `/transcript` | Open the current persisted transcript. |
| `/clear` | Clear visible output without deleting the session. |
| `/help` | Show the live key and command reference. |
| `/exit`, `/quit` | Exit packetcode. |

For exact provider configuration and advanced policy, MCP, hook, and workflow schemas, see the focused reference documents in `docs/`. Inside packetcode, `/help` is the authoritative live command list for the version you are running.
