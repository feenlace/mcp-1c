"""Verify Windows launcher integrity refusal and recovery using a disposable copy."""

import argparse
import os
from pathlib import Path
import platform
import queue
import re
import subprocess
import tempfile
import threading

from native_version import RELEASE_SHA256, stop_owned_tree, windows_arm64_mcp_pids
import windows_native as native


PACKAGE = "mcp-1c-windows-arm64"
REQUEST = native.as_json({
    "jsonrpc": "2.0", "id": 1, "method": "initialize",
    "params": {"protocolVersion": "2025-11-25", "capabilities": {},
               "clientInfo": {"name": "marketplace-launcher-qa", "version": "1"}},
}) + b"\n"


def verify(source, temp):
    source_launcher = source / "plugins" / PACKAGE / "bin/launch.cmd"
    original = source_launcher.read_bytes()
    pin = RELEASE_SHA256["windows-arm64"]
    if set(re.findall(rb"\b[0-9a-f]{64}\b", original)) != {pin.encode()}:
        raise RuntimeError("candidate launcher pin differs from the published release SHA-256")

    launcher = temp / "bin/launch.cmd"
    launcher.parent.mkdir()
    localappdata = temp / "Local"
    localappdata.mkdir()
    binary = localappdata / "Feenlace" / "mcp-1c" / ("v" + native.VERSION) / (PACKAGE + ".exe")
    system_root = Path(os.environ["SystemRoot"])
    env = {name: os.environ[name] for name in ("PATH", "SystemRoot", "WINDIR", "ComSpec", "PATHEXT")
           if name in os.environ}
    env.update({"LOCALAPPDATA": str(localappdata), "HOME": str(temp), "USERPROFILE": str(temp),
                "APPDATA": str(temp), "TMP": str(temp), "TEMP": str(temp), "MCP_1C_BASE_URL": "http://127.0.0.1:1"})
    command = [system_root / "System32/cmd.exe", "/d", "/c", "bin\\launch.cmd"]

    launcher.write_bytes(original.replace(pin.encode(), b"0" * 64))
    with subprocess.Popen(command, cwd=temp, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE) as child:
        try:
            stdout, stderr = child.communicate(input=REQUEST, timeout=native.STARTUP)
        finally:
            stop_owned_tree(child)
    diagnostic = f"mcp-1c: Download SHA-256 mismatch for {PACKAGE}.exe (v{native.VERSION}).".encode()
    expected_reason = diagnostic in stderr.splitlines()
    if child.returncode != 1 or not expected_reason or stdout or binary.exists():
        raise RuntimeError(f"wrong pin refusal: exit {child.returncode}, expected reason {expected_reason}, "
                           f"stdout empty {not stdout}, binary exists {binary.exists()}")
    print("wrong pin PASS: SHA-256 mismatch, exit 1, empty stdout, no installed binary", flush=True)

    launcher.write_bytes(original)
    if launcher.read_bytes() != original:
        raise RuntimeError("restored launcher differs from candidate E")
    print("restored exact candidate launcher SHA-256", native.digest(launcher), flush=True)
    with subprocess.Popen(command, cwd=temp, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE) as child:
        try:
            inbox = queue.Queue()
            threading.Thread(target=native.read_json_lines, args=(child.stdout, inbox), daemon=True).start()
            child.stdin.write(REQUEST)
            child.stdin.flush()
            try:
                reply = inbox.get(timeout=native.STARTUP)
            except queue.Empty:
                raise RuntimeError("restored launcher did not answer MCP initialize") from None
            info = reply.get("result", {}).get("serverInfo", {})
            if (reply.get("jsonrpc") != "2.0" or reply.get("id") != 1 or info.get("name") != "mcp-1c"
                    or info.get("version", "").removeprefix("v") != native.VERSION):
                raise RuntimeError("restored launcher did not return the expected MCP initialize version")
            proof = native.matching_binary(windows_arm64_mcp_pids(child.pid), binary)
            if not proof or proof["sha256"] != pin or proof["architecture"] != "arm64":
                raise RuntimeError("restored launcher did not start the expected native MCP image")
            child.stdin.close()
            if child.wait(timeout=15) != 0:
                raise RuntimeError("restored launcher EOF returned nonzero")
            print("recovery PASS: MCP", native.VERSION, "parent", child.pid, "image", proof, "EOF 0", flush=True)
        finally:
            stop_owned_tree(child)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    args = parser.parse_args()
    if os.name != "nt" or platform.machine().lower() not in ("arm64", "aarch64"):
        raise RuntimeError("native Windows ARM64 runner required")
    with tempfile.TemporaryDirectory(prefix="mp-pin-", dir=os.environ.get("RUNNER_TEMP")) as name:
        verify(args.source.resolve(), Path(name))


if __name__ == "__main__":
    main()
