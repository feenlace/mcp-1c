"""Действие каждого параметра: вызов с ним обязан дать заранее известный ответ.

Строка: P(инструмент, параметр, стенд, остальные аргументы, значение, проверка, «что ожидаем»).
Проверка получает ответ a и ответ без параметра b (для обязательных b = None).
Параметр, которого здесь нет, на карте будет помечен «нет проверки».
Стенды описаны в stands.py: dump — только выгрузка, live — только база, both — база и выгрузка, proj — папка проекта.
"""

from __future__ import annotations

import hashlib
import re
from typing import Any, Callable, NamedTuple

from . import model as m, project, truth
from .fake1c import REF

DOC = {"object_type": "Document", "object_name": "ЗаказПокупателя"}
Q = "ВЫБРАТЬ Т.Наименование ИЗ Справочник.Номенклатура КАК Т"
ORDERS = "CommonModules/РаботаСЗаказами/Ext/Module.bsl"
OBJ = "Documents/ЗаказПокупателя/Ext/ObjectModule.bsl"


def sha(data: str | bytes) -> str:
    return hashlib.sha256(data.encode("utf-8") if isinstance(data, str) else data).hexdigest()


# Общий хеш набора исходников по правилу из docs/local-helpers.md: SHA-256 от строк «путь NUL хеш LF».
TREE = sha(f"ext/Продажи.xml\0{sha(project.report('Продажи'))}\n")
HELP = {"manifest_path": "ext/Продажи.xml", "expected_source_sha256": TREE, "language": "ru", "content": "Справка по отчёту", "mode": "patch"}
# Второй отчёт: справку к нему никто не добавлял, хеш набора остаётся прежним.
HELP2 = {**HELP, "manifest_path": "ext/Остатки.xml", "expected_source_sha256": sha(f"ext/Остатки.xml\0{sha(project.report('Остатки'))}\n")}
GRID = {"input_path": "img/a.png", "output_path": "out/base.png", "spacing": 20}
SCHEMA = {"xsd_path": "xsd/a.xsd", "version": "1", "manifest_path": "out/base.json"}

# Опорный вызов инструмента: (стенд, аргументы). Обязан вернуть содержательный ответ.
BASE: dict[str, tuple[str, dict[str, Any]]] = {
    "analyze_subsystems": ("dump", {"action": "orphans"}), "bsl_syntax_help": ("dump", {"query": "СтрНайти"}), "count_records": ("live", dict(DOC)),
    "environment_passport": ("dump", {}), "execute_query": ("live", {"query": Q}), "find_event_subscriptions": ("dump", {"name": "ЗаказПокупателя"}),
    "form_patterns": ("dump", {}), "get_configuration_info": ("live", {}), "get_event_log": ("live", {}), "get_form_structure": ("dump", dict(DOC)),
    "get_metadata_tree": ("live", {}), "get_object_structure": ("live", dict(DOC)), "get_storage_structure": ("live", dict(DOC)), "help_add": ("proj", HELP),
    "image_grid": ("proj", GRID), "metadata_summary": ("dump", {"kind": "object", "object_type": "Document", "name": "ЗаказПокупателя"}), "register_schema": ("proj", SCHEMA),
    "reload_dump": ("dump", {}), "search_code": ("dump", {"query": "РассчитатьСумму"}), "validate_query": ("live", {"query": Q}),
}
GROUPS = {"Из базы 1С": ["get_metadata_tree", "get_object_structure", "get_storage_structure", "execute_query", "validate_query", "count_records", "get_event_log", "get_configuration_info"],
          "Из выгрузки": ["metadata_summary", "find_event_subscriptions", "get_form_structure", "analyze_subsystems", "search_code", "reload_dump", "environment_passport"],
          "Файлы проекта и справка": ["register_schema", "image_grid", "help_add", "form_patterns", "bsl_syntax_help"]}
