# Local release screenshots

After publication, run the capture tool from `main`. It checks the latest
stable release, validates the archive hash and executable version against
the Git tag, then captures four application sessions. It also verifies the
OpenSSH signature before executing a local release. The release commit must
belong to `main`.

The real executable runs in a POSIX PTY against a loopback-only, scripted
OpenAI-compatible provider named **Local demo**. Each scenario has fresh app
and home directories. Conversations and the catalog are demo data; file reads,
the pending patch and permission prompt, background jobs, and picker UI come
from the running app. The patch is never approved. No TUI fixture mode or
injected UI state is involved, and no AI account or API secret is needed.

The app receives an allowlisted environment without developer credentials. ANSI recordings are rendered by pinned xterm.js
in Chromium, then captured as full, unedited 1280 × 720 JPEGs. Content bounds
are measured from the rendered terminal so previews stay focused even if a
release changes layout or runner fonts. Original files remain available from
the website's enlarged viewer.

The tool updates the four images, `docs/images/captures.json`, capture
notes, website preview bounds and labels, and README version references.
Review the diff and the originals before committing. Nothing pushes or
deploys automatically.

## Local regeneration

Requirements: macOS or Linux, GitHub CLI authenticated for the repository,
OpenSSH, Python 3.13+, Node.js 20+, and the repository's pinned dependencies. Fetch the
release tags before running:

```bash
git fetch origin main --tags
npm ci --ignore-scripts
npx playwright install chromium
python3 -m venv dist/screenshot-venv
dist/screenshot-venv/bin/python -m pip install -r scripts/requirements-tui.txt
dist/screenshot-venv/bin/python tools/screenshots/update_release.py
```

An optional `--tag vMAJOR.MINOR.PATCH` must match the latest stable release.
`--no-apply` captures evidence under ignored `dist/release-screenshots/` without
changing product assets. `--force` regenerates an already current release and
recipe. The recipe hash includes the capture/renderer scripts and dependency
locks; unchanged reruns are otherwise a no-op. After applying captures:

```bash
dist/screenshot-venv/bin/python -m unittest discover -s tools/screenshots -p '*_test.py'
npm run build:site
npm run test:site
```

`npm run screenshots:release` is a convenience entry point when `python3` has
the dependencies installed. The Linux release check also exercises all
four scenarios with the current application code. After checking the new
images follow [the website guide](../../docs/website.md#static-publication).

## Optional live-provider captures

[`capture_pty.py`](capture_pty.py) remains available for manual, real Codex
sessions using an existing official CLI login. It records ordinary released
executable output and accepts newline-delimited JSON on stdin:

```bash
python3 tools/screenshots/capture_pty.py \
  --binary /absolute/path/to/packetcode \
  --project /absolute/path/to/example-project \
  --home /absolute/path/to/isolated-app-state \
  --output dist/manual-capture
```

```json
{"text":"Your example prompt\r"}
{"snapshot":"chat"}
{"stop":true}
```

Manual live captures must identify their provider and provenance accurately;
they are not part of the credential-free release automation.
