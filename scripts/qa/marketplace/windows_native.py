#!/usr/bin/env python3
"""One native Windows x64 check of both installed marketplace clients."""

import argparse
import base64
import contextlib
import ctypes
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import hashlib
import json
import os
from pathlib import Path
import platform
import queue
import re
import secrets
import shutil
import struct
import subprocess
import tarfile
import tempfile
import threading
import time


TOOL = "environment_passport"
CONFIG = "БухгалтерияПредприятия"
CONFIG_VERSION = "3.0.150.1"
VERSION = "1.25.1"
STARTUP = 150
CALL_TIMEOUT = 30


def as_json(data):
    return json.dumps(data, ensure_ascii=False).encode()


class LocalHandler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def reply(self, body, content_type="application/json", code=200):
        self.send_response(code)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class Fixture1C(LocalHandler):
    def do_GET(self):
        data = {
            "/configuration": {"name": CONFIG, "version": CONFIG_VERSION, "vendor": "1C",
                               "platform_version": "8.3.25.1000", "mode": "file"},
            "/version": {"version": "0.4.10"},
        }
        if self.path not in data:
            self.reply(b"{}", code=404)
            return
        authorized = secrets.compare_digest(self.headers.get("Authorization", ""), self.server.expected_auth)
        status = 200 if authorized else 401
        self.server.observed.append((self.path, status, time.monotonic()))
        self.reply(as_json(data[self.path]) if authorized else b"{}", code=status)


def passport(payload):
    if isinstance(payload, dict):
        if "configuration_status" in payload and "product_version" in payload:
            return payload
        for value in payload.values():
            found = passport(value)
            if found is not None:
                return found
    elif isinstance(payload, list):
        for item in payload:
            found = passport(item)
            if found is not None:
                return found
    elif isinstance(payload, str):
        match = re.search(r"```json\n(.*?)\n```", payload, re.DOTALL)
        content = match[1] if match else payload
        if content.lstrip().startswith(("{", "[")):
            try:
                return passport(json.loads(content))
            except json.JSONDecodeError:
                pass
    return None


class Messages(LocalHandler):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path.startswith("/v1/messages/count_tokens"):
            self.reply(as_json({"input_tokens": 30}))
            return
        if not self.path.startswith("/v1/messages"):
            self.reply(b"{}", code=404)
            return
        turn = [block for message in request.get("messages", []) for block in message.get("content", [])
                if isinstance(block, dict)]
        results = [block for block in turn if block.get("type") == "tool_result"
                   and block.get("tool_use_id") == "toolu_feenlace"]
        if results:
            self.server.result_at = time.monotonic()
            self.server.result = passport(results[-1].get("content"))
            self.server.tool_error = bool(results[-1].get("is_error"))
            if self.server.tool_error:
                error = str(results[-1].get("content", "")).lower()
                self.server.error_kind = next((name for name in ("denied", "permission", "input", "unavailable")
                                               if name in error), "other")
            block = {"type": "text", "text": "Паспорт получен."}
            stop = "end_turn"
        else:
            names = [tool["name"] for tool in request.get("tools", [])
                     if tool.get("name", "").endswith("__" + TOOL)]
            self.server.tool_names = names
            if len(names) != 1:
                block = {"type": "text", "text": "Инструмент недоступен."}
                stop = "end_turn"
            else:
                self.server.ready_at = time.monotonic()
                block = {"type": "tool_use", "id": "toolu_feenlace", "name": names[0], "input": {}}
                stop = "tool_use"
        envelope = {"id": "msg_feenlace", "type": "message", "role": "assistant", "model": request["model"],
                    "content": [block], "stop_reason": stop, "stop_sequence": None,
                    "usage": {"input_tokens": 30, "output_tokens": 10}}
        if not request.get("stream"):
            self.reply(as_json(envelope))
            return
        events = [{"type": "message_start", "message": {
            **envelope, "content": [], "stop_reason": None, "usage": {"input_tokens": 30, "output_tokens": 0},
        }}]
        if stop == "tool_use":
            start, delta = block, {"type": "input_json_delta", "partial_json": "{}"}
        else:
            start, delta = {"type": "text", "text": ""}, {"type": "text_delta", "text": block["text"]}
        events += [
            {"type": "content_block_start", "index": 0, "content_block": start},
            {"type": "content_block_delta", "index": 0, "delta": delta},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None},
             "usage": {"output_tokens": 10}},
            {"type": "message_stop"},
        ]
        self.reply(b"".join(b"event: " + item["type"].encode() + b"\ndata: " + as_json(item) + b"\n\n"
                            for item in events), "text/event-stream")


