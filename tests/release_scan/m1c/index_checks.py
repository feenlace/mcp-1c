"""Индекс кода: все виды модулей, сверка поиска с прямым просмотром файлов, обновление после правок, раскладки папок, кэш."""

from __future__ import annotations

import base64
import random
import re
import shutil
import time
from collections import Counter
from pathlib import Path
from typing import Any, Callable

from . import model as m, truth
from .effects import hits, page, refs, total
from .lab import Answer, Lab
from .server import Server, write

T = "Индекс кода"
NAMES = {"ObjectModule": "МодульОбъекта", "ManagerModule": "МодульМенеджера", "RecordSetModule": "МодульНабораЗаписей", "CommandModule": "МодульКоманды", "ValueManagerModule": "МодульМенеджераЗначения"}
WORD = {"РаботаСЗаказами": "МаркерТекстаЗапроса", "ОбщегоНазначения": "ПриЗаписиСправочника", "Сложный": "marker_english"}


def unique(path: str, text: str) -> str:
    f = re.search(r"Маркер[0-9a-f]{8}", text)
    return f.group() if f else WORD.get(path.split("/")[1]) or ("СообщитьМаркерФормы" if "/Form/" in path else "ОбработкаПроведения")


def files_of(text: str) -> list[str]:
    return re.findall(r"^Файл в выгрузке `([^`]*)`", text, re.M)


def places(text: str) -> list[tuple[str, int]]:
    """Найденные строки по порядку: [(путь в выгрузке, номер строки)]."""
    return [(p, int(n)) for n, p in re.findall(r"^### `[^`\n]*` \(строка (\d+)[^\n]*\nФайл в выгрузке `([^`\n]+)`", text, re.M)]


def suits(query: str, mode: str) -> Callable[[str], bool]:
    """Подходит ли строка файла точному запросу или выражению. \\p{L} и \\s в Go значат не то же, что в Python."""
    if mode == "exact":
        return lambda x: query.lower() in x.lower()
    rx = re.compile(query.replace("\\p{L}", "[^\\W\\d_]").replace("\\s", "[ \\t\\f]"))
    return lambda x: bool(rx.search(x))


SAME_WORD = {"выбрать": ("select",), "процедура": ("procedure",), "функция": ("function",), "возврат": ("return",), "strfind": ("стрнайти",)}  # smart ищет слово языка в обоих написаниях, список в dump/analyzer.go


def alone(word: str) -> re.Pattern[str]:
    """Слово, стоящее в строке отдельно: такое smart обязан найти, в том числе во втором написании."""
    return re.compile(rf"(?<![\w.])(?:{'|'.join(map(re.escape, (word, *SAME_WORD.get(word.lower(), ()))))})(?![\w.])", re.I)


def whole(query: str, both: bool = True) -> re.Pattern[str]:
    """Слово запроса целиком в любом из написаний, а без both только в своём: лишь по нему smart мог выбрать модуль и строку. Часть другого слова не в счёт."""
    words = [x for w in re.findall(r"\w+", query.lower()) for x in (w, *(SAME_WORD.get(w, ()) if both else ()))]
    return re.compile(rf"(?<!\w)(?:{'|'.join(map(re.escape, words))})(?!\w)" if words else re.escape(query), re.I)


def modules(lab: Lab) -> None:
    """Каждый модуль находится всеми режимами и отбирается по виду, типу модуля и пути."""
    files = {p: t for p, t in m.dump_files().items() if p.endswith(".bsl")}
    find = lambda **a: lab.call("dump", "search_code", a)  # noqa: E731
    for p, text in files.items():
        q = unique(p, text)
        k = next((k for k in m.KINDS.values() if k.folder == p.split("/")[0]), None)
        stem = p.rsplit("/", 1)[1][:-4]
        kind = NAMES.get(stem) or ("МодульФормы" if "/Form/" in p else "Модуль")
        lang = k.ru if k else "Конфигурация"
        has = lambda a: p in files_of(a.text)  # noqa: B023, E731
        bad = [x for x in ("smart", "exact", "regex") if not has(find(query=q, mode=x))]
        a = find(query=q, mode="exact")
        lab.add(f"module.{p}.found", f"{p}: модуль найден", not bad, tool="search_code", area="index", sev="crit", cause="module-lost", call=a, expected=f"{q} находится во всех режимах; не нашли: {', '.join(bad) or 'нет таких'}", table=T, lang=lang)
        bad = [c for c in ([k.ru, k.en, k.folder, k.many] if k else ["Конфигурация", "Configuration"]) for x in ("smart", "exact") if not has(find(query=q, mode=x, category=c))]
        lab.add(f"module.{p}.category", f"{p}: фильтр по виду", not bad, tool="search_code", param="category", area="index", cause="module-filter", call=a, expected="модуль отбирается по-русски и по-английски; не отобран: " + (", ".join(bad) or "нет таких"), table=T, lang=lang)
        other = find(query=q, mode="exact", category="Роль")
        lab.add(f"module.{p}.category_other", f"{p}: чужой вид его не отбирает", total(other) == 0, tool="search_code", param="category", area="index", cause="module-filter", call=other, expected="0 совпадений", table=T, lang=lang)
        bad = [v for v in {kind, stem if k else "Module"} if not has(find(query=q, mode="exact", module=v))]
        lab.add(f"module.{p}.module", f"{p}: фильтр по типу модуля", not bad, tool="search_code", param="module", area="index", cause="module-filter", call=a, expected="модуль отбирается по " + kind + "; не отобран: " + (", ".join(bad) or "нет таких"), table=T, lang=lang)
        bad = [v for v in (p, p.rsplit("/", 1)[0] + "/") if set(files_of(find(query=q, mode="exact", path=v).text)) != {p}]
        lab.add(f"module.{p}.path", f"{p}: фильтр по пути", not bad, tool="search_code", param="path", area="index", cause="module-filter", call=a, expected="отбирается файлом и каталогом; не отобран: " + (", ".join(bad) or "нет таких"), table=T, lang=lang)


