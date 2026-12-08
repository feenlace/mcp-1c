"""Read the actual MCP initialize version from the installed Claude Code plugin."""

import argparse
import contextlib
import os
from pathlib import Path
import platform
import queue
import re
import subprocess
import tempfile
import threading
import time

import windows_native as native


def controls(child):
    inbox = queue.Queue()
    threading.Thread(target=native.read_json_lines, args=(child.stdout, inbox), daemon=True).start()
    sequence = 0

    def request(subtype, timeout, **fields):
        nonlocal sequence
        sequence += 1
        identifier = str(sequence)
        child.stdin.write(native.as_json({"type": "control_request", "request_id": identifier,
                                         "request": {"subtype": subtype, **fields}}) + b"\n")
        child.stdin.flush()
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                message = inbox.get(timeout=max(0.01, deadline - time.monotonic()))
            except queue.Empty:
                break
            if message.get("type") != "control_response":
                continue
            response = message.get("response", {})
            if response.get("request_id") == identifier:
                if response.get("subtype") != "success":
                    raise RuntimeError(f"Claude Code {subtype}: control failure")
                return response.get("response", {})
        raise RuntimeError(f"Claude Code {subtype}: control deadline")

    return request


def safe_mcp_error(value):
    for pattern, category in ((r"enoent|cannot find the file|no such file", "executable-missing"),
                              (r"eacces|eperm|access is denied|permission denied", "permission-denied"),
                              (r"timeout|timed out", "timeout"), (r"connection closed|eof", "connection-closed")):
        if re.search(pattern, str(value), re.IGNORECASE):
            return category
    return "unclassified" if value else "none"


def stop_owned_tree(child):
    if child.poll() is None:
        taskkill = Path(os.environ["SystemRoot"]) / "System32/taskkill.exe"
        with contextlib.suppress(subprocess.TimeoutExpired, OSError):
            subprocess.run([taskkill, "/PID", str(child.pid), "/T", "/F"], capture_output=True, timeout=5)
        native.stop(child)


def terminal_children(parent, binary):
    results = {}
    cmd = Path(os.environ["SystemRoot"]) / "System32/cmd.exe"
    try:
        for pid in native.descendants(parent):
            image = native.image(pid)
            if image and image.resolve() == cmd.resolve():
                results["cmd"] = pid
            if image and image.resolve() == binary.resolve():
                results["mcp"] = {"pid": pid, "sha256": native.digest(image), "architecture": native.native_arch(image)}
    except (OSError, ValueError, subprocess.SubprocessError):
        results["observation"] = "incomplete"
    return results


def installed_version(client):
    status_name = f"plugin:{client.package}:1c"
    debug = client.base / "private-debug.log"
    started = time.monotonic()
    with client.start(["-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
                       "--debug-file", str(debug)]) as child:
        try:
            request = controls(child)
            request("initialize", 15, hooks={})
            print("Claude Code initialize control PASS; no prompt sent", flush=True)
            previous = None
            deadline = started + native.STARTUP
            while time.monotonic() < deadline:
                statuses = request("mcp_status", min(8, max(0.01, deadline - time.monotonic()))).get("mcpServers", [])
                matches = [server for server in statuses if server.get("name") == status_name]
                if len(matches) > 1:
                    raise RuntimeError("Claude Code returned more than one installed MCP registration")
                server = matches[0] if matches else {}
                state = server.get("status")
                if state not in ("connected", "failed", "pending", "disabled", "needs-auth"):
                    state = "other" if state else "not-listed"
                if state != previous:
                    print("installed plugin MCP state", state, "error", safe_mcp_error(server.get("error")),
                          "elapsed-s", round(time.monotonic() - started, 3), flush=True)
                    previous = state
                if state == "connected":
                    info = server.get("serverInfo", {})
                    if info.get("name") != "mcp-1c" or info.get("version", "").removeprefix("v") != native.VERSION:
                        raise RuntimeError("connected MCP did not return the expected initialize name and version")
                    proof = native.running_binary(child.pid, client.path())
                    if not proof or proof["sha256"] != native.PIN or proof["architecture"] != "amd64":
                        raise RuntimeError("connected MCP did not have the expected live descendant image")
                    if native.digest(client.path()) != native.PIN:
                        raise RuntimeError("downloaded binary SHA mismatch")
                    print("Claude Code installed MCP", native.VERSION, "parent", child.pid, "image", proof,
                          "cache path", client.path().relative_to(client.home), flush=True)
                    child.stdin.close()
                    if child.wait(timeout=15) != 0:
                        raise RuntimeError("Claude Code session EOF returned nonzero")
                    return
                if state in ("failed", "disabled", "needs-auth"):
                    raise RuntimeError(f"Claude Code installed MCP {state}: {safe_mcp_error(server.get('error'))}")
                time.sleep(0.4)
            raise RuntimeError("Claude Code did not report a connected installed MCP before the deadline")
        except (RuntimeError, OSError, subprocess.SubprocessError):
            binary = client.path()
            cache = "absent"
            try:
                if binary.is_file():
                    cache = "pinned" if native.digest(binary) == native.PIN else "invalid"
            except OSError:
                cache = "unreadable"
            print("cold binary cache at terminal status", cache, "children", terminal_children(child.pid, binary),
                  "elapsed-s", round(time.monotonic() - started, 3), flush=True)
            raise
        finally:
            stop_owned_tree(child)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--ref", required=True)
    parser.add_argument("--expected-qa", required=True)
    args = parser.parse_args()
    if not re.fullmatch(r"qa/marketplace-[0-9a-f]{7}-native", args.ref) or not re.fullmatch(r"[0-9a-f]{40}", args.expected_qa):
        parser.error("explicit native task branch and full QA SHA required")
    if platform.system() != "Windows" or platform.machine().lower() not in ("amd64", "x86_64"):
        raise RuntimeError("native Windows x64 runner required")
    source = args.source.resolve()
    with tempfile.TemporaryDirectory(prefix="mp-", dir=os.environ.get("RUNNER_TEMP")) as name:
        temp = Path(name)
        closed = "http://127.0.0.1:1"
        client = native.Client(temp, "claude", temp / "claude.exe", native.PACKAGE, "synthetic", "unused", closed, closed)
        native.resolve_client(temp, "claude", client.env, client.project)
        client.install(source, args.ref, args.expected_qa)
        print("installed public Git snapshot", args.expected_qa, flush=True)
        if client.path().exists():
            raise RuntimeError("native binary cache was already populated")
        client.env["MCP_TIMEOUT"] = "120000"
        print("initial native binary cache empty; Claude Code MCP_TIMEOUT=120000 ms", flush=True)
        installed_version(client)


if __name__ == "__main__":
    main()
