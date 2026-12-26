"""Живые проверки инструментов: опорные вызовы, параметры, виды объектов, сбои базы, согласованность ответов."""

from __future__ import annotations

import json
import re
import traceback
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any
from urllib.parse import quote

from . import model as m, truth, whole
from .effects import BASE, DOC, EFFECTS, HELP, HELP2, Q, form_name, hits, names, sha, total
from .fake1c import FAULTS, OBJECT_KINDS, REF, UNIVERSE, forest, storage
from .lab import Answer, Lab

BOGUS = "НетТакогоИмени"
LIVE = ["get_metadata_tree", "get_object_structure", "get_form_structure", "get_storage_structure", "execute_query", "validate_query", "get_event_log", "get_configuration_info",
        "count_records", "analyze_subsystems", "environment_passport"]


def run(lab: Lab) -> None:
    for tool in BASE:
        lab.add(f"{tool}.present", "Инструмент есть у сервера", lab.has(tool), tool=tool, area="tool", sev="crit", cause="tool-gone",
                expected=f"{tool} в ответе tools/list", actual="инструмента нет. Если он убран намеренно, уберите его из BASE и строк P(…) в m1c/effects.py")
    for tool in sorted(lab.schema):
        guard(lab, base, tool)
    for tool in sorted(lab.schema):
        if tool in BASE:
            guard(lab, negative, tool)
    for step in (effects, objects, offline, subsystems, portable, forms, queries, details, faults, local_files, help_pages, promises, escapes, language, whole.run):
        guard(lab, step)


def guard(lab: Lab, step: Any, *args: Any, area: str = "tool") -> None:
    """Сбой самой проверки не должен останавливать прогон: он попадает в отчёт. Если в прошлой версии
    его не было, изменилась форма ответа, и выпуск останавливается. area="source" на выпуск не влияет."""
    try:
        step(lab, *args)
    except Exception as exc:  # noqa: BLE001
        where = traceback.extract_tb(exc.__traceback__)[-1]
        lab.add(f"scanner.crash.{where.name}.{where.lineno}", "Сбой проверки сканера", False, area=area, sev="major", cause="scanner-crash", expected="проверка выполняется",
                actual=f"{type(exc).__name__}: {exc} ({Path(where.filename).name}:{where.lineno})")


# ─────────────────────────── опорные вызовы ─────────────────────────────────

def base(lab: Lab, tool: str) -> None:
    if tool not in BASE:
        lab.add(f"{tool}.base", "Инструмент известен сканеру", None, tool=tool, area="tool", cause="no-coverage", expected="строка в BASE (m1c/effects.py)", actual="новый инструмент, проверок для него нет")
        return
    stand, args = BASE[tool]
    a = lab.call(stand, tool, args, keep=True)
    lab.add(f"{tool}.base", "Опорный вызов отвечает", a.ok and len(a.text) > 40, tool=tool, area="tool", sev="crit", cause="answer-error", call=a, expected="содержательный ответ без ошибки")


def same(a: Answer, b: Answer) -> bool:
    return a.kind == b.kind and a.norm() == b.norm()


def english(a: Answer) -> bool:
    """В причине отказа нет русских слов. Имена в кавычках не считаются."""
    r = re.sub(r"[\"`'«].*?[\"`'»]", "", re.sub(r"^-?\d+: ", "", a.reason))
    return bool(r.strip()) and not re.search(r"[а-яё]{3}", r.replace("аргументы разобрать не удалось", ""), re.I)


def negative(lab: Lab, tool: str) -> None:
    stand, args = BASE[tool]
    b = lab.call(stand, tool, args)
    if not b.ok:
        return
    fresh = {"image_grid": {"output_path": "out/neg.png"}, "register_schema": {"manifest_path": "out/neg.json"}}.get(tool, {})
    writes = tool in ("image_grid", "register_schema", "help_add")

    if tool not in ("reload_dump", "get_configuration_info", "environment_passport"):  # у них параметров нет
        a = lab.call(stand, tool, {**args, **fresh, "проба_параметр": 1})
        lab.add(f"{tool}.unknown_param", "О лишнем параметре сказано", "проба_параметр" in a.text, tool=tool, area="param", cause="extra-param-silent", call=a,
                expected="ошибка или предупреждение, где назван проба_параметр", actual="Ответ такой же, как без лишнего параметра:\n" + a.short(500) if same(a, b) else "")
        lab.add(f"{tool}.unknown_param.language", "Отказ из-за лишнего параметра написан по-русски", "проба_параметр" in a.text and not english(a), tool=tool, area="param", cause="error-language", sev="minor", call=a,
                expected="русский текст, где назван проба_параметр")
    required = lab.required(tool)
    if not required and tool != "search_code":  # у search_code обязательность зависит от mode
        a = lab.call(stand, tool, None)
        lab.add(f"{tool}.no_arguments", "Вызов без поля arguments", a.ok, tool=tool, area="param", cause="arguments-missing", call=a, expected="то же, что при пустых аргументах {}: обязательных параметров у инструмента нет")
    for name in required:
        a = lab.call(stand, tool, {k: v for k, v in {**args, **fresh}.items() if k != name})
        lab.add(f"{tool}.{name}.required", f"Без {name} — понятная ошибка", a.refuses(name), tool=tool, param=name, area="param", sev="minor", cause="required-unclear", call=a, expected=f"отказ, где назван параметр {name}")
    if writes:
        return
    for name, spec in lab.params(tool).items():
        kind = spec.get("type")
        e = next((e for e in EFFECTS if (e.tool, e.param) == (tool, name)), None)
        rest = dict(e.rest) if e else dict(args)
        st = e.stand if e else stand
        wrong: Any = {"string": 12345, "integer": "5", "boolean": "true", "array": "x", "object": "x"}.get(kind)
        a = lab.call(st, tool, {**rest, name: wrong})
        lab.add(f"{tool}.{name}.type", f"Неверный тип {name}", a.refuses(name, "string", "строк"), tool=tool, param=name, area="param", sev="minor", cause="wrong-type-silent", call=a, expected=f"ошибка о типе параметра {name} (нужен {kind})")
        if spec.get("enum") or (tool, name) in (("analyze_subsystems", "action"),):
            a = lab.call(st, tool, {**rest, name: BOGUS})
            lab.add(f"{tool}.{name}.enum", f"Неизвестное значение {name}", a.kind in ("refusal", "protocol"), tool=tool, param=name, area="param", cause="bad-enum-silent", call=a,
                    expected="отказ со списком допустимых значений")


# ─────────────────────────── действие параметров ────────────────────────────

