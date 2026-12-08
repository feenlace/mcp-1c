"""Verify Windows Claude startup from a local copy of the prebundled ZIP payload."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import tempfile
import zipfile

from native_version import claude_version
import windows_native as native


PACKAGE = native.PACKAGE
MANIFEST = ".claude-plugin/plugin.json"
LAUNCH = "bin/launch.cmd"
BINARY = f"bin/{PACKAGE}.exe"
PINS = {
    MANIFEST: "72674df0560c2f7dabf2cdb1fc41dfb2007a31593bbe748f21c363ff4051ff0b",
    LAUNCH: "02412b33d48073428e77450c9c4fc035e1f564ffa98e4826df55f534ee9c370c",
    BINARY: native.PIN,
}
LAUNCHER = r"""@echo off
setlocal EnableExtensions DisableDelayedExpansion
set "FEENLACE_PACKAGED_EXE=%~dp0mcp-1c-windows-amd64.exe"
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -NonInteractive -Command ^
    "$ErrorActionPreference = 'Stop';" ^
    "$file = Get-Item -LiteralPath $env:FEENLACE_PACKAGED_EXE -Force;" ^
    "if ($file.PSIsContainer -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint) -or" ^
    "    (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash -ne 'f7fbe8cb77b61718ecd2e849c466f2a93ad2a6f256ce2de6743b9673f0477045') {" ^
    "    throw 'Packaged MCP executable failed its SHA-256 or file type check.'" ^
    "}"
if errorlevel 1 exit /b %errorlevel%
"%FEENLACE_PACKAGED_EXE%" %*
exit /b %errorlevel%
"""


def build_zip(source, staged_exe, output):
    manifest = (source / "plugins" / PACKAGE / MANIFEST).read_bytes().replace(b"\r\n", b"\n")
    files = {MANIFEST: manifest, LAUNCH: LAUNCHER.replace("\n", "\r\n").encode("ascii"),
             BINARY: staged_exe.read_bytes()}
    if {path: hashlib.sha256(data).hexdigest() for path, data in files.items()} != PINS:
        raise RuntimeError("bundled input differs from the checked fixture")
    with zipfile.ZipFile(output, "w") as archive:
        for path, data in files.items():
            archive.writestr(zipfile.ZipInfo(path, (1980, 1, 1, 0, 0, 0)), data,
                             zipfile.ZIP_DEFLATED, compresslevel=6)


def verify(source, temp):
    closed = "http://127.0.0.1:1"
    client = native.Client(temp, "claude", None, PACKAGE, "synthetic", "unused", closed, closed)
    client.command = native.resolve_client(temp, "claude", client.env, client.project, "windows-amd64")
    staged_exe = temp / "released.exe"
    url = f"https://github.com/feenlace/mcp-1c/releases/download/v{native.VERSION}/{PACKAGE}.exe"
    download = native.download(url, staged_exe, client.env, client.project)
    if download != 0:
        raise RuntimeError(f"official MCP release download exit {download}")
    if native.digest(staged_exe) != native.PIN or native.native_arch(staged_exe) != "amd64":
        raise RuntimeError("official MCP release PE does not match the published x64 artifact")

    fixture = temp / "fixture.zip"
    build_zip(source, staged_exe, fixture)
    print("prepared fixture ZIP SHA-256", native.digest(fixture), flush=True)
    catalog = temp / "marketplace"
    with zipfile.ZipFile(fixture) as archive:
        if archive.namelist() != list(PINS):
            raise RuntimeError("unexpected bundled ZIP paths")
        archive.extractall(catalog / "plugins" / PACKAGE)
    catalog_manifest = catalog / ".claude-plugin/marketplace.json"
    catalog_manifest.parent.mkdir()
    catalog_manifest.write_bytes(native.as_json({
        "name": "feenlace", "owner": {"name": "Feenlace"},
        "plugins": [{"name": PACKAGE, "source": f"./plugins/{PACKAGE}"}],
    }))

    plugin_id = f"{PACKAGE}@feenlace"
    client.run(["plugin", "marketplace", "add", str(catalog)])
    client.run(["plugin", "install", "--json", plugin_id])
    installed = json.loads(client.run(["plugin", "list", "--json"]))
    reports = [item for item in installed if item["id"] == plugin_id and item["enabled"]
               and item["version"] == native.VERSION]
    if len(reports) != 1:
        raise RuntimeError("Claude did not report the expected installed plugin")
    installed_path = Path(reports[0]["installPath"]).resolve()
    if not installed_path.is_relative_to(client.state.resolve()):
        raise RuntimeError("unexpected installation path outside the disposable profile")
    if {path: native.digest(installed_path / path) for path in PINS} != PINS:
        raise RuntimeError("installed package differs from the prebundled fixture")
    if client.path().exists() or "MCP_TIMEOUT" in client.env:
        raise RuntimeError("expected an empty launcher cache and the default MCP timeout")
    print("local install of extracted ZIP; stock MCP timeout; original launcher cache empty", flush=True)
    claude_version(client, native.PIN, "amd64", expected_binary=installed_path / BINARY)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    args = parser.parse_args()
    if os.name != "nt" or platform.machine().lower() not in ("amd64", "x86_64"):
        raise RuntimeError("native Windows x64 runner required")
    with tempfile.TemporaryDirectory(prefix="mp-bundled-", dir=os.environ.get("RUNNER_TEMP")) as name:
        verify(args.source.resolve(), Path(name))


if __name__ == "__main__":
    main()