# ─────────────────────────── сверка с прямым просмотром ─────────────────────

WORDS = ["Цена", "цена", "ЦЕНА", "Ёлка", "елка", "й", "Контрагент", "Контрагент1", "_Имя", "x", "X1", "select", "ВЫБРАТЬ", '"текст"', '""', "// комм", "|Поле", "&Параметр", "#Если", "1.5", "%", "\u00a0",
         "\t", ".", "Справочники.Номенклатура.НайтиПоКоду", "СтрНайти", "StrFind", "Для", "each", "Каждого", "е\u0301", "😀", "(", ")", "[А-Я]", "\\d", "$", "^"]


def random_dump(seed: int = 5, count: int = 60) -> dict[str, str]:
    r = random.Random(seed)
    files = {"Configuration.xml": m.configuration_xml([m.common_module(f"Случай{i}", "") for i in range(count)], [])}
    for i in range(count):
        eol = r.choice(["\n", "\r\n"])
        rows = [r.choice(["", "\t", "  "]) + " ".join(r.choice(WORDS) for _ in range(r.randint(0, 6))) for _ in range(r.randint(1, 30))]
        files[f"CommonModules/Случай{i}/Ext/Module.bsl"] = ("\ufeff" if r.random() < 0.4 else "") + eol.join(rows) + r.choice(["", eol, eol * 2])
    return files


def lines(text: str) -> list[str]:
    return [x[:-1] if x.endswith("\r") else x for x in text.removeprefix("\ufeff").split("\n")]


PAGE = 500    # больше за один вызов сервер не показывает


def everywhere(lab: Lab, query: str, mode: str) -> tuple[Answer, list[tuple[str, int]]]:
    """Первый ответ и найденные строки со всех страниц."""
    args = {"query": query, "mode": mode, "limit": PAGE}
    first = lab.call("rnd", "search_code", args)
    got = places(first.text)
    while len(got) < total(first):
        more = places(lab.call("rnd", "search_code", {**args, "offset": len(got)}).text)
        if not more:
            break
        got += more
    return first, got


def astray(got: list[tuple[str, int]], want: list[tuple[str, int]]) -> list[str]:
    """Какие строки пропали, а какие лишние или повторились: равное число одну за другой не спрячет."""
    a, b = Counter(got), Counter(want)
    return [f"нет {p}:{n}" for p, n in b - a] + [f"лишняя {p}:{n}" for p, n in a - b]


COMBINED = [  # отборы вместе со страницами и во всех режимах. Ответы сверяет sweep.py
    {"mode": "exact", "query": "Процедура", "category": "Документ", "limit": 2, "offset": 1}, {"mode": "exact", "query": "Процедура", "module": "МодульФормы", "category": "Документ"},
    {"mode": "regex", "query": "^\\s*Функция", "category": "ОбщийМодуль", "limit": 1}, {"mode": "regex", "query": "Отказ", "path": "Documents/", "module": "ObjectModule", "offset": 1},
    {"mode": "smart", "query": "Процедура", "category": "Документ"}, {"mode": "smart", "query": "Процедура", "module": "МодульМенеджера"}, {"mode": "smart", "query": "Процедура", "limit": 2},
    {"mode": "smart", "query": "ОкруглитьСумму СообщитьМаркерФормы"},
    {"mode": "all_of", "terms": ["ПризнакОдин", "ПризнакДва"], "category": "ОбщийМодуль"}, {"mode": "all_of", "terms": ["ПризнакОдин", "ПризнакДва"], "category": "Документ"}]
