import hashlib
import json
import platform
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("package-marketplace.py")
PACKAGE = "mcp-1c-darwin-arm64"


class MarketplaceTest(unittest.TestCase):
    def test_pins_verified_bytes_and_refuses_bad_assets(self):
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            asset = folder / PACKAGE
            data = bytes.fromhex("cffaedfe0c000001") + b"test Mach-O payload"
            asset.write_bytes(data)
            digest = hashlib.sha256(data).hexdigest()
            (folder / "checksums.txt").write_text(f"{digest}  {PACKAGE}\n")

            def run(tag, destination, *options):
                return subprocess.run([sys.executable, SCRIPT, tag, folder, destination, "--platform", "darwin-arm64",
                                       *options],
                                      capture_output=True, check=False)

            previous = folder / "previous"
            result = run("v1.25.0", previous)
            self.assertEqual(result.returncode, 0, result.stderr)
            plugin = previous / "plugins" / PACKAGE
            launcher = plugin / "bin" / "launch.sh"
            original = launcher.read_bytes()
            self.assertIn(digest.encode(), original)
            self.assertEqual(launcher.stat().st_mode & 0o777, 0o755)
            manifest = json.loads((plugin / ".codex-plugin" / "plugin.json").read_text())
            self.assertEqual(manifest["version"], "1.25.0")
            self.assertEqual(manifest["mcpServers"]["1c"]["startup_timeout_sec"], 120)
            self.assertEqual(list((plugin / "bin").iterdir()), [launcher])

            updated = folder / "updated"
            result = run("v1.25.0", updated, "--plugin-version", "1.25.1")
            self.assertEqual(result.returncode, 0, result.stderr)
            newer = updated / "plugins" / PACKAGE
            for name in (".codex-plugin", ".claude-plugin"):
                self.assertEqual(json.loads((newer / name / "plugin.json").read_text())["version"], "1.25.1")
            market = json.loads((updated / ".claude-plugin/marketplace.json").read_text())
            self.assertEqual(market["plugins"][0]["version"], "1.25.1")
            self.assertEqual((newer / "bin/launch.sh").read_bytes(), original)
            refused = run("v1.25.0", folder / "invalid", "--plugin-version", "1.025.1")
            self.assertNotEqual(refused.returncode, 0)
            self.assertIn(b"--plugin-version", refused.stderr)
            self.assertFalse((folder / "invalid").exists())

            next_catalog = folder / "next"
            asset.unlink()
            self.assertNotEqual(run("v1.25.1", next_catalog).returncode, 0)
            self.assertFalse(next_catalog.exists())
            asset.write_bytes(data + b"changed")
            refused = run("v1.25.1", next_catalog)
            self.assertNotEqual(refused.returncode, 0)
            self.assertIn(b"SHA-256 mismatch", refused.stderr)
            self.assertFalse(next_catalog.exists())
            self.assertEqual(launcher.read_bytes(), original)


    @unittest.skipUnless(platform.system() in ("Darwin", "Linux"), "Unix launcher")
    def test_unix_launcher_requires_private_cache_and_preserves_client_path(self):
        with tempfile.TemporaryDirectory(dir="/tmp") as temp:
            home = Path(temp).resolve()
            project_bin = home / "project bin"
            project_bin.mkdir()
            spoof = project_bin / "stat"
            spoof.write_text("#!/bin/sh\nexit 99\n")
            spoof.chmod(0o700)
            launch = home / "launch.sh"
            payload = b'#!/bin/sh\nprintf "%s\\n" "$PATH"\n'
            asset = "mcp-1c-test"
            system = platform.system().lower()
            template = SCRIPT.with_name("marketplace") / "launch.sh.in"
            launcher = template.read_text().replace("@SYSTEM@", system).replace("@TAG@", "v1.25.0")
            launcher = launcher.replace("@ASSET@", asset).replace("@SHA256@", hashlib.sha256(payload).hexdigest())
            launch.write_text(launcher)
            root = home / ("Library/Caches" if system == "darwin" else ".cache")
            cache = root / "Feenlace" / "mcp-1c" / "v1.25.0"
            cache.mkdir(parents=True)
            cache.chmod(0o700)
            cache.parent.chmod(0o755)
            (root / "Feenlace").chmod(0o755)
            binary = cache / asset
            binary.write_bytes(payload)
            binary.chmod(0o700)

            def run():
                return subprocess.run(["/bin/sh", launch], env={"HOME": str(home), "PATH": str(project_bin)},
                                      capture_output=True, check=False)

            verified = run()
            self.assertEqual(verified.returncode, 0, verified.stderr)
            self.assertEqual(verified.stdout.decode().strip(), str(project_bin))
            root.chmod(0o777)
            protected = run()
            self.assertEqual(protected.returncode, 0, protected.stderr)
            home.chmod(0o755)
            refused = run()
            self.assertEqual(refused.returncode, 1, refused.stderr)
            self.assertIn(b"cache directory is not private", refused.stderr)
            self.assertFalse(refused.stdout)


if __name__ == "__main__":
    unittest.main()
