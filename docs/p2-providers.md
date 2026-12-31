# Preview local changes and verify providers

## Review a configuration draft

Before replacing your configuration, save the proposed **complete** TOML
file to a private location. Run `packetcode config diff /path/to/draft.toml`.
The command compares the draft with `config.toml` in the current PacketCode
home. A missing saved file counts as empty. Both files must fit in 2 MiB each.

The preview lists added, changed and removed fields. A line such as
`changed providers.#2.api_key` refers to the second name in the sorted union
of the two files' provider names. Custom names and all values stay hidden.
Arrays, header maps and environment maps are compared as units. Unknown
fields are labelled `<unknown>`. Comments and whitespace are ignored.

This compares stored settings offline. It never saves the draft, applies
environment variables, contacts a provider or displays raw parser errors.
Use `packetcode doctor` to check the effective configuration after saving.

## Preview a provider switch

Use `/provider preview <slug> [model]` with a registered provider. Omit the
model to inspect the same local default as `/provider <slug>`. With a cold
catalog and no default, supply a model ID. The preview never selects,
validates online, saves or sends a request. It cannot confirm account access.

The estimate includes system instructions, normalized history, projected
tool results, replayable reasoning and the offered tool schemas. It excludes
the next prompt and its attachments. The preview reports how many reasoning
blocks were eligible for the destination and which default fields differ
from the current settings. It never prints reasoning or tool results.
Changing the model, refreshing metadata, editing the transcript or changing
tools can change those counts before the next request.
