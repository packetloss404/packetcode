"""Local release gates. No remote operations or permanent keys."""
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import release


class ReleaseTests(unittest.TestCase):
    tag = "v1.2.3"
    head = "a" * 40

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        for name in ("install.sh", "install.ps1"):
            shutil.copyfile(release.ROOT / name, self.root / name)
        pins = (self.root / "install.sh", self.root / "install.ps1")
        for field, value in (("CHECKS", self.root), ("DIST", self.root), ("INSTALLERS", pins)):
            self.enterContext(patch.object(release, field, value))

    def test_checks_must_all_match(self):
        with self.assertRaisesRegex(ValueError, "linux"):
            release.require_checks(self.head)
        for system in release.SYSTEMS:
            (self.root / f"{system}.json").write_text(json.dumps(release.evidence(system, self.head)))
        release.require_checks(self.head)
        with self.assertRaisesRegex(ValueError, "stale"):
            release.require_checks("b" * 40)
        (self.root / "windows.json").write_text(json.dumps(release.evidence("linux", self.head)))
        with self.assertRaisesRegex(ValueError, "windows"):
            release.require_checks(self.head)

    def test_gate_rejects_old_or_malformed_tag(self):
        for tag in ("v0.6.3", "1.2.3", "v00.8.9", "v1.2.3-rc", "--help", "v1.2.3\n"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release.gate(tag)

    def test_no_tag_or_upload_when_checks_missing(self):
        with patch.object(release, "host", return_value="linux"), \
             patch.object(release, "clean_head", return_value=self.head), \
             patch.object(release, "run") as run:
            for operation in (lambda: release.prepare(self.tag, self.root), lambda: release.publish(self.tag)):
                with self.assertRaisesRegex(ValueError, "Missing or stale"):
                    operation()
            run.assert_not_called()

    def test_dirty_checkout_blocks_evidence(self):
        with patch.object(release, "output", return_value="?? untracked.go"), self.assertRaises(ValueError):
            release.clean_head()

    def sign_example(self):
        # Replace the pin in disposable copies only, even after the first release.
        for path in release.INSTALLERS:
            text = path.read_text(encoding="utf8")
            path.write_text(release.PIN.sub(r"\1''", text), encoding="utf8")
        key = self.root / "test"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key], check=True)
        release.pin(key.with_suffix(".pub"))
        self.assertTrue(release.installer_keys().startswith("ssh-ed25519 "))
        for archive in release.ARCHIVES:
            (self.root / archive).write_text(archive)
        (self.root / "build.json").write_text(json.dumps(release.metadata(self.tag, self.head)))
        checksums = self.root / "checksums.txt"
        checksums.write_bytes(release.manifest(self.root, release.ARCHIVES + ["build.json"]).encode())
        subprocess.run(["ssh-keygen", "-Y", "sign", "-f", key, "-n", "packetcode-" + self.tag, checksums], check=True)

    def test_download_verifies_partial_archives_and_metadata(self):
        self.sign_example()
        for name in release.ARCHIVES[1:]:
            (self.root / name).unlink()
        release.verify_download(self.root, self.tag)
        metadata = self.root / "build.json"
        metadata.write_text("{}")
        with self.assertRaisesRegex(ValueError, "Checksum mismatch for build.json"):
            release.verify_download(self.root, self.tag)
        metadata.unlink()
        release.verify_download(self.root, self.tag)
        archive = self.root / release.ARCHIVES[0]
        archive.write_bytes(b"modified")
        with self.assertRaisesRegex(ValueError, "Checksum mismatch for packetcode"):
            release.verify_download(self.root, self.tag)
        archive.unlink()
        with self.assertRaisesRegex(ValueError, "Download a release archive"):
            release.verify_download(self.root, self.tag)

    def test_download_rejects_ambiguous_or_unexpected_manifest_names(self):
        self.sign_example()
        manifest = (self.root / "checksums.txt").read_bytes()
        for invalid in (manifest + manifest, manifest.replace(b"build.json", b"../outside"),
                        manifest.replace(b"  build.json", b"*build.json")):
            with patch.object(release, "verify_signature", return_value=invalid), self.assertRaises(ValueError):
                release.verify_download(self.root, self.tag)

    def test_signature_binds_version_commit_and_every_asset(self):
        self.sign_example()
        release.verify_build(self.root, self.tag, self.head)
        with self.assertRaises(subprocess.CalledProcessError):
            release.verify_build(self.root, "v9.9.9", self.head)
        with self.assertRaisesRegex(ValueError, "metadata"):
            release.verify_build(self.root, self.tag, "b" * 40)
        (self.root / release.ARCHIVES[-1]).write_bytes(b"modified")
        with self.assertRaisesRegex(ValueError, "contents"):
            release.verify_build(self.root, self.tag, self.head)
        (self.root / "checksums.txt").write_bytes(b"forged")
        with self.assertRaises(subprocess.CalledProcessError):
            release.verify_build(self.root, self.tag, self.head)

    def test_installer_verifies_raw_bytes_and_rejects_forgery(self):
        self.sign_example()
        if sys.platform == "win32":
            script = release.INSTALLERS[1].read_text(encoding="utf8")
            function = script[script.index("function Confirm-"):script.index("$archive =")]
            args = ["powershell.exe", "-NoProfile", "-Command",
                    "$ErrorActionPreference='Stop'\n" + function + "Confirm-ReleaseSignature $PWD 'v1.2.3'"]
        else:
            script = release.INSTALLERS[0].read_text(encoding="utf8")
            args = ["bash", "-ec", script[:script.index("# Everything runs from main")] + """
VERSION=v1.2.3
TMPDIR=$PWD
CHECKSUMS_URL=https://example.invalid/checksums.txt
curl() { test "$2" = "$CHECKSUMS_URL.sig" && test -f "$4"; }
verify_signature
"""]
        subprocess.run(args, cwd=self.root, check=True)
        (self.root / "checksums.txt").write_bytes(b"forged")
        self.assertNotEqual(subprocess.run(args, cwd=self.root, capture_output=True).returncode, 0)

    def publication(self, *, authorized="true", download=None):
        outputs = [self.head, "tag", f"git@github.com:{release.REPO}.git",
                   self.head + "\trefs/heads/main", "", authorized]
        self.enterContext(patch.object(release, "gate", return_value=self.head))
        self.enterContext(patch.object(release, "output", side_effect=outputs))
        return self.enterContext(patch.object(release, "run", side_effect=download))

    def test_missing_release_access_stops_before_push(self):
        run = self.publication(authorized="false")
        with patch.object(release, "verify_build"), self.assertRaisesRegex(ValueError, "write access"):
            release.publish(self.tag)
        run.assert_not_called()

    def test_invalid_draft_never_goes_public(self):
        run = self.publication()
        with patch.object(release, "verify_build"):
            with self.assertRaisesRegex(ValueError, "draft assets"):
                release.publish(self.tag)
        calls = [call.args for call in run.call_args_list]
        self.assertIn("--draft", calls[1])
        self.assertIn("--verify-tag", calls[1])
        self.assertFalse(any("edit" in args for args in calls))

    @staticmethod
    def download_assets(*args):
        if args[2] == "download":
            for name in release.ASSETS:
                (Path(args[-1]) / name).touch()

    def test_publish_requires_verified_download(self):
        run = self.publication(download=self.download_assets)
        with patch.object(release, "verify_build", side_effect=[None, ValueError("corrupt")]):
            with self.assertRaisesRegex(ValueError, "corrupt"):
                release.publish(self.tag)
        self.assertFalse(any("edit" in call.args for call in run.call_args_list))

    def test_successful_publication_uploads_only_release_files(self):
        run = self.publication(download=self.download_assets)
        with patch.object(release, "verify_build") as verify:
            release.publish(self.tag)
        calls = [call.args for call in run.call_args_list]
        self.assertEqual([args[2] for args in calls], ["--no-follow-tags", "create", "download", "edit", "view"])
        self.assertEqual([arg.name for arg in calls[1] if isinstance(arg, Path)], release.ASSETS)
        self.assertEqual(verify.call_count, 2)
        self.assertIn("--draft=false", calls[3])


if __name__ == "__main__":
    unittest.main()