def effects(lab: Lab) -> None:
    for e in EFFECTS:
        if not lab.has(e.tool, e.param) or e.test is None:
            continue
        optional = e.param not in lab.required(e.tool)
        b = lab.call(e.stand, e.tool, e.rest, keep=True) if optional or e.tool in ("search_code",) else None
        a = lab.call(e.stand, e.tool, {**e.rest, e.param: e.value}, keep=True)
        try:
            ok = bool(e.test(a, b))
        except Exception as exc:  # noqa: BLE001 — ответ не той формы, что ожидали
            ok = False
            a.text += f"\n[проверка не разобрала ответ: {type(exc).__name__} {exc}]"
        lab.add(f"{e.tool}.{e.param}.effect", f"{e.param} действует", ok, tool=e.tool, param=e.param, area="param", sev=e.sev, cause="param-ignored" if b is not None and same(a, b) else "answer-wrong",
                call=a, expected=e.expect)
    covered = {(e.tool, e.param) for e in EFFECTS}
    for tool in lab.schema:
        for p in lab.params(tool):
            if (tool, p) not in covered:
                lab.add(f"{tool}.{p}.effect", f"{p} действует", None, tool=tool, param=p, area="param", cause="no-coverage", expected="строка P(…) в m1c/effects.py", actual="новый параметр, проверки его действия нет")


# ─────────────────────────── виды объектов ──────────────────────────────────

SUBSCRIBED = {"Document": "DocumentObject", "Catalog": "CatalogObject", "InformationRegister": "InformationRegisterRecordSet"}


def objects(lab: Lab) -> None:
    nameless: list[str] = []

    def one(_: Lab, k: m.Kind) -> None:
        o = next((x for x in m.OBJECTS if x.kind == k.en), None)
        if o is None:
            return
        add = lambda what, tool, ok, a, exp, cause="answer-wrong", sev="major", param=None, actual="": lab.add(  # noqa: E731
            f"kind.{k.en}.{what}", f"{k.ru}: {what}", ok, tool=tool, param=param, sev=sev, cause=cause, call=a, expected=exp, actual=actual, lang=k.ru)
        # сводка из выгрузки
        a = lab.call("dump", "metadata_summary", {"kind": "object", "object_type": k.en, "name": o.name}, keep=True)
        d = a.data if isinstance(a.data, dict) else {}
        nameless.extend(f"{o.ru}: {x}" for x in truth.differs(lambda: truth.silent(d, truth.summary(o))) if x.endswith("synonym") and not x.startswith("columns"))
        want = {"attributes": [x[0] for x in o.attrs], "dimensions": [x[0] for x in o.dims] or re.findall(r"<Dimension [^>]*><Properties><Name>(\w+)", o.kids), "resources": [x[0] for x in o.res],
                "values": [x[0] for x in o.values], "table_parts": [x[0] for x in o.tabs]}
        lists = {**want, "forms": [f for f in o.forms if f], "types": o.types}
        ok = a.ok and not truth.differs(lambda: [key for key, v in lists.items() if (names(d.get(key) or []) if key in want else d.get(key) or []) != v])
        add("сводка", "metadata_summary", ok, a, f"состав {o.ru}: " + ", ".join(f"{key} {v}" for key, v in want.items() if v))
        diff = truth.differs(lambda: truth.gaps(d, truth.summary(o)) + truth.unshown(o, d)) if a.ok else [a.short()]
        add("сводка целиком", "metadata_summary", not diff, a, "каждый раздел совпадает с файлом объекта: имена, типы, значения свойств, порядок и число записей", actual="; ".join(diff[:4]))
        # части, которые сервер не показал: имя обязано быть хотя бы в предупреждении
        hidden = [n for t, n in re.findall(r"<(AccountingFlag|ExtDimensionAccountingFlag|AddressingAttribute|Column|IntegrationServiceChannel) [^>]*><Properties><Name>(\w+)", o.kids)] + re.findall(r"<Recalculation>(\w+)", o.kids)
        if hidden:
            add("особые части", "metadata_summary", all(n in a.text for n in hidden), a, "названы " + ", ".join(hidden), "child-hidden", "minor")
        # пять написаний вида: ответ тот же, что на основное
        bad = []
        for n in (k.folder, k.ru, k.many, k.ru.lower()):
            b = lab.call("dump", "metadata_summary", {"kind": "object", "object_type": n, "name": o.name})
            same = b.data if isinstance(b.data, dict) else {}
            if not b.ok or {**same, "selection": None} != {**d, "selection": None} or truth.gaps(same.get("selection"), b.args):
                bad.append(n)
        add("названия вида", "metadata_summary", not bad, a, "вид принимается по-русски и по-английски, в единственном и множественном числе, и ответ тот же; отклонено или ответ другой: " + (", ".join(bad) or "ничего"), "kind-name", param="object_type")
        # структура из базы
        a = lab.call("live", "get_object_structure", {"object_type": k.en, "object_name": o.name}, keep=True)
        if k.en in OBJECT_KINDS:
            fields = [x[0] for x in o.attrs + o.dims + o.res + o.values]
            add("структура", "get_object_structure", a.ok and all(f"**{x}**" in a.text for x in fields), a, "реквизиты " + ", ".join(fields))
        else:
            add("структура", "get_object_structure", a.refuses("вид", "object_type", "kind", "поддерж"), a, f"отказ, где сказано, что вид {k.en} этим инструментом не читается: объект в базе есть", "kind-not-found", "minor")
        # формы
        if o.forms:
            first = sorted(o.forms)[0] or o.name
            a = lab.call("dump", "get_form_structure", {"object_type": k.en, "object_name": o.name, "form_name": first}, keep=True)
            add("форма", "get_form_structure", a.ok and form_name(a) == first and "## Элементы формы" in a.text, a, f"состав формы {first}")
        # таблицы хранения
        if k.en in OBJECT_KINDS and k.en not in ("Report", "DataProcessor", "DefinedType", "Subsystem"):
            a = lab.call("live", "get_storage_structure", {"object_type": k.en, "object_name": o.name})
            want = stored_by(k.en, o.name)
            add("хранение", "get_storage_structure", a.ok and stored(a) == want, a, "одна таблица, её колонки и индексы: " + ", ".join(w[1] for t in want["колонки"] for w in t))
        # подсистемы
        a = lab.call("dump", "analyze_subsystems", {"action": "containing", "object": f"{k.en}.{o.name}"})
        want_sub = sorted(p for p, c in members() if f"{k.en}.{o.name}" in c)
        total, rows = listed(a.text)
        named = any(f"`{x}`" in a.text.split("\n")[0] for x in (f"{k.en}.{o.name}", o.ru))
        if want_sub:
            ok = a.ok and named and (total, rows) == (len(want_sub), {o.ru: want_sub})
        else:  # вместо списка одна фраза
            ok = a.ok and named and total == 0 and [len(v) for v in rows.values()] == [1] and "\n- " not in a.text and ("Объект найден" in a.text or k.en in ("Language", "Bot", "IntegrationService"))
        add("подсистемы", "analyze_subsystems", ok, a, "подсистемы: " + (", ".join(want_sub) or "нет, и сказано, что объект есть в конфигурации"))
    for k in m.KINDS.values():
        guard(lab, one, k)
    a = lab.call("dump", "metadata_summary", {"kind": "object", "object_type": "Document", "name": "ЗаказПокупателя"}, keep=True)
    lab.add("metadata_summary.parts.synonym", "Синоним назван у каждой части объекта", a.ok and not nameless, tool="metadata_summary", cause="synonym-lost", sev="minor", call=a, expected="синоним у реквизитов, измерений, ресурсов, табличных частей и их реквизитов",
            actual="нет синонима: " + "; ".join(nameless[:6]))


