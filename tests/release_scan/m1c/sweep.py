"""Каждый удачный ответ прогона против эталона. Отдельные проверки спрашивают об одном вызове, а здесь чужая,
лишняя, повторная или пропавшая запись видна в любом: и в ответе на другое имя объекта, и в ответе с отбором."""

from __future__ import annotations

import json
import re
import unicodedata
import zlib
from collections import Counter
from functools import lru_cache
from typing import Any

from . import index_checks, model as m, truth, whole
from .checks import full_name, guard, listed, located, members, stored, stored_by
from .fake1c import UNIVERSE, eventlog, form as fake_form, granted, query, structure, tree
from .index_checks import NAMES, lines as file_lines
from .lab import Answer, Lab
from .truth import plain

BASE_STANDS = ("live", "warn")  # здесь отвечает исправная поддельная 1С


@lru_cache
def dumps() -> dict[str, dict[str, str]]:
    """Файлы каждого стенда с выгрузкой: {стенд: {путь: текст}}."""
    return {"dump": truth.FILES, "rnd": index_checks.random_dump(), "odd": index_checks.odd_files(), "cfe": m.extension_files(), "ext": {**truth.FILES, **m.extension_files("extensions/Доработки/")}}


def cid(a: Answer) -> str:
    """Имя вызова: одно и то же от прогона к прогону и у каждого вызова своё."""
    args = a.args if isinstance(a.args, dict) else {"arguments": a.args}
    text = ".".join(v if k in ("object_type", "object_name", "name", "filter") and isinstance(v, str) and v else f"{k}={json.dumps(v, ensure_ascii=False, sort_keys=True)}" for k, v in args.items())
    return f"{a.tool}.every.{a.stand}.{text}" if len(text) <= 80 else f"{a.tool}.every.{a.stand}.{text[:60]}~{zlib.crc32(text.encode()):08x}"


# ─────────────────────────── состав объекта ──────────────────────────────────

def rows(text: str) -> list[str]:
    """Заголовки, пункты списков, вид набора данных и код. Раздел с новым названием не читается: ответ могли дополнить."""
    out: list[str] = []
    code = False
    for x in truth.known("get_object_structure", text).split("\n"):
        if x.startswith("```"):
            code = not code
        if not x.strip() or x.startswith("```"):
            continue
        if code or re.match(r"#+ |\s*- ", x):
            out.append(x.rstrip() if code else x.rstrip().replace("`", ""))
        elif kind := re.match(r"Объединение|Набор данных типа «\w+»", x):
            out.append(kind[0])
    return out


def described(o: dict[str, Any]) -> list[str]:
    """Строки ответа об объекте по данным базы."""
    line = lambda f: f"- **{f['name']}** ({f['synonym']}) — {f['type']}"  # noqa: E731
    part = lambda title, items: [title, *items] if items else []  # noqa: E731
    out = [f"# {o['name']} ({o['synonym']})"]
    for title, key in (("Измерения", "dimensions"), ("Ресурсы", "resources"), ("Стандартные реквизиты", "standardAttributes"), ("Реквизиты", "attributes")):
        out += part(f"## {title}", [line(f) for f in o.get(key) or []])
    out += part("## Табличные части", [x for t in o.get("tabularParts") or [] for x in (
        f"### {t['name']}", *map(line, t["attributes"]), *part("#### Стандартные реквизиты", [line(f) for f in t["standardAttributes"]]))])
    out += part("## Значения", [f"- **{v['name']}** ({v['synonym']})" for v in o.get("values") or []])
    out += part("## Состав типа", [f"- {t}" for t in sorted(o.get("types") or [])])
    if schema := o.get("dcs"):
        out += ["## Схема компоновки данных", *datasets(schema["dataSets"]), "### Параметры", *(f"- {p['name']} ({p['title']})" for p in schema["parameters"])]
    return out


def datasets(sets: list[dict], parent: str = "") -> list[str]:
    out = []
    for s in sets:
        name = parent + s["name"]
        inside = {"union": lambda: ["Объединение", *datasets(s["children"], name + " / ")], "query": lambda: s["query"].split("\n"), "object": lambda: ["Набор данных типа «Объект»"]}  # noqa: B023
        out += [f"### Набор данных {name}", *inside[s["kind"]]()]
    return out


