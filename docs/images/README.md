# Product screenshots

Automatically captured on 2026-12-17 from the unmodified
linux-amd64 executable in [release v0.9.1](https://github.com/packetloss404/packetcode/releases/tag/v0.9.1).
The executable reports commit `262f9b775a398a11b39abad298a48951f896e9b8`.

These are actual PacketCode screens, driven through a real PTY in an isolated
Beacon example project. **Responses and model choices come from a scripted local
demo provider**, not a live AI service. The executable performs the real file
reads, patch preview, permission prompt, background jobs, and model selection.
No `--tui-fixture` mode, injected application state, or image retouching is used.

| Image | Running application state |
| --- | --- |
| `packetcode-chat.jpg` | A demo conversation about the example health endpoint. |
| `packetcode-approval.jpg` | An actual README patch preview awaiting permission; the edit is never approved. |
| `packetcode-agents.jpg` | Two actual read-only jobs, including real file-read artifacts, completed in Agent View. |
| `packetcode-models.jpg` | The normal model picker with the local demo catalog and current selection. |

The archive SHA-256 is `1e4346615ce74a523c8637750c93f8085fca48ba5bf4493b1bfc838bd45ec898`.
`captures.json` records release, executable, image, and raw ANSI hashes,
dimensions, preview bounds, and the generation recipe hash. Raw recordings and
isolated session data stay in ignored `dist/`; only the images and provenance
are committed. Browser screenshots are complete, uncropped 1280 × 720 JPEGs.
xterm.js 6.0.0 displays the executable's recorded ANSI output without repainting
its UI. Gallery previews focus on its visible content; **Full original** opens
the unchanged capture.

## Local refresh

Use the [capture tooling guide](../../tools/screenshots/README.md) to
verify the latest stable release and regenerate these assets locally.
Review the changes and run both website checks before publishing.
