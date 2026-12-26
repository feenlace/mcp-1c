"""Разбор исходников Go и обработчиков на языке 1С: связь инструмента с кодом, договор между сервером и расширением, документация."""

from __future__ import annotations

import re
from pathlib import Path
from typing import Any

from .effects import READS
from .lab import SOURCES, Lab

PACKAGES = ["tools", "server", "onec", "dump", "bsl"]
QUIET = {"Error", "Unwrap", "String", "NFC", "SameName", "textResult", "textError", "InvalidParams", "InternalError", "WithToolErrors", "argumentDecodeError", "inlineCode", "escapePipe", "add", "write", "Close", "Read", "Write", "Name"}
EXT = "extension/src/HTTPServices/MCPService/Ext/Module.bsl"
# О чём документация прямо говорит: схему отчёта и состав формы внешняя обработка не отдаёт.
EPF_WITHOUT = {"object": {"dcs", "dcsStatus", "dataSets", "parameters", "children", "kind", "query", "title"}, "form": {"elements", "commands", "handlers", "action", "dataPath", "event", "handler", "type", "warnings"}}
EPF = "epf/source/MCPConnector/Forms/Main/Ext/Form/Module.bsl"


def read(p: Path) -> str:
    return p.read_text(encoding="utf-8-sig", errors="replace") if p.is_file() else ""


class Go:
    """Функции пакетов сервера: имя, файл, строки, тело."""

    def __init__(self, root: Path):
        self.root = root
        self.funcs: list[dict[str, Any]] = []
        self.text: dict[str, str] = {}
        for pkg in PACKAGES:
            for p in sorted((root / pkg).glob("*.go")):
                if p.name.endswith("_test.go"):
                    continue
                rel = p.relative_to(root).as_posix()
                text = self.text[rel] = read(p)
                for m in re.finditer(r"^func (?:\((\w+) \*?(\w+)(?:\[[^\]]*\])?\) )?(\w+)(?:\[[^\]]*\])?\(.*?\{$(.*?)^\}", text, re.S | re.M):
                    line = text.count("\n", 0, m.start()) + 1
                    self.funcs.append({"pkg": pkg, "recv": m.group(2), "name": m.group(3), "file": rel, "line": line, "end": line + m.group(0).count("\n"), "body": m.group(0)})
        self.by: dict[str, list[dict]] = {}
        for f in self.funcs:
            self.by.setdefault(f["name"], []).append(f)

    def one(self, name: str, pkg: str | None = None, method: bool | None = None) -> dict | None:
        found = [f for f in self.by.get(name, []) if (pkg is None or f["pkg"] == pkg) and (method is None or bool(f["recv"]) == method)]
        return found[0] if len(found) == 1 else None

    def callees(self, f: dict) -> list[dict]:
        out = []
        for m in re.finditer(r"(?:\b(\w+)\.)?\b([A-Za-z]\w*)\(", f["body"].split("{", 1)[1]):
            q, n = m.groups()
            if n in QUIET:
                continue
            g = self.one(n, q, False) if q in PACKAGES else self.one(n, f["pkg"], False) if q is None else self.one(n, None, True)
            if g and g is not f and g not in out:
                out.append(g)
        return out

    def chain(self, start: list[dict], depth: int = 3, limit: int = 26) -> list[dict]:
        out, seen, queue = [], set(), [(f, 0) for f in start]
        while queue and len(out) < limit:
            f, d = queue.pop(0)
            k = (f["file"], f["line"])
            if k in seen:
                continue
            seen.add(k)
            out.append({"name": (f["recv"] + "." if f["recv"] else "") + f["name"], "file": f["file"], "line": f["line"], "end": f["end"], "depth": d})
            if d < depth:
                queue += [(g, d + 1) for g in self.callees(f)]
        return out