def branch(path: str, live: bool, args: dict[str, Any], tree: list[tuple] = m.SUBSYSTEMS) -> list[str]:
    """Строки ответа о подсистеме: её ветка по порядку имён, ссылки - только со своей страницы."""
    paged = any(k.startswith("subsystem_content_") for k in args)
    start = args.get("subsystem_content_offset") or 0
    window, n = range(start, start + (args.get("subsystem_content_limit") or 50)), 0

    def content(node: tuple) -> list[str]:
        nonlocal n
        names = sorted(map(m.ru_name, node[2]))
        shown = [x for i, x in enumerate(names, n) if not paged or i in window]
        n += len(names)
        return shown

    def show(nodes: list[tuple], at: str, depth: int) -> list[str]:
        out = []
        for x in sorted(nodes, key=lambda x: x[0]):
            here, refs = f"{at}.{x[0]}", content(x)
            out.append(f"{'  ' * depth}- **{x[0]}** ({x[1]}) [{full_name(here) if live else 'Подсистема.' + here}]" + (" [прямые ссылки на других страницах]" if x[2] and not refs else ""))
            out += [f"{'  ' * depth}  - {r}" for r in refs] + show(x[3], here, depth + 1)
        return out
    node, at = ("", "", [], tree), path.split(".")
    for name in at:
        node = next(x for x in node[3] if x[0] == name)
    refs = content(node)
    out = [f"# {node[0]} ({node[1]})"]
    if refs or paged:
        out += ["## Состав", *(f"- {r}" for r in refs or ["Прямые ссылки на других страницах." if node[2] else "Прямых ссылок не прочитано."])]
    kids = show(node[3], path, 0)
    return out + (["## Подсистемы", *kids] if kids else [])


def short(kind: str | None, name: str) -> str:
    """Имя без вида, если вид тот же: «Документ.ЗаказПокупателя» при object_type=Document."""
    head, _, rest = name.partition(".")
    return rest if rest and kind in m.KINDS and plain(head) in map(plain, m.KINDS[kind]) else name


def described_by(a: Answer) -> list[str]:
    kind, name = a.args["object_type"], a.args["object_name"]
    if kind != "Subsystem":
        code, found = structure(kind, short(kind, name))
        return described(found) if code == 200 else [f"отказ: в базе нет объекта «{name}»"]
    return branch(under(name, a.stand), a.stand in BASE_STANDS, a.args, subsystems(a.stand))


def subsystems(stand: str) -> list[tuple]:
    return index_checks.ODD_SUBSYSTEMS if stand == "odd" else m.SUBSYSTEMS


def under(name: str, stand: str) -> str:
    """Путь подсистемы по любому её имени. Регистр в вызове может быть любым: принимает ли его инструмент, решает отдельная проверка."""
    tree = subsystems(stand)
    known = {x.casefold(): x for p, _ in members(tree) for x in (p.split(".")[-1], p, "Подсистема." + p, full_name(p))}
    return next(filter(None, (located(known.get(name.casefold(), name), x[0], tree) for x in tree)))


def subscribed_by(a: Answer) -> dict[str, Any]:
    want = truth.subscriptions(owner(a.args))
    return {**want, "complete": False} if a.stand == "ext" else want    # подписки расширения не читаются, и об этом должно быть сказано


# ─────────────────────────── подсистемы объекта ──────────────────────────────

def places(a: Answer) -> tuple[int | None, dict[str, list[str]]]:
    """Ответ analyze_subsystems целиком. Почему показывать нечего, пишут словами, они не сверяются."""
    total, out = listed(a.text)
    return total, {k: v for k, v in out.items() if v}


def places_by(a: Answer) -> tuple[int, dict[str, list[str]]]:
    paths: dict[str, list[str]] = {}
    for path, content in members():
        for c in content:
            paths.setdefault(c, []).append(path)
    if a.args["action"] == "orphans":
        lone = sorted(f"- {o.ru}" for o in m.OBJECTS if o.kind in UNIVERSE and f"{o.kind}.{o.name}" not in paths)
        return len(lone), {"": lone}
    if a.args["action"] == "containing":
        kind = a.args.get("object_type")
        rows = {c: p for c, p in paths.items() if short(c.split(".")[0], a.args["object"]) == c.split(".", 1)[1] and (kind is None or plain(kind) in map(plain, m.KINDS[c.split(".")[0]]))}
        return sum(map(len, rows.values())), {m.ru_name(c): sorted(p) for c, p in rows.items()}
    rows = {c: p for c, p in paths.items() if len({x.split(".")[0] for x in p} if a.args.get("cross_branch_only") else p) > 1}
    return len(rows), {m.ru_name(c): sorted(p) for c, p in rows.items()}


# ─────────────────────────── сводки и формы из выгрузки ──────────────────────

def is_subsystem(args: dict[str, Any]) -> bool:
    return args["kind"] == "subsystem" or args["kind"] == "object" and args["object_type"] == "Subsystem"


def summed(a: Answer) -> Any:
    if is_subsystem(a.args):    # вид «Bot» не переведён: об этом говорит metadata_summary.content.kinds
        return {**a.data, "content": [x.replace("Bot.", "Бот.") for x in a.data.get("content") or []]}
    return {**a.data, "части": truth.unshown(owner(a.args), a.data)} if a.args["kind"] == "object" else a.data


