#!/usr/bin/env python3
"""Check a native checkout, prepare a signed local build, or explicitly publish it."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
REPO = "packetloss404/packetcode"
DIST = Path("dist/release")
CHECKS = Path("dist/checks")
SYSTEMS = ("linux", "darwin", "windows")
GO = "go1.26.12"
ARCHIVES = [
    f"packetcode-{system}-{arch}" + (".zip" if system == "windows" else ".tar.gz")
    for system in SYSTEMS for arch in ("amd64", "arm64")
]
ASSETS = ARCHIVES + ["build.json", "checksums.txt", "checksums.txt.sig"]
PIN = re.compile(r"(?m)^( *\$?RELEASE_KEY=)'([^'\n]*)'$")
INSTALLERS = (Path("install.sh"), Path("install.ps1"))


def require(ok, message):
    if not ok:
        raise ValueError(message)


def run(*args, **options):
    print("+", *args, flush=True)
    subprocess.run(args, check=True, **options)


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def clean_head():
    require(not output("git", "status", "--porcelain", "--untracked-files=all"),
            "Release evidence requires a clean checkout. Commit or set aside local changes first.")
    return output("git", "rev-parse", "HEAD")


def version(tag):
    require(re.fullmatch(r"v(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", tag),
            "Expected a stable vMAJOR.MINOR.PATCH tag")
    return tuple(map(int, tag[1:].split(".")))


def public_key(value):
    fields = value.split()
    require(len(fields) >= 2 and fields[0] == "ssh-ed25519", "Pin an Ed25519 public key first")
    raw = base64.b64decode(fields[1], validate=True)
    require(len(raw) == 51 and raw[:19] == b"\0\0\0\x0bssh-ed25519\0\0\0\x20", "Invalid Ed25519 key")
    return " ".join(fields[:2])


def installer_keys():
    keys = []
    for path in INSTALLERS:
        matches = PIN.findall(path.read_text(encoding="utf8"))
        require(len(matches) == 1, f"Missing or ambiguous public key in {path}")
        keys.append(matches[0][1])
    require(keys[0] == keys[1], "Installer public keys disagree")
    return keys[0]


def pin(path):
    require(path.suffix == ".pub", "Supply only the public .pub file")
    key = public_key(path.read_text(encoding="utf8"))
    require(installer_keys() in ("", key), "Key rotation requires preserving historical verification")
    for path in INSTALLERS:
        text = path.read_text(encoding="utf8")
        path.write_text(PIN.sub(r"\1'" + key + "'", text), encoding="utf8", newline="\n")
    print("Review and commit both installer pins before running release checks.")


def verify_signature(folder, tag):
    key = public_key(installer_keys())
    checksums = (folder / "checksums.txt").read_bytes()
    with tempfile.TemporaryDirectory() as directory:
        allowed = Path(directory) / "allowed_signers"
        allowed.write_text("packetcode " + key + "\n", encoding="ascii")
        run("ssh-keygen", "-Y", "verify", "-f", allowed, "-I", "packetcode", "-n", "packetcode-" + tag,
            "-s", folder / "checksums.txt.sig", input=checksums)
    return checksums


def host():
    system = {"win32": "windows", "darwin": "darwin", "linux": "linux"}[sys.platform]
    require(output("go", "env", "GOOS") == system and
            output("go", "env", "GOARCH") == output("go", "env", "GOHOSTARCH"),
            "Unset cross-compilation overrides for native checks")
    require(output("go", "env", "GOVERSION") == GO, f"Use GOTOOLCHAIN={GO}")
    return system


def evidence(system, head):
    return {"system": system, "commit": head, "go": GO, "passed": True}


def require_checks(head):
    for system in SYSTEMS:
        path = CHECKS / f"{system}.json"
        require(path.is_file() and json.loads(path.read_text()) == evidence(system, head),
                f"Missing or stale {system} release checks for {head}")


def linux_checks(binary):
    require("version 2.9.0 " in output("golangci-lint", "version"), "Use golangci-lint v2.9.0")
    require(re.search(r"\b2\.9\.0\b", output("goreleaser", "--version")), "Use GoReleaser v2.9.0")
    for system in SYSTEMS:
        run("golangci-lint", "run", "--max-issues-per-linter=0", "--max-same-issues=0", "./...",
            env=dict(os.environ, GOOS=system))
    run("make", "vulncheck")
    run("make", "tui-golden-check", "install-test")
    run("sh", "scripts/test-signing-config.sh")
    run(sys.executable, "-m", "unittest", "discover", "-s", "tools/screenshots", "-p", "*_test.py")
    run("npm", "ci", "--ignore-scripts")
    run("npx", "playwright", "install", "chromium")
    run("make", "browser-test", "site-check")
    with tempfile.TemporaryDirectory(dir="dist") as directory:
        preview = Path(directory) / "capture"
        run(sys.executable, "tools/screenshots/demo_capture.py", "--binary", binary, "--output", preview)
        run("node", "tools/screenshots/render.mjs", preview)
    run("make", "goreleaser-check", "release-dry-run")
    smoke_archive()


def smoke_archive(expected=None):
    arch = output("go", "env", "GOHOSTARCH")
    with tempfile.TemporaryDirectory() as directory:
        run("tar", "-xzf", DIST / f"packetcode-linux-{arch}.tar.gz", "-C", directory, "packetcode")
        actual = output(Path(directory) / "packetcode", "--version")
        print(actual)
        if expected:
            require(actual == expected, "Archive version or commit does not match")


def check():
    system = host()
    CHECKS.mkdir(parents=True, exist_ok=True)
    result = CHECKS / f"{system}.json"
    result.unlink(missing_ok=True)
    head = output("git", "rev-parse", "HEAD")
    dirty = bool(output("git", "status", "--porcelain", "--untracked-files=all"))
    if dirty:
        print("Local changes present. Checks will run without recording release evidence.", flush=True)
    run(sys.executable, "-m", "unittest", "discover", "-s", "scripts", "-p", "release_test.py")
    run("go", "mod", "verify")
    run("go", "vet", "./...")
    flags = ["-race", "-coverprofile=coverage.out"] if system == "linux" else []
    run("go", "test", "-count=1", *flags, "./...")
    if system == "windows":
        run("go", "test", "-count=10", "./internal/atomicfile")
    binary = CHECKS / ("packetcode.exe" if system == "windows" else "packetcode")
    run("go", "build", "-trimpath", "-ldflags", f"-s -w -X main.version=check -X main.commit={head}",
        "-o", binary, "./cmd/packetcode")
    run(binary, "--version")
    run(binary, "--help")
    run(binary, "run", "--help")
    # On Windows use Git Bash, not the system32 WSL launcher.
    bash = Path(shutil.which("git")).parent.parent / "bin/bash.exe" if system == "windows" else "bash"
    run(bash, "smoke.sh")
    if system == "linux":
        linux_checks(binary)
    if dirty:
        print("Checks passed for local changes. Run again from a clean commit before release.")
        return
    require(clean_head() == head, "HEAD changed during checks")
    result.write_text(json.dumps(evidence(system, head)) + "\n")
    print("Passed:", result, head)


def digest(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def manifest(folder, names):
    return "".join(f"{digest(folder / name)}  {name}\n" for name in sorted(names))


def metadata(tag, head):
    return {"tag": tag, "commit": head, "repository": REPO, "go": GO, "native_checks": list(SYSTEMS)}


def verify_build(folder, tag, head):
    signed = verify_signature(folder, tag)
    require(json.loads((folder / "build.json").read_text()) == metadata(tag, head),
            "Signed build metadata does not match this release")
    expected = manifest(folder, ARCHIVES + ["build.json"]).encode()
    require(signed == expected, "Release contents differ from signed checksums")


def verify_download(folder, tag):
    """Verify a user's subset of the release without following manifest paths."""
    signed = verify_signature(folder, tag)
    entries = {}
    for line in signed.decode("ascii").splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  (.+)", line)
        require(match is not None, "Malformed checksums.txt entry")
        checksum, name = match.groups()
        require(name not in entries, f"Duplicate checksum for {name}")
        entries[name] = checksum
    names = ARCHIVES + ["build.json"]
    require(set(entries) == set(names), "Unexpected or missing release filenames in checksums.txt")
    verified = []
    for name in names:
        path = folder / name
        if not path.exists() and not path.is_symlink():
            continue
        require(not path.is_symlink() and path.is_file(), f"Expected a regular file for {name}")
        require(digest(path) == entries[name], f"Checksum mismatch for {name}")
        verified.append(name)
    require(any(name in ARCHIVES for name in verified), "Download a release archive to verify")
    for name in verified:
        print("Verified:", name)


