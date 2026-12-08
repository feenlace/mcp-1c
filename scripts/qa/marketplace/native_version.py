"""Confirm first and subsequent Windows Claude Code startup in one installed profile."""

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


RELEASE_SHA256 = {
    "windows-amd64": native.PIN,
    "windows-arm64": "97beb17e01dd10fc7287d8c121d7b43492167cb499348575ae881c0a44ec9588",
}


class ClaudeMCPStartupTimeout(RuntimeError):
    """The installed MCP reported a connection timeout through mcp_status."""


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
        if os.name == "nt":
            taskkill = Path(os.environ["SystemRoot"]) / "System32/taskkill.exe"
            with contextlib.suppress(subprocess.TimeoutExpired, OSError):
                subprocess.run([taskkill, "/PID", str(child.pid), "/T", "/F"], capture_output=True, timeout=5)
        native.stop(child)


def claude_version(client, pin, architecture, phase):
    status_name = f"plugin:{client.package}:1c"
    debug = client.base / f"private-{phase}-debug.log"
    started = time.monotonic()
    with client.start(["-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
                       "--debug-file", str(debug)]) as child:
        try:
            print(phase, "Claude Code PID", child.pid, "process MCP_TIMEOUT", client.env.get("MCP_TIMEOUT", "absent"),
                  flush=True)
            request = controls(child)
            request("initialize", 15, hooks={})
            print(phase, "Claude Code initialize control PASS; no prompt sent", flush=True)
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
                    print(phase, "installed plugin MCP state", state, "error", safe_mcp_error(server.get("error")),
                          "elapsed-s", round(time.monotonic() - started, 3), flush=True)
                    previous = state
                if state == "connected":
                    info = server.get("serverInfo", {})
                    if info.get("name") != "mcp-1c" or info.get("version", "").removeprefix("v") != native.VERSION:
                        raise RuntimeError("connected MCP did not return the expected initialize name and version")
                    if os.name == "nt" and architecture == "arm64":
                        proof = native.matching_binary(windows_arm64_mcp_pids(child.pid), client.path())
                    else:
                        proof = native.running_binary(child.pid, client.path())
                    if not proof or proof["sha256"] != pin or proof["architecture"] != architecture:
                        raise RuntimeError("connected MCP did not have the expected live descendant image")
                    print(phase, "Claude Code installed MCP", native.VERSION, "parent", child.pid, "image", proof,
                          "cache path", client.path().relative_to(client.home), flush=True)
                    child.stdin.close()
                    if child.wait(timeout=15) != 0:
                        raise RuntimeError("Claude Code session EOF returned nonzero")
                    print(phase, "Claude Code session EOF exit 0", flush=True)
                    return
                if state in ("failed", "disabled", "needs-auth"):
                    error = server.get("error")
                    if os.name == "nt" and state == "failed" and isinstance(error, str):
                        # The SDK exposes these connection timeout messages without the internal error code.
                        named_timeout = rf'MCP server "{re.escape(status_name)}" connection timed out after [0-9]+ms'
                        if error == "MCP error -32001: Request timed out" or re.fullmatch(named_timeout, error):
                            child.stdin.close()
                            child.wait(timeout=15)
                            raise ClaudeMCPStartupTimeout("Claude Code installed MCP connection timed out")
                    raise RuntimeError(f"Claude Code installed MCP {state}: {safe_mcp_error(error)}")
                time.sleep(0.4)
            raise RuntimeError("Claude Code did not report a connected installed MCP before the deadline")
        except (RuntimeError, OSError, subprocess.SubprocessError):
            binary = client.path()
            cache = "absent"
            try:
                if binary.is_file():
                    cache = "pinned" if native.digest(binary) == pin else "invalid"
            except OSError:
                cache = "unreadable"
            print(phase, "binary cache at terminal status", cache,
                  "elapsed-s", round(time.monotonic() - started, 3), flush=True)
            raise
        finally:
            stop_owned_tree(child)


def windows_arm64_mcp_pids(parent):
    # PowerShell 7 resolves Parent through the native process API.
    command = f"""
        foreach ($process in (Get-Process -Name 'mcp-1c-windows-arm64' -ErrorAction SilentlyContinue)) {{
            $ancestor = $process.Parent
            while ($ancestor -and $ancestor.Id -ne {parent}) {{
                $ancestor = $ancestor.Parent
            }}
            if ($ancestor) {{ $process.Id }}
        }}
    """
    try:
        result = subprocess.run(["pwsh.exe", "-NoProfile", "-NonInteractive", "-Command", command],
                                capture_output=True, timeout=15, check=True)
    except subprocess.TimeoutExpired:
        raise RuntimeError("live MCP process lookup timed out") from None
    except subprocess.CalledProcessError as error:
        raise RuntimeError(f"live MCP process lookup exited with code {error.returncode}") from None
    pids = result.stdout.split()
    if not all(pid.isdigit() for pid in pids):
        raise RuntimeError("live MCP process lookup returned an invalid PID")
    return [int(pid) for pid in pids]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--ref", required=True)
    parser.add_argument("--expected-qa", required=True)
    parser.add_argument("--target", choices=RELEASE_SHA256, required=True)
    args = parser.parse_args()
    if not re.fullmatch(r"qa/marketplace-[0-9a-f]{7}-native", args.ref) or not re.fullmatch(r"[0-9a-f]{40}", args.expected_qa):
        parser.error("explicit native task branch and full QA SHA required")
    system, architecture = args.target.split("-")
    runner_arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine().lower(), platform.machine().lower())
    if system != platform.system().lower() or architecture != runner_arch:
        raise RuntimeError("native runner OS or architecture mismatch")
    source = args.source.resolve()
    package = "mcp-1c-" + args.target
    launcher = source / "plugins" / package / "bin/launch.cmd"
    pin = RELEASE_SHA256[args.target]
    if set(re.findall(r"\b[0-9a-f]{64}\b", launcher.read_text(encoding="utf-8"))) != {pin}:
        raise RuntimeError("candidate launcher pin differs from the published release SHA-256")
    with tempfile.TemporaryDirectory(prefix="mp-", dir=os.environ.get("RUNNER_TEMP")) as name:
        temp = Path(name)
        closed = "http://127.0.0.1:1"
        client = native.Client(temp, "claude", None, package, "synthetic", "unused", closed, closed)
        client.command = native.resolve_client(temp, "claude", client.env, client.project, args.target)
        client.install(source, args.ref, args.expected_qa)
        print("installed public Git snapshot", args.expected_qa, flush=True)
        if client.path().exists():
            raise RuntimeError("native binary cache was already populated")
        print("first startup binary cache empty", flush=True)
        client.env["MCP_TIMEOUT"] = "120000"
        claude_version(client, pin, architecture, "first")
        del client.env["MCP_TIMEOUT"]
        if native.digest(client.path()) != pin:
            raise RuntimeError("second startup requires the binary verified by the first session")
        print("subsequent startup uses the same profile and verified cache", flush=True)
        claude_version(client, pin, architecture, "subsequent")


if __name__ == "__main__":
    main()