READS = {
    "get_metadata_tree": ["1С: metadata"], "get_object_structure": ["1С: object", "XML подсистем"], "get_storage_structure": ["1С: storage"], "execute_query": ["1С: query"],
    "validate_query": ["1С: validate-query"], "count_records": ["1С: count"], "get_event_log": ["1С: eventlog"], "get_configuration_info": ["1С: configuration"],
    "metadata_summary": ["Configuration.xml", "XML объектов", "XML подсистем"], "find_event_subscriptions": ["Configuration.xml", "XML объектов", "XML подписок"],
    "get_form_structure": ["XML форм", "1С: form"], "analyze_subsystems": ["XML подсистем", "XML объектов", "1С: subsystems"], "search_code": ["Индекс кода"], "reload_dump": ["Индекс кода"],
    "environment_passport": ["Configuration.xml", "1С: configuration", "1С: version"], "register_schema": ["Файлы проекта"], "image_grid": ["Файлы проекта"], "help_add": ["Файлы проекта"],
    "form_patterns": ["Справка в программе"], "bsl_syntax_help": ["Справка в программе"],
}


class P(NamedTuple):
    tool: str
    param: str
    stand: str
    rest: dict[str, Any]
    value: Any
    test: Callable[..., Any]
    expect: str
    sev: str = "major"


def parts(a) -> list[str]:
    """Заголовки разделов без числа в квадратных скобках в конце."""
    return re.findall(r"^## (.+?)(?: \[\d+\])?$", a.text, re.M)


def hits(a) -> list[tuple[str, int]]:
    """Найденные строки: [(модуль, строка)]."""
    return [(x, int(n)) for x, n in re.findall(r"^### `([^`]*)` \(строка (\d+)", a.text, re.M)]


def total(a) -> int:
    f = re.search(r"с совпадениями: (\d+)", a.text)
    return int(f.group(1)) if f else -1


def form_name(a) -> str:
    f = re.match(r"# Форма: (.*?)(?: \[\d+\])?(?:\n|\Z)", a.text)
    return f.group(1) if f else ""


def names(rows: list[dict]) -> list[str]:
    return [r["name"] for r in rows]


def refs(a) -> list[str]:
    """Ссылки на объекты в ветке подсистемы, сверху вниз."""
    return re.findall(r"^\s*- (?!\*\*)(\S+)$", truth.known("get_object_structure", a.text), re.M)


def page(a) -> tuple[int, ...]:
    """Страница ветки подсистемы: (показано, всего, смещение, предел)."""
    f = re.search(r"Показано вхождений ссылок: (\d+) из (\d+)\. Смещение: (\d+)\. Лимит: (\d+)", a.text)
    return tuple(map(int, f.groups())) if f else ()


def used(a) -> tuple[list, int]:
    """Состав общего реквизита: (записи, всего)."""
    c = a.data["common_content"]
    return [(i["metadata"], i["use"]) for i in c["items"]], c["total"]


def part(a) -> tuple[Any, ...]:
    """Страница прямых ссылок в сводке: (ссылки, всего, смещение, предел)."""
    return (a.data["content"], *(a.data.get(f"subsystem_content_{k}") for k in ("total", "offset", "limit")))


PERIOD = {"field": "Дата", "start": "2026-01-01T00:00:00", "end": "2026-02-01T00:00:00"}
ORG = {"field": "Контрагент", "reference": REF}
CAT = {"kind": "object", "object_type": "Catalog", "name": "Контрагенты"}
PLAN = {"kind": "object", "object_type": "ExchangePlan", "name": "Филиалы"}
COMMON = {"kind": "object", "object_type": "CommonAttribute", "name": "Филиал"}
EXACT = {"query": "ОбработатьЗаказ", "mode": "exact"}

