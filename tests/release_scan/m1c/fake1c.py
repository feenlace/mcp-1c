"""Поддельная база 1С: отвечает на те же адреса, что расширение MCP_HTTPService, и записывает, что к ней пришло.

Ответы собраны из model.py по правилам обработчиков extension/src/HTTPServices/MCPService/Ext/Module.bsl.
Первый отрезок адреса выбирает сценарий: /ok — исправная база, остальные — сбои (см. FAULTS).
"""

from __future__ import annotations

import json
import re
import socket
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import unquote

from . import model as m

REF = {"catalog_name": "Контрагенты", "uuid": "3f2c1a4e-0b7d-4c55-9a1e-2d6f8b9c0e11"}
EVENTS = ["_$Session$_.Start", "_$Session$_.Finish", "_$Data$_.Update", "Обмен.Ошибка"]
UNIVERSE = [k for k in m.KINDS if k not in ("Subsystem", "Language", "Bot", "IntegrationService")]
OBJECT_KINDS = ["Catalog", "Document", "Enum", "DataProcessor", "Report", "InformationRegister", "AccumulationRegister", "AccountingRegister", "CalculationRegister",
                "ChartOfAccounts", "ChartOfCharacteristicTypes", "ChartOfCalculationTypes", "ExchangePlan", "BusinessProcess", "Task", "DefinedType", "Subsystem"]
TREE_KINDS = [k for k in m.KINDS if m.KINDS[k].many in (
    "Справочники Документы Перечисления Обработки Отчеты РегистрыСведений РегистрыНакопления РегистрыБухгалтерии РегистрыРасчета ПланыСчетов ПланыВидовХарактеристик "
    "ПланыВидовРасчета ПланыОбмена БизнесПроцессы Задачи ОпределяемыеТипы ЖурналыДокументов Константы ОбщиеМодули ОбщиеФормы ОбщиеКоманды ОбщиеМакеты Роли Подсистемы "
    "РегламентныеЗадания WebСервисы HTTPСервисы").split()]


def attrs(rows: list[tuple]) -> list[dict]:
    return [{"name": n, "synonym": s, "type": m.ru_type(t)} for n, s, t in rows]


def tree() -> dict[str, list[str]]:
    out = {m.KINDS[k].many: [o.name for o in m.OBJECTS if o.kind == k] for k in TREE_KINDS}
    out["Подсистемы"] = [s[0] for s in m.SUBSYSTEMS]
    return out


def subsystem(node: tuple, parent: str = "") -> dict:
    name, syn, content, kids = node
    full = f"{parent}Подсистема.{name}"
    return {"name": name, "fullName": full, "synonym": syn, "content": [m.ru_name(c) for c in content], "subsystems": [subsystem(k, full + ".") for k in kids]}


def forest() -> dict:
    return {"subsystems": [subsystem(s) for s in m.SUBSYSTEMS], "allObjects": [o.ru for k in UNIVERSE for o in m.OBJECTS if o.kind == k]}


def find_subsystems(name: str) -> list[dict]:
    out: list[dict] = []

    def walk(nodes: list[dict]) -> None:
        for n in nodes:
            if (n["fullName"] if "." in name else n["name"]) == name:
                out.append(n)
            walk(n["subsystems"])
    walk(forest()["subsystems"])
    return out


