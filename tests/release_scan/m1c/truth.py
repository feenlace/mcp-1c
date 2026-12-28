"""Эталонные ответы целиком. Они посчитаны по файлам выгрузки и данным поддельной 1С отдельным разбором,
поэтому лишняя, повторная, потерянная или подменённая запись видна, даже когда число записей верное."""

from __future__ import annotations

import hashlib
import json
import re
import xml.etree.ElementTree as ET
from collections import Counter
from typing import Any, Callable

from . import model as m

FILES = m.dump_files()
# Раздел сводки, где названы части объекта этого вида. Части других видов есть только в предупреждениях.
PARTS = {"Attribute": "attributes", "Dimension": "dimensions", "Resource": "resources", "TabularSection": "table_parts", "EnumValue": "values", "Form": "forms", "Template": "templates",
         "Command": "commands", "Operation": "operations", "URLTemplate": "url_templates", "Method": "methods", "AccountingFlag": "accounting_flags",
         "ExtDimensionAccountingFlag": "ext_dimension_accounting_flags", "AddressingAttribute": "addressing_attributes", "Column": "columns", "Recalculation": "recalculations"}
EVENT_ROLES = ("Object", "RecordSet", "Manager")  # объекты, чьи события ловит подписка: cfg:CatalogObject.Имя


# ─────────────────────────── разбор XML ──────────────────────────────────────

def tag(e: ET.Element) -> str:
    return e.tag.rsplit("}", 1)[-1]


def node(path: str, files: dict[str, str] = FILES) -> ET.Element:
    """Описание объекта из файла: <MetaDataObject><Catalog>…"""
    return ET.fromstring(files[path].encode())[0]


def part(e: ET.Element) -> tuple[str, dict[str, ET.Element], list[ET.Element]]:
    """Имя, свойства и дочерние узлы объекта, реквизита или метода."""
    inside = {tag(x): x for x in e}
    props = {tag(p): p for p in inside["Properties"]}
    return props["Name"].text or "", props, list(inside.get("ChildObjects", []))


def types(e: ET.Element) -> list[str]:
    return [t.text or "" for t in e if tag(t) in ("Type", "TypeSet")]


class Maybe:
    """Сведение, которое ответ может не называть. Названное сверяется целиком, а его пропажу видит silent()."""

    def __init__(self, value: Any):
        self.value = value


def synonym(props: dict[str, ET.Element]) -> str:
    return next((x.text or "" for x in props["Synonym"].iter() if tag(x) == "content"), "") if "Synonym" in props else ""


def field(e: ET.Element) -> dict[str, Any]:
    name, props, _ = part(e)
    return {"name": name, "types": types(props["Type"]), "synonym": Maybe(synonym(props))}


def source(path: str, files: dict[str, str] = FILES) -> dict[str, str]:
    return {"kind": "dump_xml", "path": path, "sha256": hashlib.sha256(files[path].encode()).hexdigest()}


def page(rows: list, args: dict[str, Any], key: str) -> dict[str, Any]:
    """Страница, которую просит вызов: без параметров - первые 50."""
    start, size = args.get(f"{key}_offset") or 0, args.get(f"{key}_limit") or 50
    return {"status": "ok", "offset": start, "limit": size, "total": len(rows), "items": rows[start:start + size]}


# ─────────────────────────── metadata_summary ────────────────────────────────

