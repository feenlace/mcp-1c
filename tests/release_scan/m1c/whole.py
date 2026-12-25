"""Ответы, которые сверяются с эталоном целиком: каждая строка, ячейка и поле, а не только их число."""

from __future__ import annotations

import re
from collections import Counter
from pathlib import Path
from typing import Any, Callable

from . import model as m, project, truth
from .effects import EXACT, GRID, HELP, ORG, PERIOD, SCHEMA, form_name, sha
from .fake1c import FAULTS
from .lab import Answer, Lab


def bullets(a: Answer) -> list[str]:
    return re.findall(r"^\s*[-*] (.+)$", a.text, re.M)


def values(a: Answer, *labels: str) -> list[str]:
    """Значения строк «Метка: значение» и «- Метка: значение» в порядке появления."""
    return [v for _, v in re.findall(rf"^(?:- )?({'|'.join(map(re.escape, labels))}): ?(.*?)\.?$", a.text, re.M)]


def expected(xml: str, owner: list[tuple[str, str]] | None = None) -> dict[str, Any]:
    want = truth.form(xml)
    return {**want, "расширение": truth.Maybe(owner or []), "связи": [], "повтор раздела": [], "выбрана другая": [], "события": [x for x, _ in want["события"]], "команды": sorted(want["команды"]), "списков": [str(len(want["списки"]))] if want["списки"] else []}


def form(a: Answer, xml: str) -> dict[str, Any]:
    """Ответ о форме в виде эталона. У команды расширения бывает два обработчика, их число ждёт отдельная проверка,
    поэтому здесь команда верна, если показан хотя бы один и ни одного чужого. Вид обработчика (callType), команду
    и родителя элемента можно не называть, но названные должны быть верными."""
    want, lines, tables = truth.form(xml), bullets(a), truth.tables(a.text)
    spelled = lambda rows: {f"{x} (callType: `{kind}`)": x for x, kind in rows if kind} | {x: x for x, _ in rows}  # noqa: E731
    full = {name: spelled(actions) for name, actions in want["команды"].items()}
    lines = [next((known[x] for known in (*full.values(), spelled(want["события"])) if x in known), x) for x in lines]
    shown = {name: [x for x in lines if x in known] for name, known in full.items()}
    return {"форма": form_name(a), "расширение": re.findall(r"^> XML формы `(.*?)` прочитан из расширения `(.*?)`", a.text, re.M) or None, "заголовок": "".join(re.findall(r"^\*\*Заголовок:\*\* (.*)$", a.text, re.M)),
            "элементы": [r[:3] if r[1] == "Кнопка" else r for r in truth.columns(tables[0], "Имя", "Тип", "Заголовок", "Путь к данным")],
            "реквизиты": truth.columns(tables[1], "Имя", "Типы", "Основной", "Колонки"), "списки": [r for t in tables[2:] if "Имя реквизита" in t[0] for r in truth.columns(t, "Имя реквизита", "Произвольный запрос", "Основная таблица")],
            "связи": [(n, r[0], w) for n, rows in want["связи"].items() if n in tables[0][0] for r, w in zip(truth.columns(tables[0], n), rows) if r[0] != w],
            "повтор раздела": [x for x, n in Counter(re.findall(r"^#+ .*$", a.text, re.M)).items() if n > 1], "выбрана другая": [x for x in re.findall(r"выбрана форма `(\w+)`", a.text) if x != form_name(a)],
            "списков": re.findall(r"^Списков: (\d+)", a.text, re.M), "события": [x for x in lines if not any(x in v for v in shown.values())], "команды": sorted(n for n, v in shown.items() if v and len(v) == len(set(v)))}