def stored(a: Answer) -> dict[str, Any]:
    """Таблицы хранения из ответа: их число, заголовки и строки списков, колонки."""
    return {"таблиц": re.findall(r"^Таблиц: (\d+)\.", a.text, re.M), "строки": re.findall(r"^(?:#+|-) .*$", a.text, re.M), "колонки": [truth.columns(x, "Поле", "Колонка СУБД", "Метаданные") for x in truth.tables(a.text)]}


def stored_by(kind: str, name: str) -> dict[str, Any]:
    d = storage(kind, name)[1]
    lines = [x for t in d["tables"] for x in (f"## `{t['storage_name']}` ({t['purpose']})", f"- Имя в языке запросов: `{t['table_name']}`", f"- Метаданные: `{t['metadata']}`",
                                              *(f"- `{i['storage_name']}` ({i['name']}): " + ", ".join(f["storage_name"] for f in i["fields"]) for i in t["indexes"]))]
    return {"таблиц": [str(len(d["tables"]))], "строки": [f"# Хранение `{d['full_name']}` в СУБД", *lines], "колонки": [[(f["name"], f["storage_name"], f["metadata"]) for f in t["fields"]] for t in d["tables"]]}


def members(tree=None, path: str = "") -> list[tuple[str, list[str]]]:
    out = []
    for name, _, content, kids in tree if tree is not None else m.SUBSYSTEMS:
        out.append((path + name, content))
        out += members(kids, path + name + ".")
    return out


# Подсистема в ответе analyze_subsystems. Строка без имени или без корня тоже попадает сюда: такой ответ неверный.
SHOWN = re.compile(r"^-(?: (.*?))??(?: \(корень: *(.*?)\))?$", re.M)


def located(name: str, root: str, tree: list[tuple] | None = None) -> str | None:
    """Путь подсистемы, которую назвал ответ, или None, если такой нет. До v1.30.1 включительно вместо пути стоит короткое имя: оно годится, когда под этим корнем такое одно."""
    under = [p for p, _ in members(tree) if p.split(".")[0] == root]
    # Имя могут написать путём, путём с видом впереди и полным именем 1С.
    exact = [p for p in under if name in (p, "Подсистема." + p, full_name(p))]
    short = [p for p in under if p.split(".")[-1] == name]
    return exact[0] if exact else short[0] if len(short) == 1 else None


def listed(text: str) -> tuple[int | None, dict[str, list[str]]]:
    """Весь ответ analyze_subsystems: число из заголовка и подсистемы каждого объекта. Неузнанная строка с эталоном не совпадёт."""
    total, out, key = None, {}, ""
    for line in text.splitlines():
        if not line.strip() or line.startswith("> Диагностика"):
            continue
        if line.startswith("# "):
            count = re.search(r"\((\d+)\)$", line)
            total = int(count[1]) if count else None
        elif line.startswith("## "):
            key = line[3:].replace("Bot.", "Бот.", 1)  # вид не переведён: об этом говорит своя проверка, metadata_summary.content.kinds
            out[key] = [*out[key], "раздел повторяется"] if key in out else []
        else:
            row = SHOWN.fullmatch(line)
            out.setdefault(key, []).append(row and located(row[1] or "", row[2] or "") or (line if line.startswith("- ") else f"не пункт списка: {line}"))
    return total, {k: sorted(v) for k, v in out.items()}


def full_name(path: str) -> str:
    return "Подсистема." + path.replace(".", ".Подсистема.")


# ─────────────────────────── только выгрузка ────────────────────────────────

def offline(lab: Lab) -> None:
    for tool in ("get_metadata_tree", "get_object_structure"):
        a = lab.call("dump", tool, BASE[tool][1])
        if a.kind == "refusal":
            lab.add(f"offline.{tool}", "Без базы инструмент подсказывает metadata_summary", "metadata_summary" in a.text, tool=tool, cause="offline-hint", sev="minor", call=a, expected="отказ называет metadata_summary: он отвечает по выгрузке")
    a = lab.call("dump", "metadata_summary", {"kind": "object", "object_type": "Document", "name": "Заказ клиента"})
    lab.add("metadata_summary.name.synonym", "Имя по синониму", "ЗаказПокупателя" in a.text, tool="metadata_summary", param="name", cause="name-hint", sev="minor", call=a, expected="подсказка: синоним «Заказ клиента» у Document.ЗаказПокупателя")
    if not lab.has("find_event_subscriptions"):
        return
    a = lab.call("dump", "find_event_subscriptions", {"name": "ЗаказПокупателя"})
    lab.add("find_event_subscriptions.direct", "Прямая подписка и подписка через определяемый тип", a.ok and names(a.data["subscriptions"]) == ["ПередЗаписьюЗаказа", "ПриЗаписиВладельца"] and a.data["complete"],
            tool="find_event_subscriptions", cause="answer-wrong", sev="crit", call=a, expected="ПередЗаписьюЗаказа и ПриЗаписиВладельца, complete=true", table="XML подписок")
    a = lab.call("dump", "find_event_subscriptions", {"name": "Договоры"})
    lab.add("find_event_subscriptions.type_set", "Подписка на весь вид", a.ok and names(a.data["subscriptions"]) == ["ПриЗаписиЛюбогоСправочника"], tool="find_event_subscriptions", cause="answer-wrong", sev="crit", call=a,
            expected="ПриЗаписиЛюбогоСправочника", table="XML подписок")
    a = lab.call("ext", "find_event_subscriptions", {"name": "ЗаказПокупателя"})
    lab.add("find_event_subscriptions.extension", "О неучтённом расширении сказано", a.ok and a.data["complete"] is False and "Доработки" in a.text, tool="find_event_subscriptions", cause="answer-wrong", call=a,
            expected="complete=false и предупреждение о расширении Доработки", table="XML подписок")


# ─────────────────────────── подсистемы: выгрузка = база ────────────────────