ROOTED = [("analyze_subsystems", {"action": "orphans"}), ("metadata_summary", {"kind": "configuration"}), ("get_form_structure", {"object_type": "Document", "object_name": "ЗаказПокупателя", "form_name": "ФормаДокумента"})]


def combined(lab: Lab) -> None:
    whole_list = [y for x in COMBINED if x["mode"] in ("exact", "regex") and (y := {k: v for k, v in x.items() if k not in ("limit", "offset")}) != x]    # по полному списку sweep.py сверяет страницы
    answers = [lab.call("dump", "search_code", x) for x in COMBINED + whole_list if all(lab.has("search_code", p) for p in x)] + [lab.call("ext", "search_code", {"mode": x, "query": "Возврат", "namespace": "ext"}) for x in ("smart", "regex")]
    bad = [a for a in answers if not a.ok]
    lab.add("search_code.combined", "Отборы работают вместе, со страницами и во всех режимах", not bad, tool="search_code", param="category", area="index", cause="module-filter", call=bad[0] if bad else answers[0], expected="ответ, а не отказ", table=T)
    for tool, args in ROOTED:    # расширение в подпапке extensions: постоянный стенд, его ответы целиком сверяет sweep.py
        a = lab.call("ext", tool, args)
        lab.add(f"layout.ext.{tool}", f"расширение в подпапке extensions: {tool}", a.ok and ("Доработки" in a.text or tool == "get_form_structure"), tool=tool, area="answer", cause="wrong-root", sev="major" if a.ok else "minor", call=a,
                expected="ответ по основной конфигурации" + (" и пометка о расширении" if tool != "get_form_structure" else ""), table="Configuration.xml")


def differential(lab: Lab) -> None:
    files = random_dump()
    rows = {p: lines(t) for p, t in files.items() if p.endswith(".bsl")}
    r = random.Random(9)
    phrases = sorted({x.strip(" \t") for x in [w for w in WORDS] + [r.choice(r.choice(list(rows.values()))) for _ in range(120)]} - {""})
    regex = ("Цена", "(?i)цена", "^\\s*$", "Контрагент\\d", "[А-Я]{5,}", "\\.$", "^\\t", "x|X1", "\\(", "Для.*Каждого", "ё|Ё", "\\p{L}+1", '""')
    for mode, asked, count in (("exact", phrases, f"{len(phrases)} запросов"), ("regex", regex, f"{len(regex)} выражений")):
        bad, last = [], None
        for q in asked:
            fits = suits(q, mode)
            want = [(p, n) for p, v in rows.items() for n, x in enumerate(v, 1) if fits(x)]
            a, got = everywhere(lab, q, mode)
            if total(a) != len(want) or astray(got, want):
                bad.append(f"{q!r}: сервер {total(a)}, в файлах {len(want)}. {', '.join(astray(got, want)[:3])}")
                last = a
        lab.add(f"search_code.{mode}.truth", f"{mode} совпадает с прямым просмотром файлов: {count}", not bad, tool="search_code", param="query", area="index", sev="crit", cause="search-truth", call=last, expected="те же строки тех же файлов, каждая один раз", actual="\n".join(bad[:12]), table=T)
    full = hits(lab.call("rnd", "search_code", {"query": "Цена", "mode": "exact", "limit": 500}))
    got: list = []
    while len(got) < 1000:
        a = lab.call("rnd", "search_code", {"query": "Цена", "mode": "exact", "limit": 7, "offset": len(got)})
        page = hits(a)
        if not page:
            break
        got += page
    lab.add("search_code.pages", "Страницы по 7 строк складываются в полный список", got == full and len(full) > 50, tool="search_code", param="offset", area="index", sev="crit", cause="search-truth", call=a, expected=f"{len(full)} строк в том же порядке", actual=f"собрано {len(got)}", table=T)
    # smart: каждое слово запроса, стоящее в модуле отдельно, обязано его находить
    bad, last = [], None
    for w in ("Цена", "ВЫБРАТЬ", "StrFind", "Контрагент1", "Ёлка"):
        a = lab.call("rnd", "search_code", {"query": w, "limit": 500})
        want = {p for p, v in rows.items() if any(map(alone(w).search, v))}
        lost = want - set(files_of(a.text))
        if lost:
            bad.append(f"{w}: не найдено модулей {len(lost)}")
            last = a
    lab.add("search_code.smart.truth", "smart находит все модули, где слово стоит отдельно", not bad, tool="search_code", param="query", area="index", sev="crit", cause="search-truth", call=last, expected="все модули со словом", actual="\n".join(bad), table=T)