def run(lab: Lab) -> None:
    def check(cid: str, title: str, a: Answer, got: Callable[[], Any], want: Any, table: str | None = None, param: str | None = None) -> None:
        try:
            diff = truth.gaps(got(), want() if callable(want) else want) if a.ok else [a.short()]
        except Exception as exc:  # noqa: BLE001 - ответ не той формы, что ожидали
            diff = [f"ответ не разобран: {type(exc).__name__} {exc}. {a.short(400)}"]
        lab.add(f"{a.tool}.whole.{cid}", title, not diff, tool=a.tool, param=param, cause="answer-wrong", sev="crit", call=a, table=table,
                expected="ответ совпадает с эталоном целиком: ничего лишнего, повторного и пропущенного", actual="; ".join(diff[:4]))

    # ─── выгрузка
    a = lab.call("dump", "metadata_summary", {"kind": "configuration"}, keep=True)
    check("configuration", "Сводка конфигурации целиком", a, lambda: a.data, truth.configuration(), "Configuration.xml", "kind")
    plain: list[str] = []
    for file in (f for f in truth.FILES if re.fullmatch(r"(Subsystems/\w+/?)+\.xml", f)):
        path = re.findall(r"Subsystems/(\w+)", file)
        name = "Подсистема." * (path == ["Администрирование"]) + ".".join(path)  # короткое имя есть и у вложенной
        a = lab.call("dump", "metadata_summary", {"kind": "subsystem", "name": name})
        check("subsystem." + ".".join(path), f"Сводка подсистемы {'.'.join(path)} целиком", a, lambda: {**a.data, "content": [c.replace("Bot.", "Бот.") for c in a.data["content"]] if "content" in a.data else []},
              lambda: {**truth.subsystem(path, a.data.get("properties")), "selection": {"kind": "subsystem", "name": name}}, "XML подсистем", "name")
        plain += [] if a.ok and isinstance(a.data, dict) and not truth.silent(a.data, truth.subsystem(path)) else [name]
    lab.add("metadata_summary.subsystem.properties", "У подсистемы видны её свойства", not plain, tool="metadata_summary", cause="subsystem-properties", sev="minor", call=a, table="XML подсистем",
            expected="синоним, комментарий, пояснение и включение в командный интерфейс", actual="не названы: " + ", ".join(plain))
    a = lab.call("dump", "metadata_summary", {"kind": "subsystem", "name": "Подсистема.Администрирование"})
    lab.add("metadata_summary.content.kinds", "Виды в составе подсистемы названы по-русски", "Помощник" in a.text and "Bot." not in a.text, tool="metadata_summary", cause="content-kind", sev="minor", call=a, table="XML подсистем",
            expected="«Бот.Помощник» рядом с «Роль.Менеджер»: остальные виды переведены")
    for kind, name in (("Document", "ЗаказПокупателя"), ("Catalog", "Контрагенты"), ("Catalog", "Склады"), ("InformationRegister", "ЦеныНоменклатуры"), ("ChartOfAccounts", "Хозрасчетный")):
        a = lab.call("dump", "find_event_subscriptions", {"name": name, "object_type": kind})
        check(f"{kind}.{name}", f"Подписки объекта {m.KINDS[kind].ru}.{name} целиком", a, lambda: a.data, truth.subscriptions(m.BY_NAME[kind, name]), "XML подписок", "name")
    doc = m.BY_NAME["Document", "ЗаказПокупателя"]
    nested: list[Answer] = []
    for stand, o, forms in [("dump", o, {name or o.name: xml for name, xml in o.forms.items()}) for o in m.OBJECTS if o.forms] + [("cfe", doc, {"др_Форма": m.FORM_EXT})]:
        for name in (None, *forms) if stand in lab.stands else ():
            a = lab.call(stand, "get_form_structure", {"object_type": o.kind, "object_name": o.name, **({"form_name": name} if name else {})}, keep=True)
            shown = name or (truth.main_form(o) if stand == "dump" else "др_Форма")
            check(f"{stand}.{o.kind}.{o.name}.{name or 'основная'}", f"Форма {shown} объекта {o.ru} целиком", a, lambda: form(a, forms[shown]), {"форма": shown, **expected(forms[shown], [(shown, m.EXT_CONF["name"])] if stand == "cfe" else None)}, "XML форм")
            if any(truth.form(forms[shown])["связи"]["Родитель"]):
                nested.append(a)
    flat = [str(a.args) for a in nested if not a.ok or "Родитель" not in truth.tables(a.text)[0][0]]
    lab.add("get_form_structure.parents", "Видно, в какой группе лежит элемент", bool(nested) and not flat, tool="get_form_structure", cause="form-details", sev="minor", call=nested[0] if nested else None, table="XML форм",
            expected="столбец «Родитель» у каждой формы с вложенными элементами", actual="нет столбца: " + "; ".join(flat))
    for cid, args, count in (("exact", EXACT, 3), ("smart", {"query": "РассчитатьСумму"}, 1)):
        a = lab.call("dump", "search_code", args, keep=True)
        found = re.findall(r"^Файл в выгрузке `([^`]+)`\n```bsl\n(.*?)\n```$", a.text, re.M | re.S)
        lines = [int(n) for n in re.findall(r"^### .*?\(строка (\d+)", a.text, re.M)]
        bad = [f"{p}: строки {n} нет в показанном фрагменте" for n, (p, code) in zip(lines, found) if args["query"] not in code or not holds(p, n, code)]
        check(f"fragment.{cid}", "Фрагменты кода взяты из названных мест", a, lambda: {"фрагментов": [len(found), len(lines)], "ошибки": bad, "повторы": len(lines) - len(set(zip([p for p, _ in found], lines)))},
              {"фрагментов": [count, count], "ошибки": [], "повторы": 0}, "Индекс кода", "query")
    a = lab.call("dump", "search_code", {"mode": "all_of", "terms": ["ПризнакОдин", "ПризнакДва", "ПризнакТри"]}, keep=True)
    check("all_of", "Поиск всех слов в методе целиком", a, lambda: [bullets(a), values(a, "Показано методов")],
          [["`ОбщийМодуль.Сложный.Модуль`, `РазныеСтроки`, строки 26–33 (`CommonModules/Сложный/Ext/Module.bsl`). Найдено 3 из 3."], ["1"]], "Индекс кода", "terms")
    # сервер повторяет условия вызова: по ним видно, на что он ответил
    pages = [a for a in lab.calls.values() if a.tool == "metadata_summary" and a.ok and isinstance(a.args, dict) and any(k.endswith(("_offset", "_limit")) for k in a.args)]
    wrong = [f"{a.args}: {(a.data or {}).get('selection')}" for a in pages if truth.gaps((a.data or {}).get("selection"), a.args)]
    lab.add("metadata_summary.whole.selection", "Сводка повторяет условия вызова", bool(pages) and not wrong, tool="metadata_summary", cause="answer-wrong", call=pages[0] if pages else None, expected="selection равен параметрам вызова",
            actual="; ".join(wrong[:3]))
    a = lab.call("ext", "find_event_subscriptions", {"name": "ЗаказПокупателя"}, keep=True) if "ext" in lab.stands else None
    if a:
        check("extension", "Предупреждение о неучтённом расширении", a, lambda: [a.data["complete"], a.data["count"], [(w["name"], w["code"]) for w in a.data["warnings"]], all(w["name"] in w["message"] for w in a.data["warnings"])],
              [False, 2, [(m.EXT_CONF["name"], "extension_not_included")], True], "XML подписок")
    a = lab.call("dump", "reload_dump", {}, keep=True)
    check("count", "Число модулей в индексе", a, lambda: values(a, "Модулей в индексе"), [str(sum(f.endswith(".bsl") for f in truth.FILES))], "Индекс кода")

    # ─── база
    conf = {"configuration_name": m.CONFIG["name"], "configuration_version": m.CONFIG["version"], "vendor": m.CONFIG["vendor"]}
    status = lambda src, st="available", **more: {"source": src, "status": st, **more}  # noqa: E731
    for stand, want in (("dump", {"transport": "offline", **conf, "configuration_status": status("dump_xml"), "version_status": status("offline", "unavailable", action_code="check_declared_source_or_connection")}),
                        *((s, {"transport": "http", **conf, "platform_version": "8.3.27.1859", "database_mode": "file", "extension_version": "0.4.12", "configuration_status": status("live_configuration"),
                                  "version_status": status("live_extension")}) for s in ("live", "warn") if s in lab.stands)):
        a = lab.call(stand, "environment_passport", {}, keep=True)
        check(stand, "Паспорт среды целиком", a, lambda: a.data, {"edition": "Community", **want}, "1С: configuration")
    denied, lost = ({"status": s, "action_code": code} for s, code in (("denied", "check_current_read_rights"), ("unavailable", "check_declared_source_or_connection")))
    late = {"status": "timeout", "action_code": "retry_with_connection_available"}
    for stand, want in (("e401", denied), ("e403", denied), *((s, lost) for s in ("e500", "html", "empty", "move", "null", "cut")), ("slow", late)):
        if stand in lab.stands:
            a = lab.call(stand, "environment_passport", {}, keep=stand != "slow")
            extension = {"version_status": {"source": "live_extension", **want}} if stand != "cut" else {"extension_version": "0.4.12", "version_status": status("live_extension")}
            check(stand, f"Паспорт среды целиком: {FAULTS[stand]}", a, lambda: a.data,
                  {"edition": "Community", "transport": "http", "configuration_status": {"source": "live_configuration", **want}, **extension}, "1С: configuration")
    a = lab.call("live", "get_configuration_info", {}, keep=True)
    want = [("Параметр", "Значение"), ("Конфигурация", m.CONFIG["name"]), ("Версия", m.CONFIG["version"]), ("Поставщик", m.CONFIG["vendor"]), ("Платформа", "8.3.27.1859"), ("Режим работы", "Файловый")]
    check("table", "Сведения о конфигурации целиком", a, lambda: [r for r in truth.tables(a.text)[0] if r[0] in dict(want)], want, "1С: configuration")
    # журнал, запросы и дерево метаданных сверяет sweep.py, во всех ответах сразу
    args = {"object_type": "Document", "object_name": "ЗаказПокупателя", "period": PERIOD, "organization": ORG}
    a = lab.call("live", "count_records", args)
    check("echo", "Ответ повторяет условия подсчёта", a, lambda: a.data, {**args, "count": 42}, "1С: count")
    # ─── файлы проекта
    a = lab.call("proj", "image_grid", GRID, keep=True)
    check("fields", "Описание сетки целиком", a, lambda: {k: v for k, v in a.data.items() if k != "output_sha256"},
          {**GRID, "input_sha256": sha(project.png(100, 60)), "input_width": 100, "input_height": 60, "width": 148, "height": 84, "columns": 5, "rows": 3, "origin_x": 24, "origin_y": 12, "input_format": "png",
           "orientation": "stored_pixels_no_exif_rotation"}, "Файлы проекта")
    a = lab.call("proj", "register_schema", SCHEMA, keep=True)
    root = Path(lab.args["proj"][lab.args["proj"].index("--project-root") + 1])
    check("fields", "Запись о схеме целиком", a, lambda: a.data, lambda: {"schema": {"xsd_path": SCHEMA["xsd_path"], "version": "1", "sha256": sha(project.XSD), "size": len(project.XSD.encode())}, "manifest_path": SCHEMA["manifest_path"],
                                                       "manifest_sha256": sha((root / SCHEMA["manifest_path"]).read_bytes()), "status": "registered"}, "Файлы проекта")


