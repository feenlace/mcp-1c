"""Ноль, отрицательное число, пустая строка и явное значение по умолчанию; имена инструментов в описаниях; внутренности программы в отказах. Сервер не нужен."""

from __future__ import annotations

import itertools
import json
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from typing import Any, Callable

import scan
import test_whole as w
from m1c import checks, index_checks, report
from m1c.causes import CAUSES
from m1c.lab import Answer, Lab

failed = w.Sweep("test_correct_answers_pass").failed


def tool(required: tuple[str, ...] = (), text: str = "", **params: dict) -> dict:
    return {"description": text, "inputSchema": {"required": list(required), "properties": params}}


SCHEMA = {
    "execute_query": tool(("query",), query={"type": "string"}, limit={"type": "integer", "description": "Строк выдачи (по умолчанию 100, максимум 1000)."}, include_references={"type": "boolean", "description": "Отдельный массив. По умолчанию false."}),
    "validate_query": tool(("query",), query={"type": "string"}),
    "metadata_summary": tool(("kind",), kind={"type": "string"}, name={"type": "string"}, predefined_limit={"type": "integer", "default": 50, "minimum": 1}, predefined_offset={"type": "integer", "default": 0, "minimum": 0}),
}
Reply = tuple[str, str]


def right(name: str, args: dict) -> Reply:
    """Верный сервер: неположительный limit заменяется значением по умолчанию, остальное негодное отклоняется с именем параметра."""
    for p in SCHEMA[name]["inputSchema"]["required"]:
        if not args.get(p):
            return "refusal", f"не задан {p}"
    if name == "execute_query":
        limit = args.get("limit") or 0
        n = min(limit if limit > 0 else 100, 150)
        return "ok", "\n".join(["## Результат запроса", "", f"показано строк: {n}", "", "| Имя |", "|---|", *(f"| строка {i} |" for i in range(n))])
    if name == "validate_query":
        return "ok", "## Результат проверки\n\n✅ Запрос корректен.\n"
    at, n = args.get("predefined_offset", 0), args.get("predefined_limit", 50)
    for p, v, low in (("predefined_offset", at, 0), ("predefined_limit", n, 1)):
        if v < low:
            return "protocol", f"-32602: {p} не может быть меньше {low}"
    return "ok", framed({"kind": args["kind"], "predefined": {"items": ["А", "Б", "В"][at:at + n], "total": 3, "offset": at, "limit": n}})


def framed(data: dict) -> str:
    return f"# Сводка\n\n```json\n{json.dumps(data, ensure_ascii=False, indent=2)}\n```"


def added(text: str, new: dict) -> str:
    """Тот же ответ с новыми полями впереди."""
    return framed({**new, **json.loads(text.split("```json\n")[1].rstrip("`"))})


def edge_lab(change: Callable[[str, dict, Reply], Reply]) -> Lab:
    lab = Lab(None, [])
    lab.schema = SCHEMA

    def call(stand: str, name: str, args: Any = None, **_: Any) -> Answer:
        kind, text = change(name, args, right(name, args))
        return Answer(stand, name, args, {"kind": kind, "text": text, "ms": 0}, [])
    lab.call = call  # type: ignore[method-assign]
    for name in SCHEMA:
        checks.edges(lab, name)
    return lab


def bad(change: Callable[[str, dict, Reply], Reply]) -> dict[str, str]:
    """Какие проверки не прошли, когда верный ответ изменён, и что они сообщили."""
    return {c["id"]: c["actual"] for c in edge_lab(change).checks if c["status"] == "fail"}


def when(param: str, value: Any, change: Callable[[dict, Reply], Reply]) -> Callable[[str, dict, Reply], Reply]:
    """Изменить ответ, только когда параметр передан с этим значением."""
    return lambda name, args, r: change(args, r) if param in args and args[param] == value and type(args[param]) is type(value) else r