def summed_by(a: Answer) -> Any:
    if is_subsystem(a.args):
        return truth.subsystem(under(a.args["name"], a.stand).split("."), a.data.get("properties"), a.args, dumps()[a.stand])
    return truth.summary(owner(a.args), a.args) | {"части": []} if a.args["kind"] == "object" else truth.configuration()


def form_of(a: Answer) -> tuple[str, str, list[tuple[str, str]] | None]:
    """Какую форму должен показать вызов: имя, её XML и расширение, из которого она взята."""
    name = a.args.get("form_name")
    if a.stand == "cfe":
        return "др_Форма", m.FORM_EXT, [("др_Форма", m.EXT_CONF["name"])]
    o = owner({"object_type": a.args["object_type"], "name": a.args["object_name"]})
    name = name or truth.main_form(o)
    return name, o.forms.get(name) or o.forms[""], None


def formed(a: Answer) -> Any:
    if a.stand in BASE_STANDS:    # из базы приходят имя и заголовок, элементов, команд и обработчиков у поддельной 1С нет
        return {"форма": whole.form_name(a), "заголовок": re.findall(r"^\*\*Заголовок:\*\* (.*)$", a.text, re.M), "записи": re.findall(r"^\s*- .*$", truth.known(a.tool, a.text), re.M)}
    names = re.findall(r"есть и другие формы: (.*?)\. ", a.text)
    return {**whole.form(a, form_of(a)[1]), "другие формы": sorted(re.findall(r"`(\w+)`", " ".join(names)))}


def form_by(a: Answer) -> Any:
    if a.stand in BASE_STANDS:
        d = granted(fake_form(a.args["object_type"], short(a.args["object_type"], a.args["object_name"])))
        return {"форма": d["name"], "заголовок": [d["title"]], "записи": []}
    name, xml, ext = form_of(a)
    forms = [] if ext else owner({"object_type": a.args["object_type"], "name": a.args["object_name"]}).forms
    told = not a.args.get("form_name") or "другие формы" in a.text    # когда форма названа, остальные можно не перечислять
    return {"форма": name, **whole.expected(xml, ext), "другие формы": sorted({*forms} - {name, ""}) if told else []}


# ─────────────────────────── журнал и запросы ────────────────────────────────

FIELDS = {"Представление события": "event_presentation", "Пользователь": "user", "Компьютер": "computer", "Метаданные": "metadata", "Данные": "data", "Комментарий": "comment"}


def line(text: str, label: str) -> list[str]:
    return re.findall(rf"^{label}: (.*)$", text, re.M)


RECORD = r"\*\*(?![^*\n]*:\*\* )"


def journal(a: Answer) -> dict[str, Any]:
    """Период, число и записи журнала. Продолжение поля на следующей строке относится к нему же. Строка «**Метка:** значение» - пояснение: у записи жирным выделена дата."""
    got = [(*h.strip("*").replace("** | ", " | ", 1).split(" | "), *(re.findall(rf"^- {n}: (.*(?:\n(?!- ).+)*)$", x, re.M) for n in FIELDS)) for h, x in re.findall(rf"^({RECORD}.*)$\n((?:.+\n?)*)", a.text, re.M)]
    return {"заголовков": len(re.findall(f"^{RECORD}", a.text, re.M)), "начало": [(x[:19], "по умолчанию" in x) for x in line(a.text, "Начало периода")], "конец": line(a.text, "Конец периода"), "показано": re.findall(r"последние (\d+) записей", a.text),
            "всего": [x.rstrip(".") for x in line(a.text, "Всего")], "записи": got}


def journal_by(a: Answer) -> dict[str, Any]:
    d = granted(eventlog(a.args or {}))
    return {"заголовков": len(d["events"]), "начало": [(d["start_date"], d["start_date_defaulted"])], "конец": [d["end_date"]] if d["end_date"] else [], "показано": [str(len(d["events"]))] if d["truncated"] else [], "всего": [str(d["total"])],
            "записи": [(r["date"], r["level"], r["event"], *([r[k]] for k in FIELDS.values())) for r in d["events"]]}


def cell(v: Any) -> str:
    return str(v).lower() if isinstance(v, bool) else str(v).replace("\n", "<br>")


def table(a: Answer) -> dict[str, Any]:
    return {"показано": re.findall(r"показано строк: (\d+)", a.text), "таблица": truth.tables(truth.known(a.tool, a.text)), "усечён": "Результат усечён" in a.text, "ссылки": a.data or []}


def table_by(a: Answer) -> dict[str, Any]:
    d = granted(query({**a.args, "query": re.sub(r"\A(\s*//.*\n)+", "", a.args["query"])}))    # комментарий перед запросом на ответ не влияет
    return {"показано": [str(len(d["rows"]))], "таблица": [[tuple(d["columns"]), *(tuple(map(cell, r)) for r in d["rows"])]], "усечён": d["truncated"], "ссылки": d.get("references") or []}