def subsystems(lab: Lab) -> None:
    calls = [{"action": "orphans"}, {"action": "intersections"}, {"action": "intersections", "cross_branch_only": True}] + [{"action": "containing", "object": o} for o in ("Контрагенты", "Документ.Оплата", "Нет")]
    for args in calls:
        a, b = lab.call("dump", "analyze_subsystems", args, keep=True), lab.call("live", "analyze_subsystems", args, keep=True)
        cut = lambda x: re.sub(r"Объекта с таким именем.*|Объект не найден ни в одной.*", "не найден", x.text)  # noqa: E731
        lab.add("parity.analyze_subsystems." + "_".join(str(v) for v in args.values()), "Выгрузка и база дают один ответ: " + ", ".join(str(v) for v in args.values()), a.ok and cut(a) == cut(b), tool="analyze_subsystems", cause="source-parity",
                call=b, expected="тот же ответ, что по выгрузке:\n" + a.short(600), table="XML подсистем")
    a = lab.call("dump", "analyze_subsystems", {"action": "orphans"})
    total, rows = listed(a.text)
    shown = [x.removeprefix("- ") for x in rows.get("", [])]
    inside = {c for _, content in members() for c in content}
    want = sorted(o.ru for o in m.OBJECTS if o.kind in UNIVERSE and f"{o.kind}.{o.name}" not in inside)
    lab.add("analyze_subsystems.orphans", "Объекты вне подсистем", (total, set(rows), sorted(shown)) == (len(want), {""}, want), tool="analyze_subsystems", cause="answer-wrong", sev="crit", call=a, expected=f"{len(want)}: " + ", ".join(want), table="XML подсистем",
            actual=f"в заголовке {total}, строк {len(shown)}; лишние: " + ", ".join(sorted(set(shown) - set(want))) + "; не хватает: " + ", ".join(sorted(set(want) - set(shown))))
    # ответ целиком, а не только совпадение выгрузки с базой: ошибка у них может быть общей
    places: dict[str, list[str]] = {}
    for path, content in members():
        for c in content:
            places.setdefault(m.ru_name(c), []).append(path)

    def whole(cid: str, title: str, a: Answer, total: int, want: dict[str, list[str]], param: str | None) -> None:
        lab.add(f"analyze_subsystems.{cid}", title, a.ok and listed(a.text) == (total, want), tool="analyze_subsystems", param=param, cause="answer-wrong", sev="crit", call=a, table="XML подсистем",
                expected=f"{total}: " + "; ".join(f"{o} - {', '.join(p)}" for o, p in sorted(want.items())))

    for cross, cid, title in ((False, "intersections", "Объекты в нескольких подсистемах"), (True, "intersections.cross_branch", "Объекты в подсистемах из разных веток")):
        a = lab.call("dump", "analyze_subsystems", {"action": "intersections", **({"cross_branch_only": True} if cross else {})})
        want_in = {o: sorted(p) for o, p in places.items() if len({x.split(".")[0] for x in p} if cross else p) > 1}
        whole(cid, title, a, len(want_in), want_in, "cross_branch_only" if cross else None)
    for name in ("Контрагенты", "Документ.Оплата", "Хозрасчетный"):  # короткое имя, полное имя, одно имя у двух видов
        a = lab.call("dump", "analyze_subsystems", {"action": "containing", "object": name})
        want_in = {o: sorted(p) for o, p in places.items() if name in (o, o.split(".")[1])}
        whole(f"containing.{name}", f"Подсистемы, где есть {name}", a, sum(map(len, want_in.values())), want_in, "object")
    # счётчики справочников: служебные скрыты, об этом должно быть сказано
    a = lab.call("live", "get_metadata_tree", {})
    lab.add("get_metadata_tree.hidden.summary", "О скрытых справочниках сказано и в сводке дерева", "(5)" in "".join(re.findall(r"^- .*Справочники.*$", a.text, re.M)) or bool(re.search(r"исключ|скрыт|присоедин|не показ", a.text, re.I)),
            tool="get_metadata_tree", cause="hidden-silent", call=a, expected="5 справочников либо 4 и пометка, что НоменклатураПрисоединенныеФайлы скрыт", table="1С: metadata")
    a = lab.call("live", "get_metadata_tree", {"filter": "Справочники"})
    shown = re.findall(r"^- (\S+)", a.text, re.M)
    lab.add("get_metadata_tree.hidden", "О скрытых справочниках сказано", len(shown) == 5 or bool(re.search(r"исключ|скрыт|присоедин|не показ", a.text, re.I)), tool="get_metadata_tree", param="filter", cause="hidden-silent", call=a,
            expected="5 справочников либо 4 и пометка, что НоменклатураПрисоединенныеФайлы скрыт", table="1С: metadata")
    for value, why in (("Справочник", "единственное число"), ("Catalogs", "по-английски"), ("справочники", "строчными"), ("Регистры сведений", "как в сводке")):
        a = lab.call("live", "get_metadata_tree", {"filter": value})
        lab.add(f"get_metadata_tree.filter.{value.replace(' ', '_')}", f"filter: {why}", bool(re.search(r"^- \w", a.text, re.M)), tool="get_metadata_tree", param="filter", area="param", cause="kind-name", sev="minor", call=a,
                expected="список объектов: остальные инструменты такое написание принимают")


# ─────────────────────────── имена из ответа годятся для следующего вызова ──

def direct(a: Answer) -> list[str]:
    """Прямой состав подсистемы из ответа любого инструмента."""
    if a.tool == "metadata_summary":
        return sorted((a.data or {}).get("content", []))
    return sorted(re.findall(r"^- (\S+)$", a.text.split("## Состав")[-1].split("\n## ")[0], re.M))


# Чем спросить о подсистеме: (инструмент, как назвать в имени проверки, имя параметра, остальные аргументы)
ASK = [("get_object_structure", "get_object_structure", "object_name", {"object_type": "Subsystem"}), ("metadata_summary", "metadata_summary", "name", {"kind": "subsystem"}),
       ("metadata_summary", "metadata_summary.object", "name", {"kind": "object", "object_type": "Subsystem"})]