def gate(tag):
    require(version(tag) > (0, 6, 3), "Use a new version after v0.6.3")
    require(host() == "linux", "Prepare and publish on the Linux check host")
    head = clean_head()
    require_checks(head)
    public_key(installer_keys())
    require(not output("git", "ls-files", ".github/workflows"), "Remove all Actions workflows before tagging")
    return head


def prepare(tag, key):
    head = gate(tag)
    require(key.is_file(), "Supply a local signing key")
    require(not key.resolve().is_relative_to(ROOT), "Keep the private key outside the checkout")
    require(public_key(output("ssh-keygen", "-y", "-f", key)) == installer_keys(), "Wrong release key")
    require(re.search(r"\b2\.9\.0\b", output("goreleaser", "--version")), "Use GoReleaser v2.9.0")
    require(not output("git", "tag", "--list", tag), f"{tag} already exists")
    require(not output("git", "tag", "--points-at", head), "Commit already tagged")
    if os.environ.get("REQUIRE_SIGNING") == "1":
        require(os.getenv("MACOS_SIGN_P12") and os.getenv("WINDOWS_SIGN_P12"), "Missing OS signing credentials")
    run("sh", "scripts/report-signing-config.sh")
    run("git", "tag", "-a", tag, "-m", tag, head)
    run("goreleaser", "release", "--clean", "--skip=publish")
    run("make", "release-check")
    smoke_archive(f"packetcode {tag[1:]} ({head})")
    require(clean_head() == head, "HEAD changed during build")
    (DIST / "build.json").write_text(json.dumps(metadata(tag, head), indent=2) + "\n")
    checksums = DIST / "checksums.txt"
    checksums.write_text(manifest(DIST, ARCHIVES + ["build.json"]))
    run("ssh-keygen", "-Y", "sign", "-f", key, "-n", "packetcode-" + tag, checksums)
    verify_build(DIST, tag, head)
    print("Verified local release at", DIST, "for", tag, head)


