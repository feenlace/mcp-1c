#!/usr/bin/env python3
"""Install the exact candidate using each native client and verify its running MCP."""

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
from urllib.parse import urlsplit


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
        self.server.observed.append((self.path, authorized))
        if self.path == "/configuration" and self.server.client_pid is not None:
            self.server.proof = running_binary(self.server.client_pid, self.server.expected_binary)
        self.reply(as_json(data[self.path]) if authorized else b"{}", code=200 if authorized else 401)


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
def serve(handler):
    with ThreadingHTTPServer(("127.0.0.1", 0), handler) as server:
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


class CatalogHandler(LocalHandler):
    def do_GET(self):
        self.serve_git("/info/refs", "service=git-upload-pack")

    def do_POST(self):
        self.serve_git("/git-upload-pack", "")

    def serve_git(self, suffix, query):
        url = urlsplit(self.path)
        if url.path != "/feenlace.git" + suffix or url.query != query:
            self.send_error(404)
            return
        length = int(self.headers.get("Content-Length", 0))
        env = self.server.git_env | {
            "GIT_PROJECT_ROOT": str(self.server.git_root), "PATH_INFO": url.path, "QUERY_STRING": url.query,
            "REQUEST_METHOD": self.command, "CONTENT_TYPE": self.headers.get("Content-Type", ""),
            "CONTENT_LENGTH": str(length), "HTTP_GIT_PROTOCOL": self.headers.get("Git-Protocol", ""),
        }
        result = subprocess.run([self.server.git, "http-backend"], env=env, input=self.rfile.read(length),
                                capture_output=True, timeout=60)
        headers, divider, response = result.stdout.partition(b"\r\n\r\n")
        if result.returncode or not divider:
            self.send_error(502)
            return
        items = [line.decode("ascii").split(": ", 1) for line in headers.splitlines()]
        code = next((int(value.split()[0]) for name, value in items if name == "Status"), 200)
        self.send_response(code)
        for name, value in items:
            if name != "Status":
                self.send_header(name, value)
        self.send_header("Content-Length", str(len(response)))
        self.end_headers()
        self.wfile.write(response)


class DenyProxy(LocalHandler):
    def do_CONNECT(self):
        if self.path == "github.com:443":
            self.server.github_calls += 1
            if getattr(self.server, "hold", False):
                self.server.started.set()
                self.server.released.wait(timeout=45)
        self.send_error(403)


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def native_arch(path, system):
    with path.open("rb") as binary:
        header = binary.read(64)
        if system == "darwin":
            magic, machine = struct.unpack_from("<II", header)
            assert magic == 0xFEEDFACF
            return {0x01000007: "amd64", 0x0100000C: "arm64"}[machine]
        if system == "linux":
            assert header.startswith(b"\x7fELF\x02\x01")
            return {62: "amd64", 183: "arm64"}[struct.unpack_from("<H", header, 18)[0]]
        assert header.startswith(b"MZ")
        binary.seek(struct.unpack_from("<I", header, 60)[0])
        assert binary.read(4) == b"PE\0\0"
        return {0x8664: "amd64", 0xAA64: "arm64"}[struct.unpack("<H", binary.read(2))[0]]


def image(pid):
    if os.name == "nt":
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
    if platform.system() == "Darwin":
        buffer = ctypes.create_string_buffer(4096)
        library = ctypes.CDLL("/usr/lib/libproc.dylib")
        if library.proc_pidpath(pid, buffer, len(buffer)) > 0:
            return Path(os.fsdecode(buffer.value))
        return None
    try:
        return Path(os.readlink(f"/proc/{pid}/exe"))
    except (FileNotFoundError, PermissionError, ProcessLookupError):
        return None