@contextlib.contextmanager
def serve(handler, server_class=ThreadingHTTPServer):
    with server_class(("127.0.0.1", 0), handler) as server:
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            yield server, f"http://127.0.0.1:{server.server_port}"
        finally:
            server.shutdown()
            thread.join()


def read_json_lines(stream, inbox):
    for line in stream:
        try:
            inbox.put(json.loads(line))
        except json.JSONDecodeError:
            pass


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def native_arch(path):
    with path.open("rb") as binary:
        header = binary.read(64)
        if header.startswith(b"\xcf\xfa\xed\xfe"):
            machine = struct.unpack_from("<I", header, 4)[0]
            return {0x01000007: "amd64", 0x0100000C: "arm64"}.get(machine)
        if header.startswith(b"\x7fELF\x02\x01"):
            machine = struct.unpack_from("<H", header, 18)[0]
            return {62: "amd64", 183: "arm64"}.get(machine)
        if not header.startswith(b"MZ") or len(header) != 64:
            return None
        binary.seek(struct.unpack_from("<I", header, 60)[0])
        if binary.read(4) != b"PE\0\0":
            return None
        return {b"\x64\x86": "amd64", b"\x64\xaa": "arm64"}.get(binary.read(2))


def image(pid):
    if platform.system() == "Darwin":
        buffer = ctypes.create_string_buffer(4096)
        library = ctypes.CDLL("/usr/lib/libproc.dylib")
        if library.proc_pidpath(pid, buffer, len(buffer)) > 0:
            return Path(os.fsdecode(buffer.value))
        return None
    if os.name != "nt":
        with contextlib.suppress(FileNotFoundError, PermissionError, ProcessLookupError):
            return Path(os.readlink(f"/proc/{pid}/exe"))
        return None
    from ctypes import wintypes
    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel.OpenProcess.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
    kernel.OpenProcess.restype = wintypes.HANDLE
    kernel.CloseHandle.argtypes = [wintypes.HANDLE]
    kernel.QueryFullProcessImageNameW.argtypes = [wintypes.HANDLE, wintypes.DWORD, wintypes.LPWSTR,
                                                  ctypes.POINTER(wintypes.DWORD)]
    handle = kernel.OpenProcess(0x1000, False, pid)
    if not handle:
        return None
    try:
        buffer = ctypes.create_unicode_buffer(32768)
        length = wintypes.DWORD(len(buffer))
        if kernel.QueryFullProcessImageNameW(handle, 0, buffer, ctypes.byref(length)):
            return Path(buffer.value)
    finally:
        kernel.CloseHandle(handle)
    return None


def descendants(pid):
    if os.name == "nt":
        powershell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
        command = [powershell, "-NoProfile", "-NonInteractive", "-Command",
                   "Get-CimInstance Win32_Process | ForEach-Object { "
                   "'{0} {1}' -f $_.ProcessId,$_.ParentProcessId }"]
    else:
        command = ["ps", "-ax", "-o", "pid=,ppid="]
    rows = subprocess.check_output(command, text=True, stderr=subprocess.PIPE, timeout=10)
    children = {}
    for child, parent in (map(int, row.split()) for row in rows.splitlines() if row.strip()):
        children.setdefault(parent, []).append(child)
    pending = list(children.get(pid, ()))
    while pending:
        child = pending.pop()
        yield child
        pending.extend(children.get(child, ()))