def publish(tag):
    head = gate(tag)
    ref = f"refs/tags/{tag}"
    require(output("git", "rev-parse", ref + "^{commit}") == head, "Local tag differs from HEAD")
    require(output("git", "cat-file", "-t", ref) == "tag", "Expected an annotated tag")
    verify_build(DIST, tag, head)
    url = output("git", "remote", "get-url", "--push", "origin")
    require(url.removesuffix(".git") in (f"git@github.com:{REPO}", f"https://github.com/{REPO}"),
            "Unexpected publication remote")
    require(output("git", "ls-remote", url, "refs/heads/main") == f"{head}\trefs/heads/main",
            "Push the checked commit to main first")
    require(not output("git", "ls-remote", url, ref), "Remote tag exists. Never move it.")
    require(output("gh", "api", "--hostname", "github.com", f"repos/{REPO}", "--jq", ".permissions.push") == "true",
            "Authenticate GitHub CLI with write access before pushing a tag")
    run("git", "push", "--no-follow-tags", url, f"{ref}:{ref}")
    target = ["--repo", f"github.com/{REPO}"]
    run("gh", "release", "create", tag, *target, "--verify-tag", "--draft", "--generate-notes",
        *(DIST / name for name in ASSETS))
    with tempfile.TemporaryDirectory() as directory:
        run("gh", "release", "download", tag, *target, "--dir", directory)
        folder = Path(directory)
        require(sorted(p.name for p in folder.iterdir()) == sorted(ASSETS), "Unexpected draft assets")
        verify_build(folder, tag, head)
    run("gh", "release", "edit", tag, *target, "--draft=false")
    run("gh", "release", "view", tag, *target)


def main():
    os.chdir(ROOT)
    os.environ["GOTOOLCHAIN"] = GO
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="action", required=True)
    commands.add_parser("check", help="Run native checks and record the result only if clean")
    commands.add_parser("pin", help="Embed the public release key").add_argument("public", type=Path)
    build = commands.add_parser("prepare", help="Tag locally, build and sign without uploading")
    build.add_argument("tag")
    build.add_argument("--key", required=True, type=Path)
    commands.add_parser("publish", help="Push the tag, upload, verify and publish the draft").add_argument("tag")
    verify = commands.add_parser("verify", help="Verify the signature and downloaded release files")
    verify.add_argument("tag")
    verify.add_argument("directory", type=Path)
    args = parser.parse_args()
    if args.action == "check":
        check()
    elif args.action == "pin":
        pin(args.public)
    elif args.action == "prepare":
        prepare(args.tag, args.key)
    elif args.action == "verify":
        version(args.tag)
        verify_download(args.directory, args.tag)
    else:
        publish(args.tag)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"release: {error}")