def descendants(pid):
    if os.name == "nt":
        powershell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
        rows = subprocess.check_output([powershell, "-NoProfile", "-NonInteractive", "-Command",
                                        "Get-CimInstance Win32_Process | ForEach-Object { "
                                        "'{0} {1}' -f $_.ProcessId,$_.ParentProcessId }"], text=True, timeout=10)
    else:
        rows = subprocess.check_output(["ps", "-ax", "-o", "pid=,ppid="], text=True, timeout=5)
    children = {}
    for child, parent in (map(int, row.split()) for row in rows.splitlines() if row.strip()):
        children.setdefault(parent, []).append(child)
    pending = list(children.get(pid, ()))
    while pending:
        child = pending.pop()
        yield child
        pending.extend(children.get(child, ()))


def running_binary(parent, expected):
    for pid in descendants(parent):
        executable = image(pid)
        if executable and executable.name == expected.name and executable.resolve() == expected.resolve():
            return {"pid": pid, "sha256": digest(executable), "architecture": native_arch(executable, platform.system().lower())}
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


def download(url, output):
    subprocess.run(["curl.exe" if os.name == "nt" else "curl", "--disable", "--fail", "--silent", "--show-error",
                    "--location", "--proto", "=https", "--proto-redir", "=https", "--max-time", "220",
                    "--output", output, url], check=True, timeout=230)


def resolve_clients(temp, target, overrides=None):
    versions = {"codex": "0.174.0", "claude": "2.1.281"}
    official = json.loads(Path(__file__).with_name("clients.json").read_text())[target]
    result = {}
    for host, declared in official.items():
        path = (temp / (host + (".exe" if os.name == "nt" else ""))).resolve()
        if overrides:
            path = overrides[host].resolve(strict=True)
        else:
            payload = temp / (host + ".download")
            download(declared["url"], payload)
            if digest(payload) != declared["sha256"]:
                raise ValueError(f"{host}: official download digest mismatch")
            if "archive_member" in declared:
                with tarfile.open(payload, "r:gz") as archive:
                    members = [member for member in archive.getmembers()
                               if member.isfile() and Path(member.name).name == declared["archive_member"]]
                    if len(members) != 1:
                        raise ValueError("Codex executable is absent or ambiguous in its official archive")
                    member = members[0]
                    with archive.extractfile(member) as binary, path.open("wb") as out:
                        shutil.copyfileobj(binary, out)
            else:
                payload.rename(path)
            path.chmod(0o700)
        version = subprocess.check_output([path, "--version"], text=True, timeout=15).strip()
        if versions[host] not in version.split() or native_arch(path, target.split("-")[0]) != target.split("-")[1]:
            raise ValueError(f"{host}: incorrect client version or architecture")
        print(host, version, target, "SHA-256", digest(path), flush=True)
        result[host] = path
    return result


def git_output(args, env):
    return subprocess.check_output([shutil.which("git"), *args], env=env, text=True, timeout=45).strip()


