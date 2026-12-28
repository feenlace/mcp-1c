"""Обёртка над запущенными серверами: вызовы, что при этом ушло в 1С, и запись результатов проверок."""

from __future__ import annotations

import fnmatch
import json
import re
import threading
from contextlib import contextmanager, nullcontext
from pathlib import Path
from typing import Any, Iterator

from .fake1c import Fake1C
from .server import Server

AREAS = {"tool": "Инструмент", "param": "Параметр", "answer": "Формирование ответа", "index": "Индекс кода", "contract": "Обмен с 1С", "source": "Исходный код"}

# Откуда инструмент берёт данные. На карте это последняя колонка.
SOURCES = {
    "Configuration.xml": "Состав и свойства конфигурации из выгрузки", "XML объектов": "Описания объектов: <Вид>/<Имя>.xml", "XML форм": "Forms/<Имя>/Ext/Form.xml",
    "XML подсистем": "Subsystems/**.xml", "XML подписок": "EventSubscriptions/*.xml и DefinedTypes/*.xml", "Индекс кода": "Полнотекстовый индекс модулей .bsl и просмотр их текста",
    "1С: metadata": "GET /metadata", "1С: subsystems": "GET /subsystems", "1С: object": "GET /object/{вид}/{имя}", "1С: form": "GET /form/{вид}/{имя}", "1С: storage": "GET /storage/{вид}/{имя}",
    "1С: query": "POST /query", "1С: validate-query": "POST /validate-query", "1С: eventlog": "POST /eventlog", "1С: count": "POST /count", "1С: configuration": "GET /configuration", "1С: version": "GET /version",
    "Файлы проекта": "Каталог --project-root", "Справка в программе": "Статьи и шаблоны внутри mcp-1c",
}