# ─────────────────────────── методы (all_of) ────────────────────────────────

METHODS = {
    "ВыбратьПоУмолчанию": ["Подождать", "ЛожнаяВСтроке"], "EnglishName": ["marker_english", "If Param"], "БезПробелов": ["ПризнакОдин=А", "ПризнакДва=Б"], "РазныеСтроки": ["ПризнакТри = 1", "ПризнакДва = 2"],
}


def methods(lab: Lab) -> None:
    if not lab.has("search_code", "terms"):
        return
    text = m.M_TRICKY.split("\n")
    for name, terms in METHODS.items():
        a = lab.call("dump", "search_code", {"mode": "all_of", "terms": terms})
        start = next(i for i, x in enumerate(text, 1) if re.search(rf"(Функция|Процедура|Procedure) {name}\(", x))
        end = next(i for i, x in enumerate(text, 1) if i >= start and re.search(r"КонецПроцедуры|КонецФункции|EndProcedure", x) and "|" not in x)
        lab.add(f"search_code.all_of.{name}", f"all_of: метод {name}", f"`{name}`, строки {start}–{end}" in a.text, tool="search_code", param="terms", area="index", cause="method-bounds", call=a, expected=f"{name}, строки {start}–{end}", table=T)
    a = lab.call("dump", "search_code", {"mode": "all_of", "terms": ["ЛожнаяВКомментарии", "Подождать"]})
    lab.add("search_code.all_of.comment", "all_of не ищет в комментариях", a.ok and truth.known(a.tool, a.text).count("\n- ") == 1 and bool(re.search(r"\n- [^\n]*`ВыбратьПоУмолчанию`[^\n]* Найдено 1 из 2\. Не хватает: `ЛожнаяВКомментарии`\.", a.text)), tool="search_code", param="terms", area="index", cause="method-bounds", call=a, expected="один метод ВыбратьПоУмолчанию, найдено 1 из 2, не хватает ЛожнаяВКомментарии: это слово стоит в комментарии", table=T)


# ─────────────────────────── показ строк ────────────────────────────────────

def display(lab: Lab) -> None:
    a = lab.call("odd", "search_code", {"query": "Код"})
    shown = hits(a)
    lab.add("search_code.smart.line", "smart показывает строку со словом, а не с его частью", shown == [("ОбщийМодуль.Строки.Модуль", 5)], tool="search_code", param="query", area="answer", cause="smart-line", sev="minor", call=a, expected="строка 5: «Код = 1». В строке 2 стоит «Кодировка»", table=T)
    a = lab.call("odd", "search_code", {"query": "СоседняяСтрока", "mode": "exact"})
    lab.add("search_code.context.size", "Соседняя длинная строка не раздувает ответ", a.ok and len(a.text) < 20_000, tool="search_code", area="answer", cause="long-context", sev="minor", call=a, expected="ответ короче 20 тысяч знаков", actual=f"{len(a.text)} знаков на одно совпадение", table=T)
    big_subsystem(lab)


BIG = 900  # ссылок в большой подсистеме: страница бывает не больше 500
ODD_SUBSYSTEMS = [("Большая", "Большая", [f"Catalog.Справочник{i}" for i in range(BIG)], [])]


def big_subsystem(lab: Lab) -> None:
    """Состав из 900 ссылок читается страницами целиком: первая, следующая и сумма."""
    want = [f"Справочник.Справочник{i}" for i in range(BIG)]
    for tool, args in (("metadata_summary", {"kind": "subsystem", "name": "Большая"}), ("metadata_summary", {"kind": "object", "object_type": "Subsystem", "name": "Большая"}), ("get_object_structure", {"object_type": "Subsystem", "object_name": "Большая"})):
        way, paged = args.get("kind", "tree"), lab.has(tool, "subsystem_content_limit")
        got, seen, a = [], [], None
        for start in (0, 500) if paged else ():
            a = lab.call("odd", tool, {**args, "subsystem_content_offset": start, "subsystem_content_limit": 500})
            rows, total = (a.data["content"], a.data["subsystem_content_total"]) if tool == "metadata_summary" else (refs(a), page(a)[1])
            got, seen = got + rows, [*seen, (len(rows), total)]
        lab.add(f"{tool}.subsystem.paging.{way}", "Состав большой подсистемы читается по страницам" + ("" if way == "tree" else f", kind={way}"), paged and seen == [(500, BIG), (400, BIG)] and sorted(got) == sorted(want), tool=tool, area="answer",
                cause="answer-wrong" if paged else "no-paging", sev="major" if paged else "minor", call=a, expected="страницы по 500 и 400 ссылок, всего 900, вместе весь состав", actual=f"страницы (ссылок, всего): {seen}" if paged else "параметров страницы нет", table="XML подсистем")
    a = lab.call("odd", "metadata_summary", {"kind": "subsystem", "name": "Большая"})
    lab.add("metadata_summary.subsystem.whole", "Без параметров страницы состав большой подсистемы полный", bool(a.data) and sorted(a.data["content"]) == sorted(want), tool="metadata_summary", area="answer", cause="answer-wrong", call=a,
            expected=f"{BIG} ссылок", actual=f"{len((a.data or {}).get('content', []))} ссылок", table="XML подсистем")