def prepare_catalog(source, expected, temp, git_env):
    assert git_output(["-C", str(source), "rev-parse", "HEAD"], git_env) == expected
    repo = temp / "feenlace.git"
    git_output(["clone", "--bare", "--no-hardlinks", str(source), str(repo)], git_env)
    addr = ["--git-dir", str(repo)]
    git_output([*addr, "update-ref", "refs/heads/main", expected], git_env)
    git_output([*addr, "symbolic-ref", "HEAD", "refs/heads/main"], git_env)
    git_output([*addr, "config", "http.receivepack", "false"], git_env)
    (repo / "git-daemon-export-ok").touch()
    return repo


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
            "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0",
            "NO_PROXY": "127.0.0.1,localhost", "CODEX_DISABLE_TELEMETRY": "1", "CI": "1",
            "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "DISABLE_AUTOUPDATER": "1",
            "CLAUDE_CODE_SKIP_KEYCHAIN": "1", "ENABLE_TOOL_SEARCH": "false",
            "ANTHROPIC_BASE_URL": model_url, "ANTHROPIC_API_KEY": "synthetic-" + secrets.token_hex(16),
            "MCP_1C_BASE_URL": fixture_url, "MCP_1C_USER": user, "MCP_1C_PASSWORD": password,
        })
        if os.name != "nt":
            self.env["no_proxy"] = self.env["NO_PROXY"]
        if host == "codex":
            project = json.dumps(str(self.project), ensure_ascii=False)
            (self.state / "config.toml").write_text(
                f'[analytics]\nenabled = false\n[projects.{project}]\ntrust_level = "trusted"\n', encoding="utf-8")
        self.labels = 0

    def proxy(self, value):
        keys = ["HTTPS_PROXY", "ALL_PROXY"]
        if os.name != "nt":
            keys += [name.lower() for name in keys]
        for key in keys:
            if value is None:
                self.env.pop(key, None)
            else:
                self.env[key] = value

    def path(self):
        root = {"darwin": self.home / "Library/Caches", "linux": self.xdg, "windows": self.localappdata}
        return root[platform.system().lower()] / "Feenlace" / "mcp-1c" / ("v" + VERSION) / (
            self.package + (".exe" if os.name == "nt" else ""))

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

    def install(self, url, source):
        if os.name == "nt":
            help_output = self.run(["plugin", "marketplace", "add", "--help"])
            if b"marketplace add" not in help_output.lower():
                raise RuntimeError(f"{self.host}: marketplace add help did not confirm the command on Windows")
            print(self.host, "native Windows marketplace add help verified", flush=True)
        self.run(["plugin", "marketplace", "add", url])
        action = "add" if self.host == "codex" else "install"
        self.run(["plugin", action, f"{self.package}@feenlace"])
        launch = "launch.cmd" if os.name == "nt" else "launch.sh"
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
        source_visible = any(path.read_bytes().replace(b"\r\n", b"\n") == catalog
                             for path in self.state.rglob("marketplace.json"))
        if len(installed) != 1 or not source_visible:
            raise ValueError(f"{self.host}: installed plugin cannot be bound to the exact candidate tree")
        self.installed = installed[0]
        if "Тест R&D" not in self.installed.resolve().parts:
            raise ValueError(f"{self.host}: installed plugin path is missing the control path component")
        print(self.host, "installed launcher digest", digest(self.installed / paths[-1]),
              "control path verified", flush=True)

    def tool(self, fixture, model, phase):
        fixture.observed.clear()
        fixture.proof = None
        args = ["app-server"] if self.host == "codex" else [
            "-p", "Вызови только environment_passport.", "--allowedTools", f"mcp__plugin_{self.package}_1c__{TOOL}",
            "--output-format", "json", "--model", "claude-sonnet-4-6",
        ]
        started = time.monotonic()
        with self.start(args) as process:
            fixture.client_pid = process.pid
            fixture.expected_binary = self.path()
            try:
                if self.host == "codex":
                    result = codex_tool(process, self.project)
                else:
                    model.result = None
                    model.tool_names = []
                    model.tool_error = False
                    process.communicate(timeout=STARTUP + CALL_TIMEOUT)
                    if model.tool_error:
                        raise ValueError("Claude Code returned an error tool_result")
                    result = model.result
            except subprocess.TimeoutExpired:
                raise RuntimeError(f"{self.host}: {phase}: Claude session exceeded its deadline") from None
            finally:
                fixture.client_pid = None
                stop(process)
        print(self.host, phase, f"{time.monotonic()-started:.2f} s", flush=True)
        return result