def portable(lab: Lab) -> None:
    content = {path: sorted(m.ru_name(c) for c in objects) for path, objects in members()}
    full = {path: full_name(path) for path in content}
    for stand, title in (("dump", "по выгрузке"), ("live", "по базе")):
        shown: dict[str, str | None] = {}
        for o in ("Склады", "Документ.Оплата", "Контрагенты"):
            for name, root in SHOWN.findall(lab.call(stand, "analyze_subsystems", {"action": "containing", "object": o}).text):
                path = located(name, root)
                shown[name] = path if shown.get(name, path) == path else None  # одно имя с разными корнями: верное не прикрывает неверное
        for tool, cid, param, more in ASK:
            if tool == "metadata_summary" and stand == "live":
                continue
            kw = dict(tool=tool, param=param, table="XML подсистем" if stand == "dump" else "1С: object")

            def add(what: str, text: str, names: dict[str, str | None]) -> None:
                """names - {имя: путь подсистемы, которую оно означает; None - такой подсистемы нет}."""
                wrong, last = [], None
                for s, path in names.items():
                    a = lab.call(stand, tool, {**more, param: s})
                    if path is None or not a.ok or direct(a) != content[path]:
                        wrong, last = [*wrong, s + (" (такой подсистемы нет)" if path is None else "")], a
                lab.add(f"names.subsystem.{what}{cid}.{stand}", f"{text} ({title})", bool(names) and not wrong, call=last, expected="состав каждой подсистемы: " + ", ".join(names),
                        actual="отказ, чужой состав или неверное имя: " + ", ".join(wrong) + "\n" + (last.short(400) if last else ""), **{**kw, "cause": "name-not-portable"})

            add("", f"Имена подсистем из analyze_subsystems принимает {cid}", dict(sorted(shown.items())))
            add("full.", f"Полное имя 1С принимает {cid}", {full[p]: p for p in ("Продажи.Розница", "Продажи.Розница.Касса")})
            add("like_kind.", f"Подсистему с именем «Подсистема» по пути и по полному имени находит {cid}", {n: "Закупки.Подсистема.Заявки" for n in ("Закупки.Подсистема.Заявки", full["Закупки.Подсистема.Заявки"])})
            for s, why in (("Закупки.Заявки", "такого пути нет, есть только Закупки.Подсистема.Заявки"), ("Продажи.Касса", "Касса лежит глубже, в Продажи.Розница")):
                a = lab.call(stand, tool, {**more, param: s})
                lab.add(f"names.subsystem.missing.{s}.{cid}.{stand}", f"Неверный путь {s} отклоняет {cid} ({title})", a.kind == "refusal", sev="crit", cause="wrong-subsystem", call=a, expected=f"отказ: {why}", **kw)
    a = lab.call("dump", "get_object_structure", {"object_type": "Subsystem", "object_name": "продажи"})
    lab.add("names.subsystem.case", "Регистр в имени подсистемы", a.ok, tool="get_object_structure", param="object_name", cause="name-case", sev="minor", call=a, expected="подсистема Продажи: для остальных объектов регистр не важен", table="XML подсистем")
    for tool, stand in (("get_object_structure", "live"), ("get_form_structure", "dump"), ("metadata_summary", "dump"), ("find_event_subscriptions", "dump")):
        if not lab.has(tool):
            continue
        args = {"object_type": "Document", "object_name": "Документ.ЗаказПокупателя"} if "object_name" in lab.params(tool) else {"object_type": "Document", "name": "Документ.ЗаказПокупателя"}
        a = lab.call(stand, tool, {**args, **({"kind": "object"} if tool == "metadata_summary" else {})})
        lab.add(f"names.full.{tool}", "Имя вместе с видом: Документ.ЗаказПокупателя", a.ok or bool(re.search(r"без вида|без префикса|только имя|одного объекта", a.text)), tool=tool, param="object_name" if "object_name" in args else "name", area="param",
                cause="name-with-kind", sev="minor", call=a, expected="ответ об объекте либо отказ с подсказкой передать имя без вида: в таком виде имена приходят из analyze_subsystems")
    for what, name in (("вопросительный знак", "ЗаказПокупателя?x=1"), ("решётка", "ЗаказПокупателя#1"), ("процент", "100%"), ("косая черта", "Заказ/Покупателя")):
        for tool in ("get_object_structure", "get_form_structure"):
            a = lab.call("live", tool, {"object_type": "Document", "object_name": name})
            clean = a.kind != "ok" and (a.seen[-1]["path"].endswith("/" + name) if a.seen else bool(re.search(r"object_name(:| must| содержит)", a.text)))
            lab.add(f"{tool}.object_name.url.{what.replace(' ', '_')}", f"Имя со знаком «{what}» не ломает адрес", clean, tool=tool, param="object_name", area="contract", cause="url-escape", sev="minor", call=a,
                    expected="имя закодировано в адресе целиком либо отклонено как недопустимое", table="1С: object" if "object" in tool else "1С: form")


# ─────────────────────────── формы ───────────────────────────────────────────

def forms(lab: Lab) -> None:
    kw = dict(tool="get_form_structure", table="XML форм")
    a = lab.call("dump", "get_form_structure", {**DOC, "form_name": "ФормаДокумента"}, keep=True)
    rows = [r.split(" | ")[0].strip("| ") for r in re.findall(r"^\| (?!Имя|---).*", a.text.split("## Реквизиты формы")[0], re.M)]
    want = ["ГруппаШапка", "Контрагент", "Срочный", "Страницы", "СтраницаТовары", "Товары", "ТоварыНоменклатура", "Заполнить", "Надпись"]
    lab.add("get_form_structure.elements", "Все элементы формы", rows == want, cause="answer-wrong", sev="crit", call=a, expected=", ".join(want), **kw)
    lab.add("get_form_structure.events", "События элементов и формы", all(x in a.text for x in ("КонтрагентПриИзменении", "КонтрагентНачалоВыбора", "ТоварыПриОкончанииРедактирования", "ПриСозданииНаСервере", "ЗаполнитьТовары")), cause="answer-wrong", sev="crit", call=a,
            expected="пять обработчиков", **kw)
    lab.add("get_form_structure.attributes", "Реквизиты формы", "| Подбор | v8:ValueTable | нет | Остаток |" in a.text, cause="answer-wrong", call=a, expected="реквизит Подбор с колонкой Остаток", **kw)
    lab.add("get_form_structure.pipe", "Черта в заголовке не ломает таблицу", "Покупатель \\| клиент" in a.text, cause="markdown", sev="minor", call=a, expected="черта экранирована", **kw)
    lab.add("get_form_structure.button", "У кнопки видна её команда", bool(re.search(r"\| Заполнить \|.*(Form\.Command|Команда|команд)", a.text)), cause="form-details", sev="minor", call=a, expected="строка кнопки Заполнить называет команду Form.Command.Заполнить", **kw)
    a = lab.call("dump", "get_form_structure", {"object_type": "Catalog", "object_name": "Контрагенты"}, keep=True)
    lab.add("get_form_structure.default_form", "Без form_name читается основная форма", form_name(a) == "ФормаЭлемента", param="form_name", cause="default-form", call=a, expected="ФормаЭлемента: она указана в DefaultObjectForm", **kw)
    a = lab.call("cfe", "get_form_structure", {**DOC}, keep=True)
    lab.add("get_form_structure.extension.action", "Команда расширения с двумя обработчиками", "др_ПечатьПеред" in a.text and "др_ПечатьПосле" in a.text, cause="form-two-handlers", call=a, expected="др_ПечатьПеред и др_ПечатьПосле", **kw)
    lab.add("get_form_structure.extension.event", "Событие расширения с двумя обработчиками", "др_ПриОткрытииПеред" in a.text and "др_ПриОткрытииПосле" in a.text, cause="form-two-handlers", call=a, expected="др_ПриОткрытииПеред и др_ПриОткрытииПосле", **kw)
    lab.add("get_form_structure.extension.owner", "Сказано, что форма прочитана из расширения", m.EXT_CONF["name"] in a.text, cause="form-owner", sev="minor", call=a, expected=f"названо расширение {m.EXT_CONF['name']}", **kw)
    want = truth.form(m.FORM_EXT)
    kinds = [(x, kind) for x, kind in [*want["события"], *(y for v in want["команды"].values() for y in v)] if kind]
    lost = [f"{x} {kind}" for x, kind in kinds if not any(x in row and kind in row for row in a.text.split("\n"))]
    lab.add("get_form_structure.extension.call_type", "Видно, какой обработчик расширения выполняется до, а какой после", bool(kinds) and not lost, cause="form-two-handlers", sev="minor", call=a, expected="вид вызова из XML: " + "; ".join(f"{x} {k}" for x, k in kinds), actual="не названы: " + "; ".join(lost), **kw)
    a = lab.call("live", "get_form_structure", {"object_type": "Catalog", "object_name": "Склады"})
    lab.add("get_form_structure.no_forms.live", "У объекта нет форм: причина названа верно", a.kind == "refusal" and "не нашло" not in a.text, cause="form-not-found-text", sev="minor", call=a,
            expected="сказано, что у объекта нет своих форм: 1С ответила «Form not found», а не «Object not found»", tool="get_form_structure", table="1С: form")
    x, y = (lab.call("dump", "get_form_structure", {"object_type": "Catalog", "object_name": n}) for n in ("Склады", BOGUS))
    lab.add("get_form_structure.no_forms.dump", "Объект без форм не выдаётся за отсутствующий", bare(x, "Склады") != bare(y, BOGUS), cause="form-not-found-text", sev="minor", call=x, expected="ответы о справочнике без форм и о несуществующем справочнике различаются", **kw)