def fields(o: Any, at: str = "") -> set[str]:
    """Пути полей JSON: attributes[].name. Ключ, который сам данные (имя параметра запроса), записан как «*»."""
    if isinstance(o, list):
        return {p for v in o for p in fields(v, at + "[]")}
    out: set[str] = set()
    if isinstance(o, dict):
        for k, v in o.items():
            p = (at + "." if at else "") + (k if re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", k) else "*")
            out |= {p} | fields(v, p)
    return out


TEMP = re.compile(r"(?<![^\s`\"])[^\s`\"]*m1c-[a-z0-9_]+[\\/]+(\w+)")  # путь во временной папке прогона. Начало только с начала слова: иначе на строке в 200 тысяч знаков поиск идёт минуты


class Answer:
    def __init__(self, stand: str, tool: str, args: Any, raw: dict[str, Any], seen: list[dict]):
        self.stand, self.tool, self.args, self.kind, self.text, self.ms, self.seen = stand, tool, args, raw["kind"], raw["text"], raw["ms"], seen

    @property
    def ok(self) -> bool:
        return self.kind == "ok"

    @property
    def data(self) -> Any:
        """JSON из ответа: целиком или из блока ```json."""
        m = re.search(r"```json\n(.*?)\n```", self.text, re.S)
        try:
            return json.loads(m.group(1) if m else self.text)
        except ValueError:
            return None

    @property
    def body(self) -> Any:
        """Тело последнего запроса, ушедшего в 1С."""
        return self.seen[-1]["body"] if self.seen else None

    @property
    def reason(self) -> str:
        """Текст причины из отказа, который написал сам сервер, а не 1С."""
        m = re.search(r"Причина:\n\n```\n(.*?)\n```", self.text, re.S)
        return m.group(1) if m else self.text if self.kind != "ok" else ""

    def shape(self) -> list[str] | None:
        """Из чего состоит удачный ответ: поля JSON, а в тексте заголовки разделов и столбцы таблиц.
        Заголовок с именем объекта (Справочник.Склады) - это данные, он записан как «*». Число в квадратных скобках после названия к нему не относится."""
        if self.kind != "ok":
            return None
        out = fields(self.data)
        text = re.sub(r"^```.*?^```", "", self.text, flags=re.S | re.M)
        heads = [t.strip() for t in re.findall(r"^#{2,6} ([^`\n:(]+?)(?: *\([^`\n]*\))?(?: *\[\d+\])?$", text, re.M)]
        out |= {"раздел «*»" if re.fullmatch(r"\w+\.\w+", t) else f"раздел «{t}»" for t in heads}
        for row in re.findall(r"^\|(.+)\|\n\|[ :|-]+\|$", text, re.M):
            out |= {f"столбец «{t.strip()}»" for t in row.split("|")}
        return sorted(out)

    def norm(self) -> str:
        """Ответ без времени и временных путей."""
        t = re.sub(r"менее секунды назад|\d+ с назад", "N назад", self.text)
        t = TEMP.sub(r"<\1>", t)
        t = re.sub(r"http://127\.0\.0\.1:\d+", "http://127.0.0.1", t)
        t = re.sub(r"(Затрачено[^:]*): [\d.]+ с", r"\1: N с", t)
        t = re.sub(r"\.[0-9a-f]{24}\.(bak|tmp)", r".X.\1", t)
        return re.sub(r'"product_version": "[^"]*"', '"product_version": "N"', t)

    def short(self, limit: int = 900) -> str:
        t = {"refusal": "[отказ] ", "protocol": "[ошибка протокола] ", "dead": "[сервер упал] ", "timeout": "[нет ответа] "}.get(self.kind, "") + (self.text or "пустой ответ")
        t = TEMP.sub(r"<\1>", t)
        return t if len(t) <= limit else t[:limit] + f" … (всего {len(t)} знаков)"

    def names(self, word: str) -> bool:
        """Есть ли в ответе слово. Имя латиницей ищется целиком: query - это не execute_query и не query_text. Русское слово - по началу: «хеш» найдётся и в «хеша»."""
        return bool(re.search(rf"(?<!\w){word}(?!\w)" if re.fullmatch(r"[A-Za-z]\w*", word, re.A) else re.escape(word), self.text, re.I))

    def refuses(self, *words: str) -> bool:
        """Отказ или ошибка протокола, где есть одно из слов."""
        return self.kind in ("refusal", "protocol") and (not words or any(map(self.names, words)))


class Lab:
    def __init__(self, fake: Fake1C | None, known: list[dict[str, Any]]):
        self.fake, self.known = fake, known
        self.stands: dict[str, Server] = {}
        self.args: dict[str, list[str]] = {}
        self.schema: dict[str, dict] = {}
        self.checks: list[dict[str, Any]] = []
        self.calls: dict[str, Answer] = {}
        self.snap: dict[str, dict[str, Any]] = {}
        self.locks: dict[str, threading.Lock] = {}
        self.lock = threading.Lock()
        self.fallen: list[str] = []
        self.refused: list[str] = []  # сверки ответа, на месте которого пришёл отказ

    @contextmanager
    def server(self, binary: Path, args: list[str], cache: Path) -> Iterator[Server]:
        """Сервер на время одной проверки. Если он завершился сам, это увидит server.alive."""
        with Server(binary, args, cache) as sv:
            try:
                yield sv
            finally:
                self.check(sv)

    def check(self, sv: Server) -> None:
        """Запомнить временный сервер, если он завершился сам или не ответил на последний вызов."""
        if sv.late or not sv.alive:
            self.fallen.append(f"{sv.cache.parent.name}/{sv.cache.name}: {'нет ответа на последний вызов. ' if sv.late else ''}{sv.tail(600)}")

    def start(self, name: str, binary: Path, args: list[str], ws: Path) -> Server:
        sv = Server(binary, args, ws / ("cache_" + name))
        self.stands[name], self.args[name], self.locks[name] = sv, args, threading.Lock()
        for t in sv.tools():
            self.schema.setdefault(t["name"], t)
        if sv.late:  # следующие стенды зависнут так же, а их больше десяти
            raise RuntimeError(f"стенд {name} не отвечает на initialize и tools/list. {sv.tail(400)}")
        return sv

    def has(self, tool: str, param: str | None = None) -> bool:
        return tool in self.schema and (param is None or param in self.params(tool))

    def params(self, tool: str) -> dict[str, Any]:
        return self.schema[tool]["inputSchema"].get("properties") or {}

    def required(self, tool: str) -> list[str]:
        return self.schema[tool]["inputSchema"].get("required") or []

    def call(self, stand: str, tool: str, args: Any = None, keep: bool = False, again: bool = False, together: bool = False) -> Answer:
        """Вызов на стенде. Одинаковые вызовы повторно не выполняются, если не просить again. together - вместе с другими
        на том же стенде: чьи тогда запросы пришли в 1С, не различить, поэтому к ответу они не привязаны."""
        key = f"{stand}: {tool} {json.dumps(args, ensure_ascii=False, sort_keys=True)}"
        if key in self.calls and not again:
            return self.calls[key]
        with nullcontext() if together else self.locks[stand]:
            start = len(self.fake.log) if self.fake else 0
            raw = self.stands[stand].call(tool, args) if args is not None else self.bare(stand, tool)
            seen = self.fake.log[start:] if self.fake and not together else []
        mode = next((a.rsplit("/", 1)[1] for a in self.args[stand] if a.startswith("http://127.")), "")
        a = Answer(stand, tool, args, raw, [r for r in seen if r["mode"] == mode and r["path"] != "/version"] or [r for r in seen if r["mode"] == mode])
        with self.lock:
            self.calls[key] = a
            if keep and a.kind != "timeout":
                self.snap[key] = {"tool": tool, "args": args, "stand": stand, "answer": a.norm()[:6000], "fields": a.shape()}
        return a

    def bare(self, stand: str, tool: str) -> dict[str, Any]:
        """Вызов без поля arguments: по протоколу оно необязательно."""
        r = self.stands[stand].request("tools/call", {"name": tool})
        if "result" in r:
            return {"kind": "refusal" if r["result"].get("isError") else "ok", "text": "\n".join(c.get("text", "") for c in r["result"].get("content", [])), "ms": 0}
        return {"kind": "protocol" if "error" in r else "dead", "text": json.dumps(r.get("error", "нет ответа"), ensure_ascii=False), "ms": 0}

    def add(self, cid: str, title: str, ok: bool | None, *, tool: str | None = None, param: str | None = None, area: str = "answer", sev: str = "major",
            cause: str = "", call: Any = None, expected: str = "", actual: str = "", note: str = "", table: str | None = None, lang: str | None = None, at: str | None = None, crash: bool = False) -> bool | None:
        rec: dict[str, Any] = {"id": cid, "title": title, "status": "skip" if ok is None else "pass" if ok else "fail", "tool": tool, "param": param, "area": area, "sev": sev, "cause": cause or cid}
        for k, v in (("table", table), ("lang", lang), ("at", at), ("note", note)):
            if v:
                rec[k] = v
        if crash and ok is False:  # упал сервер самой проверки: удачный повтор этого не отменяет
            rec["crash"] = True
        if isinstance(call, Answer):
            rec["call"] = {"tool": call.tool, "args": call.args}
            rec["stand"] = call.stand
            if call.seen and call.stand not in ("dump",):
                r = call.seen[-1]
                rec["sent"] = f"{r['method']} {r['path']}" + (" " + json.dumps(r["body"], ensure_ascii=False) if r["body"] is not None else "")
            actual = actual or call.short()
        elif call:
            rec["call"] = call
        if ok is not True:
            rec["expected"], rec["actual"] = expected, actual[:1800]
            for k in self.known:
                if (rec["cause"] in k.get("causes", ()) or any(fnmatch.fnmatchcase(cid, p) for p in k.get("checks", ()))) and re.search(k.get("actual", ""), actual, re.S):
                    rec["known"] = {"url": k["url"], "title": k["title"]}
                    break
        elif expected:
            rec["expected"] = expected
        with self.lock:
            self.checks.append(rec)
        return ok

    def close(self) -> None:
        for sv in self.stands.values():
            sv.close()