def help_patch(lab: Lab, a: Answer, root: Path) -> None:
    """Ответ help_add против файлов на диске. Вызывается до замены справки: потом хеши будут другими."""
    info = lambda f: {"path": f, "sha256": sha((root / f).read_bytes())}  # noqa: E731
    name = Path(HELP["manifest_path"]).stem
    files = [HELP["manifest_path"], f"ext/{name}/Ext/Help.xml", f"ext/{name}/Ext/Help/ru.html"]
    try:
        want = {"patch": {"status": "patched", "source": {"manifest_path": files[0], "kind": "ExternalReport", "name": name, "format_version": "2.20",
                                                          "files": [{**info(f), "size": (root / f).stat().st_size} for f in files],
                                                          "source_tree_sha256": sha("".join(f"{f}\0{info(f)['sha256']}\n" for f in files))}, "changes": [info(f) for f in files[1:]]},
                "check": {"native_check_status": "NOT_RUN", "ui_open_status": "NOT_RUN", "stage": "source_patch", "reason_code": "source_only"}}
        diff = truth.gaps(a.data, want) if a.ok else [a.short()]
    except OSError as exc:
        diff = [f"файл справки не записан: {exc}"]
    lab.add("help_add.whole.patch", "Ответ о записи справки совпадает с файлами на диске", not diff, tool="help_add", cause="answer-wrong", sev="crit", call=a, table="Файлы проекта",
            expected="пути, размеры и хеши всех файлов", actual="; ".join(diff[:4]))


def holds(path: str, line: int, code: str) -> bool:
    """Фрагмент дословно стоит в файле выгрузки и накрывает названную строку."""
    rows, part = truth.FILES[path].splitlines(), code.splitlines()
    return any(rows[i:i + len(part)] == part for i in range(max(0, line - len(part)), line))