class Edges(unittest.TestCase):
    def test_right_answers_pass(self) -> None:
        n = itertools.count()
        note = lambda line: lambda name, args, r: (r[0], f"{r[1]}\n{line(args)}") if name == "execute_query" and r[0] == "ok" else r  # noqa: E731
        field = lambda new: lambda name, args, r: (r[0], added(r[1], new(args))) if "```json" in r[1] else r  # noqa: E731
        for what, change in {
            "без изменений": lambda name, args, r: r,
            "пояснение к негодному пределу": note(lambda args: "Число строк задано неверно, взято значение по умолчанию." if (args.get("limit") or 1) < 0 else ""),
            "пояснение без предела": note(lambda args: "" if "limit" in args else "Предел не задан, взято значение по умолчанию."),
            "параметры названы в ответе": note(lambda args: f"- limit: {args.get('limit', 'не задан')}, include_references: {args.get('include_references')}, query: {args['query']}"),
            "время в каждом ответе": note(lambda args: f"Запрос выполнен за {next(n)} мс"),
            "свой номер у каждого ответа": field(lambda args: {"request": {"id": next(n)}}),
            "отбор повторён в ответе": field(lambda args: {"selection": args}),
            "предупреждение": field(lambda args: {"warnings": ["Пустое имя не учтено."] if args.get("name") == "" else []}),
            "весь ответ - JSON в одну строку": lambda name, args, r: (r[0], json.dumps({**json.loads(r[1].split("```json\n")[1].rstrip("`")), "selection": args})) if "```json" in r[1] else r,
            "отказ вместо замены": lambda name, args, r: ("refusal", "limit должен быть больше нуля") if name == "execute_query" and args.get("limit", 1) < 1 else r,
            "отказ без имени тот же, что без параметра": lambda name, args, r: ("refusal", "данных не хватает") if name == "execute_query" and not args.get("query") else r,
            **{f"пустой отбор: {line}": lambda name, args, r, line=line: (r[0], r[1].replace("# Сводка", f"# Сводка\n\n{line}")) if name == "metadata_summary" and args.get("name") == "" else r
               for line in ("Пустое имя не учтено", "Фильтр пуст: показано всё", "> Фильтр пуст, показано всё", "**Примечание:** показано всё", "ℹ️ Показаны все записи",
                            "> **Примечание:** отбор пустой, показано всё", "⚠️ **Внимание:** отбор пустой", "> ℹ️ Отбор пустой", "_Отбор пустой_", "*Отбор пустой, показано всё*")},
            "подсказка вместо данных": when("query", "", lambda args, r: ("ok", "## Нет запроса\n\nУкажите текст в query:\n\n| Пример |\n|---|\n| ВЫБРАТЬ 1 |")),
            "таблица примера без заголовка раздела": when("query", "", lambda args, r: ("ok", "Укажите текст в query:\n\n| Пример |\n|---|\n| ВЫБРАТЬ 1 |")),
            "черта в подсказке": when("query", "", lambda args, r: ("ok", "Укажите в query текст, например ВЫБРАТЬ 'А | Б'.")),
        }.items():
            with self.subTest(what):
                self.assertEqual(bad(change), {})

    def test_wrong_answers_are_noticed(self) -> None:
        rows = lambda n: lambda args, r: right("execute_query", {**args, "limit": n})  # noqa: E731
        more = lambda text: lambda args, r: (r[0], r[1] + text)  # noqa: E731
        first = lambda args, r: right("metadata_summary", {"kind": args["kind"]})  # noqa: E731
        for what, change, want in (
                ("ноль снимает предел", when("limit", 0, rows(150)), {"execute_query.limit.edge.zero"}),
                ("на минус единицу одна строка", when("limit", -1, rows(1)), {"execute_query.limit.edge.negative"}),
                ("отказ без имени", when("limit", -1, lambda args, r: ("refusal", "внутренняя ошибка")), {"execute_query.limit.edge.negative"}),
                ("пустой запрос выполнен", when("query", "", lambda args, r: right("execute_query", {"query": "ВЫБРАТЬ 1"})), {"execute_query.query.edge.empty", "validate_query.query.edge.empty"}),
                ("отказ не о том", when("query", "", lambda args, r: ("refusal", "В базе нет таких данных.")), {"execute_query.query.edge.empty", "validate_query.query.edge.empty"}),
                ("пустой вид принят", when("kind", "", lambda args, r: right("metadata_summary", {**args, "kind": "configuration"})), {"metadata_summary.kind.edge.empty"}),
                ("пустое имя - это имя", when("name", "", lambda args, r: ("refusal", "объект не найден")), {"metadata_summary.name.edge.empty"}),
                ("запрет схемы не действует", when("predefined_offset", -1, first), {"metadata_summary.predefined_offset.edge.negative"}),
                ("допустимый ноль отклонён", when("predefined_offset", 0, lambda args, r: ("refusal", "predefined_offset неверен")), {"metadata_summary.predefined_offset.edge.zero", "metadata_summary.predefined_offset.default"}),
                ("действует не то значение", when("limit", 100, rows(50)), {"execute_query.limit.default"}),
                *((f"пустой отбор добавил {line}", when("name", "", lambda args, r, line=line: (r[0], r[1].replace("# Сводка", f"# Сводка\n\n{line}"))), {"metadata_summary.name.edge.empty"})
                  for line in ("- Лишняя запись", "> - Лишняя запись", "• Лишняя запись", "+ Лишняя запись", "| Лишняя | строка |", "> | Лишняя | строка |", "## Лишний раздел", "**Склад** (Склад) - Строка", "лишнее")),
                ("пустой отбор потерял запись", when("name", "", lambda args, r: (r[0], r[1].replace('"Б",', "").replace("# Сводка", "# Сводка\n\nПустое имя не учтено"))), {"metadata_summary.name.edge.empty"}),
                ("другое число во фразе", when("limit", 0, lambda args, r: (r[0], r[1].replace("показано строк: 100", "показано строк: 7"))), {"execute_query.limit.edge.zero"}),
                ("отказ о другом параметре", when("query", "", lambda args, r: ("refusal", "execute_query: не задан query_text")), {"execute_query.query.edge.empty", "validate_query.query.edge.empty"}),
                ("подсказка о другом инструменте", when("query", "", lambda args, r: ("ok", "Укажите текст для execute_query.")), {"execute_query.query.edge.empty", "validate_query.query.edge.empty"}),
                ("лишнее в тексте", when("include_references", False, more("\nzz_default")), {"execute_query.include_references.default"}),
                ("лишнее поле", when("predefined_limit", 50, lambda args, r: (r[0], added(r[1], {"zz_note": "zz_default"}))), {"metadata_summary.predefined_limit.default"})):
            with self.subTest(what):
                self.assertEqual({*bad(change)}, want)
        self.assertEqual(bad(when("include_references", False, more("\nzz_default"))), {"execute_query.include_references.default": "другие строки: zz_default"})    # названо само отличие, а не весь ответ

    def test_empty_query_data_stops_release(self) -> None:
        before = report.build(edge_lab(lambda name, args, reply: reply), {}, Path("."), "1.0.0", "", 0)
        recovered = report.build(edge_lab(when("query", "", lambda args, reply: ("ok", "Укажите текст в query."))), {}, Path("."), "1.2.0-local", "", 0)
        _, rows = right("execute_query", {"query": "ВЫБРАТЬ 1", "limit": 1})
        for tool, text in (
            ("execute_query", rows),
            ("execute_query", "## Результат запроса (показано строк: 0)\n\nНет данных.\n"),
            ("execute_query", "| Поле |\n|---|\n| 1 |"),
            ("execute_query", '```json\n{"rows": [[1]]}\n```'),
            ("validate_query", "## Результат проверки\n\n✅ Запрос корректен.\n"),
            ("validate_query", "## Результат проверки\n\n❌ Запрос содержит ошибки. 1С не передала подробности.\n"),
            ("validate_query", '## Результат проверки\n\n❌ Запрос содержит ошибки:\n\n- {(1, 9)}: Синтаксическая ошибка "ОШИБКА"\n'),
        ):
            with self.subTest(tool=tool, text=text):
                def data(name, args, reply):
                    return ("ok", f"Указан параметр query.\n\n{text}") if name == tool and args.get("query") == "" else reply  # noqa: B023

                cid = f"{tool}.query.edge.empty"
                after = report.build(edge_lab(data), {}, Path("."), "1.1.0-local", "", 0)
                again = report.build(edge_lab(data), {}, Path("."), "1.1.0-local", "", 0)
                diff = report.compare(after, before)
                self.assertEqual(diff["regressed"], [cid])
                self.assertEqual(diff["appeared"], [])
                report.confirm(after, again, before)
                self.assertEqual(scan.stops(after, before, report.compare(after, before), []), ([], {cid: "работало и перестало"}))
                diff = report.compare(recovered, after)
                self.assertEqual(diff["fixed"], [cid])
                self.assertEqual(scan.stops(recovered, after, diff, []), ([], {}))

    def test_default_limit_is_reached(self) -> None:
        """Находок больше, чем показывают без limit: иначе другое значение по умолчанию осталось бы незамеченным."""
        found = sum("если" in x.lower() for path, text in index_checks.random_dump().items() if path.endswith(".bsl") for x in index_checks.lines(text))
        self.assertGreater(found, 50)

    def test_promised_value(self) -> None:
        modes = {"type": "string", "enum": ["smart", "regex", "exact"]}
        for spec, want in (({"type": "integer", "default": 50, "description": "по умолчанию 20"}, 50), ({"type": "integer", "description": "Сколько строк (по умолчанию 100, максимум 1000)"}, 100), ({"type": "integer", "description": "По умолчанию: 0."}, 0),
                           ({"type": "integer", "description": "по умолчанию 1 000 строк"}, None), ({"type": "integer", "description": "По умолчанию без предела, но не больше 500"}, None), ({"type": "integer"}, None),
                           ({"type": "boolean", "description": "По умолчанию false."}, False), ({**modes, "description": "smart - по словам (по умолчанию). regex - выражение."}, "smart"),
                           ({**modes, "description": "smart - по словам, exact - подстрока (по умолчанию)."}, "exact"), ({**modes, "description": "Режим, по умолчанию regex"}, "regex"), ({**modes, "description": "Режим поиска"}, None)):
            with self.subTest(spec.get("description")):
                self.assertEqual(checks.promised(spec), want)

    def test_unnamed_default_does_not_fail(self) -> None:
        """Из описания убрали значение по умолчанию: сверять нечего, но проверка остаётся, иначе сравнение версий было бы неполным."""
        lab = Lab(None, [])
        lab.schema = {"execute_query": tool(limit={"type": "integer"})}
        lab.call = lambda stand, name, args=None, **_: Answer(stand, name, args, {"kind": "ok", "text": "нет", "ms": 0}, [])  # type: ignore[method-assign]
        checks.edges(lab, "execute_query")
        self.assertEqual([(c["status"], bool(c.get("note"))) for c in lab.checks if c["id"] == "execute_query.limit.default"], [("pass", True)])

    def test_nothing_is_written(self) -> None:
        """Необязательные параметры инструментов записи с пустым значением не вызываются: файл был бы записан."""
        asked, lab = [], Lab(None, [])
        lab.schema = {"help_add": tool(("mode",), mode={"type": "string"}, html={"type": "string"}, overwrite={"type": "boolean"})}
        lab.call = lambda stand, name, args=None, **_: asked.append(args) or Answer(stand, name, args, {"kind": "refusal", "text": "mode", "ms": 0}, [])  # type: ignore[method-assign]
        checks.edges(lab, "help_add")
        self.assertEqual([a.get("mode") for a in asked], [None, ""])

    def test_answers_are_compared_with_the_same_reference(self) -> None:
        """Общая сверка считает эталон для пустой строки и неположительного предела так же, как без них."""
        found = 0
        for c in w.Sweep.CALLS:
            for more in ({"limit": 0}, {"limit": -1}, {"object_type": ""}, {"path": ""}):
                if not {*more} & {*c["args"]} and ("limit" not in more or c["tool"] in ("execute_query", "get_event_log", "search_code")):
                    found += 1
                    self.assertEqual(failed({**c, "args": {**c["args"], **more}}), set(), (c["tool"], c["args"], more))
        self.assertGreater(found, 20)