def codex_tool(process, project):
    inbox = queue.Queue()
    threading.Thread(target=read_json_lines, args=(process.stdout, inbox), daemon=True).start()
    sequence = 0

    def rpc(method, params, timeout):
        nonlocal sequence
        sequence += 1
        process.stdin.write(as_json({"id": sequence, "method": method, "params": params}) + b"\n")
        process.stdin.flush()
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                reply = inbox.get(timeout=max(0.01, deadline - time.monotonic()))
            except queue.Empty:
                break
            if reply.get("id") == sequence:
                if "error" in reply:
                    raise RuntimeError(f"Codex {method} returned error {reply['error']['code']}")
                return reply["result"]
        raise RuntimeError(f"Codex {method} exceeded {timeout} seconds")

    rpc("initialize", {"clientInfo": {"name": "marketplace-qa", "version": "1"},
                       "capabilities": {"experimentalApi": True}}, 20)
    process.stdin.write(b'{"method":"initialized"}\n')
    process.stdin.flush()
    status = rpc("mcpServerStatus/list", {"detail": "toolsAndAuthOnly"}, STARTUP)
    names = [entry["name"] for entry in status["data"] if TOOL in entry.get("tools", {})]
    if not names:
        return None
    assert len(names) == 1
    thread = rpc("thread/start", {"cwd": str(project)}, STARTUP)["thread"]["id"]
    answer = rpc("mcpServer/tool/call", {"threadId": thread, "server": names[0], "tool": TOOL, "arguments": {}},
                 CALL_TIMEOUT)
    if answer.get("isError"):
        raise ValueError("Codex MCP returned isError")
    return passport(answer)


def expected_digest(source, package, system):
    extension = "cmd" if system == "windows" else "sh"
    launcher = (source / "plugins" / package / "bin" / f"launch.{extension}").read_text()
    hashes = set(re.findall(r"\b[0-9a-f]{64}\b", launcher))
    assert len(hashes) == 1
    assert f"/download/v{VERSION}/" in launcher or f"tag='v{VERSION}'" in launcher
    return hashes.pop()


def assert_passport(result, expected):
    if not result:
        raise ValueError(f"missing MCP tool result for status {expected}")
    assert result["product_version"] == VERSION, result.get("product_version")
    assert result["configuration_status"]["status"] == expected, result["configuration_status"]
    if expected == "available":
        assert result["configuration_name"] == CONFIG and result["configuration_version"] == CONFIG_VERSION
    else:
        assert not result.get("configuration_name")


def assert_process(fixture, pin, arch):
    proof = fixture.proof
    assert proof and proof["sha256"] == pin and proof["architecture"] == arch, proof
    print("actual MCP process", proof, flush=True)