def verdict(a: Answer) -> list[Any]:
    """Верен ли запрос по словам ответа и какие ошибки названы. «Некорректен» и «не корректен» - это не «корректен». Вердикт может стоять после пояснений, но не в пунктах и цитатах."""
    text = truth.known(a.tool, a.text)
    said = [x for x in text.splitlines() if not re.match(r"[#>|]|\s*- ", x)]
    clean = re.compile(r"\bне содерж\w+ (?:\w+ ){0,2}ошиб\w*|(?:^\W*|[.!]\s+)(?:\w+[иы]х )?ошиб(?:ок|ки) (?:в запросе )?(?:нет|не (?:найден|обнаружен|выявлен)[оы])", re.I)
    denied = any("❌" in x or re.search(r"\bне ?корректен|содерж\w+ (?:\w+ ){0,2}ошиб", clean.sub("", x), re.I) for x in said)
    unsure = any(re.search(r"не (?:ответил|удалось|заверш|выполнен)|результат\w* неизвест", x, re.I) for x in said)    # «ошибок нет», потому что проверки не было
    return [any(re.search(r"\bкорректен", x, re.I) or clean.search(x) and not unsure for x in said) and not denied, re.findall(r"^- (.*(?:\n.+)*)$", text, re.M)]


def verdict_by(a: Answer) -> list[Any]:
    bad = "ОШИБКА" in a.args["query"]
    return [not bad, ['{(1, 9)}: Синтаксическая ошибка "ОШИБКА"\n<<?>>ОШИБКА'] if bad else []]


# ─────────────────────────── дерево метаданных ───────────────────────────────

def category(name: str) -> str | None:
    """Категория дерева, которую называют словом name: «Справочник», «Catalogs», «справочники»."""
    ways = {plain(x): k.many for k in m.KINDS.values() for x in k}
    return next((c for c in tree() if ways.get(plain(name), plain(name)) in (c, plain(c))), None)


HIDDEN = [x for v in tree().values() for x in v if x.endswith("ПрисоединенныеФайлы")]


def hidden(a: Answer) -> Any:
    """Состав дерева и число скрытых справочников: его можно не называть, но названное должно быть верным и стоять только там, где эти справочники показаны."""
    return {"состав": categories(a), "скрыто": re.findall(r"^Скрыто справочников присоединённых файлов: (.*?)\.?$", a.text, re.M) or None}


def hidden_by(a: Answer) -> Any:
    name = (a.args or {}).get("filter")
    return {"состав": categories_by(a), "скрыто": truth.Maybe([str(len(HIDDEN))] if not name or category(name) == "Справочники" else [])}


def categories(a: Answer) -> Any:
    text = truth.known(a.tool, a.text)
    items = re.findall(r"^- (.*)$", text, re.M)
    if (a.args or {}).get("filter"):
        return [re.findall(r"^## (.*)$", text, re.M), items, re.findall(r'^Категории "(.*?)"', a.text, re.M)]
    return sorted((re.sub(r"^\*\*(.*?)\*\* .*", lambda x: plain(x[1]), b), *(re.findall(r'\((\d+)\).*filter="(.*)"', b) or [b])) for b in items)


def categories_by(a: Answer) -> Any:
    seen = {k: [n for n in v if not n.endswith("ПрисоединенныеФайлы")] for k, v in tree().items()}
    if name := (a.args or {}).get("filter"):
        key, got, none = category(name), categories(a), [[], [], [name]]
        if not key or name != key and got == none:    # понимает ли инструмент другое написание, решает отдельная проверка
            return none
        return [[*filter(lambda x: plain(x) == plain(key), got[0][:1])] or [key], seen[key], []]
    return sorted((k.lower().replace("ё", "е"), (str(len(v)), k)) for k, v in seen.items() if v)


def no_category(a: Answer) -> bool:
    """Категории с таким именем нет, и отказ называет это имя: то же самое, что ответ «нет такой категории»."""
    name = (a.args or {}).get("filter") if a.tool == "get_metadata_tree" else None
    return bool(name) and name not in tree() and f'"{name}"' in a.text.replace("«", '"').replace("»", '"')


# ─────────────────────────── поиск по коду ───────────────────────────────────

HIT = re.compile(r"^### `([^`\n]+)` \(строка (\d+)(?:, строк с совпадениями в модуле: (\d+))?[^\n]*\nФайл в выгрузке `([^`\n]+)`\n```bsl\n(.*?)\n```$", re.M | re.S)

APPLICATION = {"SessionModule": "МодульСеанса", "ManagedApplicationModule": "МодульУправляемогоПриложения", "OrdinaryApplicationModule": "МодульОбычногоПриложения",
               "ExternalConnectionModule": "МодульВнешнегоСоединения"}