def odd_files() -> dict[str, str]:
    """Выгрузка с необычным, но допустимым содержимым."""
    lone = "// Настройки\nКодировка = \"UTF-8\";\n\n// ниже отдельное слово\nКод = 1;\n"
    long = "СоседняяСтрока = 1;\nДанные = \"" + "A" * 200_000 + "\";\n"
    objs = [m.common_module("Строки", lone), m.common_module("Длинный", long)]
    out = {"Configuration.xml": m.configuration_xml(objs, ODD_SUBSYSTEMS)}
    for o in objs:
        out |= m.object_files(o)
    return out | m.subsystem_files(ODD_SUBSYSTEMS)


# ─────────────────────────── правки файлов ──────────────────────────────────

M = "CommonModules/ОбщегоНазначения/Ext/Module.bsl"
EDITS: list[tuple[str, dict[str, Any], dict[str, int]]] = [
    ("изменён текст", {M: m.M_COMMON + "\nПроцедура НоваяПроцедура()\nКонецПроцедуры\n"}, {"НоваяПроцедура": 1}),
    ("удалена строка", {M: m.M_COMMON}, {"НоваяПроцедура": 0, "ОкруглитьСумму": 2}),
    ("новый модуль", {"CommonModules/Новый/Ext/Module.bsl": "Процедура ИзНового()\nКонецПроцедуры\n"}, {"ИзНового": 1}),
    ("удалён модуль", {"CommonModules/Новый/Ext/Module.bsl": None}, {"ИзНового": 0}),
    ("переименован каталог", {"Reports/АнализПродаж/Ext/ObjectModule.bsl": None, "Reports/АнализПродаж2/Ext/ObjectModule.bsl": "Процедура ПослеПереноса()\nКонецПроцедуры\n"}, {"ПослеПереноса": 1, "Reports/АнализПродаж/Ext": 0}),
    ("CRLF и BOM", {M: "\ufeffПроцедура СМеткой()\r\n\tА = 1;\r\nКонецПроцедуры\r\n"}, {"СМеткой": 1, "А = 1;": 1}),
    ("пустой файл", {M: ""}, {"СМеткой": 0}),
    ("вернули как было", {M: m.M_COMMON}, {"ОкруглитьСумму": 2}),
]


def ready(sv: Server, seconds: float = 20) -> bool:
    t = time.monotonic()
    while time.monotonic() - t < seconds:
        if sv.call("search_code", {"query": "готов", "mode": "exact"})["kind"] == "ok":
            return True
        time.sleep(0.1)
    return False


def found(r: dict[str, Any]) -> int:
    """Сколько строк нашёл поиск; -1, если не ответил или показал не столько разных строк, сколько сосчитал. Удачный ответ, в котором ничего нет, исправным поиском не считается."""
    n = re.search(r"с совпадениями: (\d+)", r["text"]) if r["kind"] == "ok" else None
    return int(n[1]) if n and len(set(re.findall(r"^### `([^`]*)` \(строка (\d+)", r["text"], re.M))) == min(int(n[1]), 50) else -1    # пути файла у находок 1.25.1 ещё нет


def snapshot(sv: Server) -> str:
    out = []
    for args in ({"query": ".", "mode": "regex", "limit": 500}, {"query": "Процедура", "limit": 500}, {"query": "Сообщить", "limit": 500}, {"query": "ОкруглитьСумму", "mode": "exact"}):
        out.append(sv.call("search_code", args)["text"].split("Состав выгрузки")[0])
    return "\n".join(out)