def bare(a: Answer, name: str) -> str:
    return a.text.replace(name, "").replace(quote(name), "")


# ─────────────────────────── запросы и журнал ───────────────────────────────

def queries(lab: Lab) -> None:
    kw = dict(tool="execute_query", table="1С: query")
    a = lab.call("live", "execute_query", {"query": Q}, keep=True)
    lab.add("execute_query.cells", "Ячейки таблицы: большие числа, черта, перенос", "| Товар 1 | 9007199254740993 | 10.5 | false |  | a\\|b<br>в две строки |" in a.text, cause="markdown", call=a, expected="число без потери знаков, черта и перенос экранированы", **kw)
    a = lab.call("live", "execute_query", {"query": "// Остатки по складам\n" + Q})
    lab.add("execute_query.comment", "Запрос с комментарием в первой строке", a.ok, param="query", cause="query-comment", sev="minor", call=a, expected="запрос выполнен: язык запросов 1С допускает //", **kw)
    for key, what in (("&Склад", "амперсандом"), ("Имя склада", "пробелом")):
        a = lab.call("live", "execute_query", {"query": Q, "parameters": {key: "Основной"}})
        sent = (a.body or {}).get("parameters", {})
        lab.add(f"execute_query.parameters.name.{'amp' if '&' in key else 'space'}", f"Имя параметра с {what}", a.refuses("параметр", key) or key not in sent, param="parameters", area="contract", cause="query-param-name", call=a,
                expected="амперсанд убран либо отказ с пояснением: 1С не разбирает JSON с таким ключом", actual=f"в 1С ушло {json.dumps(sent, ensure_ascii=False)}", **kw)
    a = lab.call("live", "execute_query", {"query": "ВЫБРАТЬ * ИЗ НетТаблицы"})
    lab.add("execute_query.error", "Ошибка 1С показана вместе с местом", a.kind == "refusal" and "Таблица не найдена" in a.text and "<<?>>" in a.text, cause="answer-wrong", sev="crit", call=a, expected="отказ с текстом 1С", **kw)
    a = lab.call("live", "execute_query", {"query": "ИЗМЕНИТЬ Справочник"})
    lab.add("execute_query.select_only", "Не запрос на чтение отклоняется", a.kind == "refusal" and not a.seen, cause="answer-wrong", sev="crit", call=a, expected="отказ до обращения к 1С", **kw)
    a = lab.call("live", "execute_query", {"query": Q + " СТРОК_1500", "limit": 5000})
    lab.add("execute_query.limit.max", "Предел выше допустимого", a.ok and a.body["limit"] == 1000 and "1000" in a.text, param="limit", cause="answer-wrong", call=a, expected="1000 строк и пометка о максимуме", **kw)
    a = lab.call("live", "get_event_log", {"start_date": "2026-03-05T00:00:00", "end_date": "2026-03-01T00:00:00"})
    lab.add("get_event_log.period.order", "Начало периода позже конца", a.kind != "ok" or "раньше" in a.text, tool="get_event_log", param="start_date", area="param", cause="period-order", sev="minor", call=a,
            expected="ошибка о порядке дат, как у count_records: иначе «Записей не найдено» читается как пустой журнал", table="1С: eventlog")
    a = lab.call("live", "get_object_structure", {"object_type": "Report", "object_name": "АнализПродаж"}, keep=True)
    lab.add("get_object_structure.dcs", "Схема компоновки отчёта", all(x in a.text for x in ("`Основной` / `Продажи`", "ИЗ\n\tДокумент.ЗаказПокупателя", "`НачалоПериода`")), tool="get_object_structure", cause="answer-wrong", sev="crit", call=a, expected="наборы, текст запроса и параметр", table="1С: object")


def details(lab: Lab) -> None:
    a = lab.call("dump", "metadata_summary", {"kind": "object", "object_type": "Document", "name": "ЗаказПокупателя"})
    lab.add("metadata_summary.attributes.synonym", "Синонимы реквизитов есть в сводке", "Покупатель" in a.text, tool="metadata_summary", cause="synonym-lost", sev="minor", call=a, expected="реквизит Контрагент с синонимом «Покупатель»: в выгрузке он записан, get_object_structure его показывает", table="XML объектов")


# ─────────────────────────── сбои базы ──────────────────────────────────────

def faults(lab: Lab) -> None:
    if "slow" in lab.stands:  # каждый вызов ждёт предела, поэтому пускаем их вместе. Паспорт спрашивает 1С дважды и называет причину каждого отказа, ему нужен свободный стенд
        with ThreadPoolExecutor(len(LIVE)) as pool:
            for tool in (x for x in LIVE if x != "environment_passport"):
                pool.submit(lab.call, "slow", tool, BASE[tool][1] if tool != "analyze_subsystems" else {"action": "orphans"}, together=True)
    advice = re.compile(r"Проверьте|Что делать|Укажите|Поднимите|недоступ|--base|check_|retry_|use_final|update_", re.I)
    for mode, title in FAULTS.items():
        if mode not in lab.stands:
            continue
        for tool in LIVE:
            if not lab.has(tool):
                continue
            a = lab.call(mode, tool, BASE[tool][1] if tool != "analyze_subsystems" else {"action": "orphans"}, keep=mode not in ("slow",))
            if mode == "warn":
                if tool not in ("get_metadata_tree", "analyze_subsystems"):
                    continue
                ok, exp = a.ok and "Роли" in a.text and bool(re.search("неполн", a.text)), "ответ с пометкой, что роли прочитать не удалось"
                cause, sev = "fault-silent", "major"
            elif tool == "environment_passport":
                ok, exp = a.ok and '"status": "available"' not in a.text.split('"configuration_status"')[-1].split("}")[0], "паспорт со статусом источника, а не «available»"
                cause, sev = "fault-silent", "major"
            elif mode == "null":
                ok, exp = a.kind == "refusal" or "не оказалось" in a.text or "недоступен" in a.text, "отказ: ответ 1С не содержит данных"
                cause, sev = "fault-empty-answer", "minor"
            elif mode == "e403":
                ok, exp = a.kind == "refusal" and "Нарушение прав доступа" in a.text, "отказ с текстом 1С"
                cause, sev = "fault-silent", "crit"
            else:
                ok, exp = a.kind == "refusal" and bool(advice.search(a.text)), "отказ с советом, что проверить"
                cause, sev = ("fault-no-advice", "minor") if a.kind == "refusal" else ("fault-silent", "crit")
            lab.add(f"fault.{mode}.{tool}", f"{title}: {tool}", ok, tool=tool, area="contract", sev=sev, cause=cause, call=a, expected=exp)
        lab.add(f"fault.{mode}.alive", f"{title}: сервер работает дальше", lab.stands[mode].alive, area="contract", sev="crit", cause="server-down", expected="процесс жив", actual="процесс завершился")


