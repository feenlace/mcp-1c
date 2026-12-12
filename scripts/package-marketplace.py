#!/usr/bin/env python3
"""Generate platform launchers pinned to a verified Community release."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import struct
import tempfile


PLATFORMS = tuple(f"{system}-{arch}" for system in ("darwin", "linux", "windows")
                  for arch in ("amd64", "arm64"))
VARIABLES = ["MCP_1C_BASE_URL", "MCP_1C_USER", "MCP_1C_PASSWORD",
             "MCP_1C_REQUEST_TIMEOUT", "MCP_1C_MAX_RESPONSE_SIZE"]
DESCRIPTION = "MCP для 1С, Открытая редакция"
SETTINGS_DESCRIPTION = DESCRIPTION + ". После установки напишите в чате «Открой настройки 1С»."
STABLE_VERSION = r"(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)"
TEMPLATES = Path(__file__).resolve().with_name("marketplace")


def release_checksums(path):
    seen = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        match = re.fullmatch(r"([a-fA-F0-9]{64}) [ *]([^\s/\\]+)", line)
        if match is None or match[2] in seen:
            raise ValueError(f"Invalid or duplicate checksum entry in {path.name}")
        seen[match[2]] = match[1].lower()
    return seen


def verify_binary(path, platform, expected):
    if expected is None:
        raise ValueError(f"Missing checksum for {path.name}")
    with path.open("rb") as binary:
        if hashlib.file_digest(binary, "sha256").hexdigest() != expected:
            raise ValueError(f"SHA-256 mismatch for {path.name}")
        binary.seek(0)
        header = binary.read(64)
        system, arch = platform.split("-")
        arm = arch == "arm64"
        if system == "darwin":
            cpu = 0x0100000C if arm else 0x01000007
            valid = header.startswith(struct.pack("<II", 0xFEEDFACF, cpu))
        elif system == "linux":
            machine = 183 if arm else 62
            valid = header.startswith(b"\x7fELF\x02\x01") and header[18:20] == struct.pack("<H", machine)
        else:
            valid = False
            if len(header) == 64 and header.startswith(b"MZ"):
                binary.seek(struct.unpack_from("<I", header, 60)[0])
                machine = 0xAA64 if arm else 0x8664
                valid = binary.read(6) == b"PE\0\0" + struct.pack("<H", machine)
        if not valid:
            raise ValueError(f"Unexpected executable format for {path.name} ({platform})")


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def plugin_servers(system, settings_entry=False):
    windows = system == "windows"
    settings_args = ["--stdio", "--marketplace"] if settings_entry else []
    proxy = ["HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"]
    env_vars = [*VARIABLES, *proxy]
    if not windows:
        env_vars += [name.lower() for name in proxy]
    if system == "linux":
        env_vars += ["XDG_CACHE_HOME"]
    if windows:
        env_vars += ["LOCALAPPDATA", "SystemRoot"]
        codex = {"command": "cmd.exe", "args": ["/d", "/c", r"bin\launch.cmd", *settings_args]}
        # Expand the installed path after cmd has parsed operators, keeping its characters literal.
        claude = {
            "command": r"${SystemRoot}\System32\cmd.exe",
            "args": ["/d", "/e:on", "/v:on", "/s", "/c",
                     r"if defined FEENLACE_PLUGIN_ROOT (cd /d !FEENLACE_PLUGIN_ROOT! && .\bin\launch.cmd"
                     + "".join(" " + arg for arg in settings_args) + ") else exit /b 1"],
            "env": {"FEENLACE_PLUGIN_ROOT": "${CLAUDE_PLUGIN_ROOT}"},
        }
    else:
        codex = {"command": "/bin/sh", "args": ["bin/launch.sh", *settings_args]}
        claude = {"command": "/bin/sh", "args": ["${CLAUDE_PLUGIN_ROOT}/bin/launch.sh", *settings_args]}
    if settings_entry and system == "darwin":
        env_vars.append("CODEX_HOME")
    codex.update(cwd=".", env_vars=env_vars, startup_timeout_sec=120)
    return codex, claude


def package(tag, assets, destination, platforms, plugin_version=None, settings_entry=False):
    if not re.fullmatch("v" + STABLE_VERSION, tag):
        raise ValueError("Expected a release tag in the form vMAJOR.MINOR.PATCH")
    version = tag[1:] if plugin_version is None else plugin_version
    if not re.fullmatch(STABLE_VERSION, version):
        raise ValueError("Expected --plugin-version in the form MAJOR.MINOR.PATCH")
    if settings_entry and any(tuple(map(int, number.split("."))) <= (1, 25, 1) for number in (tag[1:], version)):
        raise ValueError("--settings-entry requires both a compatible binary and a plugin version newer than 1.25.1")
    if destination.exists() or destination.is_symlink():
        raise ValueError("The catalog destination must be a new directory")
    checksums = release_checksums(assets / "checksums.txt")
    entries = []
    with tempfile.TemporaryDirectory(prefix=".marketplace-", dir=destination.parent) as temp:
        catalog = Path(temp) / "catalog"
        for platform in dict.fromkeys(platforms):
            system, _ = platform.split("-")
            name = f"mcp-1c-{platform}"
            asset = name + (".exe" if system == "windows" else "")
            expected = checksums.get(asset)
            verify_binary(assets / asset, platform, expected)
            plugin = catalog / "plugins" / name
            filename = "launch.cmd" if system == "windows" else "launch.sh"
            launcher = plugin / "bin" / filename
            launcher.parent.mkdir(parents=True)
            script = (TEMPLATES / f"{filename}.in").read_text(encoding="utf-8")
            script = script.replace("@ASSET@", asset).replace("@TAG@", tag).replace("@SYSTEM@", system)
            if settings_entry and platform == "darwin-arm64":
                execute = 'exec "$binary" "$@"'
                script = script.replace(execute, 'FEENLACE_MCP_SHORTCUT_PACKAGE="$tag:$expected" ' + execute)
            launcher.write_text(script.replace("@SHA256@", expected), encoding="utf-8", newline="\n")
            launcher.chmod(0o644 if system == "windows" else 0o755)
            metadata = {"name": name, "version": version,
                        "description": SETTINGS_DESCRIPTION if settings_entry else DESCRIPTION}
            codex, claude = plugin_servers(system, settings_entry)
            write_json(plugin / ".codex-plugin" / "plugin.json", {**metadata, "mcpServers": {"1c": codex}})
            write_json(plugin / ".claude-plugin" / "plugin.json", {**metadata, "mcpServers": {"1c": claude}})
            entries.append({**metadata, "source": f"./plugins/{name}"})
        write_json(catalog / ".claude-plugin" / "marketplace.json", {
            "name": "feenlace", "owner": {"name": "Feenlace"}, "plugins": entries,
        })
        catalog.rename(destination)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag")
    parser.add_argument("assets", type=Path, help="directory containing verified binaries and checksums.txt")
    parser.add_argument("destination", type=Path, help="new catalog directory")
    parser.add_argument("--platform", action="append", choices=PLATFORMS,
                        help="generate one platform for a pilot (repeatable, defaults to all six)")
    parser.add_argument("--plugin-version", help="stable plugin version MAJOR.MINOR.PATCH (defaults to the tagged release)")
    parser.add_argument("--settings-entry", action="store_true",
                        help="pass the Marketplace settings arguments to assets that support them")
    args = parser.parse_args()
    try:
        package(args.tag, args.assets, args.destination, args.platform or PLATFORMS, args.plugin_version, args.settings_entry)
    except (OSError, ValueError) as error:
        parser.exit(1, f"{error}\n")


if __name__ == "__main__":
    main()