def summary(o: m.Obj, args: dict[str, Any] | None = None) -> dict[str, Any]:
    args = args or {"kind": "object", "object_type": o.kind, "name": o.name}
    name, props, kids = part(node(o.path + ".xml"))
    of = lambda t: [k for k in kids if tag(k) == t]  # noqa: E731
    lists = {n: p for n, p in props.items() if len(p) and n not in ("Synonym", "Type")}
    out = {
        "selection": args, "name": name, "sources": [source(o.path + ".xml")],
        "properties": [{"name": "Synonym.ru", "value": o.syn}] + [{"name": n, "value": p.text or ""} for n, p in props.items() if n != "Name" and not len(p)],
        "attributes": [field(k) for k in of("Attribute")], "dimensions": [field(k) for k in of("Dimension")], "resources": [field(k) for k in of("Resource")],
        "table_parts": [{"name": part(k)[0], "synonym": Maybe(synonym(part(k)[1])), "attributes": [field(x) for x in part(k)[2]]} for k in of("TabularSection")],
        "values": [{"name": part(k)[0], "synonym": s} for k, (_, s) in zip(of("EnumValue"), o.values)],
        "forms": [k.text for k in of("Form")], "templates": [k.text for k in of("Template")], "commands": [part(k)[0] for k in of("Command")],
        "types": types(props["Type"]) if o.types else [],
        "type_properties": {n: types(p) for n, p in lists.items() if types(p)},
        "reference_lists": {n: [x.text for x in p] for n, p in lists.items() if not types(p) and not any(len(x) for x in p)},
        "operations": [{"name": n, "procedure": p["ProcedureName"].text} for n, p, _ in map(part, of("Operation"))],
        "url_templates": [{"name": n, "template": p["Template"].text, "methods": [{"name": x, "http_method": y["HTTPMethod"].text, "handler": y["Handler"].text} for x, y, _ in map(part, ks)]}
                          for n, p, ks in map(part, of("URLTemplate"))],
    }
    flags = {PARTS[t]: [field(k) for k in of(t)] for t in ("AccountingFlag", "ExtDimensionAccountingFlag", "AddressingAttribute")}
    for row, k in zip(flags["addressing_attributes"], of("AddressingAttribute")):
        row["addressing_dimension"] = Maybe(next((p.text or "" for n, p in part(k)[1].items() if n == "AddressingDimension"), ""))
    flags["columns"] = [{"name": n, "synonym": Maybe(synonym(p)), "references": [x.text for x in p["References"]]} for n, p, _ in map(part, of("Column"))]
    flags["recalculations"] = [k.text for k in of("Recalculation")]
    out |= {n: Maybe(rows) for n, rows in flags.items()}
    if o.kind == "CommonAttribute":
        out["common_content"] = page([{"metadata": n, "use": u} for n, u in m.COMMON_USE], args, "common_content")
    for rel, key, rows in (("Ext/Predefined.xml", "predefined", predefined), ("Ext/Content.xml", "exchange_content", exchange)):
        if rel in o.extra:
            out["sources"].append(source(f"{o.path}/{rel}"))
            out[key] = page(rows(ET.fromstring(o.extra[rel].encode())), args, key)
    if "Ext/Schedule.xml" in o.extra:    # прежние версии расписание не читают
        out["sources"].append(Maybe(source(f"{o.path}/Ext/Schedule.xml")))
        out["schedule"] = Maybe(schedule(ET.fromstring(o.extra["Ext/Schedule.xml"].encode())[0]))
    out.setdefault("predefined", {"status": "missing"} if o.kind in ("ChartOfAccounts", "ChartOfCalculationTypes") else {})
    return out


def unshown(o: m.Obj, d: dict[str, Any]) -> list[str]:
    """Части объекта, которых нет в разделах сводки, должны быть названы в предупреждениях: каждая один раз и ни одной лишней.
    Имя части после её вида можно не называть, но названное должно быть верным. Остальные предупреждения говорят о свойстве
    со вложенными узлами: такое свойство есть в файле, и ответ его не показал."""
    root = node(o.path + ".xml")
    _, props, kids = part(root)
    inner = [x for k in kids if tag(k) == "Operation" for x in part(k)[2]]
    text = json.dumps(d, ensure_ascii=False)
    # Имя части без своего раздела в самой сводке заменяет предупреждение
    hidden = [(tag(k), n) for k in kids + inner for n in [k.text or part(k)[0]] if not (d.get(PARTS[tag(k)]) if tag(k) in PARTS else f'"{n}"' in text)]
    kinds = Counter(t for t, _ in hidden)
    told = {*(d.get("reference_lists") or {}), *(d.get("type_properties") or {}), *("Type" for _ in d.get("types") or []), *("Content" for _ in d.get("common_content") or {}),
            *(str(p.get("name")).split(".")[0] for p in d.get("properties") or [])}
    closed = Counter(n for n, p in props.items() if len(p) and n not in told)

    def inside(parts: list[ET.Element], shown: dict[str, Any]) -> None:
        seen: Counter[str] = Counter()
        for k in (x for x in parts if len(x)):
            rows = shown.get(PARTS.get(tag(k), "")) or []
            row = rows[seen[tag(k)]] if isinstance(rows, list) and seen[tag(k)] < len(rows) and isinstance(rows[seen[tag(k)]], dict) else {}
            seen[tag(k)] += 1
            closed.update(n for n, p in part(k)[1].items() if len(p) and {"Type": "types"}.get(n, n.lower()) not in row)
            inside(part(k)[2], row)
    inside(kids, d)
    named = [re.fullmatch(r".* child node: (\w+)(?:: (\w+))?", w) or w.split()[-1] for w in d.get("warnings") or []]
    said = Counter((x[1], x[2]) for x in named if isinstance(x, re.Match))
    wrong = [x for x, n in said.items() if x[1] and n > hidden.count(x) or sum(said[y] for y in said if y[0] == x[0]) > kinds[x[0]]]
    wrong += [x for x, n in Counter(x for x in named if isinstance(x, str)).items() if n > closed[x]]
    lost = [x for x in hidden if x not in said and (x[0], None) not in said]
    return [f"предупреждения: лишние {wrong}, не названы {lost}"] if wrong or lost else []


