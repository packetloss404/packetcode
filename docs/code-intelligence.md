# Code Intelligence

Ask PacketCode to locate a definition, inspect references or check a file for
type errors. Models that support tool calling can use local parsers or an
installed language server. The local parser runs without a subprocess.

## Built-in tools

- `list_symbols`: lists functions, methods, classes, types, constants, and variables in a file, directory, or workspace.
- `find_definition`: finds likely definition candidates for a symbol.
- `find_references`: finds bounded whole-identifier references with one-line snippets.
- `get_diagnostics`: reports bounded syntax diagnostics. Go syntax diagnostics are supported locally.

All results are scoped to the project root, capped, and rendered as `path:line:column` entries. Defaults are intentionally context-conscious: 50 symbols, 20 definitions, 50 references, and 50 diagnostics, with hard caps of 200/100/200/200. These tools never edit files and do not require approval under built-in permission profiles.

Go files use the standard Go parser and AST. Other common languages use
lexical heuristics for symbols and references. Successful local Go writes and
patches include a bounded report of new syntax errors where possible.
`[behavior] post_edit_diagnostics_disabled = true` suppresses automatic
diagnostics, including the optional language server check.

## Local source paths

The built-in readers and language server tools resolve explicit paths through
the same `LocalBackend` as `read_file`. A link to a source file inside the
workspace is allowed. Each existing path component must resolve inside the
workspace. Dotenv checks apply to both the requested name and the resolved
file. Directory scans skip links and special files.

Source reads use a workspace directory handle and a 1 MiB limit per file.
The Go parser receives the checked bytes directly. A skipped file contributes
no symbols, references or diagnostics. These checks cover PacketCode's own
file access. An installed language server runs as a separate process.

## Language servers

`lsp_diagnostics` requests type errors and other diagnostics for one source file.
`lsp_navigation` supports `definition`, `references` and document `symbols`.
Positions use one-based lines and one-based UTF-16 columns. For example, an
agent could use these arguments for `lsp_navigation`.

```json
{"path":"src/example.ts","action":"definition","line":12,"column":5}
```

| File types | Installed server command |
| --- | --- |
| Go | `gopls` |
| Python | `pyright-langserver --stdio` |
| JavaScript, JSX, TypeScript, TSX | `typescript-language-server --stdio` |
| C and C++ | `clangd` |
| Rust | `rust-analyzer` |

Server commands are fixed. PacketCode searches absolute PATH entries outside
the workspace. Install a trusted executable there before using these tools.
Windows requires an `.exe`, so a package that supplies only a `.cmd` launcher
will be unavailable. PacketCode never installs a server automatically.

**Approve only trusted servers and workspaces.** A language server can run
project build tools and read local files with your account's access. PacketCode
passes a limited environment, rejects server requests to edit files or run
commands, and filters returned locations to the project. These measures do
not sandbox a server. The usual tool policy applies to both LSP tools.
The default profile prompts before launch and read-only mode blocks launch.

Each call opens a project-relative regular UTF-8 source file of up to 1 MiB
and starts a fresh server in the project root. Calls have a 12-second
deadline. Results default to 50 entries with limits of 200 entries and
64 KiB of text. A missing, stalled or failed server yields an unavailable
report. Local parsers remain usable. Verify important results with tests.

### Automatic checks after edits

Automatic language server runs are off by default. Enable them only if you
trust the projects opened with this configuration. The following global
settings allow diagnostics to launch without a prompt in writable profiles,
including for explicit tool calls.

```toml
[behavior]
auto_lsp = true

[[permissions.rules]]
tool = "lsp_diagnostics"
action = "allow"
```

After a successful local `write_file` or `patch_file`, PacketCode runs an
automatic check only when policy already allows `lsp_diagnostics`. An ask
decision, deny rule or blocking pre-tool hook skips it. The check has a
five-second budget and includes up to ten reported diagnostics for the
current file, including any pre-existing issues. A missing report leaves
the edit result unchanged.

## Background Agents

Local background jobs receive the four built-in tools. Write-capable jobs
use their isolated worktree. Language server tools are limited to local
foreground sessions. SSH sessions omit local code intelligence.