EFFECTS: list[P] = [
    P("analyze_subsystems", "action", "dump", {"object": "Контрагенты"}, "containing", lambda a, b: "Продажи.Розница" in a.text or "Розница (корень: Продажи)" in a.text, "Продажи и Розница"),
    P("analyze_subsystems", "object", "dump", {"action": "containing"}, "Документ.Оплата", lambda a, b: "Касса (корень: Продажи)" in a.text and a.text.count("(корень:") == 1, "одна подсистема: Касса", "crit"),
    P("analyze_subsystems", "object_type", "dump", {"action": "containing", "object": "Хозрасчетный"}, "ПланСчетов", lambda a, b: "ПланСчетов.Хозрасчетный" in a.text and "РегистрБухгалтерии" not in a.text and "РегистрБухгалтерии" in b.text, "только план счетов; без object_type — ещё и регистр"),
    P("analyze_subsystems", "cross_branch_only", "dump", {"action": "intersections"}, True, lambda a, b: "Контрагенты" not in a.text and "Контрагенты" in b.text and "Номенклатура" in a.text, "Контрагенты лежат в одной ветке и из ответа уходят"),

    P("bsl_syntax_help", "query", "dump", {}, "StrReplace", lambda a, b: a.text.startswith("## СтрЗаменить / StrReplace"), "статья СтрЗаменить"),

    P("count_records", "object_type", "live", {"object_name": "Контрагенты"}, "Catalog", lambda a, b: a.body == {"object_type": "Catalog", "object_name": "Контрагенты"} and a.data["count"] == 42, "в 1С ушёл Catalog, в ответе 42", "crit"),
    P("count_records", "object_name", "live", {"object_type": "Document"}, "Оплата", lambda a, b: a.body["object_name"] == "Оплата" and a.data["object_name"] == "Оплата", "в 1С ушло имя Оплата", "crit"),
    P("count_records", "period", "live", DOC, PERIOD, lambda a, b: a.body.get("period") == PERIOD and not truth.gaps(a.data["period"], PERIOD), "период дошёл до 1С и вернулся в ответе", "crit"),
    P("count_records", "organization", "live", DOC, ORG, lambda a, b: a.body.get("organization") == ORG and not truth.gaps(a.data["organization"], ORG), "ссылка дошла до 1С и вернулась в ответе", "crit"),

    P("execute_query", "query", "live", {}, "  ВЫБРАТЬ 1 КАК Поле СТРОК_3 ", lambda a, b: a.body["query"] == "ВЫБРАТЬ 1 КАК Поле СТРОК_3" and "показано строк: 3" in a.text, "текст дошёл до 1С, показаны 3 строки", "crit"),
    P("execute_query", "limit", "live", {"query": Q + " СТРОК_150"}, 7, lambda a, b: a.body["limit"] == 7 and "показано строк: 7" in a.text and "усечён" in a.text and "показано строк: 100" in b.text, "7 строк и пометка об усечении; без limit — 100", "crit"),
    P("execute_query", "parameters", "live", {"query": Q}, {"Дата": "2026-01-01", "Число": 9007199254740993, "Склад": REF}, lambda a, b: a.ok and a.body["parameters"] == {"Дата": "2026-01-01", "Число": 9007199254740993, "Склад": REF}, "параметры дошли до 1С без изменений", "crit"),
    P("execute_query", "include_references", "live", {"query": Q}, True, lambda a, b: a.body.get("include_references") is True and not truth.gaps(a.data[0]["reference"], REF) and "```json" not in b.text, "к таблице добавлен список ссылок"),

    P("find_event_subscriptions", "name", "dump", {}, "ЦеныНоменклатуры", lambda a, b: names(a.data["subscriptions"]) == ["ПередЗаписьюЦен"] and a.data["complete"] is True, "одна подписка: ПередЗаписьюЦен", "crit"),
    P("find_event_subscriptions", "object_type", "dump", {"name": "Хозрасчетный"}, "ПланСчетов", lambda a, b: a.ok and a.data["selection"]["object_type"] == "ChartOfAccounts" and b.refuses("object_type"), "вид снимает неоднозначность имени"),

    P("form_patterns", "selection", "dump", {}, "list", lambda a, b: [x for x in parts(a) if x in truth.PATTERNS] == ["Список"] and all(parts(b).count(x) == 1 for x in truth.PATTERNS),
      "из известных разделов только «Список», а без параметра каждый один раз"),

    P("get_event_log", "start_date", "live", {}, "2026-03-01T00:00:00", lambda a, b: a.body["start_date"] == "2026-03-01T00:00:00" and "Начало периода: 2026-03-01T00:00:00\n" in a.text and "по умолчанию" in b.text, "дата дошла до 1С и показана", "crit"),
    P("get_event_log", "end_date", "live", {}, "2026-03-02T00:00:00", lambda a, b: a.body["end_date"] == "2026-03-02T00:00:00" and "Конец периода: 2026-03-02T00:00:00" in a.text, "дата дошла до 1С и показана", "crit"),
    P("get_event_log", "level", "live", {}, "Предупреждение", lambda a, b: a.body["level"] == "Предупреждение" and a.ok, "уровень дошёл до 1С", "crit"),
    P("get_event_log", "event", "live", {}, ["_$Data$_.Update"], lambda a, b: a.body["event"] == ["_$Data$_.Update"] and a.ok, "имена событий дошли до 1С", "crit"),
    P("get_event_log", "user", "live", {}, "Администратор", lambda a, b: a.body["user"] == "Администратор" and a.ok, "пользователь дошёл до 1С", "crit"),
    P("get_event_log", "limit", "live", {}, 2, lambda a, b: a.body["limit"] == 2 and a.text.count("Пользователь:") == 2 and "Показаны последние 2" in a.text and "Заказ 59" in a.text, "две последние записи и пометка, что есть ещё", "crit"),

    P("get_form_structure", "object_type", "dump", {"object_name": "ЖурналПродаж"}, "DocumentJournal", lambda a, b: form_name(a) == "ФормаСписка" and "ПолеЖурнала" in a.text, "форма списка журнала"),
    P("get_form_structure", "object_name", "dump", {"object_type": "DataProcessor"}, "ЗагрузкаЦен", lambda a, b: form_name(a) == "Форма" and "ПолеЗагрузки" in a.text, "форма обработки", "crit"),
    P("get_form_structure", "form_name", "dump", DOC, "ФормаСписка", lambda a, b: form_name(a) == "ФормаСписка" and "`Document.ЗаказПокупателя`" in a.text and form_name(b) == "ФормаДокумента", "форма списка с динамическим списком", "crit"),

    P("get_metadata_tree", "filter", "live", {}, "Документы", lambda a, b: re.findall(r"^- (.*)", truth.known("get_metadata_tree", a.text), re.M) == ["ЗаказПокупателя", "Оплата"] and "filter=" in b.text, "два документа"),

    P("get_object_structure", "object_type", "live", {"object_name": "ВидыЦен"}, "Enum", lambda a, b: a.seen[-1]["path"] == "/object/Enum/ВидыЦен" and "**Оптовая** (Оптовая цена)" in a.text, "значения перечисления", "crit"),
    P("get_object_structure", "object_name", "live", {"object_type": "InformationRegister"}, "ЦеныНоменклатуры", lambda a, b: [x for x in parts(a) if x in truth.SECTIONS] == ["Измерения", "Ресурсы", "Реквизиты"], "измерения, ресурсы и реквизиты", "crit"),
    # Структура подсистемы показывает всю ветку: 4 ссылки в самой Продажи и 4 во вложенных. Сводка - только прямые.
    P("get_object_structure", "subsystem_content_offset", "dump", {"object_type": "Subsystem", "object_name": "Продажи"}, 3, lambda a, b: len(refs(b)) == 8 and refs(a) == refs(b)[3:] and page(a) == (5, 8, 3, 50), "последние 5 ссылок ветки из 8"),
    P("get_object_structure", "subsystem_content_limit", "dump", {"object_type": "Subsystem", "object_name": "Продажи"}, 3, lambda a, b: refs(a) == refs(b)[:3] and page(a) == (3, 8, 0, 3) and "subsystem_content_offset=3" in a.text, "первые 3 ссылки ветки из 8 и совет продолжить"),

    P("get_storage_structure", "object_type", "live", {"object_name": "Хозрасчетный"}, "ПланСчетов", lambda a, b: a.seen[-1]["path"] == "/storage/ChartOfAccounts/Хозрасчетный" and a.ok, "в 1С ушёл ChartOfAccounts"),
    P("get_storage_structure", "object_name", "live", {"object_type": "Catalog"}, "Договоры", lambda a, b: "`Справочник.Договоры`" in a.text and "| Сумма | _Fld101RRef |" in a.text, "колонка реквизита Сумма", "crit"),

    P("metadata_summary", "kind", "dump", {}, "configuration", lambda a, b: a.data["name"] == m.CONFIG["name"] and a.data["object_counts"]["Catalog"] == 5 and a.data["version"] == m.CONFIG["version"], "имя, версия и 5 справочников", "crit"),
    P("metadata_summary", "object_type", "dump", {"kind": "object", "name": "Хозрасчетный"}, "AccountingRegister", lambda a, b: names(a.data["dimensions"]) == ["Организация"], "измерение регистра бухгалтерии", "crit"),
    P("metadata_summary", "name", "dump", {"kind": "object", "object_type": "Document"}, "Оплата", lambda a, b: names(a.data["attributes"]) == ["Сумма"], "реквизит Сумма", "crit"),
    P("metadata_summary", "predefined_offset", "dump", CAT, 1, lambda a, b: names(a.data["predefined"]["items"]) == names(b.data["predefined"]["items"])[1:] and a.data["predefined"]["total"] == 3, "два элемента из трёх"),
    P("metadata_summary", "predefined_limit", "dump", CAT, 1, lambda a, b: names(a.data["predefined"]["items"]) == ["Розница"] and a.data["predefined"]["total"] == 3 and len(b.data["predefined"]["items"]) == 3, "один элемент, total=3"),
    P("metadata_summary", "exchange_content_offset", "dump", PLAN, 2, lambda a, b: len(a.data["exchange_content"]["items"]) == 1 and len(b.data["exchange_content"]["items"]) == 3, "одна запись из трёх"),
    P("metadata_summary", "exchange_content_limit", "dump", PLAN, 1, lambda a, b: len(a.data["exchange_content"]["items"]) == 1 and a.data["exchange_content"]["total"] == 3, "одна запись, total=3"),
    P("metadata_summary", "subsystem_content_offset", "dump", {"kind": "subsystem", "name": "Продажи"}, 1, lambda a, b: len(b.data["content"]) == 4 and part(a) == (b.data["content"][1:], 4, 1, 50), "три прямые ссылки из четырёх, total=4"),
    P("metadata_summary", "subsystem_content_limit", "dump", {"kind": "subsystem", "name": "Продажи"}, 1, lambda a, b: part(a) == (b.data["content"][:1], 4, 0, 1), "одна прямая ссылка, total=4"),
    P("metadata_summary", "common_content_offset", "dump", COMMON, 1, lambda a, b: used(a) == (m.COMMON_USE[1:], 3) and used(b) == (m.COMMON_USE, 3), "две записи состава из трёх, total=3"),
    P("metadata_summary", "common_content_limit", "dump", COMMON, 1, lambda a, b: used(a) == (m.COMMON_USE[:1], 3), "первая запись состава, total=3"),

    P("search_code", "query", "dump", {}, "ОкруглитьСумму", lambda a, b: total(a) == 1 and hits(a) == [("ОбщийМодуль.ОбщегоНазначения.Модуль", 2)], "строка 2 модуля ОбщегоНазначения", "crit"),
    P("search_code", "mode", "dump", {"query": "РассчитатьСумму"}, "exact", lambda a, b: hits(a) == [("ОбщийМодуль.РаботаСЗаказами.Модуль", 2), ("ОбщийМодуль.РаботаСЗаказами.Модуль", 12)] and total(b) == 1, "две строки; без mode — один модуль", "crit"),
    P("search_code", "terms", "dump", {"mode": "all_of"}, ["ПризнакОдин", "ПризнакДва", "ПризнакТри"], lambda a, b: "`РазныеСтроки`, строки 26–33" in a.text and "совпадений по проверенным методам выбранного состава: 1" in a.text, "один метод: РазныеСтроки", "crit"),
    P("search_code", "limit", "dump", EXACT, 1, lambda a, b: len(hits(a)) == 1 and total(a) == 3 and "offset=1" in a.text and len(hits(b)) == 3, "одна строка из трёх и совет продолжить", "crit"),
    P("search_code", "offset", "dump", EXACT, 2, lambda a, b: a.ok and hits(a) == hits(b)[2:], "третья строка"),
    P("search_code", "path", "dump", EXACT, OBJ, lambda a, b: hits(a) == [("Документ.ЗаказПокупателя.МодульОбъекта", 2)], "только модуль документа"),
    P("search_code", "category", "dump", EXACT, "Документ", lambda a, b: hits(a) == [("Документ.ЗаказПокупателя.МодульОбъекта", 2)], "только документ"),
    P("search_code", "module", "dump", EXACT, "ObjectModule", lambda a, b: hits(a) == [("Документ.ЗаказПокупателя.МодульОбъекта", 2)], "только модуль объекта"),
    P("search_code", "namespace", "ext", {"query": "Возврат", "mode": "exact"}, "ext", lambda a, b: {x.split(".")[0] for x, _ in hits(a)} == {"ext"} and total(b) > total(a) > 0, "только модули расширения"),

    P("validate_query", "query", "live", {}, "ВЫБРАТЬ ОШИБКА", lambda a, b: a.body == {"query": "ВЫБРАТЬ ОШИБКА"} and "Синтаксическая ошибка" in a.text, "текст ошибки разбора из 1С", "crit"),

    P("image_grid", "input_path", "proj", {**GRID, "output_path": "out/p1.png"}, "img/a.png", lambda a, b: a.data["input_width"] == 100 and a.data["input_height"] == 60 and a.data["input_sha256"] == sha(project.png(100, 60)), "размер и хеш исходной картинки"),
    P("image_grid", "output_path", "proj", GRID, "out/p2.png", lambda a, b: a.data["output_path"] == "out/p2.png" and (a.data["width"], a.data["height"]) == (148, 84), "новый файл 148×84"),
    P("image_grid", "spacing", "proj", {**GRID, "output_path": "out/p3.png"}, 50, lambda a, b: (a.data["columns"], a.data["rows"]) == (2, 2), "два столбца и две строки"),

    P("register_schema", "xsd_path", "proj", {**SCHEMA, "manifest_path": "out/s1.json"}, "xsd/a.xsd", lambda a, b: a.data["schema"]["sha256"] == sha(project.XSD) and a.data["status"] == "registered", "хеш файла и статус registered"),
    P("register_schema", "version", "proj", {**SCHEMA, "manifest_path": "out/s2.json"}, "2.0", lambda a, b: a.data["schema"]["version"] == "2.0", "версия записана"),
    P("register_schema", "manifest_path", "proj", SCHEMA, "out/s3.json", lambda a, b: a.data["manifest_path"] == "out/s3.json" and a.data["status"] == "registered", "создан новый перечень"),
    P("register_schema", "source_url", "proj", {**SCHEMA, "manifest_path": "out/s4.json"}, "http://example.org/a.xsd", lambda a, b: a.data["schema"]["source_url"] == "http://example.org/a.xsd", "источник записан"),
    P("register_schema", "expected_sha256", "proj", {**SCHEMA, "manifest_path": "out/s5.json"}, "0" * 64, lambda a, b: a.refuses("hash mismatch", "хеш") and b.ok, "отказ: хеш не совпал"),

    P("help_add", "manifest_path", "proj", HELP, "ext/Нет.xml", lambda a, b: a.kind == "refusal", "отказ: такого файла нет"),
    P("help_add", "expected_source_sha256", "proj", HELP, "0" * 64, lambda a, b: a.refuses("digest", "хеш"), "отказ: хеш не совпал"),
    P("help_add", "language", "proj", HELP, "en", lambda a, b: a.refuses("ru"), "отказ: только ru"),
    P("help_add", "mode", "proj", HELP, "check", lambda a, b: a.refuses("patch"), "отказ со списком режимов"),
    P("help_add", "content", "proj", {k: v for k, v in HELP2.items() if k != "content"}, "", None, "проверяется в checks.local_files"),
    P("help_add", "html", "proj", {k: v for k, v in HELP2.items() if k != "content"}, "<script>1</script>", lambda a, b: a.refuses("tag", "tags", "тег"), "отказ: недопустимый тег"),
    P("help_add", "artifact_path", "proj", {**HELP2, "mode": "patch_and_check"}, "", None, "проверяется в checks.local_files"),
    P("help_add", "overwrite", "help", {**HELP, "content": "Новый текст"}, True, None, "замена с резервной копией"),
]