def windows_stdio(client):
    launcher = client.installed / "bin/launch.cmd"
    cmd = Path(os.environ["SystemRoot"]) / "System32/cmd.exe"
    with subprocess.Popen([cmd, "/d", "/c", "bin\\launch.cmd"], cwd=launcher.parents[1], env=client.env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:
        inbox = queue.Queue()

        def read():
            for line in process.stdout:
                inbox.put(line)
            inbox.put(None)

        threading.Thread(target=read, daemon=True).start()

        def wire(message):
            process.stdin.write(as_json({"jsonrpc": "2.0", **message}) + b"\n")
            process.stdin.flush()

        def frame(line):
            assert line and line.endswith(b"\n")
            value = json.loads(line.decode("utf-8", errors="strict"))
            assert value["jsonrpc"] == "2.0"
            return value

        def reply(seq):
            deadline = time.monotonic() + CALL_TIMEOUT
            while time.monotonic() < deadline:
                value = frame(inbox.get(timeout=max(0.01, deadline - time.monotonic())))
                if "id" in value:
                    assert value["id"] == seq and "error" not in value
                    return value["result"]
                assert value.get("method")
            raise RuntimeError(f"Windows stdio reply {seq} timed out")

        try:
            wire({"id": 1, "method": "initialize", "params": {"protocolVersion": "2025-11-25", "capabilities": {},
                  "clientInfo": {"name": "Тест R&D", "version": "1"}}})
            initialized = reply(1)
            assert initialized["serverInfo"]["version"].lstrip("v") == VERSION
            wire({"method": "notifications/initialized"})
            wire({"id": 2, "method": "tools/call", "params": {"name": TOOL, "arguments": {}}})
            assert_passport(passport(reply(2)), "available")
            before = list(descendants(process.pid))
            assert before
            process.stdin.close()
            assert process.wait(timeout=10) == 0
            while (line := inbox.get(timeout=5)) is not None:
                notification = frame(line)
                assert "id" not in notification and notification.get("method")
            assert not any(image(pid) for pid in before)
            print("Windows direct stdout is UTF-8 JSON-RPC, EOF terminated the process tree", flush=True)
        finally:
            stop(process)



def windows_claude_stop(client, fixture, model, proxy, proxy_url, pin):
    tool_name = f"mcp__plugin_{client.package}_1c__{TOOL}"
    server_name = f"plugin:{client.package}:1c"
    binary = client.path()
    args = ["-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
            "--allowedTools", tool_name, "--model", "claude-sonnet-4-6"]

    def scenario(cold):
        proxy.started = threading.Event()
        proxy.released = threading.Event()
        proxy.hold = cold
        model.result = None
        fixture.proof = None
        with client.start(args) as process:
            fixture.client_pid = process.pid
            fixture.expected_binary = binary
            inbox = queue.Queue()
            threading.Thread(target=read_json_lines, args=(process.stdout, inbox), daemon=True).start()

            def send(message):
                process.stdin.write(as_json(message) + b"\n")
                process.stdin.flush()

            def wait_for(predicate, seconds):
                deadline = time.monotonic() + seconds
                while time.monotonic() < deadline:
                    try:
                        event = inbox.get(timeout=max(0.01, deadline-time.monotonic()))
                    except queue.Empty:
                        break
                    if predicate(event):
                        return event
                raise RuntimeError("Claude Code stream-json event timed out")

            try:
                send({"type": "user", "message": {"role": "user", "content": "Вызови только environment_passport."}})
                if cold:
                    assert proxy.started.wait(timeout=30), "cold launcher did not reach the download proxy"
                    assert not binary.exists()
                else:
                    wait_for(lambda m: m.get("type") == "result", STARTUP)
                    assert_passport(model.result, "available")
                children = {pid: image(pid) for pid in descendants(process.pid)}
                launcher_images = {"cmd.exe", "powershell.exe", "curl.exe", binary.name.lower()}
                owned = {pid: exe for pid, exe in children.items() if exe and exe.name.lower() in launcher_images}
                assert owned and (cold or fixture.proof["pid"] in owned)
                send({"type": "control_request", "request_id": "stop-plugin", "request": {
                    "subtype": "mcp_toggle", "serverName": server_name, "enabled": False,
                }})
                receipt = wait_for(lambda m: m.get("type") == "control_response" and
                                   m.get("response", {}).get("request_id") == "stop-plugin", 15)
                assert receipt["response"]["subtype"] == "success"
                deadline = time.monotonic() + 10
                while any(image(pid) == exe for pid, exe in owned.items()) and time.monotonic() < deadline:
                    time.sleep(0.1)
                assert not any(image(pid) == exe for pid, exe in owned.items())
                if cold:
                    assert not binary.exists()
                else:
                    assert digest(binary) == pin
                send({"type": "control_request", "request_id": "resume-plugin", "request": {
                    "subtype": "mcp_toggle", "serverName": server_name, "enabled": True,
                }})
                if cold:
                    proxy.released.set()
                receipt = wait_for(lambda m: m.get("type") == "control_response" and
                                   m.get("response", {}).get("request_id") == "resume-plugin", 20)
                assert receipt["response"]["subtype"] == "success"
                if not cold:
                    deadline = time.monotonic() + 20
                    relaunched = None
                    while time.monotonic() < deadline:
                        relaunched = running_binary(process.pid, binary)
                        if relaunched is not None:
                            break
                        time.sleep(0.1)
                    assert relaunched and relaunched["pid"] not in owned and relaunched["sha256"] == pin
                remaining = {pid: exe for pid in descendants(process.pid)
                             if (exe := image(pid)) and exe.name.lower() in launcher_images}
                process.stdin.close()
                assert process.wait(timeout=20) == 0
                assert not any(image(pid) == exe for pid, exe in remaining.items())
                print("Claude Code stopped", "cold download" if cold else "live and relaunched MCP",
                      "without leaving a launcher child after EOF", flush=True)
            finally:
                fixture.client_pid = None
                proxy.released.set()
                proxy.hold = False
                stop(process)

    scenario(cold=False)
    binary.unlink()
    scenario(cold=True)
    client.proxy(None)
    assert_passport(client.tool(fixture, model, "clean restart after cancellation"), "available")
    assert digest(binary) == pin


def verify(source, expected, target, temp, overrides):
    system, arch = target.split("-")
    host_arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine().lower()]
    if system != platform.system().lower() or arch != host_arch:
        raise ValueError("runner architecture or operating system does not match the test matrix")
    package = "mcp-1c-" + target
    pin = expected_digest(source, package, system)
    cli_dir = temp / "clients"
    cli_dir.mkdir(mode=0o700)
    clients = resolve_clients(cli_dir, target, overrides)
    git_env = {name: os.environ[name] for name in ("PATH", "SystemRoot", "WINDIR", "ComSpec") if name in os.environ}
    git_env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1", GIT_TERMINAL_PROMPT="0")
    prepare_catalog(source, expected, temp, git_env)
    user, password = secrets.token_hex(8), secrets.token_hex(16)
    with serve(CatalogHandler) as (catalog, catalog_url), serve(Fixture1C) as (fixture, fixture_url), \
            serve(Messages) as (model, model_url), serve(DenyProxy) as (proxy, proxy_url):
        catalog.git_root = temp
        catalog.git = shutil.which("git")
        catalog.git_env = git_env
        fixture.expected_auth = "Basic " + base64.b64encode(f"{user}:{password}".encode()).decode()
        fixture.observed = []
        fixture.client_pid = None
        proxy.github_calls = 0
        address = catalog_url + "/feenlace.git"
        revision = git_output(["-c", "http.proxy=", "ls-remote", address, "refs/heads/main"], git_env)
        assert revision.split()[0] == expected
        print("tested C", expected, "platform", target, flush=True)
        for host, exe in clients.items():
            client = Client(temp / "profiles" / host, host, exe, package, user, password, model_url, fixture_url)
            client.install(address, source)
            client.proxy(proxy_url)
            initial = proxy.github_calls
            assert not client.path().exists()
            assert client.tool(fixture, model, "cold proxy denial") is None
            assert proxy.github_calls > initial and not client.path().exists() and not fixture.observed
            print(host, "blocked GitHub CONNECTs", proxy.github_calls - initial, flush=True)

            client.proxy(None)
            client.env["MCP_1C_PASSWORD"] = "wrong-" + secrets.token_hex(6)
            assert_passport(client.tool(fixture, model, "download and rejected Basic Auth"), "denied")
            assert ("/configuration", False) in fixture.observed
            assert_process(fixture, pin, arch)
            assert digest(client.path()) == pin

            client.env["MCP_1C_PASSWORD"] = password
            client.proxy(proxy_url)
            initial = proxy.github_calls
            assert_passport(client.tool(fixture, model, "warm run with download blocked"), "available")
            assert ("/configuration", True) in fixture.observed and ("/version", True) in fixture.observed
            assert proxy.github_calls == initial and digest(client.path()) == pin
            assert_process(fixture, pin, arch)
            if system == "windows" and host == "claude":
                windows_stdio(client)
                windows_claude_stop(client, fixture, model, proxy, proxy_url, pin)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", required=True, type=Path)
    parser.add_argument("--expected", required=True)
    parser.add_argument("--target", required=True)
    parser.add_argument("--codex", type=Path)
    parser.add_argument("--claude", type=Path)
    options = parser.parse_args()
    if not re.fullmatch(r"[0-9a-f]{40}", options.expected):
        parser.error("--expected must be the full C SHA")
    if bool(options.codex) != bool(options.claude):
        parser.error("local client overrides require both absolute paths")
    overrides = {"codex": options.codex, "claude": options.claude} if options.codex else None
    with tempfile.TemporaryDirectory(prefix="marketplace-qa-") as temp:
        verify(options.source.resolve(), options.expected, options.target, Path(temp), overrides)


if __name__ == "__main__":
    main()