def structure(kind: str, name: str) -> tuple[int, Any]:
    if kind not in OBJECT_KINDS:
        return 404, {"error": "Object not found"}
    if kind == "Subsystem":
        found = find_subsystems(name)
        if not found:
            return 404, {"error": "Object not found"}
        if len(found) > 1:
            return 200, {"ambiguous": [n["fullName"] for n in found]}
        n = found[0]
        return 200, {"name": n["name"], "synonym": n["synonym"], "attributes": [], "content": n["content"], "subsystems": n["subsystems"]}
    o = next((o for o in m.OBJECTS if o.kind == kind and o.name.lower() == name.lower()), None)
    if o is None:
        return 404, {"error": "Object not found"}
    out: dict[str, Any] = {"name": o.name, "synonym": o.syn, "attributes": attrs(o.attrs)}
    if kind in ("Catalog", "Document"):
        out["standardAttributes"] = [{"name": "Ссылка", "synonym": "Ссылка", "type": o.ru}, {"name": "ПометкаУдаления", "synonym": "Пометка удаления", "type": "Булево"}]
    if o.tabs or kind in ("Catalog", "Document"):
        out["tabularParts"] = [{"name": n, "attributes": attrs(r), "standardAttributes": [{"name": "НомерСтроки", "synonym": "Номер строки", "type": "Число"}]} for n, r in o.tabs]
    if o.dims or o.res:
        out["dimensions"], out["resources"] = attrs(o.dims), attrs(o.res)
    if o.values:
        out["values"] = [{"name": n, "synonym": s, "comment": ""} for n, s in o.values]
    if kind == "DefinedType":
        out["types"] = [m.ru_type(t) for t in o.types if "Ref." in t or t in m.TYPE_RU]
    if kind == "Report" and not o.templates:
        out["dcsStatus"] = "absent"
    elif kind == "Report":
        out["dcs"] = {"dataSets": [{"name": "Основной", "kind": "union", "children": [{"name": "Продажи", "kind": "query", "query": "ВЫБРАТЬ\n\tЗаказ.Ссылка\nИЗ\n\tДокумент.ЗаказПокупателя КАК Заказ"},
                                                                                      {"name": "Таблица", "kind": "object"}]}],
                      "parameters": [{"name": "НачалоПериода", "title": "Начало периода"}]}
    return 200, out


def granted(reply: tuple[int, Any]) -> Any:
    """Тело удачного ответа. Если 1С на такой вызов отказывает, то и программа должна была отказать."""
    code, body = reply
    if code != 200:
        raise LookupError(f"1С отказала, {code} {body}")
    return body


def form(kind: str, name: str) -> tuple[int, Any]:
    o = next((o for o in m.OBJECTS if o.kind == kind and o.name.lower() == name.lower()), None) if kind in OBJECT_KINDS else None
    if o is None:
        return 404, {"error": "Object not found"}
    if not o.forms:
        return 404, {"error": "Form not found"}
    main = re.search(r"<DefaultObjectForm>[^<]*\.Form\.(\w+)<", o.props)
    return 200, {"name": main.group(1) if main else next(iter(o.forms)), "title": "Синоним формы", "elements": [], "commands": [], "handlers": []}


def storage(kind: str, name: str) -> tuple[int, Any]:
    o = next((o for o in m.OBJECTS if o.kind == kind and o.name.lower() == name.lower()), None) if kind in OBJECT_KINDS else None
    if o is None:
        return 404, {"error": "Object not found"}
    fields = [{"name": "Ссылка", "storage_name": "_IDRRef", "metadata": ""}] + [{"name": n, "storage_name": f"_Fld{i}RRef", "metadata": f"{o.ru}.Реквизит.{n}"} for i, (n, _, _) in enumerate(o.attrs, 101)]
    tables = [{"storage_name": "_Reference12", "table_name": o.ru, "metadata": o.ru, "purpose": "Основная", "fields": fields,
               "indexes": [{"name": "ByCode", "storage_name": "_Reference12_1", "fields": fields[:1]}]}]
    return 200, {"name": o.name, "full_name": o.ru, "tables": [] if kind in ("Report", "DataProcessor", "DefinedType") else tables}