def tools(go: Go, lab: Lab) -> dict[str, Any]:
    root = go.root
    docs = {p.relative_to(root).as_posix(): read(p) for p in [root / "README.md", *sorted((root / "docs").glob("*.md"))]}
    tests = "\n".join(read(p) for pkg in (*PACKAGES, "cmd/mcp-1c", "prompts") for p in (root / pkg).glob("*_test.go"))
    out: dict[str, Any] = {}
    for f in go.funcs:
        m = re.search(r'\bName:\s*"([a-z][a-z0-9_]+)"', f["body"]) if f["pkg"] == "tools" and "*mcp.Tool" in f["body"].split("\n", 1)[0] else None
        if not m:
            continue
        tool = m.group(1)
        stem = f["name"].removesuffix("Tool")
        handlers = [g for g in go.funcs if g["pkg"] == "tools" and re.fullmatch(rf"New\w*{stem.removeprefix('Find')}\w*Handler\w*|Handle{stem}", g["name"])]
        main = next((g for g in handlers if g["file"] == f["file"]), f)
        chain = go.chain([main, *[h for h in handlers if h is not main]])
        text = go.text[f["file"]]
        params = {}
        for p in lab.params(tool) if tool in lab.schema else re.findall(r'"(\w+)":\s*\{\s*"type"', f["body"]):
            at = text.find(f'"{p}"', text.find(f["body"][:60]))
            tag = next(((rel, t.count("\n", 0, i.start()) + 1, i.group(1)) for rel, t in go.text.items() for i in [re.search(rf'^\s+(\w+)\s+[^\n]*`json:"{p}[",]', t, re.M)] if i and rel.split("/")[0] in ("tools", "onec", "dump")), None)
            use = None
            if tag:
                for c in chain:
                    body = go.text[c["file"]].split("\n")[c["line"] - 1:c["end"]]
                    hit = next((n for n, x in enumerate(body) if re.search(rf"\.{tag[2]}\b", x)), None)
                    if hit is not None:
                        use = f"{c['file']}:{c['line'] + hit}"
                        break
            params[p] = {"declared": f"{f['file']}:{text.count(chr(10), 0, at) + 1 if at >= 0 else f['line']}", "read": bool(tag), "at": use or (f"{tag[0]}:{tag[1]}" if tag else None)}
        out[tool] = {"origin": "", "handler": {"name": main["name"], "file": main["file"], "line": main["line"]}, "chain": chain, "params": params,
                     "tables": {s: {"at": f"{main['file']}:{main['line']}"} for s in READS.get(tool, [])},
                     "tests": tests.count(f'"{tool}"') + tests.count(f["name"] + "(") + sum(tests.count(h["name"] + "(") for h in handlers), "ext_tests": 0, "docs": [d for d, t in docs.items() if tool in t]}
    return out


# ─────────────────────────── обработчики 1С ─────────────────────────────────

def bsl_functions(text: str) -> dict[str, dict[str, Any]]:
    out = {}
    for m in re.finditer(r"^(?:Функция|Процедура)\s+(\w+)\s*\(.*?^Конец(?:Функции|Процедуры)", text, re.S | re.M):
        out[m.group(1)] = {"line": text.count("\n", 0, m.start()) + 1, "body": re.sub(r"//[^\n]*", "", m.group(0))}
    return out


def keys(fn: dict[str, dict], name: str, seen: set[str] | None = None) -> set[str]:
    """Имена полей JSON, которые собирает обработчик и вызванные им функции того же модуля."""
    seen = seen if seen is not None else set()
    if name in seen or name not in fn:
        return set()
    seen.add(name)
    body = fn[name]["body"]
    out = set(re.findall(r'\.Вставить\("([a-zA-Z_]+)"', body))
    for s in re.findall(r'Новый Структура\("([a-zA-Z_, ]+)"', body):
        out |= {x.strip() for x in s.split(",")}
    for n in re.findall(r"\b(\w+)\(", body):
        out |= keys(fn, n, seen)
    return {k for k in out if re.fullmatch(r"[a-z][A-Za-z_]*", k)}


def dates_in_lists(convert: str, module: str, server: str) -> bool:
    """Даты внутри списка доходят до запроса: либо массив разбирает само расширение, либо сервер помечает его, а расширение знает эту пометку."""
    return 'Тип("Массив")' in convert or "date_array" in module and "date_array" in server