def module_name(path: str) -> str:
    """ОбщийМодуль.Имя.Модуль по пути файла выгрузки."""
    at = path.split("/")
    if at[0] == "extensions":
        return f"ext.{at[1]}.{module_name('/'.join(at[2:]))}"
    if at[0] == "Ext":
        return f"Конфигурация.{APPLICATION[at[-1][:-4]]}.Модуль"
    kind = next(k.ru for k in m.KINDS.values() if k.folder == at[0])
    stem = "МодульФормы" if "Form" in at else NAMES.get(at[-1][:-4], "Модуль")
    if at[2] in ("Forms", "Commands"):
        return ".".join([kind, at[1], "Форма" if at[2] == "Forms" else "Команда", at[3], stem])
    return ".".join([kind, at[1], stem])


def chosen(path: str, args: dict[str, Any]) -> bool:
    """Проходит ли модуль отборы вызова: path, category, module и namespace."""
    name = module_name(path)
    ext = name.startswith("ext.")
    own = path.split("/", 2)[2] if ext else path
    kind = next((k for k in m.KINDS.values() if k.folder == own.split("/")[0]), m.Kind("Configuration", "Configurations", "Конфигурация", "Конфигурации"))
    stem = "Module" if own.startswith("Ext/") else own.rsplit("/", 1)[1][:-4]
    at, category, module, space = (args.get(k) or "" for k in ("path", "category", "module", "namespace"))
    category, module = category.strip(), module.strip()    # у path и namespace программа пробелы по краям не отбрасывает
    asked = category == kind.ru or category.lower() in (kind.en.lower(), kind.folder.lower(), kind.many.lower())    # русское имя вида сравнивается с учётом регистра
    return (not at or path == at or at.endswith("/") and path.startswith(at)) and (not space or space == "ext" and ext) and (not category or asked) \
        and (not module or module.lower() == stem.lower() or module == name.split(".")[-1])


def same(shown: str, row: str) -> bool:
    """Строка фрагмента равна строке файла. Середину длинной строки можно заменить пометкой «[... пропущено … ...]»."""
    parts = re.split(r"\[\.\.\. .*? \.\.\.\]", shown)
    return shown == row or len(parts) > 1 and len(row) > len(shown) and bool(re.fullmatch(".+".join(map(re.escape, parts)), row))


def repeated(q: str, text: list[str]) -> range:
    """Сколько строк модуля smart может назвать: со словом в своём написании, а если таких нет - во втором.
    Строку, где слово стоит только через точку с другим, одни версии программы считают, другие нет."""
    def count(rows: list[str]) -> int:
        return next((n for both in (False, True) if (n := sum(map(bool, map(index_checks.whole(q, both).search, rows))))), 0)

    n = count([re.sub(r"\w+(?:[.':]\w+)+", " ", x) for x in text]), count(text)
    return range(max(1, min(n)), max(n) + 1)


def notes(a: Answer, shown: int, total: int, pages: bool) -> list[str]:
    """Числа под находками: какие позиции показаны, сколько из скольких и с какого offset продолжать."""
    text, at = re.sub(r"^#.*$", "", HIT.sub("", truth.known(a.tool, a.text)), flags=re.M), a.args.get("offset") or 0
    right = {r"Позиции выдачи (\d+)–(\d+) из (\d+)": (at + 1, at + shown, total), r"Показано (\d+) из (\d+)": (shown, total)}
    out = [f"сказано {x}, а верно {want}" for rx, want in right.items() for x in re.findall(rx, text) if tuple(map(int, x)) != want]
    told, following = {int(x) for x in re.findall(r"offset=(\d+)", text)} - {0}, {at + shown} if pages and at + shown < total else set()
    return out + ([f"продолжать с {sorted(told)}, а верно {sorted(following)}"] if told != following and (shown or told != {at}) else [])


def shuffled(found: list[Answer]) -> list[tuple[Answer, str]]:
    """Страницы одного запроса - части одного списка: на одной позиции во всех ответах та же строка, и на другой её нет."""
    seen: dict[Any, Any] = {}
    out = []
    for a in found:
        ask = json.dumps({k: v for k, v in a.args.items() if k not in ("limit", "offset")}, ensure_ascii=False, sort_keys=True)
        for n, row in enumerate(index_checks.places(a.text), 1 + (a.args.get("offset") or 0)):
            if (there := seen.setdefault((ask, n), row)) != row or (other := seen.setdefault((ask, row), n)) != n:
                out.append((a, f"на позиции {n} строка {row}, а в другом ответе " + (f"здесь {there}" if there != row else f"она на позиции {other}")))
    return out