def query(body: dict) -> tuple[int, Any]:
    text = body.get("query") or ""
    if not text.strip():
        return 400, {"error": "query is required"}
    if not re.match(r"ВЫБРАТЬ|SELECT", text.strip()[:10].upper()):
        return 400, {"error": "Only SELECT queries allowed"}
    if "НетТаблицы" in text:
        return 400, {"error": '{ВнешнееСоединение.Модуль(1)}: Ошибка при вызове метода контекста (Выполнить)\n{(3, 2)}: Таблица не найдена "Справочник.НетТаблицы"\n<<?>>Справочник.НетТаблицы'}
    limit = min(body.get("limit") or 100, 1000)
    size = int((re.search(r"СТРОК_(\d+)", text) or [0, 2])[1])
    rows = [[f"Товар {i}", 9007199254740993 if i == 1 else i, 10.5, i % 2 == 0, "", "a|b\nв две строки"] for i in range(1, size + 1)]
    out = {"columns": ["Наименование", "Код", "Цена", "Активен", "Пусто", "Описание"], "rows": rows[:limit], "total": min(size, limit), "truncated": size > limit}
    typed = any(isinstance(v, dict) for v in (body.get("parameters") or {}).values())
    if body.get("include_references"):
        out["references"] = [{"row": 1, "column": 1, "reference": REF}]
    elif typed:
        out["references"] = []
    return 200, out


def eventlog(body: dict) -> tuple[int, Any]:
    names = body.get("event") or []
    for n in names if isinstance(names, list) else [names]:
        if n not in EVENTS:
            return 400, {"error": f"unknown event: {n}. This base lists no event under that name. The name is a technical identifier such as _$Session$_.Start"}
    if body.get("user") and body["user"] != "Администратор":
        return 400, {"error": "unknown infobase user: " + body["user"]}
    for key in ("start_date", "end_date"):
        if body.get(key) and not re.match(r"\d{4}-\d\d-\d\d(T\d\d:\d\d:\d\d)?$", body[key]):
            return 400, {"error": f"{key} is not an ISO 8601 date (e.g. 2026-03-01T00:00:00): {body[key]}"}
    limit = min(body.get("limit") or 50, 500)
    rows = [{"date": f"2026-03-01T10:{i // 60:02d}:{i % 60:02d}", "level": "Ошибка", "event": EVENTS[3], "event_presentation": "Обмен. Ошибка", "user": "Администратор", "computer": "srv",
             "metadata": "Документ.ЗаказПокупателя", "data": f"Заказ {i}", "comment": "первая строка\nвторая | строка", "transaction": ""} for i in range(60)]
    full = lambda d: d if not d or "T" in d else d + "T00:00:00"  # noqa: E731
    return 200, {"events": rows[-limit:], "total": min(limit, len(rows)), "start_date": full(body.get("start_date")) or "2026-02-22T00:00:00", "start_date_defaulted": not body.get("start_date"),
                 "end_date": full(body.get("end_date")) or "", "truncated": len(rows) > limit}


def answer(method: str, path: str, body: Any) -> tuple[int, Any]:
    part = [unquote(p) for p in path.strip("/").split("/")]
    if method == "GET":
        if part == ["metadata"]:
            return 200, tree()
        if part == ["subsystems"]:
            return 200, forest()
        if part == ["version"]:
            return 200, {"version": "0.4.12"}
        if part == ["configuration"]:
            return 200, {"name": m.CONFIG["name"], "version": m.CONFIG["version"], "vendor": m.CONFIG["vendor"], "platform_version": "8.3.27.1859", "mode": "file"}
        if len(part) == 3 and part[0] in ("object", "form", "storage"):
            return {"object": structure, "form": form, "storage": storage}[part[0]](part[1], part[2])
    if method == "POST":
        if not isinstance(body, dict):
            return 400, {"error": "request body must be a JSON object"}
        if part == ["query"]:
            return query(body)
        if part == ["validate-query"]:
            return 200, {"valid": "ОШИБКА" not in body.get("query", ""), "errors": ["{(1, 9)}: Синтаксическая ошибка \"ОШИБКА\"\n<<?>>ОШИБКА"] if "ОШИБКА" in body.get("query", "") else []}
        if part == ["eventlog"]:
            return eventlog(body)
        if part == ["count"]:
            return 200, {**body, "count": 42}
    return 404, None  # страница веб-сервера, не расширения