def incremental(lab: Lab, binary: Path, args: Any, ws: Path) -> None:
    """Правка + reload_dump обязаны дать то же, что индекс, построенный с нуля."""
    root = write(ws / "inc" / "dump", m.dump_files())
    with lab.server(binary, args(dump=root), ws / "inc" / "cache") as sv:
        if not ready(sv):
            lab.add("incremental.start", "Индекс строится", False, tool="reload_dump", area="index", sev="crit", cause="index-start", expected="поиск отвечает за 20 с", actual=sv.tail(), table=T)
            return
        for n, (title, files, want) in enumerate(EDITS):
            for rel, text in files.items():
                p = root / rel
                if text is None:
                    shutil.rmtree(p.parent)
                else:
                    write(root, {rel: text})
            r = sv.call("reload_dump", {})
            got = {q: found(sv.call("search_code", {"query": q, "mode": "exact"})) for q in want}
            lab.add(f"incremental.{n + 1}", f"После правки: {title}", r["kind"] == "ok" and got == want, tool="reload_dump", area="index", sev="crit", cause="index-stale", call={"tool": "reload_dump", "args": {}},
                    expected=f"число строк {want}", actual=f"{got}\n{r['text'][:500]}", table=T)
        after = snapshot(sv)
    with lab.server(binary, args(dump=root), ws / "inc" / "cache_clean") as sv:
        ready(sv)
        clean = snapshot(sv)
    lab.add("incremental.same", "Обновлённый индекс совпадает с построенным с нуля", after == clean, tool="reload_dump", area="index", sev="crit", cause="index-stale", expected="одинаковые ответы на четыре запроса", actual=first_diff(after, clean), table=T)
    # повторный запуск берёт готовый кэш и видит правку, сделанную пока сервер был выключен
    write(root, {M: m.M_COMMON + "\nПроцедура ПокаСерверВыключен()\nКонецПроцедуры\n"})
    with lab.server(binary, args(dump=root), ws / "inc" / "cache") as sv:
        ready(sv)
        a = sv.call("search_code", {"query": "ПокаСерверВыключен", "mode": "exact"})
    lab.add("incremental.offline_edit", "Правка при выключенном сервере видна после запуска", "(строка" in a["text"], tool="search_code", area="index", sev="crit", cause="index-stale", call={"tool": "search_code", "args": {"query": "ПокаСерверВыключен", "mode": "exact"}},
            expected="одна строка", actual=a["text"][:600], table=T)
    damaged_cache(lab, binary, args, ws, root)


def damaged_cache(lab: Lab, binary: Path, args: Any, ws: Path, root: Path) -> None:
    """Файлы кэша обрезаются, как после сбоя питания. От раскладки страниц зависит, что именно случится, поэтому попыток несколько."""
    good = ws / "inc" / "cache_good"
    query = {"query": "ОкруглитьСумму", "mode": "exact"}
    with lab.server(binary, args(dump=root), good) as sv:
        ready(sv)
        want = found(sv.call("search_code", query))
    crashed, silent = "", ""
    cuts = [("root.bolt", n) for n in (32768, 36864, 40960, 20000)] * 2 + [(".zap", 0.5), (".zap", 0.9), ("manifest.json", 0.5)]
    for n, (name, size) in enumerate(cuts):
        if name == "root.bolt" and crashed and silent:
            continue
        cache = ws / "inc" / f"cache_cut{n}"
        shutil.copytree(good, cache)
        for p in cache.rglob("*"):
            if p.is_file() and p.name.endswith(name):
                data = p.read_bytes()
                p.write_bytes(data[: size if isinstance(size, int) else int(len(data) * size)])
        with Server(binary, args(dump=root), cache) as sv:
            ready(sv, 2)
            a = sv.call("search_code", query)
            r = sv.call("metadata_summary", {"kind": "configuration"})
            what = f"{name} обрезан до {size if isinstance(size, int) else f'{size:.0%}'}"
            if not sv.alive or r["kind"] == "dead":
                crashed = crashed or f"{what}: сервер завершился, код {sv.proc.poll()}\n" + (cache / "stderr.txt").read_text(encoding="utf-8", errors="replace")[:500]
            elif want < 0 or found(a) != want if a["kind"] == "ok" else "--reindex" not in a["text"]:
                silent = silent or f"{what}, целый кэш даёт строк: {want}\n{a['text'][:500]}"
        shutil.rmtree(cache, ignore_errors=True)
    lab.add("cache.crash", "Обрезанный root.bolt не роняет сервер", not crashed, crash=bool(crashed), tool="search_code", area="index", sev="crit", cause="cache-crash", call={"tool": "metadata_summary", "args": {"kind": "configuration"}},
            expected="сервер жив, инструменты без индекса отвечают", actual=crashed, table=T, at="dump/generation.go:761")
    lab.add("cache.broken", "Повреждённый кэш: сказано, что делать", not silent, tool="search_code", area="index", sev="major", cause="cache-broken", call={"tool": "search_code", "args": {"query": "ОкруглитьСумму", "mode": "exact"}},
            expected="поиск находит то же, что с целым кэшем, либо отказ советует запустить сервер с --reindex", actual=silent, table=T, at="dump/generation.go:762")