def running_binary(parent, expected):
    return matching_binary(descendants(parent), expected)


def matching_binary(pids, expected):
    for pid in pids:
        executable = image(pid)
        if executable and executable.name == expected.name and executable.resolve() == expected.resolve():
            return {"pid": pid, "sha256": digest(executable), "architecture": native_arch(executable)}
    return None


def stop(process):
    if process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


def download(url, output, env, cwd):
    curl = Path(os.environ["SystemRoot"]) / "System32/curl.exe" if os.name == "nt" else "curl"
    return subprocess.run([curl, "--disable", "--fail", "--silent",
                    "--location", "--proto", "=https", "--proto-redir", "=https", "--max-time", "220",
                    "--output", output, url], env=env, cwd=cwd, capture_output=True, timeout=230).returncode


def cli_error(stdout, stderr_path):
    with stderr_path.open("rb") as stderr:
        private = (stderr.read(16384) + b"\n" + stdout[:16384]).lower()
    known = (
        (rb"(could not find git|git executable.{0,50}not found|'git' is not recognized)", "git-unavailable"),
        (rb"detected dubious ownership", "git-unsafe-ownership"),
        (rb"(authentication failed|could not read username|terminal prompts disabled)", "git-authentication"),
        (rb"(permission denied|access is denied|access denied)", "permission-denied"),
        (rb"(failed to connect|couldn't connect|connection refused|connection timed out|could not resolve)", "git-network"),
        (rb"(repository not found|does not appear to be a git repository|not a git repository)", "git-repository"),
        (rb"(invalid marketplace manifest|invalid marketplace source|marketplace\.json.{0,30}not found)", "marketplace-manifest"),
        (rb"(cannot find the path specified|no such file or directory|path not found)", "path-unavailable"),
        (rb"(failed to clone|failed to fetch|git clone failed)", "git-transfer"),
    )
    category = next((name for pattern, name in known if re.search(pattern, private)), "unclassified-cli-error")
    status = re.search(rb"(?:http (?:code |status )?|returned error: )([45][0-9]{2})\b", private)
    curl = re.search(rb"\bcurl(?: exit)? ([1-9][0-9]?)\b", private)
    # Emit only allowlisted categories and numeric status codes from private CLI output.
    if status:
        category += f" http={int(status[1])}"
    if curl:
        category += f" curl={int(curl[1])}"
    return category