def predefined(e: ET.Element, parent: str = "") -> list[dict]:
    out = []
    for x in e:
        p = {tag(y): y for y in x}
        row = {"name": p["Name"].text, "code": p["Code"].text, "description": p["Description"].text, "is_folder": p["IsFolder"].text == "true", "parent": parent or None,
               "types": types(p["Type"]) if "Type" in p else []}
        out += [row, *predefined(p.get("ChildItems", []), row["name"])]
    return out


def schedule(e: ET.Element) -> dict[str, Any]:
    daily = [x for x in e if tag(x) == "DetailedDailySchedules"]
    rows = lambda x: [{"name": n, "value": v} for n, v in x.items()] + [{"name": tag(y), "value": y.text} for y in x if y not in daily]  # noqa: E731
    return {"status": "ok", "properties": rows(e), "detailed_daily_schedules": [{"properties": rows(x)} for x in daily]}


def exchange(e: ET.Element) -> list[dict]:
    return [{"metadata": x[0].text, "auto_record": x[1].text} for x in e]


def configuration() -> dict[str, Any]:
    counts = Counter(tag(k) for k in part(node("Configuration.xml"))[2])
    return {"selection": {"kind": "configuration"}, "name": m.CONFIG["name"], "version": m.CONFIG["version"], "vendor": m.CONFIG["vendor"], "object_counts": dict(counts),
            "sources": [source("Configuration.xml")]}


def subsystem(path: list[str], got: Any = None, args: dict[str, Any] | None = None, files: dict[str, str] = FILES) -> dict[str, Any]:
    """Свойства подсистемы можно не показывать. Показанные идут в порядке файла, и четыре из них обязательны."""
    file = "Subsystems/" + "/Subsystems/".join(path) + ".xml"
    name, props, kids = part(node(file, files))
    ru = "Подсистема." + ".".join(path)
    rows = [{"name": "Synonym.ru", "value": synonym(props)} if n == "Synonym" else {"name": n, "value": p.text or ""} for n, p in props.items() if n not in ("Name", "Content")]
    named = {x.get("name") for x in got or [] if isinstance(x, dict)} | {"Synonym.ru", "Comment", "IncludeInCommandInterface", "Explanation"}
    content = sorted(m.ru_name(x.text or "") for x in props["Content"])
    out = {"name": name, "properties": Maybe([x for x in rows if x["name"] in named]), "content": content, "children": sorted(f"{ru}.{k.text}" for k in kids), "sources": [source(file, files)]}
    if args and any(k.startswith("subsystem_content_") for k in args):
        p = page(content, args, "subsystem_content")
        out |= {"content": p["items"], **{f"subsystem_content_{k}": p[k] for k in ("offset", "limit", "total")}}
    return out | ({"selection": args} if args else {})


# ─────────────────────────── подписки ─────────────────────────────────────────

def subscriptions(o: m.Obj) -> dict[str, Any]:
    mine = {f"cfg:{o.kind}{r}.{o.name}" for r in EVENT_ROLES}
    whole = {f"cfg:{o.kind}{r}" for r in EVENT_ROLES}
    rows, defined = [], {}
    for s in (x for x in m.OBJECTS if x.kind == "EventSubscription"):
        name, props, _ = part(node(s.path + ".xml"))
        found = []
        for t in types(props["Source"]):
            through = [x for x in m.BY_NAME["DefinedType", t.split(".")[1]].types if x in mine | whole] if t.startswith("cfg:DefinedType.") else []
            if through:
                defined[t] = through
            found += [([t, x], x in whole) for x in through] or [([t], t in whole)] * (t in mine | whole)
        if found:
            handler = props["Handler"].text or ""
            rows.append({"name": name, "event": props["Event"].text, "handler": handler, "common_module": handler.split(".")[1], "procedure": handler.split(".")[2],
                         "source": source(s.path + ".xml"), "matches": [{"kind": "type_set" if w else "direct", "path": p} for p, w in found]})
    out = {"selection": {"name": o.name, "object_type": o.kind}, "sources": [source("Configuration.xml"), source(o.path + ".xml")], "complete": True, "count": len(rows),
           "subscriptions": sorted(rows, key=lambda r: r["name"])}
    return out | ({"defined_type_sources": defined} if defined else {})