# ─────────────────────────────── сбои ─────────────────────────────────────────

FAULTS = {
    "e401": "неверный пароль: 401 и страница веб-сервера", "e403": "отказ расширения: 403 и JSON с текстом", "e500": "сбой платформы: 500 и HTML",
    "html": "200 и HTML вместо JSON", "cut": "оборванный JSON", "empty": "200 и пустое тело", "move": "перенаправление на другой хост",
    "slow": "ответ дольше предела ожидания", "null": "200 и null", "warn": "часть коллекций недоступна",
}


class Fake1C:
    def __init__(self) -> None:
        self.log: list[dict] = []
        self.lock = threading.Lock()
        outer = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *a: Any) -> None:
                pass

            def reply(self, code: int, data: bytes, kind: str = "application/json; charset=utf-8", more: dict | None = None) -> None:
                self.send_response(code)
                self.send_header("Content-Type", kind)
                self.send_header("Content-Length", str(len(data)))
                for k, v in (more or {}).items():
                    self.send_header(k, v)
                self.end_headers()
                try:
                    self.wfile.write(data)
                except OSError:
                    pass

            def handle_one(self, method: str) -> None:
                raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                target = self.path
                _, _, rest = target.partition("/")
                mode, _, path = rest.partition("/")
                path = path.partition("?")[0]
                try:
                    body = json.loads(raw) if raw else None
                except ValueError:
                    body = raw.decode("utf-8", "replace")
                with outer.lock:
                    outer.log.append({"mode": mode, "method": method, "target": "/" + rest.partition("/")[2], "path": "/" + unquote(path), "body": body, "auth": self.headers.get("Authorization") or ""})
                dump = lambda v: json.dumps(v, ensure_ascii=False).encode("utf-8")  # noqa: E731
                page = b"<html><body>Internal page</body></html>"
                if mode == "e401":
                    return self.reply(401, page, "text/html")
                if mode == "e403":
                    return self.reply(403, dump({"error": "Нарушение прав доступа!"}))
                if mode == "e500":
                    return self.reply(500, page, "text/html")
                if mode == "html":
                    return self.reply(200, page, "text/html")
                if mode == "cut":
                    return self.reply(200, dump(answer(method, path, body)[1])[:25])
                if mode == "empty":
                    return self.reply(200, b"")
                if mode == "null":
                    return self.reply(200, b"null")
                if mode == "move":
                    return self.reply(302, b"", more={"Location": "http://example.invalid/other"})
                if mode == "slow":
                    time.sleep(2.5)
                code, out = answer(method, path, body)
                if mode == "warn" and code == 200 and path in ("metadata", "subsystems"):
                    out = {**out, "warnings": ["Роли: Нарушение прав доступа"]}
                if out is None:
                    return self.reply(code, page, "text/html")
                return self.reply(code, dump(out))

            def do_GET(self) -> None:  # noqa: N802
                self.handle_one("GET")

            def do_POST(self) -> None:  # noqa: N802
                self.handle_one("POST")

        self.http = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.http.daemon_threads = True
        self.port = self.http.server_address[1]
        self.closed = socket.socket()  # адрес занят, но его никто не слушает: соединение сразу отклоняется
        self.closed.bind(("127.0.0.1", 0))
        threading.Thread(target=self.http.serve_forever, daemon=True).start()

    def url(self, mode: str = "ok") -> str:
        return f"http://127.0.0.1:{self.port}/{mode}"

    @property
    def nowhere(self) -> str:
        """База, которой нет: соединение с ней всегда отклоняется."""
        return f"http://127.0.0.1:{self.closed.getsockname()[1]}/hs/mcp-1c"

    def seen(self, mode: str, since: int = 0) -> list[dict]:
        with self.lock:
            return [r for r in self.log[since:] if r["mode"] == mode]

    def close(self) -> None:
        self.http.shutdown()
        self.http.server_close()
        self.closed.close()