class Client:
    def __init__(self, base, host, command, package, user, password, model_url, fixture_url):
        self.base = base
        self.host = host
        self.command = command
        self.package = package
        self.project = base / "Пустой тестовый проект R&D"
        self.home = base / "Тест R&D"
        self.state = self.home / host
        self.localappdata = self.home / "AppData/Local"
        self.xdg = self.home / "XDG Cache"
        self.tmp = base / "tmp"
        for directory in (self.project, self.home, self.state, self.localappdata, self.tmp):
            directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.env = {name: os.environ[name] for name in ("PATH", "SystemRoot", "WINDIR", "ComSpec", "PATHEXT")
                    if name in os.environ}
        self.env.update({
            "HOME": str(self.home), "USERPROFILE": str(self.home), "LOCALAPPDATA": str(self.localappdata),
            "APPDATA": str(self.home / "AppData/Roaming"), "XDG_CACHE_HOME": str(self.xdg),
            "CODEX_HOME": str(self.state), "CLAUDE_CONFIG_DIR": str(self.state),
            "TMPDIR": str(self.tmp), "TEMP": str(self.tmp), "TMP": str(self.tmp),
            "GIT_CONFIG_GLOBAL": str(base / "gitconfig"), "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_TERMINAL_PROMPT": "0", "GCM_INTERACTIVE": "never",
            "NO_PROXY": "127.0.0.1,localhost", "CODEX_DISABLE_TELEMETRY": "1", "CI": "1",
            "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "DISABLE_AUTOUPDATER": "1",
            "CLAUDE_CODE_SKIP_KEYCHAIN": "1", "ENABLE_TOOL_SEARCH": "false",
            "ANTHROPIC_BASE_URL": model_url, "ANTHROPIC_API_KEY": "synthetic-" + secrets.token_hex(16),
            "MCP_1C_BASE_URL": fixture_url, "MCP_1C_USER": user, "MCP_1C_PASSWORD": password,
        })
        if host == "codex":
            project = json.dumps(str(self.project), ensure_ascii=False)
            (self.state / "config.toml").write_text(
                f'[analytics]\nenabled = false\n[projects.{project}]\ntrust_level = "trusted"\n', encoding="utf-8")
        (base / "gitconfig").touch()
        self.labels = 0

    def proxy(self, value):
        keys = ["HTTPS_PROXY", "ALL_PROXY"]
        for key in keys:
            if value is None:
                self.env.pop(key, None)
            else:
                self.env[key] = value

    def path(self):
        roots = {"Darwin": self.home / "Library/Caches", "Linux": self.xdg, "Windows": self.localappdata}
        binary = self.package + (".exe" if os.name == "nt" else "")
        return roots[platform.system()] / "Feenlace" / "mcp-1c" / ("v" + VERSION) / binary

    def start(self, args):
        self.labels += 1
        logfile = self.base / f"process-{self.labels}.stderr"
        with logfile.open("wb") as stderr:
            return subprocess.Popen([self.command, *args], env=self.env, cwd=self.project, stdin=subprocess.PIPE,
                                    stdout=subprocess.PIPE, stderr=stderr)

    def run(self, args, expected=True):
        with self.start(args) as process:
            try:
                stdout, _ = process.communicate(timeout=STARTUP)
            except subprocess.TimeoutExpired:
                stop(process)
                raise RuntimeError(f"{self.host}: CLI command timeout") from None
        if process.returncode != 0 and expected:
            failure = cli_error(stdout, self.base / f"process-{self.labels}.stderr")
            raise RuntimeError(f"{self.host}: {' '.join(args[:3])} exit {process.returncode} [{failure}]")
        return stdout

    def install(self, source, ref, expected_revision):
        if self.host == "codex":
            sparse = ["--sparse", ".claude-plugin", "--sparse", "plugins"] if os.name == "nt" else []
            reference = ["--ref", ref] if ref else []
            self.run(["plugin", "marketplace", "add", *sparse, *reference, PUBLIC])
            action = "add"
            mirror = self.state / ".tmp/marketplaces/feenlace"
        else:
            self.run(["plugin", "marketplace", "add", PUBLIC + "#" + ref if ref else PUBLIC])
            action = "install"
            mirror = self.state / "plugins/marketplaces/feenlace"
        self.run(["plugin", action, f"{self.package}@feenlace"])
        launch = "launch.cmd" if os.name == "nt" else "launch.sh"
        git = shutil.which("git")
        receipt = subprocess.run([git, "-C", mirror, "rev-parse", "HEAD"], env=self.env,
                                 capture_output=True, timeout=20)
        if receipt.returncode or receipt.stdout.decode("ascii", errors="replace").strip() != expected_revision:
            raise RuntimeError(f"{self.host}: marketplace Git snapshot differs from the expected revision")
        paths = (f".codex-plugin/plugin.json", f".claude-plugin/plugin.json", f"bin/{launch}")
        prefix = source / "plugins" / self.package
        installed = []
        for launcher in self.state.rglob(launch):
            root = launcher.parent.parent
            if "cache" not in root.relative_to(self.state).parts or self.package not in root.parts:
                continue
            if all((root / p).is_file() and (root / p).read_bytes().replace(b"\r\n", b"\n") ==
                   (prefix / p).read_bytes().replace(b"\r\n", b"\n") for p in paths):
                installed.append(root)
        catalog = (source / ".claude-plugin/marketplace.json").read_bytes().replace(b"\r\n", b"\n")
        installed_catalog = mirror / ".claude-plugin/marketplace.json"
        source_visible = installed_catalog.read_bytes().replace(b"\r\n", b"\n") == catalog
        if len(installed) != 1 or not source_visible:
            raise ValueError(f"{self.host}: installed plugin cannot be bound to the exact candidate tree")
        self.installed = installed[0]
        if os.name != "nt" and not os.access(self.installed / paths[-1], os.X_OK):
            raise RuntimeError(f"{self.host}: installed launcher is not executable")
        if "Тест R&D" not in self.installed.resolve().parts:
            raise ValueError(f"{self.host}: installed plugin path is missing the control path component")
        print(self.host, "installed launcher digest", digest(self.installed / paths[-1]),
              "control path verified", flush=True)


