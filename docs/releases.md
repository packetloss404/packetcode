# Releases

How a packetcode release is built, what is signed, and how anyone can check it.

## Installing a release

The [README](../README.md#install) and [Getting Started](getting-started.md)
describe installation on macOS, Linux, and Windows. The curl installer selects
the native macOS or Linux archive automatically; the PowerShell installer does
the same for Windows. Go is only needed when building from source.

## Self-updates

**Upgrading from v0.9.1 or earlier?** Once v0.10.0 is published, run
the installer once more in the same directory without a version pin.
Check `packetcode --version` and restart older windows. The commands
below apply from v0.10.0 onward. Installing a specific version selects
the initial binary and leaves future notifications enabled.

| Action | In the TUI | In the shell |
| --- | --- | --- |
| Check immediately | `/update check` | `packetcode update check` |
| Read the latest notes | `/update notes` | `packetcode update notes` |
| Install a newer stable release | `/update` | `packetcode update` |

The TUI asks [GitHub for the latest public release](https://docs.github.com/en/rest/releases/releases#get-the-latest-release)
at startup and during long sessions. It caches the last check time and stable
tag in `update-check.json` under the PacketCode home. Automatic checks are
limited to once per 24 hours and fail quietly. The requests carry no prompts,
paths, provider keys or GitHub token. Set `PACKETCODE_NO_UPDATE_CHECK=1` to
turn off background checks. Manual commands still work. Development versions
such as `dev` and `v0.9.1-13-g989fd06` skip automatic checks and refuse binary
replacement. Only a published stable `vMAJOR.MINOR.PATCH` tag newer than the
running version can be installed.

PacketCode verifies the [OpenSSH signature](https://github.com/openssh/openssh-portable/blob/master/PROTOCOL.sshsig)
on `checksums.txt` using the built-in Ed25519 key and release-specific
namespace. It checks `build.json` and the native archive against that
manifest, then verifies the new executable's version and commit before and
after replacement. The update process uses the executable's resolved path
and never runs a downloaded installer script. No GitHub Actions job is needed.

For a user-owned installation, the updater writes beside the executable.
An eligible root-owned `/usr/local/bin/packetcode` may offer `/update sudo`
after a permission error. This explicit command hands the terminal to
`sudo -H -- /usr/local/bin/packetcode update`. The chat resumes as your
regular user. For other protected locations, have the administrator update
the installation or use the user-only install in the [getting started guide](getting-started.md).

Finish background work and resolve drafts before installing from the TUI.
For a failed job save, repair storage and use `/jobs retry`. Keep the chat
open until the record is saved. If another window deletes the chat while
installation runs, PacketCode stays open so you can copy the conversation.
When safe, it restarts with `--resume <session-id>` after shutting down the old runtime.
With automatic window placement, `--in-place` keeps the same terminal.
The current permission mode carries over, but a temporary bypass does not.
If the restart would loosen this session's permissions, for example by losing
a `/permissions` deny rule, PacketCode installs the update and leaves the
restart to you.
The CLI leaves running chats alone. If a replacement or version
check fails, the updater keeps the installed copy or restores it. If the
filesystem prevents restoration, close active processes and restore the
reported `.previous` file to the original executable path. This recovers
the executable only. It does not rewind saved conversations or settings.

## Local release process

Use a clean checkout of the same commit on Windows, macOS and Linux. The
[release driver](../scripts/release.py) runs tests locally. GitHub Releases
stores the finished archives. Application checks and publishing run locally.
GitHub only deploys the [prebuilt website](website.md) from `gh-pages`.

### One-time signing setup

Both installers already pin the Ed25519 key used for v0.6.4. Its fingerprint
is `SHA256:FKdVNbsgpwbn4DWKWv2YLVIqbeU2HTUJJLPWMDDV0ls`. For subsequent
releases, use the same key and [start with the checks](#1-run-the-checks).
The setup below is for a new project with empty pins.

The release maintainer keeps a dedicated passphrase-protected Ed25519 key
outside the repository. On Linux, create it once if you do not have one.
Keep an encrypted backup of the private key and share the public fingerprint.

```bash
ssh-keygen -t ed25519 -f "$HOME/.ssh/packetcode-release"
ssh-keygen -lf "$HOME/.ssh/packetcode-release.pub"
python3 scripts/release.py pin "$HOME/.ssh/packetcode-release.pub"
git diff -- install.sh install.ps1
```

Review and commit both installer changes before collecting release checks.
The command embeds only the public key, without its comment. An empty or
mismatched pin blocks preparation. A rotation needs an explicit plan for
verifying earlier tags. Use the installers from the updated `main` branch
for new releases. Saved copies of older installers only understand Sigstore.

### 1. Run the checks

All three machines need Git, Go, Python 3.11 or newer, Bash and OpenSSH with
`ssh-keygen -Y` support. On Windows, install Git for Windows and run
`python scripts/release.py check` in PowerShell. The driver selects Go 1.26.12 via `GOTOOLCHAIN`.

Linux also needs a C compiler for the race detector, Make, tar, unzip,
sha256sum, Node.js 20 or newer, Chromium system libraries, GoReleaser v2.9.0
and golangci-lint v2.9.0 built with Go 1.26. Use a Linux checkout with LF
line endings and full tag history. Keep the Python environment outside
`dist/release`. For example, on Linux run

```bash
python3 -m venv dist/venv
. dist/venv/bin/activate
python3 -m pip install -r scripts/requirements-tui.txt
GOTOOLCHAIN=go1.26.12 go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.9.0
export PATH="$(go env GOPATH)/bin:$PATH"
npm ci --ignore-scripts
npx playwright install --with-deps chromium
```

On Linux and macOS run

```bash
python3 scripts/release.py check
```

Each host verifies modules, vets and tests the code, tests signing with
temporary keys, builds the native CLI and runs the smoke scenarios. Windows
also repeats the persistence tests ten times. The [offline updater checks](testing.md#signed-updates-and-restart)
cover replacement, rollback and reopening a saved chat. Linux runs race detection,
lint for all three OS targets, govulncheck, terminal goldens, both Chromium
suites, screenshot capture, installer tests and a six-archive snapshot. The
snapshot also runs the packaged Linux executable. Run `make release-dry-run`
for packaging alone. It cleans only `dist/release/`.

Copy `dist/checks/windows.json` and `dist/checks/darwin.json` from your
trusted native checkouts into `dist/checks/` beside `linux.json` on the
Linux host. These files are local records of test results. Anyone with
write access can modify them. Review the logs and transfer the files
directly between machines you control. A dirty run records no pass.
Recheck all three after changing the commit.

### 2. Prepare locally

Check `git ls-remote origin refs/heads/main` against `git rev-parse HEAD`
before creating a local tag. Publication requires an exact match. If main
has advanced, select the new final commit and repeat the three native
checks before preparing the release.

Choose an unused stable version newer than all published versions. From
the checked Linux checkout, with your Git author identity configured, run

```bash
tag=v0.10.0  # use only if still unused
python3 scripts/release.py prepare "$tag" --key "$HOME/.ssh/packetcode-release"
```

This checks the local records and key, creates an annotated **local** tag,
builds the six archives with publishing disabled, verifies them, runs the
packaged executable and signs the checksum file. It checks the signature
against the pinned public key and verifies the tag, commit and file hashes.
Review `dist/release/` before proceeding. A new snapshot replaces that
directory. Preserve a failed tag for diagnosis and use a fresh patch version
for a source fix. Never move a published tag.

### 3. Publish explicitly

First get the checked commit onto `main` with the workflow removals and
installer pins. Use the GitHub CLI authenticated for `packetloss404/packetcode`
and an `origin` push URL for that repository. Run only when ready to publish.

```bash
python3 scripts/release.py publish "$tag"
```

The driver rechecks the local evidence, signed assets and remote `main`,
refuses an existing remote tag, pushes just the annotated tag, then uploads
the nine files as a draft. It downloads and verifies the draft before making
it public. If an upload or verification fails, inspect the remote tag and
draft before attempting recovery. Keep incomplete drafts private. After
publication, check the displayed assets, follow the
[screenshot guide](../tools/screenshots/README.md) and rebuild the
[static website](website.md). Those steps do not run automatically.

## What is published

New archives include the executable, `LICENSE`, `THIRD-PARTY-NOTICES`, `README.md` and `CHANGELOG.md`.
The [download table](../README.md#download-a-binary-directly) links to the latest
published assets.

| Platform | Archive | Executable |
| --- | --- | --- |
| macOS Apple silicon (ARM64) | `packetcode-darwin-arm64.tar.gz` | `packetcode` |
| macOS Intel (x86-64) | `packetcode-darwin-amd64.tar.gz` | `packetcode` |
| Linux x86-64 | `packetcode-linux-amd64.tar.gz` | `packetcode` |
| Linux ARM64 | `packetcode-linux-arm64.tar.gz` | `packetcode` |
| Windows x86-64 | `packetcode-windows-amd64.zip` | `packetcode.exe` |
| Windows ARM64 | `packetcode-windows-arm64.zip` | `packetcode.exe` |

Local releases also include

| File | Contents |
| --- | --- |
| `build.json` | Tag, full commit, repository, Go version and native systems checked |
| `checksums.txt` | SHA-256 for all six archives and `build.json` |
| `checksums.txt.sig` | OpenSSH signature of the exact checksum file, bound to the version |

The signed metadata is the maintainer's statement about the build. Local
builds do not issue independent GitHub provenance attestations.

## Verifying a download

For versions after v0.6.3 both current installers require `ssh-keygen` and
the detached signature. A missing key, missing signature or failed
verification stops installation before extraction. Use a trusted installer
or checkout. Do not trust a public key supplied alongside the download.

To verify manually from a trusted checkout, put the archive, `checksums.txt`,
`checksums.txt.sig` and `build.json` in a new directory. For example, from
the repository root run

```bash
python3 scripts/release.py verify v0.7.0 /path/to/download
```

Use Python 3.11 or newer. Verify prints each archive it checked, plus
`build.json` if present. Check that your archive appears before extracting it.
The command rejects a missing archive, an invalid signature, unexpected or
duplicate manifest entries and mismatched bytes. In the v0.6.4 checkout
the script checks only the signature. Also use `sha256sum --check --ignore-missing checksums.txt`
in the download directory with that older verifier. On macOS use
`shasum -a 256 --check --ignore-missing checksums.txt`. The
[OpenSSH manual](https://man.openbsd.org/ssh-keygen.1) documents signature
verification. The signer is `packetcode` and the namespace is
`packetcode-<tag>`.

For old releases through v0.6.3, the installers keep the original Sigstore
verification with `cosign` and `checksums.txt.pem`. Use `REQUIRE_SIGNATURE=1`
or `-RequireSignature` to require that check. Versions before v0.6.0 were
unsigned. Legacy verification only reads existing signatures.

## Rollback and recovery

Stop active sessions and save local changes before replacing a binary.
Keep a private, encrypted backup of the configuration, session files and
workspaces you need. They can contain credentials and conversation data.
For the 0.7.0 to 0.6.4 rollback, use a trusted checkout and the same install
directory you used before. On macOS or Linux run

```bash
VERSION=v0.6.4 bash install.sh
packetcode --version
```

In PowerShell run

```powershell
./install.ps1 -Version v0.6.4
packetcode --version
```

Check the version on your PATH. Inspect any interrupted write before
resubmitting a job. No state migration is needed between these two versions.
If a published asset is wrong, keep the original tag intact, document the
problem and issue a corrected patch after rerunning the native checks.

## Optional OS signing

The checksum signature is mandatory for every local publication. OS signing
uses separate credentials supplied to the Linux build environment. Keep them
out of Git. `sh scripts/report-signing-config.sh` reports their presence.
Set `REQUIRE_SIGNING=1` to require both OS credentials.

- For Apple Developer ID signing and notarization, GoReleaser uses
  `MACOS_SIGN_P12` (base64), `MACOS_SIGN_PASSWORD`, `MACOS_NOTARY_ISSUER_ID`,
  `MACOS_NOTARY_KEY_ID` and `MACOS_NOTARY_KEY` (the .p8 contents).
- The existing [Windows hook](../scripts/sign-windows.sh) accepts an exportable
  PKCS#12 via `WINDOWS_SIGN_P12` (base64), `WINDOWS_SIGN_PASSWORD` and an
  optional `WINDOWS_SIGN_TIMESTAMP`. It needs `osslsigncode`. Hardware-backed
  public signing requires a different integration. See [backlog](backlog.md).

## Local checks

For native macOS or Linux development, build and verify the current checkout:

```bash
make build
./bin/packetcode --version
./bin/packetcode doctor --check version
```

To compile Apple silicon and Linux executables explicitly from either host:

```bash
GOOS=darwin GOARCH=arm64 make build BINARY=dist/packetcode-darwin-arm64/packetcode
GOOS=linux GOARCH=amd64 make build BINARY=dist/packetcode-linux-amd64/packetcode
GOOS=linux GOARCH=arm64 make build BINARY=dist/packetcode-linux-arm64/packetcode
```

`make build` embeds the current checkout's version and commit. `bin/` and
`dist/` are ignored local build output; a Linux executable needs a Linux host
or container to run. To validate packaging and installer behavior on Linux run

```bash
make release-dry-run
make release-check
make install-test
python3 -m unittest discover -s scripts -p release_test.py
```