# ─────────────────────────── файлы проекта ──────────────────────────────────

def local_files(lab: Lab) -> None:
    from .project import png
    root = next(lab.args["proj"][i + 1] for i, x in enumerate(lab.args["proj"]) if x == "--project-root")
    from pathlib import Path
    project = Path(root)
    kw = dict(table="Файлы проекта")
    before = (project / "img/a.png").read_bytes()
    a = lab.call("proj", "image_grid", {"input_path": "img/a.png", "output_path": "out/check.png", "spacing": 25})
    out = project / "out/check.png"
    drawn = out.read_bytes() if out.is_file() else b""
    size = [int.from_bytes(drawn[at:at + 4], "big") for at in (16, 20)]    # ширина и высота из заголовка PNG
    lab.add("image_grid.file", "Файл записан, оригинал цел", a.ok and sha(drawn) == a.data["output_sha256"] and size == [a.data["width"], a.data["height"]] and min(size) > 60 and before == (project / "img/a.png").read_bytes() == png(100, 60), tool="image_grid", cause="answer-wrong", sev="crit", call=a,
            expected="out/check.png с тем же хешем и размером, что в ответе", **kw)
    for what, path in (("выход за папку", "../x.png"), ("абсолютный путь", "/tmp/x.png"), ("обратная косая черта", "out\\x.png"), ("существующий файл", "out/check.png"), ("нет папки", "нет/x.png")):
        a = lab.call("proj", "image_grid", {"input_path": "img/a.png", "output_path": path, "spacing": 25}, again=True)
        lab.add(f"image_grid.output_path.{what.replace(' ', '_')}", f"output_path: {what}", a.kind == "refusal", tool="image_grid", param="output_path", area="param", cause="answer-wrong", sev="crit", call=a, expected="отказ, ничего не записано", **kw)
    s = {"xsd_path": "xsd/a.xsd", "version": "1", "manifest_path": "out/check.json"}
    first, second = lab.call("proj", "register_schema", s), lab.call("proj", "register_schema", s, again=True)
    lab.add("register_schema.repeat", "Повтор ничего не меняет", first.ok and second.data["status"] == "unchanged" and first.data["manifest_sha256"] == second.data["manifest_sha256"], tool="register_schema", cause="answer-wrong", call=second, expected="status=unchanged", **kw)
    a = lab.call("proj", "register_schema", {**s, "xsd_path": "xsd/bad.xsd"})
    lab.add("register_schema.not_xsd", "Не схема XSD отклоняется", a.kind == "refusal", tool="register_schema", param="xsd_path", area="param", cause="answer-wrong", call=a, expected="отказ", **kw)
    base = BASE["help_add"]
    html = project / "ext/Продажи/Ext/Help/ru.html"
    lab.add("help_add.content.effect", "content действует: справка записана", html.is_file() and "Справка по отчёту" in html.read_text(encoding="utf-8-sig"), tool="help_add", cause="answer-wrong", sev="crit", call=lab.call(*("proj", "help_add", base[1])), expected="ext/Продажи/Ext/Help/ru.html с текстом справки", **kw)
    whole.help_patch(lab, lab.call(*base[:1], "help_add", base[1]), project)
    files = sorted(p for p in [project / "ext/Продажи.xml", *(project / "ext/Продажи").rglob("*")] if p.is_file())
    tree = sha("".join(f"{p.relative_to(project).as_posix()}\0{sha(p.read_bytes())}\n" for p in sorted(files, key=lambda p: p.relative_to(project).as_posix())))
    a = lab.call("proj", "help_add", {**HELP, "content": "Новый текст", "expected_source_sha256": tree})
    lab.add("help_add.no_overwrite", "Без overwrite готовая справка не трогается", a.refuses("overwrite"), tool="help_add", param="overwrite", area="param", cause="answer-wrong", call=a, expected="отказ, где назван overwrite", **kw)
    a = lab.call("proj", "help_add", {**HELP, "content": "Новый текст", "expected_source_sha256": tree, "overwrite": True})
    lab.add("help_add.overwrite.effect", "overwrite действует", a.ok and "Новый текст" in html.read_text(encoding="utf-8-sig") and "backup" in a.text, tool="help_add", param="overwrite", area="param", cause="answer-wrong", call=a, expected="новый текст и путь к резервной копии", **kw)
    lab.add("help_add.hash_hint", "В схеме сказано, какой хеш нужен", bool(lab.params("help_add")["expected_source_sha256"].get("description")), tool="help_add", param="expected_source_sha256", area="param", cause="help-hash", sev="minor",
            expected="описание параметра с правилом расчёта: оно есть только в docs/local-helpers.md", actual="описания нет", **kw)
    a = lab.call("proj", "help_add", {**HELP2, "mode": "patch_and_check"})
    b = lab.call("proj", "help_add", {**HELP2, "mode": "patch_and_check", "artifact_path": "out/x.erf"})
    lab.add("help_add.artifact_path.effect", "artifact_path действует", a.refuses("artifact_path") and "unavailable" in b.text, tool="help_add", param="artifact_path", area="param", cause="answer-wrong", call=b,
            expected="без него отказ, с ним — справка записана и статус unavailable: Конфигуратор не настроен", **kw)
    lab.add("help_add.heading", "Записанная справка не названа невыполненной", not ('"patched"' in b.text and "не выполнено" in b.text.split("\n")[0]), tool="help_add", param="mode", cause="help-heading", call=b,
            expected="«Справка записана, проверка сборкой не настроена»: файлы изменены", **kw)
    if "read" in lab.stands:
        for tool, args in (("image_grid", {"input_path": "img/a.png", "output_path": "out/ro.png", "spacing": 25}), ("register_schema", {**s, "manifest_path": "out/ro.json"})):
            a = lab.call("read", tool, args)
            lab.add(f"{tool}.read_only", "При --project-read-only запись запрещена", a.kind == "refusal" and not (project / args.get("output_path", args.get("manifest_path"))).exists(), tool=tool, cause="answer-wrong", sev="crit", call=a, expected="отказ, файл не создан", **kw)


