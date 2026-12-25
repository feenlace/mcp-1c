"""Клиент MCP поверх stdio и запуск mcp-1c во временной папке."""

from __future__ import annotations

import json
import os
import queue
import re
import subprocess
import threading
import time
from pathlib import Path
from typing import Any

PROTOCOL = "2025-06-18"


def clean_env(cache: Path) -> dict[str, str]:
    """Окружение без настроек пользователя: чужой MCP_1C_* и кэш не должны влиять на проверку."""
    env = {k: v for k, v in os.environ.items() if not k.startswith("MCP_1C_")}
    env |= {"MCP_1C_CACHE_DIR": str(cache), "XDG_CACHE_HOME": str(cache), "XDG_CONFIG_HOME": str(cache / "config"), "NO_PROXY": "*", "no_proxy": "*"}
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"):
        env.pop(k, None)
    return env


class Server:
    """Один процесс mcp-1c. Вызовы можно слать из нескольких потоков."""

    until = float("inf")  # когда кончается время прогона: дальше сервер считается зависшим

    def __init__(self, binary: Path, args: list[str], cache: Path, cwd: Path | None = None):
        cache.mkdir(parents=True, exist_ok=True)
        self.args, self.cache = args, cache
        self.err = open(cache / "stderr.txt", "ab")
        self.proc = subprocess.Popen([str(binary), *args, "--cache-dir", str(cache)], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err, env=clean_env(cache), cwd=str(cwd or cache))
        self.lock = threading.Lock()
        self.waiting: dict[int, queue.Queue] = {}
        self.n = self.late = 0
        self.noise: list[str] = []
        self.eof = False  # вывод закрыт: ответов больше не будет
        threading.Thread(target=self._read, daemon=True).start()
        self.info = self.request("initialize", {"protocolVersion": PROTOCOL, "capabilities": {}, "clientInfo": {"name": "m1c-map", "version": "1"}}, 40).get("result", {})
        try:
            self.send({"jsonrpc": "2.0", "method": "notifications/initialized"})
        except OSError:
            pass  # процесс уже завершился: это покажет первый же вызов

    def _read(self) -> None:
        for line in self.proc.stdout:  # type: ignore[union-attr]
            try:
                msg = json.loads(line)
                if not isinstance(msg, dict):
                    raise ValueError
            except ValueError:
                self.noise.append(line.decode("utf-8", "replace")[:300])
                continue
            q = self.waiting.pop(msg.get("id"), None) if msg.get("id") is not None else None
            if q:
                q.put(msg)
        self.eof = True
        for q in list(self.waiting.values()):
            q.put({"dead": True})

    def send(self, msg: dict) -> None:
        with self.lock:
            self.proc.stdin.write(json.dumps(msg, ensure_ascii=False).encode("utf-8") + b"\n")  # type: ignore[union-attr]
            self.proc.stdin.flush()  # type: ignore[union-attr]

    def halt(self, why: str) -> None:
        self.err.write(f"{why}, сканер его остановил\n".encode())
        self.err.flush()
        self.proc.kill()

    def request(self, method: str, params: dict, timeout: float = 60) -> dict:
        if time.monotonic() > Server.until and self.alive:  # отвечает, но так медленно, что прогон не закончить
            self.late += 1
            self.halt("время прогона вышло, сервер отвечает слишком долго")
            return {"timeout": True}
        q: queue.Queue = queue.Queue()
        with self.lock:
            self.n += 1
            i = self.n
            self.waiting[i] = q
        try:
            self.send({"jsonrpc": "2.0", "id": i, "method": method, "params": params})
            if self.eof and q.empty():
                return {"dead": True}
            answer = q.get(timeout=min(timeout, max(Server.until - time.monotonic(), 1)))
            self.late = 0
            return answer
        except queue.Empty:
            self.late += 1
            over = time.monotonic() > Server.until
            if (self.late > 1 or over) and self.alive:  # завис: дальше каждый вызов ждал бы столько же
                self.halt("время прогона вышло, сервер отвечает слишком долго" if over else "сервер дважды подряд не ответил")
            return {"timeout": True}
        except OSError:
            return {"dead": True}

    def tools(self) -> list[dict]:
        out, cursor = [], None
        for _ in range(100):  # сервер, который всё время отдаёт «есть ещё», не должен держать прогон
            r = self.request("tools/list", {"cursor": cursor} if cursor else {}).get("result", {})
            out += r.get("tools", [])
            cursor = r.get("nextCursor")
            if not cursor:
                return out
        return []

    def call(self, tool: str, args: Any, timeout: float = 60) -> dict[str, Any]:
        """{kind: ok|refusal|protocol|dead|timeout, text, ms}. refusal — ответ с isError, protocol — ошибка JSON-RPC."""
        t = time.monotonic()
        r = self.request("tools/call", {"name": tool, "arguments": args}, timeout)
        ms = round((time.monotonic() - t) * 1000)
        if "result" in r:
            content = r["result"].get("content", [])
            return {"kind": "refusal" if r["result"].get("isError") else "ok", "text": "\n".join(c.get("text", f"[{c.get('type')}]") for c in content), "ms": ms}
        if "error" in r:
            return {"kind": "protocol", "text": f"{r['error'].get('code')}: {r['error'].get('message')}", "ms": ms}
        return {"kind": "timeout" if r.get("timeout") else "dead", "text": "нет ответа" if r.get("timeout") else "сервер завершился: " + self.tail(), "ms": ms}

    def tail(self, n: int = 1500) -> str:
        """Почему сервер остановился: с этой строки, если она есть. Иначе концы журналов."""
        out = ""
        for name in ("stderr.txt", "stderr.log", "server.log"):
            p = self.cache / name
            if p.is_file():
                text = p.read_text(encoding="utf-8", errors="replace")
                if (m := re.search(r"^(panic: |fatal error: |unexpected fault |сервер дважды |время прогона )", text, re.M)):
                    return text[m.start():][:n]
                out += text[-n:]
        return out

    @property
    def alive(self) -> bool:
        if self.eof:  # вывод закрывается чуть раньше, чем процесс завершится
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                return False
        return self.proc.poll() is None

    def close(self) -> int | None:
        try:
            try:
                self.proc.stdin.close()  # type: ignore[union-attr]
            except OSError:
                pass
            self.proc.wait(timeout=8)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.wait()
        self.err.close()
        return self.proc.returncode

    def __enter__(self) -> "Server":
        return self

    def __exit__(self, *exc: Any) -> None:
        self.close()


def write(root: Path, files: dict[str, str | bytes]) -> Path:
    for rel, text in files.items():
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(text if isinstance(text, bytes) else text.encode("utf-8"))
    return root