# ─────────────────────────── формы ───────────────────────────────────────

ELEMENTS = {"UsualGroup": "ОбычнаяГруппа", "Pages": "Страницы", "Page": "Страница", "Table": "ТаблицаФормы", "InputField": "ПолеВвода", "CheckBoxField": "ПолеФлажка",
            "LabelField": "ПолеНадписи", "Button": "Кнопка", "LabelDecoration": "Надпись"}


def form(xml: str) -> dict[str, Any]:
    """Состав формы по её Form.xml: таблицы и списки ответа в порядке файла."""
    root = {tag(x): x for x in ET.fromstring(xml.encode())}
    title = lambda e: next((c.text or "" for t in e if tag(t) == "Title" for c in t.iter() if tag(c) == "content"), "")  # noqa: E731
    one = lambda e, name: next((x.text or "" for x in e.iter() if tag(x) == name), "")  # noqa: E731
    call = lambda x: x.get("callType", "")  # noqa: E731
    out: dict[str, Any] = {"заголовок": title(root.values()), "элементы": [], "реквизиты": [], "списки": [], "связи": {"Команда": [], "Родитель": []}}
    events, commands = [], {}

    def walk(e: ET.Element, parent: str = "") -> None:
        for x in e:
            if tag(x) not in ELEMENTS:
                continue
            inside = {tag(y): y for y in x}
            row = (x.get("name"), ELEMENTS[tag(x)], title(x), inside["DataPath"].text if "DataPath" in inside else "")
            out["элементы"].append(row[:3] if tag(x) == "Button" else row)  # путь кнопки ждёт отдельная проверка
            out["связи"]["Команда"].append(inside["CommandName"].text if "CommandName" in inside else "")
            out["связи"]["Родитель"].append(parent)
            events.extend((f"**{x.get('name')}** (`{y.get('name')}`) → {y.text}()", call(y)) for y in inside.get("Events", []))
            walk(inside.get("ChildItems", []), x.get("name"))
    walk(root["ChildItems"])
    for x in root.get("Commands", []):
        commands[x.get("name")] = [(f"**{x.get('name')}** → {y.text}", call(y)) for y in x if tag(y) == "Action"]
    for x in root["Attributes"]:
        kinds = next(types(y) for y in x if tag(y) == "Type")
        out["реквизиты"].append((x.get("name"), ", ".join(kinds), "да" if one(x, "MainAttribute") == "true" else "нет", ", ".join(y.get("name") for y in x.iter() if tag(y) == "Column")))
        if "cfg:DynamicList" in kinds:
            out["списки"].append((f"`{x.get('name')}`", "да" if one(x, "ManualQuery") == "true" else "нет", f"`{one(x, 'MainTable')}`"))
    return {**out, "события": events + [(f"**{y.get('name')}** → {y.text}()", call(y)) for y in root.get("Events", [])], "команды": commands}


def main_form(o: m.Obj) -> str:
    """Форма, которую сервер выбирает сам: основная из свойств объекта, иначе единственная."""
    named = re.search(r"<Default(?:Object)?Form>[\w.]+\.(\w+)</", o.props)
    return named[1] if named else next(iter(o.forms)) or o.name


# ─────────────────────────── сравнение ────────────────────────────────────────

def gaps(got: Any, want: Any, at: str = "") -> list[str]:
    """Чем ответ отличается от эталона. Пустой раздел сервер не показывает. Новое поле записи расхождением
    не считается: ответ могли дополнить, и это видно в сравнении версий."""
    if isinstance(want, Maybe):
        return [] if got is None else gaps(got, want.value, at)
    if want in ([], {}, None) and got in ([], {}, None):
        return []
    if isinstance(got, dict) and isinstance(want, dict):
        return [x for k, v in want.items() for x in gaps(got.get(k), v, f"{at}.{k}".strip("."))]
    if isinstance(got, list) and isinstance(want, list) and len(got) <= len(want) and all(isinstance(x, Maybe) for x in want[len(got):]):
        return [x for i, (a, b) in enumerate(zip(got, want)) for x in gaps(a, b, f"{at}[{i}]")]
    return [] if type(got) is type(want) and got == want else [f"{at}: {got!r} вместо {want!r}"]