PUBLIC = "https://github.com/feenlace/mcp-1c.git"
PACKAGE = "mcp-1c-windows-amd64"
PIN = "f7fbe8cb77b61718ecd2e849c466f2a93ad2a6f256ce2de6743b9673f0477045"


def resolve_client(temp, host, env, project, target="windows-amd64"):
    info = json.loads(Path(__file__).with_name("clients.json").read_text())[target][host]
    payload = temp / (host + ".download")
    code = download(info["url"], payload, env, project)
    if code != 0:
        raise RuntimeError(f"{host}: official CLI archive download exit {code}")
    if digest(payload) != info["sha256"]:
        raise RuntimeError(f"{host}: official CLI archive hash mismatch")
    executable = temp / (host + (".exe" if os.name == "nt" else ""))
    if "archive_member" in info:
        with tarfile.open(payload, "r:gz") as archive:
            entries = [item for item in archive.getmembers() if item.isfile() and
                       Path(item.name).name == info["archive_member"]]
            if len(entries) != 1:
                raise RuntimeError(f"{host}: official executable archive member unavailable")
            with archive.extractfile(entries[0]) as src, executable.open("wb") as dst:
                shutil.copyfileobj(src, dst)
    else:
        payload.rename(executable)
    executable.chmod(0o700)
    version = "0.174.0" if host == "codex" else "2.1.281"
    receipt = subprocess.run([executable, "--version"], env=env, cwd=project, capture_output=True, timeout=15)
    if receipt.returncode or version.encode() not in receipt.stdout.split() or native_arch(executable) != target.split("-")[1]:
        raise RuntimeError(f"{host}: native CLI version or architecture mismatch")
    print(host, "native CLI", version, target, "SHA-256", digest(executable), flush=True)
    return executable


class PhaseProxyServer(ThreadingHTTPServer):
    # Closing the listening socket joins every accepted handler before reading receipts.
    daemon_threads = False


@contextlib.contextmanager
def deny_for_phase(phase):
    with serve(AttributedProxy, PhaseProxyServer) as (server, address):
        server.phase = phase
        server.client_pid = None
        server.observed = []
        yield server, address


class AttributedProxy(LocalHandler):
    timeout = 5

    def do_CONNECT(self):
        entry = {"phase": self.server.phase, "kind": "pending"}
        self.server.observed.append(entry)
        client_pid = self.server.client_pid
        kind = "unattributed"
        try:
            if client_pid is not None:
                pid = outgoing_pid(self.client_address[1], self.server.server_port)
                if pid == client_pid:
                    kind = "client"
                elif pid and self.path.lower() == "github.com:443":
                    curl = Path(os.environ["SystemRoot"]) / "System32/curl.exe"
                    executable = image(pid)
                    if (executable and executable.resolve() == curl.resolve()
                            and pid in set(descendants(client_pid)) and targets_pinned_release(pid)):
                        kind = "launcher-curl"
        except (OSError, ValueError, subprocess.SubprocessError):
            pass
        finally:
            entry["kind"] = kind
        with contextlib.suppress(BrokenPipeError, ConnectionResetError, TimeoutError):
            self.send_error(403)