def contract(go: Go, lab: Lab) -> None:
    root, add = go.root, lambda cid, title, ok, **kw: lab.add(cid, title, ok, area="source", **kw)
    module = read(root / EXT)
    if not module:
        return
    fn = bsl_functions(module)
    xml = read(root / "extension/src/HTTPServices/MCPService.xml")
    routes = re.findall(r"<Template>([^<]+)</Template>.*?<HTTPMethod>(\w+)</HTTPMethod>.*?<Handler>(\w+)</Handler>", xml, re.S)
    server = "\n".join(t for f, t in go.text.items() if f.split("/")[0] in ("tools", "onec"))
    tags = set(re.findall(r'json:"([A-Za-z_]+)', server)) | {"warnings", "errors"}
    epf = read(root / EPF)
    epf_fn = bsl_functions(epf)
    for template, method, handler in routes:
        name = template.strip("/").split("/")[0]
        source = f"1С: {name}" if f"1С: {name}" in SOURCES else None
        tool = next((t for t, r in READS.items() if source in r), None)
        at = f"{EXT}:{fn[handler]['line']}" if handler in fn else EXT + ":1"
        add(f"contract.{name}.handler", f"/{name}: обработчик есть в модуле", handler in fn, tool=tool, table=source, sev="crit", cause="contract", at=at, expected=f"функция {handler}", actual="в модуле расширения её нет")
        if name != "extensions":
            add(f"contract.{name}.used", f"/{name}: сервер обращается к этому адресу", bool(re.search(rf'"/{name}[/"]', server)), tool=tool, table=source, sev="major", cause="contract", at=at, expected=f"{method} /{name} в коде сервера", actual="адрес не найден")
        sent = keys(fn, handler)
        lost = sorted(k for k in sent if k not in tags and k not in ("name", "data", "error"))
        if name not in ("extensions", "metadata"):
            add(f"contract.{name}.fields", f"/{name}: сервер знает все поля ответа", not lost, tool=tool, table=source, sev="major", cause="contract-fields", at=at, expected="каждому полю JSON соответствует тег в структурах Go", actual="не читаются: " + ", ".join(lost))
        if epf:
            other = next((k for k in epf_fn if k == handler), None)
            diff = sorted((sent ^ keys(epf_fn, other)) - {"body", "status"} - EPF_WITHOUT.get(name, set())) if other else None
            if name not in ("version", "extensions"):
                add(f"contract.{name}.epf", f"/{name}: обработка EPF возвращает те же поля", diff == [], tool=tool, table=source, sev="major", cause="contract-epf", at=f"{EPF}:{epf_fn[other]['line']}" if other else EPF + ":1", expected="тот же набор полей, что в расширении", actual="обработчика нет" if diff is None else "отличаются: " + ", ".join(diff))
    ours, theirs = set(re.findall(r'"/([a-z-]+)[/"]', "\n".join(re.findall(r'(?:Get|Post)\(ctx, "[^"]+"|Sprintf\("/[^"]+"|endpoint := "[^"]+"', server)))), {t.strip("/").split("/")[0] for t, _, _ in routes}
    add("contract.routes", "У каждого запроса сервера есть обработчик в расширении", ours <= theirs, sev="crit", cause="contract", at="extension/src/HTTPServices/MCPService.xml:1", expected=", ".join(sorted(theirs)), actual="нет обработчика: " + ", ".join(sorted(ours - theirs)))
    conv = fn.get("ПреобразоватьЗначениеПараметра", {"body": "", "line": 1})
    add("contract.query.date_array", "Даты внутри массива параметров становятся датами", dates_in_lists(conv["body"], module, server), tool="execute_query", param="parameters", table="1С: query", sev="major", cause="query-date-array", at=f"{EXT}:{conv['line']}",
        expected="ПреобразоватьЗначениеПараметра обходит массив или сервер и модуль знают date_array: описание параметра предлагает передавать списки для В (&Список)", actual="массив возвращается как есть, даты в нём остаются строками, и условие В (&Даты) не находит ничего")
    m = re.search(r"Версия расширения: ([\d.]+)", module)
    want = re.search(r'ExpectedExtensionVersion\s*=\s*"([\d.]+)"', read(root / "internal/config/config.go") + "".join(read(p) for p in (root / "internal/config").glob("*.go")))
    conf = re.search(r"<Version>([\d.]+)</Version>", read(root / "extension/src/Configuration.xml"))
    if m and want:
        got = {"модуль": m.group(1), "сервер": want.group(1), **({"Configuration.xml": conf.group(1)} if conf else {})}
        add("contract.version", "Версия расширения одинакова в модуле, сервере и Configuration.xml", len(set(got.values())) == 1, table="1С: version", sev="major", cause="contract", at=EXT + ":3", expected="одно значение", actual=str(got))