class Descriptions(unittest.TestCase):
    def ghosts(self, text: str, instructions: str = "") -> dict[str, str]:
        lab = Lab(None, [])
        lab.schema = {"search_code": tool(text=text, object_type={"type": "string"}, find_all={"type": "boolean"}), "count_records": tool(period={"type": "object", "properties": {"field": {"description": text}}})}
        lab.stands = {"dump": SimpleNamespace(info={"instructions": instructions})}  # type: ignore[dict-item]
        checks.described(lab)
        return {c["id"]: c["actual"] for c in lab.checks if c["status"] == "fail"}

    def test_existing_names(self) -> None:
        for text in ("Для числа записей вызови count_records.", "Инструмент search_code ищет код.", "Вызовите инструмент с object_type=Catalog.", "С find_all=true ответ полный.", "Ответ содержит object_counts, url_templates и warnings.", "Режим all_of ищет в теле метода.", "Адрес http://host/get_report?find_all=1", ""):
            with self.subTest(text):
                self.assertEqual(self.ghosts(text, text), {})

    def test_missing_names(self) -> None:
        """Новое имя, имя с опечаткой и инструмент, который из программы убрали."""
        for text, name in (("Подробности даёт инструмент `get_zz_missing`, глубину задаёт параметр `zz_depth`.", "get_zz_missing"), ("Сначала вызови code_search.", "code_search"), ("Имена полей бери из get_object_struct", "get_object_struct"),
                           ("Сводку даёт metadata_summary.", "metadata_summary")):
            with self.subTest(text):
                self.assertEqual(self.ghosts(text), {"search_code.description.tools": name, "count_records.description.tools": name})
                self.assertEqual(self.ghosts("", text), {"instructions.tools": name})


    def test_tool_named_like_a_parameter(self) -> None:
        """object_type - параметр search_code, но инструмента с таким именем нет."""
        for text in ("Дальше нужен инструмент `object_type`.", "Сначала вызови object_type.", "Вызовите `object_type`.", "Use the tool object_type.", "Вызывайте object_type.", "Нужно вызвать `object_type`.", "Есть инструмент **object_type**.", "Проверьте инструментом object_type.",
                     "Для вызова инструмента `object_type` выберите вид.", "После вызова инструмента `object_type` прочтите ответ."):
            with self.subTest(text):
                self.assertEqual(self.ghosts("", text), {"instructions.tools": "object_type"})
        for text in ("При вызове object_type обязателен.", "У этого инструмента object_type обязателен.", "В этом инструменте object_type обязателен.", "Параметры инструмента object_type и name обязательны.",
                     "Передайте инструменту object_type.", "Этот инструмент object_type не проверяет.", "In this tool object_type is required.", "Вызовите object_type=Catalog.", "Каждый инструмент object_type понимает на двух языках.", "Инструмент search_code принимает object_type.", "Параметр object_type - вид объекта.",
                     "Для вызова инструмента передайте параметр `object_type`.", "Для вызова инструмента `object_type` = Catalog.", "После вызова инструмента `search_code` прочтите `object_type`.",
                     "Для вызова инструмента `object_type` обязателен.", "Для вызова инструмента `object_type` и `name` обязательны."):
            with self.subTest(text):
                self.assertEqual(self.ghosts("", text), {})