def targets_pinned_release(pid):
    powershell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
    url = f"https://github.com/feenlace/mcp-1c/releases/download/v{VERSION}/{PACKAGE}.exe"
    pattern = r'(?:^|\s)"?' + re.escape(url) + r'"?(?:\s|$)'
    result = subprocess.run([powershell, "-NoProfile", "-NonInteractive", "-Command",
        f"$p = Get-CimInstance Win32_Process -Filter 'ProcessId = {pid}' -ErrorAction Stop; "
        f"if ($p.CommandLine -cmatch '{pattern}') {{ 'launcher-release' }}"], capture_output=True, timeout=5)
    return not result.returncode and result.stdout.strip() == b"launcher-release"


def proxy_matches(entries, *, cold):
    kinds = {entry["kind"] for entry in entries}
    return ("launcher-curl" in kinds and kinds <= {"client", "launcher-curl"}) if cold else kinds <= {"client"}


def outgoing_pid(local_port, remote_port):
    powershell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
    result = subprocess.run([powershell, "-NoProfile", "-NonInteractive", "-Command",
        f"Get-NetTCPConnection -LocalPort {local_port} -RemotePort {remote_port} -RemoteAddress 127.0.0.1 "
        "-State Established -ErrorAction Stop | Select-Object -ExpandProperty OwningProcess"],
        capture_output=True, timeout=8)
    values = result.stdout.split()
    return int(values[0]) if not result.returncode and len(values) == 1 and values[0].isdigit() else None


def session_result(client, process, model, phase, started):
    inbox = queue.Queue()
    threading.Thread(target=read_json_lines, args=(process.stdout, inbox), daemon=True).start()
    sequence = 0

    def send(message):
        process.stdin.write(as_json(message) + b"\n")
        process.stdin.flush()

    def receive(predicate, deadline, stage):
        while time.monotonic() < deadline:
            try:
                message = inbox.get(timeout=max(0.01, deadline - time.monotonic()))
            except queue.Empty:
                break
            if predicate(message):
                return message
        raise RuntimeError(f"{client.host} {phase}: {stage} deadline")

    def rpc(method, params, timeout):
        nonlocal sequence
        sequence += 1
        send({"id": sequence, "method": method, "params": params})
        item = receive(lambda event: event.get("id") == sequence, time.monotonic() + timeout, method)
        if "error" in item:
            raise RuntimeError(f"{client.host} {phase}: {method} code {item['error']['code']}")
        return item["result"]

    if client.host == "codex":
        rpc("initialize", {"clientInfo": {"name": "marketplace-win", "version": "1"},
                           "capabilities": {"experimentalApi": True}}, 20)
        send({"method": "initialized"})
        thread = rpc("thread/start", {"cwd": str(client.project)}, 20)["thread"]["id"]
        status = rpc("mcpServerStatus/list", {"threadId": thread, "detail": "toolsAndAuthOnly"}, STARTUP)
        names = [entry["name"] for entry in status["data"] if TOOL in entry.get("tools", {})]
        if not names:
            return None, None, None
        if len(names) != 1:
            raise RuntimeError("Codex returned duplicate tool registrations")
        ready = time.monotonic()
        answer = rpc("mcpServer/tool/call", {"threadId": thread, "server": names[0], "tool": TOOL, "arguments": {}},
                     CALL_TIMEOUT)
        if answer.get("isError"):
            raise RuntimeError("Codex MCP returned isError")
        return passport(answer), ready - started, time.monotonic() - ready
    send({"type": "user", "message": {"role": "user", "content": "Вызови только environment_passport."}})
    ready_deadline = started + STARTUP
    finished = None
    while model.ready_at is None and time.monotonic() < ready_deadline:
        try:
            item = inbox.get(timeout=min(0.25, max(0.01, ready_deadline - time.monotonic())))
        except queue.Empty:
            continue
        if item.get("type") == "result":
            finished = item
            break
    if finished is None:
        if model.ready_at is None:
            raise RuntimeError(f"Claude Code {phase}: MCP readiness deadline")
        finished = receive(lambda item: item.get("type") == "result", model.ready_at + CALL_TIMEOUT, "tool call")
    if finished.get("is_error") or model.tool_error:
        raise RuntimeError(f"Claude Code {phase}: model fixture returned a tool error")
    if model.result is None:
        return None, None, None
    return model.result, model.ready_at - started, model.result_at - model.ready_at


