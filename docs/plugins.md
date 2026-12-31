# Plugins

packetcode does not load arbitrary Go, JavaScript, or Python plugins in-process.
The current plugin model is deliberately declarative: compose the extension
surfaces that already run through packetcode's approval, config, and diagnostics
paths.

## Supported Extension Surfaces

- **MCP servers** add model-callable tools through `[mcp.<name>]` blocks.
- **Custom OpenAI-compatible providers** add model backends through
  `[providers.<slug>] type = "openai_compatible"`.
- **Markdown prompt commands** add reusable slash prompts from
  `~/.packetcode/commands` or `.packetcode/commands`.
- **Workflow TOML** adds reusable sequential/parallel orchestration from
  `~/.packetcode/workflows` or `.packetcode/workflows`.
- **Hooks and statusline commands** run local automation around prompts, tools,
  and the bottom statusline.
- **Themes and permission profiles** customize presentation and trust policy.

This keeps extension code at process boundaries instead of inside packetcode's
address space. MCP tool calls still require approval, custom providers use the
same provider registry and model picker, and `packetcode doctor` can inspect the
configuration without executing plugin code.

## Local extension packs

Install a local `pack.toml` or a directory containing one. Installation
copies the manifest into `$PACKETCODE_HOME/packs` (normally
`~/.packetcode/packs`) and leaves it **disabled**. The command prints
the installed path for review. It never downloads dependencies, invokes
a server or runs a hook.

```sh
packetcode plugin install ./pack.toml
packetcode plugin list
packetcode plugin enable daily
packetcode plugin disable daily
```

Restart PacketCode after enabling or disabling a pack. An enabled pack
applies to your account across projects. Editing the installed manifest
invalidates its activation. Review the new contents and enable it again.
The local digest detects changes. It does not verify who wrote the file.

This example contributes a `/brief` Markdown prompt, a `handover`
workflow and one theme. All content lives in the same file.

```toml
schema_version = 1
name = "daily"

theme = """
[accent]
primary = "#abcdef"
"""

[commands]
brief = "Summarize $ARGUMENTS"

[workflows]
handover = """
schema_version = 1
[[phases]]
name = "draft"
[[phases.steps]]
name = "summarize"
mode = "single"
prompt = "Write a handover"
"""
```

For local automation, a pack can also include [stdio MCP servers](mcp.md)
and [shell hooks](hooks-and-statusline.md). For example, the following entries expect
two programs that you have already installed and reviewed.

```toml
[mcp.docs]
command = "my-docs-server"
args = ["--stdio"]

[[hooks.pre_tool_use]]
command = "my-tool-check"
matcher = "read*"
```

**Only enable executable packs you trust.** Use
`packetcode plugin enable daily --allow-exec` for a manifest with MCP or
hook entries. Local servers can start at launch, and hooks can receive
prompts and tool data. Both run outside the shell sandbox. Each MCP tool
call still follows the usual permission policy. Avoid secrets in pack
files and command arguments. Use `env_from` to pass named environment
variables to a trusted server.

### Scope and precedence

- Pack, command, workflow and server names begin with a lowercase letter
  and contain up to 48 lowercase letters, digits, underscores or hyphens.
  A manifest can contain up to 64 entries in 512 KiB. Up to 32 packs can
  be active. The installed file and activation record are regular files.
- A pack cannot override built-in commands or workflows. Enabling rejects
  conflicts with configured user commands, workflows, servers and themes.
  User settings added later take priority, including explicitly disabled
  servers. Project command and workflow files keep their usual priority.
  Hooks run after user hooks, in pack name order.
- The editor command catalog labels pack commands with `source: "user"`
  and adds the `pack` name. Enabled pack settings stay separate from
  `config.toml`. Use `packetcode plugin list` to check activation and
  contribution counts.
- Schema 1 excludes HTTP MCP, inline MCP environment values, providers,
  permissions, status lines, startup scripts, includes and unknown keys.
  These limits leave the existing configuration and trust controls in
  charge. Packs have no marketplace, updater or in-process runtime.