def strange(a: Answer, files: dict[str, str]) -> list[str]:
    """Чем найденное место отличается от файла: имя модуля, номер строки, текст фрагмента. Путь и фрагмент есть у каждой находки."""
    every, read = len(re.findall(r"^### ", truth.known(a.tool, a.text), re.M)), HIT.findall(a.text)
    out = [f"путь и фрагмент есть у {len(read)} находок из {every}"] if len(read) != every else []
    total = int(x[1]) if (x := re.search(r"^## .*совпадениями: (\d+)", a.text)) else 0    # в шапке число до деления на страницы
    due = max(0, min(a.args.get("limit") or 50, total - (a.args.get("offset") or 0)))
    out += [f"в шапке {total}, показано {every} вместо {due}"] if every != due else []
    q, mode = a.args.get("query") or "", a.args.get("mode") or "smart"
    out += notes(a, every, total, mode != "smart")
    fit = None if mode == "smart" else index_checks.suits(q, mode)
    # exact и regex показывают строки, smart - модули: второй строкой того же модуля пропажу другого не закрыть
    out += [f"{path}{f':{n}' * bool(n)}: показано {k} раза" for (path, n), k in Counter((path, n if fit else "") for _, n, _, path, _ in read).items() if k > 1]
    code = {path: file_lines(text) for path, text in files.items() if path.endswith(".bsl") and chosen(path, a.args)}    # где искать при таких отборах
    due = {(path, n) for path, text in code.items() for n, row in enumerate(text, 1) if fit(row)} if fit else set()
    if fit and total != len(due):
        out.append(f"в шапке {total}, в файлах {len(due)}")
    has = {} if fit else {path: k for path, text in code.items() if (k := sum(map(bool, map(index_checks.whole(q).search, text))))}    # модуль и сколько в нём строк со словом
    if not fit and re.fullmatch(r"\w+(\s+\w+)*", q):    # каждый модуль, где слово запроса стоит отдельно, сосчитан и показан
        want = {path for path, text in code.items() for w in q.split() if any(map(index_checks.alone(w).search, text))}
        if not len(want) <= total <= len(has):
            out.append(f"в шапке {total}, а модулей со словом {len(want)}" + f"-{len(has)}" * (len(has) > len(want)))
        out += [f"{path}: модуль не найден" for path in sorted(want - {path for *_, path, _ in read})] if len(read) < (a.args.get("limit") or 50) else []
    for name, n, lines, path, shown_code in read:
        if path not in files:
            out.append(f"{path}: такого файла нет")
            continue
        text = file_lines(files[path])
        row, part, n = text[int(n) - 1] if int(n) <= len(text) else "", shown_code.split("\n"), int(n)
        if path not in code:
            out.append(f"{path}: модуль не проходит отбор")
        elif not ((path, n) in due if fit else index_checks.whole(q).search(row)):
            out.append(f"{path}:{n}: в строке нет искомого")
        elif not fit and int(lines or 1) not in repeated(q, text):
            out.append(f"{path}: строк со словом {has[path]}, а сказано {lines or 1}")
        if not any(len(text[i:i + len(part)]) == len(part) and all(map(same, part, text[i:])) for i in range(max(0, n - len(part)), n)):
            out.append(f"{path}:{n}: фрагмент не совпадает с файлом")
        if name != module_name(path):
            out.append(f"{path}: назван {name}")
    return out


METHOD = re.compile(r"^- `([^`]+)`, `(\w+)`, строки (\d+)–(\d+) \(`([^`]+)`\)\. Найдено (\d+) из (\d+)\.(.*)$", re.M)


BODY = re.compile(r"\b(?:Процедура|Функция|Procedure|Function)\s+(\w+)\s*\((?:[^()]|\([^()]*\))*\)(?:\s*(?:Экспорт|Export)\b)?(.*?)\b(?:КонецПроцедуры|КонецФункции|EndProcedure|EndFunction)\b", re.I | re.S)


@lru_cache(None)
def bodies(text: str) -> list[tuple[str, int, int, str]]:
    """Методы модуля: имя, первая и последняя строка, тело. В теле нет ни заголовка, ни комментариев, ни строк препроцессора."""
    def blank(x: re.Match[str]) -> str:
        return re.sub(r"[^\n]", " ", x[0])

    code = re.sub(r'"(?:[^"]|"")*"|//[^\n]*|^[ \t]*#[^\n]*', lambda x: x[0] if x[0][0] == '"' else blank(x), "\n".join(file_lines(text)), flags=re.M)
    return [(x[1], 1 + code.count("\n", 0, x.start()), 1 + code.count("\n", 0, x.end()), code[x.start(2):x.end(2)]) for x in BODY.finditer(re.sub(r'"(?:[^"]|"")*"', blank, code))]