def read(client, fixture, model, phase, *, blocked=False):
    fixture.observed.clear()
    model.result = model.ready_at = model.result_at = None
    model.tool_error = False
    if client.host == "codex":
        args = ["app-server"]
    else:
        args = ["-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
                "--allowedTools", f"mcp__plugin_{PACKAGE}_1c__{TOOL}", "--model", "claude-sonnet-4-6"]
    proxy = result = proof = None
    try:
        listener = deny_for_phase(phase) if blocked else contextlib.nullcontext((None, None))
        with listener as (proxy, address):
            client.proxy(address)
            started = time.monotonic()
            with client.start(args) as process:
                if proxy:
                    proxy.client_pid = process.pid
                try:
                    result, ready, call = session_result(client, process, model, phase, started)
                    proof = running_binary(process.pid, client.path())
                    if proof:
                        proof["image"] = str(client.path().relative_to(client.home))
                    child_pids = {pid: exe for pid in descendants(process.pid) if (exe := image(pid))}
                except Exception:
                    stop(process)
                    raise
                closing = time.monotonic()
                process.stdin.close()
                try:
                    exit_code = process.wait(timeout=20)
                except subprocess.TimeoutExpired:
                    stop(process)
                    raise RuntimeError(f"{client.host} {phase}: host EOF stop deadline") from None
                if exit_code or any(image(pid) == exe for pid, exe in child_pids.items()):
                    raise RuntimeError(f"{client.host} {phase}: EOF did not stop the native process tree cleanly")
                print(client.host, phase, "ready", ready and round(ready, 3), "tool", call and round(call, 3),
                      "stop", round(time.monotonic() - closing, 3), "rc", exit_code, flush=True)
    finally:
        connects = tuple(proxy.observed) if proxy else ()
        record(client.host, phase, result, proof, fixture, connects)
    return result, proof, connects


def health_check(url, expected_auth):
    from urllib.error import HTTPError
    from urllib.request import ProxyHandler, Request, build_opener
    client = build_opener(ProxyHandler({}))
    for auth, expected in ((None, 401), (expected_auth, 200)):
        request = Request(url + "/configuration", headers={"Authorization": auth} if auth else {})
        try:
            with client.open(request, timeout=4) as response:
                actual = response.status
        except HTTPError as error:
            actual = error.code
        if actual != expected:
            raise RuntimeError(f"synthetic health before any MCP: expected {expected}, got {actual}")
    print("synthetic fixture health (separate from MCP) 401 and 200", flush=True)


def evidence(result, fixture):
    status = result.get("configuration_status", {}).get("status") if result else None
    if status not in ("denied", "available", "unavailable", "timeout", "unsupported", None):
        status = "other"
    receipts = [(path, code) for path, code, _ in fixture.observed]
    return status, receipts


def record(host, phase, result, proof, fixture, connects):
    status, receipts = evidence(result, fixture)
    origin = fixture.observed[0][2] if fixture.observed else 0
    relative_times = [round(at - origin, 3) for _, _, at in fixture.observed]
    print(host, phase, "passport status", status, "HTTP", receipts, "relative times", relative_times,
          "MCP proof", proof, "CONNECT attribution", list(connects), flush=True)


