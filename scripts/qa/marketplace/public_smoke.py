"""Verify the documented marketplace commands against the published candidate F."""

import argparse
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile
import time

from native_version import ClaudeMCPStartupTimeout, claude_version, stop_owned_tree
import windows_native as native


F = "f36c1b1b7e5cfe5cbec7b3c36ef18f61a8b13082"
F_TREE = "f97b51b4c95f549175b1f5d00e88ef8d77a2b163"
RELEASE_SHA256 = {
    "windows-amd64": native.PIN,
    "darwin-arm64": "8ced9fc60e13daa6472789875ad0582be5e680bcc51d3373cffb0cbaab5c2f6e",
}
LOCAL_CLI = {
    "codex": ("0.174.0", "5a636cfee64f3f39399a37ba9808fdeb737c6d90c5534dfa90deab7b8b9126c7"),
    "claude": ("2.1.281", "a922981f6f3b55a251ef9f9dbaa0621a5f99cbcb5ca67f8a797476ccfc83f626"),
}


def verify_source(source, env):
    git = shutil.which("git")
    candidate = subprocess.run([git, "-C", source, "rev-parse", "HEAD", "HEAD^{tree}"], env=env,
                               capture_output=True, timeout=15, text=True)
    if candidate.returncode or candidate.stdout.splitlines() != [F, F_TREE]:
        raise RuntimeError("local checkout does not identify candidate F and its exact tree")
    published = subprocess.run([git, "ls-remote", "--symref", native.PUBLIC, "HEAD", "refs/heads/main"], env=env,
                               capture_output=True, timeout=30, text=True)
    if published.returncode or set(published.stdout.splitlines()) != {
            "ref: refs/heads/main\tHEAD", f"{F}\tHEAD", f"{F}\trefs/heads/main"}:
        raise RuntimeError("public default branch and main do not identify candidate F")
    print("public Git main", F, "tree", F_TREE, flush=True)


def mac_client(client):
    executable = shutil.which(client.host)
    version, pin = LOCAL_CLI[client.host]
    if not executable:
        raise RuntimeError(f"{client.host}: the previously verified local CLI is unavailable")
    executable = Path(executable).resolve()
    if native.digest(executable) != pin or native.native_arch(executable) != "arm64":
        raise RuntimeError(f"{client.host}: the local CLI no longer matches the verified ARM64 build")
    receipt = subprocess.run([executable, "--version"], env=client.env, cwd=client.project,
                             capture_output=True, timeout=15)
    if receipt.returncode or version.encode() not in receipt.stdout.split():
        raise RuntimeError(f"{client.host}: the local CLI returned an unexpected version")
    print(client.host, "native CLI", version, "darwin-arm64 SHA-256", pin, flush=True)
    return executable


def codex_version(client, pin, architecture):
    started = time.monotonic()
    with client.start(["app-server"]) as child:
        try:
            answer, _, _ = native.session_result(client, child, None, "published", started)
            if not answer or answer.get("product_version") != native.VERSION:
                raise RuntimeError("Codex did not return the expected product_version")
            print("Codex environment_passport product_version", native.VERSION, flush=True)
            proof = native.running_binary(child.pid, client.path())
            if not proof or proof["sha256"] != pin or proof["architecture"] != architecture:
                raise RuntimeError("Codex did not start the expected native MCP image")
            child.stdin.close()
            if child.wait(timeout=20) != 0:
                raise RuntimeError("Codex app-server EOF returned nonzero")
            print("Codex MCP", native.VERSION, "parent", child.pid, "image", proof, "EOF 0", flush=True)
        finally:
            stop_owned_tree(child)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--host", choices=("codex", "claude"), required=True)
    args = parser.parse_args()
    machine = platform.machine().lower()
    architecture = {"x86_64": "amd64", "aarch64": "arm64"}.get(machine, machine)
    target = f"{platform.system().lower()}-{architecture}"
    if target not in RELEASE_SHA256:
        raise RuntimeError("this smoke requires native Windows x64 or macOS ARM64")

    with tempfile.TemporaryDirectory(prefix="mp-public-", dir=os.environ.get("RUNNER_TEMP")) as name:
        temp = Path(name)
        closed = "http://127.0.0.1:1"
        client = native.Client(temp, args.host, None, "mcp-1c-" + target, "synthetic", "unused", closed, closed)
        source = args.source.resolve()
        verify_source(source, client.env)
        if target == "windows-amd64":
            client.command = native.resolve_client(temp, args.host, client.env, client.project, target)
        else:
            client.command = mac_client(client)
        client.install(source, None, F)
        print(args.host, "installed public Git snapshot", F, flush=True)
        if client.path().exists():
            raise RuntimeError("native binary cache was already populated")
        print("first startup binary cache empty", flush=True)
        pin = RELEASE_SHA256[target]
        if args.host == "claude":
            try:
                claude_version(client, pin, architecture, "published")
            except ClaudeMCPStartupTimeout:
                if target != "windows-amd64":
                    raise
                print("published Claude Code confirmed MCP startup timeout; retry once with MCP_TIMEOUT=120000",
                      flush=True)
                client.env["MCP_TIMEOUT"] = "120000"
                claude_version(client, pin, architecture, "published-retry")
        else:
            codex_version(client, pin, architecture)


if __name__ == "__main__":
    main()