# ─────────────────────────── документация ───────────────────────────────────

def documents(go: Go, lab: Lab, st: dict[str, Any]) -> None:
    root = go.root
    readme = read(root / "README.md")
    main = read(root / "cmd/mcp-1c/main.go")
    for name, t in sorted(st["tools"].items()):
        h = f"{t['handler']['file']}:{t['handler']['line']}"
        for p, i in t["params"].items():
            lab.add(f"{name}.{p}.read", f"Параметр {p} читается в коде", i["read"], tool=name, param=p, area="source", sev="major", cause="param-ignored", at=i["at"] or i["declared"], expected="поле структуры с тегом json", actual="поля с таким тегом нет")
        lab.add(f"{name}.docs", "Инструмент описан в таблице README", f"| `{name}` |" in readme, tool=name, area="source", sev="minor", cause="no-docs", at=h, expected="строка в таблице «Доступные инструменты»", actual="строки нет")
        lab.add(f"{name}.tests", "Инструмент проверяется тестами проекта", t["tests"] > 0, tool=name, area="source", sev="minor", cause="no-tests", at=h, expected="хотя бы одно упоминание в тестах", actual="упоминаний нет")
    listed = set(re.findall(r"^\| `([a-z_]+)` \|", readme, re.M))
    ghosts = sorted(x for x in listed if x not in lab.schema)
    lab.add("readme.tools", "В README нет несуществующих инструментов", not ghosts, area="source", sev="minor", cause="doc-wrong", at="README.md:1", expected="имена из tools/list", actual=", ".join(ghosts))
    flags = set(re.findall(r'flag\.(?:Bool|String|Int)\("([a-z-]+)"', main)) | set(re.findall(r'flag\.Var\(&\w+, "([a-z-]+)"', main))
    # advanced.md описывает другие редакции, их ключей в этой программе нет
    docs = readme + "".join(read(p) for p in (root / "docs").glob("*.md") if p.name != "advanced.md") + read(root / "epf/README.md")
    told = set(re.findall(r"(?<![\w-])--([a-z][a-z-]+)", docs))
    ghosts = sorted(x for x in set(re.findall(r"mcp-1c[^`\n]*? --([a-z][a-z-]+)|^\| `--([a-z-]+)`", docs, re.M)) for x in x if x and x not in flags and x != "help")
    lab.add("readme.flags", "Документация не упоминает несуществующие ключи", not ghosts, area="source", sev="minor", cause="doc-wrong", at="README.md:1", expected="ключи из cmd/mcp-1c/main.go", actual=", ".join("--" + x for x in ghosts))
    missing = sorted(flags - told - {"version", "marketplace"})  # --marketplace — внутренний ключ плагина
    lab.add("readme.flags.missing", "Все ключи программы описаны", not missing, area="source", sev="minor", cause="no-docs", at="cmd/mcp-1c/main.go:1", expected="каждый ключ есть в README или docs", actual=", ".join("--" + x for x in missing))


def run(lab: Lab, root: Path) -> dict[str, Any]:
    go = Go(root)
    st: dict[str, Any] = {"tools": tools(go, lab), "tables": {}}
    for name in sorted(set(lab.schema) - set(st["tools"])):
        lab.add(f"{name}.source", "Инструмент найден в исходниках", None, tool=name, area="source", sev="minor", cause="no-coverage", expected="функция …Tool() в папке tools", actual="объявление не найдено: связей с кодом на карте не будет")
    contract(go, lab)
    documents(go, lab, st)
    return st