def fold(text: str) -> str:
    """Регистр и запись й и ё одним или двумя знаками при поиске не важны."""
    return unicodedata.normalize("NFC", text.lower())


def methods_by(terms: list[str], files: dict[str, str]) -> dict[tuple[str, str, int, int], list[str]]:
    """Методы, в теле которых есть хоть одно из слов: (файл, имя, строки) и каких слов там нет."""
    words = {fold(t): t for t in reversed(terms)}
    due = {(path, *where): sorted(t for w, t in words.items() if w not in fold(body)) for path, text in files.items() if path.endswith(".bsl") for *where, body in bodies(text)}
    return {k: lost for k, lost in due.items() if len(lost) < len(words)}


def strange_methods(a: Answer, files: dict[str, str]) -> list[str]:
    """То же для all_of: показаны те методы, в теле которых слова есть, а чего не хватает, названо верно."""
    every, read = re.findall(r"^- .*$", truth.known(a.tool, a.text), re.M), METHOD.findall(a.text)
    said = re.findall(r"^Показано методов: (\d+)", a.text, re.M)
    out = [f"разобрано методов {len(read)}, строк {len(every)}, сказано {said}"] if len(read) != len(every) or said and said != [str(len(read))] else []
    full, part = (int(x[1]) if (x := re.search(rf"^{w} совпадений.*: (\d+)\.", a.text, re.M)) else 0 for w in ("Полных", "Частичных"))
    due = methods_by(a.args["terms"], {path: text for path, text in files.items() if path.endswith(".bsl") and chosen(path, a.args)})
    whole = [k for k, lost in due.items() if not lost]
    best = whole or [*due]    # неполные показывают, только если полных нет
    if (full, part) != (len(whole), 0 if whole else len(due)):
        out.append(f"полных {full}, частичных {part}, а в файлах {len(whole)} и {len(due) - len(whole)}")
    if len(read) != min(a.args.get("limit") or 50, 500, len(best)):
        out.append(f"показано {len(read)}, подходит {len(best)}")
    out += [f"{path}:{start}: показано {k} раза" for (path, start, _), k in Counter((path, start, method) for _, method, start, _, path, *_ in read).items() if k > 1]
    for name, method, start, end, path, n, of, more in read:
        key, lost = (path, method, int(start), int(end)), sorted(re.findall(r"`([^`]+)`", more))
        if key not in best or name != module_name(path):
            out.append(f"{path}:{start}–{end}: {name}.{method} здесь не ждали")
        elif lost != due[key] or int(n) != int(of) - len(lost) or int(of) != len({fold(x) for x in a.args["terms"]}):
            out.append(f"{path}:{start}: найдено {n} из {of}, не хватает {lost}, а нет {due[key]}")
    return out


# ─────────────────────────── хранение и число записей ────────────────────────

def object_of(a: Answer) -> tuple[str, str]:
    """Вид объекта по-английски и имя без вида."""
    kind = next(k for k, names in m.KINDS.items() if plain(a.args["object_type"]) in map(plain, names))
    return kind, short(kind, a.args["object_name"])


def counted_by(a: Answer) -> dict[str, Any]:
    kind, name = object_of(a)
    return {**a.args, "object_type": kind, "object_name": name, "count": 42}    # столько записей у каждого объекта поддельной 1С


# ─────────────────────────── проверки ────────────────────────────────────────

KINDS = {"get_object_structure": (BASE_STANDS + ("dump", "odd"), lambda a: rows(a.text), described_by, "1С: object"), "get_event_log": (BASE_STANDS, journal, journal_by, "1С: eventlog"),
         "execute_query": (BASE_STANDS, table, table_by, "1С: query"), "validate_query": (BASE_STANDS, verdict, verdict_by, "1С: validate-query"),
         "get_metadata_tree": (BASE_STANDS, hidden, hidden_by, "1С: metadata"),
         "metadata_summary": (("dump", "odd", "ext"), summed, summed_by, "XML объектов"), "get_form_structure": (BASE_STANDS + ("dump", "cfe", "ext"), formed, form_by, "XML форм"),
         "analyze_subsystems": (BASE_STANDS + ("dump", "ext"), places, places_by, "XML подсистем"),
         "find_event_subscriptions": (("dump", "ext"), lambda a: a.data, subscribed_by, "XML подписок"),
         "get_storage_structure": (BASE_STANDS, stored, lambda a: stored_by(*object_of(a)), "1С: storage"), "count_records": (BASE_STANDS, lambda a: a.data, counted_by, "1С: count")}


def owner(args: dict[str, Any]) -> m.Obj:
    """Объект вызова: вид бывает на любом языке и в любом регистре, перед именем он может повториться, а без вида имя единственное."""
    kind = args.get("object_type")
    return next(o for o in m.OBJECTS if o.name == short(o.kind, args["name"]) and (kind is None or plain(kind) in map(plain, m.KINDS[o.kind])))