def first_diff(a: str, b: str) -> str:
    x, y = a.split("\n"), b.split("\n")
    out = [f"только после правок: {i}" for i in x if i not in set(y)][:6] + [f"только с нуля: {i}" for i in y if i not in set(x)][:6]
    return "\n".join(out) or "отличается порядок"


def startup_edit(lab: Lab, binary: Path, args: Any, ws: Path) -> None:
    """Файл меняют, пока индекс строится впервые: поиск должен стать доступен через несколько секунд."""
    body = m.M_ORDERS * 6
    files = {**m.dump_files(), **{f"CommonModules/Мод{i}/Ext/Module.bsl": body for i in range(100)}}
    root = write(ws / "edit" / "dump", files)
    query = {"query": "ОкруглитьСумму", "mode": "exact"}
    want = sum("округлитьсумму" in x.lower() for p, t in files.items() if p.endswith(".bsl") for x in lines(t))
    kw = dict(tool="search_code", area="index", sev="crit", call={"tool": "search_code", "args": query}, table=T)

    def wait(sv: Any, limit: float) -> tuple[bool, float, dict]:
        """Ждёт, пока поиск найдёт все строки, которые есть в файлах."""
        t = time.monotonic()
        while (n := found(r := sv.call("search_code", query))) < want and time.monotonic() - t < limit:
            time.sleep(0.2)
        return n == want, time.monotonic() - t, r
    with lab.server(binary, args(dump=root), ws / "edit" / "calm") as sv:
        fine, calm, r = wait(sv, 30)  # сколько первая сборка длится на этой машине без правок
    lab.add("startup.calm", "После первой сборки поиск находит всё, что есть в файлах", fine, cause="answer-wrong", expected=f"с совпадениями: {want}", actual=f"через {calm:.0f} с: {r.get('text', '')[:400]}", **kw)
    if not fine:  # без исправного поиска правка ничего не покажет
        lab.add("startup.edit", "Правка файла во время первой сборки не отключает поиск", None, cause="startup-stall", expected="сначала должна пройти startup.calm", **kw)
        return
    with lab.server(binary, args(dump=root), ws / "edit" / "cache") as sv:
        t = time.monotonic()
        while time.monotonic() - t < calm:  # столько длится сборка: хотя бы одна правка в неё попадёт, а вторая сборка пройдёт спокойно
            write(root, {M: m.M_COMMON + f"\n// правка во время запуска {time.monotonic()}\n"})
            time.sleep(0.02)
        up, spent, r = wait(sv, 40)  # с последним вызовом, а он ждёт до 10 с, меньше минуты: через минуту поиск включился бы и при ошибке
        re_dump = sv.call("reload_dump", {})
    lab.add("startup.edit", "Правка файла во время первой сборки не отключает поиск", up, cause="startup-stall", expected=f"поиск через несколько секунд, как обещает сообщение, находит столько же строк, сколько без правок: {want}",
            actual=f"через {spent:.0f} с после последней правки: {r.get('text', '')[:400]}\nreload_dump: {re_dump['text'][:300]}", at="dump/open_index.go:150", **kw)


# ─────────────────────────── раскладки папок ────────────────────────────────