# ─────────────────────────── справка и обещания в тексте ────────────────────

def help_pages(lab: Lab) -> None:
    a = lab.call("dump", "bsl_syntax_help", {"query": "Окр"})
    first = next(iter(re.findall(r"^## (.+)", a.text, re.M)), "")
    lab.add("bsl_syntax_help.exact", "Статья с точным именем идёт первой", first.startswith("Окр "), tool="bsl_syntax_help", param="query", cause="answer-wrong", call=a, expected="«Окр / Round» раньше «СокрЛП / TrimAll»", table="Справка в программе")
    for part, names in (("Окр", {"Окр", "СокрЛП", "СокрЛ", "СокрП"}), ("Стр", {"СтрНайти", "СтрДлина", "СтрЗаменить", "СтрРазделить", "СтрСоединить", "СтрНачинаетсяС", "СтрЗаканчиваетсяНа"})):
        a = lab.call("dump", "bsl_syntax_help", {"query": part})
        titles = re.findall(r"^## (\S+) / ", a.text, re.M)
        lost = names - set(titles)
        lab.add(f"bsl_syntax_help.part.{part}", f"По части имени «{part}» находятся все известные статьи, каждая один раз", not lost and len(titles) == len(set(titles)), tool="bsl_syntax_help", param="query", cause="answer-wrong", call=a, expected=", ".join(sorted(names)), actual="нет: " + ", ".join(sorted(lost)) + "; повторены: " + ", ".join(sorted({x for x in titles if titles.count(x) > 1})), table="Справка в программе")
    a = lab.call("dump", "bsl_syntax_help", {"query": BOGUS})
    lab.add("bsl_syntax_help.missing", "Нет статьи: сказано, что подборка неполная", "неполная" in a.text or "не найден" in a.text.lower(), tool="bsl_syntax_help", param="query", cause="answer-wrong", call=a, expected="пояснение", table="Справка в программе")


def promises(lab: Lab) -> None:
    """Числа и имена из описаний и instructions сверяются с делом."""
    text = lab.stands["dump"].info.get("instructions") or ""
    if (f := re.search(r"«Стр» возвращает (\d+)", text)):
        got = len(re.findall(r"^## ", lab.call("dump", "bsl_syntax_help", {"query": "Стр"}).text, re.M))
        lab.add("instructions.help_count", "Число статей в instructions верное", got == int(f.group(1)), tool="bsl_syntax_help", area="source", cause="doc-wrong", sev="minor", expected=f"по запросу «Стр» {f.group(1)} статьи", actual=f"сервер вернул {got}")
    limited = [t for t in lab.schema if any("limit" in p for p in lab.params(t))]
    if (f := re.search(r"Параметр limit есть только у ([^,]+(?:, [\w_]+)* и [\w_]+)", text)):
        told = set(re.findall(r"[a-z]+(?:_[a-z]+)+", f.group(1)))
        lab.add("instructions.limit", "instructions перечисляют все инструменты с пределами", told >= set(limited), area="source", cause="doc-wrong", sev="minor", expected="названы " + ", ".join(sorted(limited)), actual="названы " + ", ".join(sorted(told)) + "; о остальных сказано, что размер ответа ограничить нечем")
    size = sum(len(json.dumps(t, ensure_ascii=False).encode()) for t in lab.schema.values())
    big = sorted(((len(json.dumps(t, ensure_ascii=False).encode()), n) for n, t in lab.schema.items()), reverse=True)[:3]
    lab.add("tools.size", "Описания инструментов занимают разумный объём", size < 60_000, area="source", cause="doc-size", sev="minor", expected="до 60 КБ на весь список: клиент отправляет его модели в каждом запросе",
            actual=f"{size} байт, больше всех " + ", ".join(f"{n} {s}" for s, n in big))
    r = lab.stands["dump"].request("prompts/list", {}).get("result", {})
    for p in r.get("prompts", []):
        args = {a["name"]: "Тест" for a in p.get("arguments") or []}
        got = lab.stands["dump"].request("prompts/get", {"name": p["name"], "arguments": args})
        body = json.dumps(got.get("result", got), ensure_ascii=False)
        lab.add(f"prompts.{p['name']}.answers", f"Подсказка {p['name']} отвечает", "result" in got, area="tool", cause="prompt-dead", expected="result в ответе prompts/get", actual=body[:300])
        used = {t for t in re.findall(r"\b[a-z]+(?:_[a-z]+)+\b", body)}
        ghosts = [t for t in used if re.match(r"(get|find|search|execute|validate|analyze|count)_", t) and t not in lab.schema and t != p["name"]]
        lab.add(f"prompts.{p['name']}.tools", f"Подсказка {p['name']} называет только существующие инструменты", not ghosts and "result" in got, area="source", cause="doc-wrong", expected="имена из tools/list", actual=", ".join(ghosts) or body[:300])
        offline_ok = {t for t in used if t in lab.schema and t in ("get_metadata_tree", "get_object_structure", "execute_query")}
        if offline_ok:
            lab.add(f"prompts.{p['name']}.offline", f"Подсказка {p['name']} годится без базы", "metadata_summary" in body, area="source", cause="prompt-offline", sev="minor", expected="для режима «только выгрузка» назван metadata_summary", actual="шаги вызывают " + ", ".join(sorted(offline_ok)) + ", а они без базы отказывают")


def language(lab: Lab) -> None:
    """Отказы, которые написал сам сервер, должны быть на том же языке, что и остальные ответы."""
    by: dict[str, dict[str, Answer]] = {}
    for a in list(lab.calls.values()):
        if a.kind not in ("refusal", "protocol") or a.seen and a.kind == "refusal" and "1С ответила" in a.text or a.tool not in lab.schema:
            continue
        if isinstance(a.args, dict) and "проба_параметр" in a.args:    # такой отказ мог появиться впервые, у него своя проверка
            continue
        if english(a) and "ответ 1С" not in a.text:
            by.setdefault(a.tool, {})[a.reason.strip()[:160]] = a
    for tool in lab.schema:
        bad = by.get(tool, {})
        lab.add(f"{tool}.error_language", "Отказы написаны по-русски", not bad, tool=tool, cause="error-language", sev="minor", call=next(iter(bad.values()), None), expected="русский текст, как в остальных ответах сервера", actual="\n".join(bad))


def escapes(lab: Lab) -> None:
    a = lab.call("dump", "metadata_summary", {"kind": "configuration"})
    lab.add("metadata_summary.escape", "Знак & в JSON не превращается в \\u0026", "Пример & Ко" in a.text, tool="metadata_summary", cause="json-escape", sev="minor", call=a, expected="\"vendor\": \"Пример & Ко\"", actual=next((x for x in a.text.split("\n") if "vendor" in x), ""), table="Configuration.xml")