def call_key(stand: str, tool: str, args: Any) -> tuple[str, str, str]:
    return stand, tool, json.dumps(args, ensure_ascii=False, sort_keys=True)


def meant(a: Answer) -> Answer:
    """Тот же ответ без пустых строк и неположительных пределов в аргументах: для программы это то же, что без них, и эталон считается так же."""
    if not isinstance(a.args, dict):
        return a
    args = {k: v for k, v in a.args.items() if v != "" and not (k == "limit" and isinstance(v, int) and v <= 0)}
    return Answer(a.stand, a.tool, args, {"kind": a.kind, "text": a.text, "ms": a.ms}, a.seen)


def read(got: Any, a: Answer) -> Any:
    """Что взято из ответа. None - ничего: данных в нём нет."""
    try:
        return got(a)
    except Exception:  # noqa: BLE001
        return None


def whole_answer(lab: Lab, a: Answer) -> None:
    """Все записи одного ответа."""
    _, got, want, source = KINDS[a.tool]
    call = meant(a)
    try:
        right = want(call)
    except KeyError as exc:
        if a.tool not in lab.schema or exc.args[0] not in lab.params(a.tool):    # ошибся сам эталон: это запишет guard
            raise
        if a.names(exc.args[0]) and read(got, call) == read(got, Answer(a.stand, a.tool, call.args, {"kind": "ok", "text": exc.args[0], "ms": 0}, [])):    # подсказка без данных: годится ли она, решила проверка пустого значения
            return
        diff = [f"ответ вместо отказа: не задан {exc.args[0]}"]
    except Exception as exc:  # noqa: BLE001 - такого объекта нет, и ответить на вызов нечем
        diff = [f"ответ вместо отказа: {type(exc).__name__}: {exc}"]
    else:
        diff = truth.differs(lambda: truth.gaps(got(call), right))
    lab.add(cid(a), "Каждая запись ответа верна", not diff, tool=a.tool, cause="answer-wrong", sev="crit", call=a, table=source, expected="записи совпадают с эталоном: ничего лишнего, повторного, пропущенного и чужого",
            actual="; ".join(diff[:4]))


def run(lab: Lab) -> None:
    right = {call_key(c["stand"], c["call"]["tool"], c["call"]["args"]) for c in lab.checks if c["status"] == "pass" and c.get("stand")}
    for a in list(lab.calls.values()):
        if a.tool not in KINDS or a.stand not in KINDS[a.tool][0]:
            continue
        if not a.ok:    # верный отказ принимает своя проверка, а без неё отказ вместо прежнего ответа - это «перестало отвечать»
            if call_key(a.stand, a.tool, a.args) not in right and not no_category(a):
                lab.refused.append(cid(a))
            continue
        guard(lab, whole_answer, a)    # сбой сверки одного ответа не отменяет остальные
    masked = [a for a in lab.calls.values() if a.ok and re.search(r"\\u00(?:26|3c|3e)", a.text, re.I)]
    lab.add("answers.escape", "Знаки & < > не превращаются в \\u0026 ни в одном ответе", bool(lab.calls) and not masked, tool=masked[0].tool if masked else "metadata_summary", cause="json-escape", sev="minor",
            call=masked[0] if masked else None, expected="знаки записаны как есть", actual="; ".join(sorted({cid(a) for a in masked})[:4]))
    every: dict[tuple[str, str], list[Answer]] = {}
    for a in lab.calls.values():
        if a.tool != "search_code" or a.stand not in dumps() or not isinstance(a.args, dict):
            continue
        mode = a.args.get("mode") or "smart"
        asked = bool(a.args.get("terms" if mode == "all_of" else "query"))    # без слов поиска отказ верен
        if a.ok or asked and call_key(a.stand, a.tool, a.args) not in right:
            every.setdefault((a.stand, mode), []).append(a)
    for stand, mode in sorted({(s, x) for s in ("dump", "rnd") for x in ("smart", "exact", "regex")} | set(every)):
        found = every.get((stand, mode), [])
        bad = [(a, x) for a in found for x in ([f"отказ: {a.short(120)}"] if not a.ok else (strange_methods if mode == "all_of" else strange)(meant(a), dumps()[stand]))]
        bad += shuffled([meant(a) for a in found if a.ok]) if mode in ("exact", "regex") else []
        lab.add(f"search_code.every.{stand}.{mode}", "Имя модуля, номер строки и фрагмент верны во всех ответах поиска", bool(found) and not bad, tool="search_code", param="query", area="index", cause="answer-wrong",
                sev="crit", call=bad[0][0] if bad else found[0] if found else None, table="Индекс кода", expected="имя соответствует файлу, искомое стоит в названной строке, фрагмент дословный", actual="; ".join(x for _, x in bad[:4]))
