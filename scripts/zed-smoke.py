"""Run a disposable Zed external agent against the local PacketCode fixture."""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]


def verify_cancellation(stderr):
    # The saved user prompt proves only that the turn started. Do not accept
    # a second attempt as evidence for a first one that reached its deadline.
    events = stderr.splitlines()
    if "SMOKE_WAIT_TIMEOUT" in events:
        raise RuntimeError("SMOKE_WAIT timed out before cancellation")
    if events.count("SMOKE_CANCELLED") != 1:
        raise RuntimeError("Expected exactly one SMOKE_CANCELLED from the local provider")


def exercise(root, zed):
    project, home, data = root / "demo", root / "pc", root / "zed"
    project.mkdir()
    home.mkdir()
    (data / "config").mkdir(parents=True)
    subprocess.run(["git", "init", "-q", project], check=True)
    (project / "readme.txt").write_text("Disposable editor check\n")
    for name, package in [("packetcode", "./cmd/packetcode"), ("smokestub", "./tools/smokestub")]:
        subprocess.run(["go", "build", "-o", root / name, package], cwd=ROOT, check=True)
    addr = root / "address"
    token = secrets.token_hex(16)
    # A file keeps the stub draining while Zed owns the foreground.
    diagnostic = root / "smokestub.stderr"
    with diagnostic.open("wb") as log:
        stub = subprocess.Popen([root / "smokestub", "-token", token, "-addr-file", addr], stderr=log)
    try:
        for _ in range(200):
            if addr.exists() and addr.stat().st_size:
                break
            if stub.poll() is not None:
                raise RuntimeError("Local test provider exited early")
            time.sleep(0.025)
        (home / "config.toml").write_text(f'''[default]
provider = "smokestub"
model = "smoke-model"
[providers.smokestub]
type = "openai_compatible"
base_url = "{addr.read_text()}/v1"
api_key_env = "PACKETCODE_SMOKE_TOKEN"
default_model = "smoke-model"
[[providers.smokestub.models]]
id = "smoke-model"
context_window = 128000
supports_tools = true
''')
        agent = dict(type="custom", command=str(root / "packetcode"),
                     args=["acp", "--permission-mode", "ask"],
                     env=dict(PACKETCODE_HOME=str(home), PACKETCODE_SMOKE_TOKEN=token,
                              PACKETCODE_NO_UPDATE_CHECK="1", HOME=str(root)))
        settings = dict(agent_servers={"PacketCode Local": agent}, auto_update=False,
                        telemetry=dict(diagnostics=False, metrics=False))
        (data / "config/settings.json").write_text(json.dumps(settings, indent=2))
        print("Workspace", project, "PacketCode data", home, flush=True)
        env = {k: v for k, v in os.environ.items() if k in ("PATH", "LANG", "TMPDIR", "USER", "SHELL")}
        env.update(HOME=str(root), XDG_CONFIG_HOME=str(root / ".config"))
        subprocess.run([zed, "--user-data-dir", data, project], cwd=project, env=env, check=True)
        if (project / "smoke-artifact.txt").read_text() != "written-by-smoke" or (project / "rejected.txt").exists():
            raise RuntimeError("Unexpected edit result")
        checks = ("SMOKE_WRITE", "Wrote smoke-artifact.txt", "SMOKE_REJECT",
                  "user rejected the proposed action", "SMOKE_WAIT")
        if not any(all(marker in text for marker in checks)
                   for text in (p.read_text() for p in (home / "sessions").glob("*.json"))):
            raise RuntimeError("The saved chat did not contain all expected turns")
        verify_cancellation(diagnostic.read_text(errors="replace"))
        print("SMOKE_CANCELLED confirmed. Approved and rejected file states and saved turns match")
    finally:
        stub.terminate()
        stub.wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("zed", type=Path, help="Path to the Zed editor executable (not the CLI launcher)")
    with tempfile.TemporaryDirectory(prefix="pc-editor-") as tmp:
        exercise(Path(tmp).resolve(), parser.parse_args().zed.resolve(strict=True))
