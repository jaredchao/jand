#!/usr/bin/env python3
"""Exercise the actual shell installer for each site/edition pair without touching a live release."""
import hashlib
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest

from release import agent_doc, quickstart, write_installers

ORIGINS = ["https://jand.zhou-wei.com", "https://jand-global.zhou-wei.com"]
VERSION = "0.6.1"


class EditionInstallerTests(unittest.TestCase):
    def test_site_and_edition_are_pinned_even_with_a_stale_version_override(self):
        for origin in ORIGINS:
            for edition in ("cn", "global"):
                with self.subTest(origin=origin, edition=edition):
                    self.run_installer(origin, edition)

    def test_damage_stops_installation_before_replacing_existing_binary(self):
        self.run_installer(ORIGINS[0], "global", corrupt=True)

    def run_installer(self, origin, edition, corrupt=False):
        with tempfile.TemporaryDirectory() as directory:
            tmp = Path(directory)
            site = tmp / "site"
            write_installers(site, edition=edition, version=VERSION, origin=origin)
            expected_base = f"{origin}/downloads/jand/v{VERSION}/{edition}"
            powershell = (site / "install.ps1").read_text(encoding="utf-8-sig")
            self.assertIn(f"$siteBase = '{expected_base}'", powershell)
            self.assertIn(f"$edition = '{edition}'", powershell)
            name = f"jand-{VERSION}-linux-amd64"
            package = tmp / name
            package.mkdir()
            binary = package / "jand"
            binary.write_text(f"#!/bin/sh\necho {edition}\n")
            binary.chmod(0o755)
            archive = site / (name + ".tar.gz")
            with tarfile.open(archive, "w:gz") as out:
                out.add(package, arcname=name)
            digest = "0" * 64 if corrupt else hashlib.sha256(archive.read_bytes()).hexdigest()
            (site / "SHA256SUMS.txt").write_text(f"{digest}  {archive.name}\n")
            # These stand-ins only provide this target and these two exact HTTPS URLs.
            for tool, lines in {
                "uname": 'case "$1" in -s) echo Linux;; -m) echo x86_64;; *) exit 1;; esac',
                "curl": ('test "$1" = -fsSL && test "$2" = -o || exit 1\n'
                         'case "$4" in "$TEST_BASE/$TEST_ARCHIVE"|"$TEST_BASE/SHA256SUMS.txt") '
                         'cp "$TEST_FILES/${4##*/}" "$3";; *) exit 2;; esac'),
            }.items():
                executable = tmp / tool
                executable.write_text("#!/bin/sh\n" + lines + "\n")
                executable.chmod(0o755)
            dest = tmp / "install"
            dest.mkdir()
            (dest / "jand").write_text("unchanged")
            env = dict(os.environ, PATH=str(tmp) + os.pathsep + os.environ["PATH"],
                       JAND_NO_SETUP="1", JAND_INSTALL_DIR=str(dest), JAND_VERSION="v0.5.0",
                       TEST_FILES=str(site), TEST_BASE=expected_base, TEST_ARCHIVE=archive.name)
            result = subprocess.run(["sh", str(site / "install.sh")], env=env, capture_output=True, text=True)
            if corrupt:
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("Checksum mismatch", result.stderr)
                self.assertEqual((dest / "jand").read_text(), "unchanged")
            else:
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual((dest / "jand").read_bytes(), binary.read_bytes())
                self.assertIn("Installed " if edition == "global" else "已安装到", result.stdout)

    def test_global_guides_and_custom_relay(self):
        relay = ORIGINS[1]
        for windows in (True, False):
            text = quickstart(windows, relay, edition="global", default_relay=relay) + agent_doc(windows, relay, "global")
            for marker in ("__RELAY_URL__", "__JAND__", "<!--"):
                self.assertNotIn(marker, text)
            self.assertFalse(any("\u4e00" <= char <= "\u9fff" for char in text))
            custom = "https://custom.example"
            self.assertIn("setup --relay " + custom, quickstart(windows, custom, edition="global", default_relay=relay))


if __name__ == "__main__":
    unittest.main()