def differs(compare: Callable[[], list[str]]) -> list[str]:
    """Итог сверки. Ответ не той формы, что ожидали, - тоже отличие: проверка не проходит, а остальные идут дальше."""
    try:
        return compare()
    except Exception as exc:  # noqa: BLE001
        return [f"ответ не разобран: {type(exc).__name__} {exc}"]


def silent(got: Any, want: Any, at: str = "") -> list[str]:
    """Необязательные сведения, которых в ответе нет, хотя в файле они есть."""
    if isinstance(want, Maybe):
        return [at] * bool(want.value) if got is None else silent(got, want.value, at)
    if isinstance(got, dict) and isinstance(want, dict):
        return [x for k, v in want.items() for x in silent(got.get(k), v, f"{at}.{k}".strip("."))]
    if isinstance(got, list) and isinstance(want, list):
        return [x for i, b in enumerate(want) for x in silent(got[i] if i < len(got) else None, b, f"{at}[{i}]")]
    return []


def tables(text: str) -> list[list[tuple[str, ...]]]:
    """Все таблицы ответа без строки разделителя. Черта внутри ячейки экранирована и столбцы не сдвигает."""
    out: list[list[tuple[str, ...]]] = []
    for block in re.findall(r"(?:^\|.*\|[ ]*(?:\n|\Z))+", text, re.M):
        rows = [tuple(c.strip().replace("\\|", "|") for c in re.split(r"(?<!\\)\|", r.strip()[1:-1])) for r in block.splitlines()]
        out.append([r for r in rows if not all(re.fullmatch(r":?-+:?", c) for c in r)])
    return out


# ─────────────────────────── разделы ответа ───────────────────────────────────

def plain(s: str) -> str:
    return re.sub(r"[\s-]", "", s).lower().replace("ё", "е").replace("веб", "web")


SECTIONS = ("Измерения", "Ресурсы", "Стандартные реквизиты", "Реквизиты", "Табличные части", "Значения", "Состав типа", "Состав", "Подсистемы", "Схема компоновки данных")
PATTERNS = ("Документ", "Элемент справочника", "Список", "Обработка или отчёт", "Последовательные шаги")
# По заголовкам от второго уровня до текущего: этот раздел программа показывает и сейчас. Раздел с другим названием - дополнение, записи из него не читаются.
MINE: dict[str, Callable[[list[str]], Any]] = {
    "analyze_subsystems": lambda h: re.fullmatch(r"\w+\.\w+", h[-1]),
    "bsl_syntax_help": lambda h: " / " in h[-1],
    "execute_query": lambda h: h[0].startswith("Результат запроса"),
    "get_form_structure": lambda h: re.match(r"(Элементы|События|Команды|Обработчики|Реквизиты|Динамические списки)\b", h[-1]),
    "get_metadata_tree": lambda h: plain(h[-1]) in {plain(k.many) for k in m.KINDS.values()},
    "get_object_structure": lambda h: h[0] in SECTIONS and (len(h) == 1 or h[0] in ("Табличные части", "Схема компоновки данных")),    # там заголовок глубже - имя табличной части или набора данных
    "get_storage_structure": lambda h: len(h) == 1 and "`" in h[0],
    "search_code": lambda h: re.search(r"совпадени" if len(h) == 1 and "строка" not in h[0] else r"`|\(строка|\w\.\w", h[-1]),
    "validate_query": lambda h: h == ["Результат проверки"],
}


def known(tool: str, text: str) -> str:
    """Ответ без разделов, которых у инструмента раньше не было. У заголовков убрано число в квадратных скобках в конце."""
    out, path, code, skip = [], [], False, 0
    for x in text.split("\n"):
        head = None if code else re.match(r"(#+) (.*?)(?: \[\d+\])?\s*$", x)
        if x.startswith("```"):
            code = not code
        if head:
            level = len(head[1])
            path = [(n, t) for n, t in path if n < level] + [(level, head[2])]
            if not skip or level <= skip:
                skip = 0 if level == 1 or MINE[tool]([t for n, t in path if n > 1]) else level
            x = f"{head[1]} {head[2]}"
        if not skip:
            out.append(x)
    return "\n".join(out)


def columns(table: list[tuple[str, ...]], *names: str) -> list[tuple[str, ...]]:
    """Строки таблицы без заголовка, только названные столбцы: новый столбец расхождением не считается."""
    if lost := [n for n in names if n not in table[0]]:
        return [("нет столбцов", *lost)]
    at = [table[0].index(n) for n in names]
    return [tuple(r[i] for i in at) for r in table[1:]]