def verify(source, temp, host, ref, expected_qa):
    if platform.system() != "Windows" or platform.machine().lower() not in ("amd64", "x86_64"):
        raise RuntimeError("native Windows x64 runner required")
    launcher = (source / "plugins" / PACKAGE / "bin/launch.cmd").read_text()
    if set(re.findall(r"\b[0-9a-f]{64}\b", launcher)) != {PIN} or "/download/v1.25.1/" not in launcher:
        raise RuntimeError("candidate launcher differs from the published v1.25.1 pin")
    user, password = secrets.token_hex(8), secrets.token_hex(16)
    with serve(Fixture1C) as (fixture, fixture_url), serve(Messages) as (model, model_url):
        fixture.expected_auth = "Basic " + base64.b64encode(f"{user}:{password}".encode()).decode()
        fixture.observed = []
        health_check(fixture_url, fixture.expected_auth)
        client = Client(temp, host, temp / (host + ".exe"), PACKAGE, user, password, model_url, fixture_url)
        resolve_client(temp, host, client.env, client.project)
        source_ref = subprocess.run([shutil.which("git"), "-c", "credential.helper=", "ls-remote", "--exit-code",
                                     PUBLIC, "refs/heads/" + ref], env=client.env, cwd=client.project,
                                    capture_output=True, timeout=25)
        if source_ref.returncode or source_ref.stdout.decode("ascii", errors="replace").split() != [expected_qa, "refs/heads/" + ref]:
            raise RuntimeError(f"{host}: anonymous public marketplace source did not return exact QA SHA")
        client.install(source, ref, expected_qa)
        print(host, "installed marketplace source", expected_qa, flush=True)
        if client.path().exists():
            raise RuntimeError(f"{host}: cold cache is already populated")
        result, proof, connects = read(client, fixture, model, "cold proxy denial", blocked=True)
        cold_ok = (result is None and proof is None and not client.path().exists() and not fixture.observed
                   and proxy_matches(connects, cold=True))
        client.env["MCP_1C_PASSWORD"] = "wrong-" + secrets.token_hex(6)
        result, proof, _ = read(client, fixture, model, "fresh 401 and cold download")
        status, receipts = evidence(result, fixture)
        if not result or result.get("configuration_name") or status != "denied" or ("/configuration", 401) not in receipts:
            raise RuntimeError(f"{host}: 401 configuration passport was not verified")
        if result.get("product_version") != VERSION or not proof or proof["sha256"] != PIN or proof["architecture"] != "amd64":
            raise RuntimeError(f"{host}: cold launch lacked exact MCP process proof")
        if digest(client.path()) != PIN:
            raise RuntimeError(f"{host}: cold launch cache was not verified")

        client.env["MCP_1C_PASSWORD"] = password
        result, proof, connects = read(client, fixture, model, "warm read with proxy blocked", blocked=True)
        status, receipts = evidence(result, fixture)
        if not result or status != "available" or result.get("configuration_name") != CONFIG or result.get("configuration_version") != CONFIG_VERSION:
            raise RuntimeError(f"{host}: warm configuration passport was not verified")
        if result.get("product_version") != VERSION or not proof or proof["sha256"] != PIN or proof["architecture"] != "amd64":
            raise RuntimeError(f"{host}: warm launch lacked exact MCP process proof")
        if not {("/configuration", 200), ("/version", 200)}.issubset(receipts) or digest(client.path()) != PIN:
            raise RuntimeError(f"{host}: authorized HTTP and warm cache assertions were not verified")
        print(host, "installed native MCP verified:", CONFIG, CONFIG_VERSION, VERSION, PIN, flush=True)
        if not cold_ok or not proxy_matches(connects, cold=False):
            raise RuntimeError(f"{host}: launcher proxy attribution remains open (cold attributed={cold_ok})")
        print(host, "cold launcher refusal and network-free warm launcher verified", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--host", choices=("codex", "claude"), required=True)
    parser.add_argument("--ref", required=True)
    parser.add_argument("--expected-qa", required=True)
    options = parser.parse_args()
    if not re.fullmatch(r"qa/marketplace-[0-9a-f]{7}-native", options.ref) or not re.fullmatch(r"[0-9a-f]{40}", options.expected_qa):
        parser.error("explicit native task branch and full QA SHA required")
    with tempfile.TemporaryDirectory(prefix="mp-", dir=os.environ.get("RUNNER_TEMP")) as name:
        verify(options.source.resolve(), Path(name), options.host, options.ref, options.expected_qa)