class Internals(unittest.TestCase):
    def bad(self, text: str, kind: str = "refusal") -> set[str]:
        lab = Lab(None, [])
        lab.schema = {"search_code": tool(), "count_records": tool()}
        lab.calls = {k: Answer("dump", "search_code", {}, {"kind": k, "text": t, "ms": 0}, []) for k, t in ((kind, text), ("protocol" if kind == "refusal" else "refusal", "не задан query"))}
        checks.internals(lab)
        self.assertEqual(len(lab.checks), 2)
        return {c["id"] for c in lab.checks if c["status"] == "fail"}

    def test_program_is_not_shown(self) -> None:
        for text in ("panic: runtime error: index out of range [3] with length 3", "goroutine 17 [running]:\nmain.main()", "сбой в tools/search.go:214", "C:\\src\\dump\\index.go: не открыт", "cannot unmarshal number into Go struct field searchCodeInput.query of type string",
                     "json: cannot unmarshal array into Go value of type map[string][]string", "неверно поле queryLimitInput.query", "неверно поле BSLHelpInput.query", "нет данных в dump.MetadataExchangeContent", "*json.SyntaxError"):
            for kind in ("refusal", "protocol"):
                with self.subTest(text, kind=kind):
                    self.assertEqual(self.bad(f"## Нет\n\n❌ {text}\n", kind), {"search_code.internals"})

    def test_usual_text(self) -> None:
        for text in ("не задан query", "-32602: в аргументе limit должно быть целое число", "Модуль main.goal не найден", "Инструмент tools.size не найден", "{Обработка.Модуль(12)}: HTTPServiceRequest не определён", "Свойство HTTPRequest.Headers не найдено", "Свойство HTTPRequest.host не найдено", "Файл dump.xml не найден", "Файл dump.XML не найден", "Нет папки D:\\dump.Prod", "BSLHelpInput не найден", "invalid character '<' looking for beginning of value",
                     "см. https://pkg.go.dev/regexp/syntax"):
            with self.subTest(text):
                self.assertEqual(self.bad(text), set())
        self.assertEqual(self.bad("### `main.go`\npanic: из кода конфигурации", "ok"), set())    # в удачном ответе может быть любой текст

    def test_long_refusal_is_fast(self) -> None:
        started = time.monotonic()
        for text in ("A" * 200_000, "a" * 200_000, "a.b_" * 50_000, "x " * 100_000):
            self.bad(text)
            self.assertEqual(Descriptions().ghosts(text), {})
        self.assertLess(time.monotonic() - started, 5)


class Causes(unittest.TestCase):
    def test_every_cause_is_described(self) -> None:
        for key in ("edge-value", "default-wrong", "internals", "ghost-tool"):
            self.assertIn(key, CAUSES)


if __name__ == "__main__":
    unittest.main()
