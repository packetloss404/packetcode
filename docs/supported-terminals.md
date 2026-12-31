# Supported terminals

PacketCode is a keyboard-first inline TUI. Its core contract is UTF-8 plus a
modern VT/ANSI terminal with normal scrollback. It deliberately does not enable
mouse tracking or the alternate screen, so native selection, wheel scrolling,
and tmux copy mode remain terminal-owned.

## Chat colors

Run `packetcode` in PowerShell or cmd for color by default. Interactive Windows
consoles use their native color depth even if the shell inherits `NO_COLOR`,
`CLICOLOR=0`, or `CI=1`. Use `packetcode --color=never` for a plain chat session.
Other platforms and redirected output keep their usual color detection.

## Geometry

On Windows, set `windows_half_screen = true` under `[behavior]` in
`~/.packetcode/config.toml` to open interactive chats in a dedicated Windows
Terminal window on the left half of the current display. With the Windows and
Linux executables on their respective PATHs, set `wsl_half_screen = true` in
the WSL configuration to open WSL chats on the right, beside the Windows
window when it is open. Use `packetcode --in-place` to start in your current
terminal for one session. Both settings default to off. Subcommands and
redirected input or output stay in the current terminal.

Install matching builds of `packetcode` in WSL and `packetcode.exe` on
Windows. The new window uses the same distribution, Linux user and working
directory. If the Windows helper is unavailable, the home directory is
overridden, or the shell sets a nonempty `PACKETCODE_*` variable or a
configured `api_key_env`, PacketCode stays in the WSL terminal. This keeps
shell credentials out of the launch request. Use `--in-place` for other
shell-specific settings that a fresh WSL process would lose.

- `80x24` or larger is recommended.
- `72x24` is the smallest geometry in the committed golden matrix.
- `72x24`, `80x24`, `100x30`, and `120x40` are covered by cross-platform Go
  layout tests.
- Short windows may reduce detail. The POSIX PTY check resizes a live
  `100x30` window to `72x24`. The Windows ConPTY check also shrinks to
  `22x8` with an approval open. Below `12x5`, resize before approving.
  Escape can still reject the request.

## Portable keys

| Intent | Reliable input |
| --- | --- |
| Send | `Enter` |
| Newline | `Ctrl+J` or `\` then `Enter`; `Alt+Enter` when Alt is reported distinctly |
| Provider picker | `Ctrl+P` or `/provider` |
| Model picker | `/model`; `Alt+M` when Alt is reported distinctly |
| Permission mode | `Shift+Tab` |
| Cancel / clear draft / quit when empty | `Ctrl+C` |
| Quit from empty prompt | `Ctrl+D` |

Under Bubble Tea v1, `Ctrl+M` aliases carriage return/Enter and is intentionally
unbound so it cannot accidentally submit a draft. `Shift+Enter` inserts a
newline only where the terminal maps it to `Ctrl+J`; the other newline bindings
are the portable contract. True modifier-aware `Ctrl+M` and `Shift+Enter` are
gated on the Bubble Tea v2 migration and its PTY/manual evidence matrix.

Put `/spawn` flags and their values on the first line. A newline starts
the task body. Blank lines, indentation and flag-like words such as
`--write` in the body stay in the task. Pressing `Ctrl+L` during a tool call clears older
output and partial previews. The pending call stays visible so its final
result or error can still appear.

## Evidence matrix

| Environment | Automated evidence | Required manual evidence |
| --- | --- | --- |
| Ubuntu terminal/PTY | Go tests, normalized cell goldens, protocol safety, live resize | tmux copy mode and an interactive stream before release changes |
| macOS | Go tests and native build/smoke | Terminal.app or iTerm2 input, resize, scrollback, selection |
| Windows | Go tests, native build/smoke, ConPTY approval paging, selection, resize and tool output | Windows Terminal paste, Unicode, native scrollback, shortcuts and cancellation |
| Git Bash / MSYS / WSL | Build-compatible paths where applicable | Key chords and Unicode because the input path differs from native ConPTY |
| tmux | No separate CI runner | Native scrollback/copy mode, resize, and no mouse capture |

The Python PTY capture harness requires Linux, macOS or WSL. The separate
[Windows Go test](tui-parity-harness.md#native-windows-conpty) starts a real
pseudoconsole and checks the visible console cells. Test the user's emulator
separately for font, clipboard and shortcut behavior.

### P2 verification on macOS

On 2026-12-31 a private tmux 3.7b server ran the development binary with
a loopback provider. Typing `/spawn`, pressing `Ctrl+J` with completion open,
and pasting an indented task with a blank line and `café · 中文 · 👩🏽‍💻`
kept all four composer rows visible. Resizing from 100×30 to 72×24 before
submission preserved the exact task in the saved job. Copy mode reached
the original job and its result. The check used the tmux paste buffer and
character cells. Native font rendering, OS clipboard and desktop shortcuts
still need emulator checks.

## Terminal safety contract

CI rejects raw PacketCode output that enables alternate-screen buffers, mouse
tracking, or OSC 52 clipboard writes. Bracketed-paste mode must be restored on a
graceful quit. Synchronized-output markers, when emitted by a future renderer,
must be balanced.

Provider, tool, hook, statusline, and MCP text is sanitized before display.
That protects terminal state; it does not make an underlying command or remote
process safe.

## When a key behaves differently

1. Use the slash-command equivalent (`/provider`, `/model`, `/clear`).
2. Use backslash-Enter for multiline input; try `Alt+Enter` only when the
   terminal reports Alt distinctly.
3. Run `packetcode doctor` and note the terminal, shell, multiplexer, and whether
   the session is native, SSH, WSL, or MSYS.
4. Reproduce at `80x24` outside a multiplexer, then repeat inside it.
5. Include only sanitized cell output; never attach raw terminal captures until
   they have been inspected for account or path data.