def layouts(lab: Lab, binary: Path, args: Any, ws: Path) -> None:
    plain, ext = m.dump_files(), m.extension_files()
    sets = {
        "ext": ("расширение в подпапке extensions", {**plain, **{f"extensions/Доработки/{k}": v for k, v in ext.items()}}),  # не ext: в Windows и macOS это та же папка, что Ext выгрузки
        "side": ("рядом cf и cfe", {**{f"cf/{k}": v for k, v in plain.items()}, **{f"cfe/Доработки/{k}": v for k, v in ext.items()}}),
        "wrap": ("папка выше выгрузки", {f"src/cf/{k}": v for k, v in plain.items()}),
        "empty": ("пустая папка", {"readme.txt": "пусто"}),
    }
    for key, (title, files) in sets.items():
        root = write(ws / "lay" / key, files)
        with lab.server(binary, args(dump=root), ws / "lay" / f"cache_{key}") as sv:
            ready(sv, 8)
            say = lambda tool, a: {"tool": tool, "args": a}  # noqa: E731
            if key in ("ext", "side"):
                r = sv.call("search_code", {"query": "МаркерРасширения", "mode": "exact", "namespace": "ext"})
                lab.add(f"layout.{key}.extension", f"{title}: модуль расширения найден под именем расширения", "ext.Доработки." in r["text"], tool="search_code", param="namespace", area="index", cause="layout-extension", call=say("search_code", {"query": "МаркерРасширения", "mode": "exact", "namespace": "ext"}),
                        expected="модуль ext.Доработки.…", actual=r["text"][:500], table=T)
                r = sv.call("search_code", {"query": "ОкруглитьСумму(Значение)", "mode": "exact", "category": "ОбщийМодуль"})
                two = sorted(p for p, t in files.items() if p.endswith("CommonModules/ОбщегоНазначения/Ext/Module.bsl"))
                lab.add(f"layout.{key}.both", f"{title}: одноимённые модули конфигурации и расширения не слились", len(two) == 2 and sorted(files_of(r["text"])) == two, tool="search_code", area="index", cause="layout-extension", call=say("search_code", {"query": "ОкруглитьСумму(Значение)", "mode": "exact"}),
                        expected="два файла: в конфигурации и в расширении", actual=r["text"][:700], table=T)
            for tool, a in ROOTED[:0 if key == "ext" else 2 if key == "side" else 3]:    # ext сверяет combined, а форму у side - проверка ниже
                r = sv.call(tool, a)
                good = "пуст или недоступен" in r["text"] or r["kind"] == "refusal" and bool(re.search(r"--dump|Configuration\.xml|каталог|папк|directory", r["text"]))
                exp = "сказано, что объектов не видно, или отказ с советом указать папку с Configuration.xml"
                lab.add(f"layout.{key}.{tool}", f"{title}: {tool}", good, tool=tool, area="answer", cause="wrong-root", sev="major" if r["kind"] == "ok" else "minor", call=say(tool, a), expected=exp, actual=r["text"][:700], table="Configuration.xml")
            if key == "side":
                r = sv.call("get_form_structure", {"object_type": "Document", "object_name": "ЗаказПокупателя"})
                lab.add("layout.side.form_owner", "Форма расширения не выдаётся за форму конфигурации", r["kind"] != "ok" or "Доработки" in r["text"] or "расширени" in r["text"], tool="get_form_structure", area="answer", cause="form-owner", sev="minor", call=say("get_form_structure", {"object_type": "Document", "object_name": "ЗаказПокупателя"}),
                        expected="сказано, что форма взята из расширения Доработки, а формы самой конфигурации не прочитаны", actual=r["text"][:500], table="XML форм")


# ─────────────────────────── протокол ───────────────────────────────────────

def protocol(lab: Lab, binary: Path, args: Any, ws: Path) -> None:
    root = ws / "dump"
    sv = Server(binary, args(dump=root), ws / "proto")
    ready(sv)
    lab.check(sv)
    t = time.monotonic()
    code = sv.close()
    spent = time.monotonic() - t
    lab.add("server.exit", "Клиент закрыл ввод: сервер завершается с кодом 0", code == 0 and spent < 6, crash=code not in (0, 1) and spent < 8, area="tool", sev="major", cause="server-exit", expected="код 0 не позже чем через 6 с", actual=f"код {code}, {spent:.1f} с")
    lab.add("server.stderr", "В stderr ничего лишнего", not (ws / "proto" / "stderr.txt").read_text(encoding="utf-8", errors="replace").strip(), area="tool", sev="minor", cause="server-noise", expected="пустой stderr при работе через клиента", actual=(ws / "proto" / "stderr.txt").read_text(encoding="utf-8", errors="replace")[:600])
    start = len(lab.fake.log)
    with lab.server(binary, [*args(base=lab.fake.url("ok")), "--user", "Иван", "--password", "п:а"], ws / "auth") as sv:
        sv.call("get_configuration_info", {})
    want = "Basic " + base64.b64encode("Иван:п:а".encode()).decode()
    got = {r["auth"] for r in lab.fake.log[start:]}
    lab.add("contract.auth", "Логин и пароль уходят в 1С", got == {want}, area="contract", sev="crit", cause="auth", expected="заголовок Authorization: Basic с логином и паролем в UTF-8", actual=str(got), table="1С: configuration")
    dead = [n for n, s in lab.stands.items() if not s.alive]
    lab.add("server.alive", "Все серверы пережили проверки", not dead and not lab.fallen, area="tool", sev="crit", cause="server-down", expected="все процессы живы", actual="завершились: " + "\n".join([*(f"{d}: {lab.stands[d].tail(600)}" for d in dead), *lab.fallen]))
    noise = [x for s in lab.stands.values() for x in s.noise]
    lab.add("server.stdout", "В stdout только сообщения протокола", not noise, area="tool", sev="crit", cause="server-noise", expected="строки JSON-RPC", actual="\n".join(noise[:5]))
