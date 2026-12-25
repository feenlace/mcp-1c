"""Сверка ответов целиком: любая порча записи в ответе должна быть видна. Сервер не нужен."""

from __future__ import annotations

import contextlib
import copy
import json
import re
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from typing import Any, Iterator
from unittest import mock

from m1c import index_checks, model as m, sweep, truth, whole
from m1c.lab import Answer, Lab


def spoiled(value: Any) -> Iterator[Any]:
    """Каждая копия испорчена в одном месте: другое значение, лишняя, повторная или потерянная запись."""
    if isinstance(value, dict):
        for k, v in value.items():
            yield from ({**value, k: x} for x in spoiled(v))
    elif isinstance(value, list):
        if value:
            yield from ([*value, copy.deepcopy(value[-1])], value[:-1], [*value, "Чужой"])
        for i, v in enumerate(value):
            yield from ([*value[:i], x, *value[i + 1:]] for x in spoiled(v))
    else:
        yield not value if isinstance(value, bool) else value + 1 if isinstance(value, int) else f"{value}Чужой"


def told(want: Any) -> Any:
    """Ответ, который назвал всё, что мог."""
    if isinstance(want, truth.Maybe):
        return told(want.value)
    if isinstance(want, dict):
        return {k: told(v) for k, v in want.items()}
    return [told(v) for v in want] if isinstance(want, list) else want


def untold(want: Any) -> Any:
    """Ответ без необязательных сведений."""
    if isinstance(want, dict):
        return {k: untold(v) for k, v in want.items() if not isinstance(v, truth.Maybe)}
    return [untold(v) for v in want] if isinstance(want, list) else want


class Whole(unittest.TestCase):
    def every(self, want: dict) -> None:
        full = json.loads(json.dumps(told(want)))
        for good in (full, untold(want)):
            self.assertEqual(truth.gaps(good, want), [])
        self.assertEqual(truth.silent(full, want), [])
        count = 0
        for got in spoiled(full):
            count += 1
            self.assertTrue(truth.gaps(got, want), got)
        self.assertGreater(count, 5)

    def test_every_summary(self) -> None:
        for o in m.OBJECTS:
            with self.subTest(o.ru):
                self.every(truth.summary(o))
        self.every(truth.configuration())
        self.every(truth.subsystem(["Продажи", "Розница"]))

    def test_every_subscription(self) -> None:
        for kind, name, count in (("Document", "ЗаказПокупателя", 2), ("Catalog", "Контрагенты", 2), ("Catalog", "Склады", 1), ("InformationRegister", "ЦеныНоменклатуры", 1), ("ChartOfAccounts", "Хозрасчетный", 0)):
            with self.subTest(name):
                want = truth.subscriptions(m.BY_NAME[kind, name])
                self.assertEqual(want["count"], count)
                self.every(want)

    def test_empty_and_new_fields(self) -> None:
        """Пустой раздел сервер не показывает, а новое поле или столбец видны в сравнении версий и ошибкой не считаются."""
        self.assertEqual(truth.gaps({"name": "А"}, {"name": "А", "forms": []}), [])
        self.assertEqual(truth.gaps({"name": "А", "recalculations": ["Б"]}, {"name": "А"}), [])
        self.assertEqual(truth.gaps({"attributes": [{"name": "А", "synonym": "Б"}]}, {"attributes": [{"name": "А"}]}), [])
        self.assertEqual(truth.columns([("Имя", "Команда", "Тип"), ("А", "Б", "В")], "Имя", "Тип"), [("А", "В")])
        self.assertEqual(truth.columns([("Имя", "Тип"), ("А", "В")], "Имя", "Заголовок"), [("нет столбцов", "Заголовок")])
        self.assertTrue(truth.gaps({"name": "А", "forms": ["Б"]}, {"name": "А", "forms": []}))
        want = {"name": "А", "columns": [], "attributes": [{"name": "Б", "synonym": truth.Maybe("В")}, {"name": "Г", "synonym": truth.Maybe("")}]}
        self.assertTrue(truth.gaps({"name": "А", "columns": [{"name": "Д"}], "attributes": untold(want["attributes"])}, want))
        self.assertEqual(truth.silent(untold(want), want), ["attributes[0].synonym"])
        self.assertTrue(truth.gaps({"n": True}, {"n": 1}))

    def test_unshown_parts(self) -> None:
        o = m.BY_NAME["ChartOfAccounts", "Хозрасчетный"]
        rest = {"attributes": [{"name": "Комментарий", "types": [], "synonym": "Комментарий"}]}
        unshown = lambda **d: truth.unshown(o, {**rest, **d})  # noqa: E731
        both = ["unsupported child node: AccountingFlag", "unsupported child node: ExtDimensionAccountingFlag"]
        self.assertEqual(unshown(warnings=both), [])
        self.assertEqual(unshown(accounting_flags=[{"name": "Количественный"}], warnings=both[1:]), [])
        named = [both[0] + ": Количественный", both[1] + ": Суммовой"]
        for good in (named, [named[0], both[1]], [*both, "unsupported complex property: Synonym"]):
            self.assertEqual(unshown(warnings=good), [], good)
        for bad in ([], both[:1], both + both[:1], named + both[:1], named + named[:1], [both[0] + ": Суммовой", both[1]], [*both, "unsupported child node: Attribute"], [*both, "unsupported complex property: Code"]):
            self.assertTrue(unshown(warnings=bad), bad)
        for count, right in ((3, True), (4, False)):    # синоним объекта и двух признаков не показан, у реквизита показан
            self.assertEqual(not unshown(warnings=[*both, *["unsupported complex property: Synonym"] * count]), right, count)

    def test_property_is_shown_or_warned_about(self) -> None:
        """Предупреждение о свойстве, которое ответ показал, ложное: и у объекта, и у его части."""
        for kind, name, key in (("DocumentJournal", "ЖурналПродаж", "References"), ("Document", "ЗаказПокупателя", "BasedOn"), ("CommonAttribute", "Филиал", "Content"), ("Catalog", "Контрагенты", "Type"), ("DocumentJournal", "ЖурналПродаж", "Synonym")):
            o = m.BY_NAME[kind, name]
            d = told(truth.summary(o))
            with self.subTest(f"{o.ru}: {key}"):
                self.assertEqual(truth.unshown(o, d), [])
                self.assertTrue(truth.unshown(o, {**d, "warnings": [f"unsupported complex property: {key}"]}))
        o, note = m.BY_NAME["Sequence", "Партии"], "unsupported complex property: Documents"
        d = told(truth.summary(o))
        del d["reference_lists"]["Documents"]
        self.assertEqual(truth.unshown(o, {**d, "warnings": [note]}), [])
        self.assertTrue(truth.unshown(o, {**d, "warnings": [note, note]}))

    def test_new_sections(self) -> None:
        """Чужое имя рядом с верным синонимом, чужие ссылки и лишняя запись видны, как только раздел появился в ответе."""
        for kind, name, key in (("ChartOfAccounts", "Хозрасчетный", "accounting_flags"), ("Task", "ЗадачаИсполнителя", "addressing_attributes"), ("DocumentJournal", "ЖурналПродаж", "columns"), ("CalculationRegister", "Начисления", "recalculations")):
            o = m.BY_NAME[kind, name]
            want = truth.summary(o)
            self.assertTrue(told(want)[key], o.ru)
            self.assertIn(key, truth.silent(untold(want), want))
            self.assertTrue(truth.unshown(o, untold(want)), "части нет ни в разделе, ни в предупреждениях")

    def test_subsystem_properties(self) -> None:
        path = ["Продажи", "Розница"]
        rows = told(truth.subsystem(path))["properties"]
        self.assertEqual([x["name"] for x in rows], ["Synonym.ru", "Comment", "IncludeInCommandInterface", "Explanation"])
        more = [*rows, {"name": "UseOneCommand", "value": "false"}]
        more = [more[i] for i in (0, 1, 2, 4, 3)]
        gaps = lambda got: truth.gaps(got, truth.subsystem(path, got)["properties"])  # noqa: E731
        self.assertEqual((gaps(rows), gaps(more)), ([], []))
        for bad in (rows[1:], rows + rows[:1], rows[::-1], [*rows, {"name": "Чужое", "value": ""}], [{**rows[0], "value": "Чужой"}, *rows[1:]], [{**x, "value": "true"} if x["name"] == "UseOneCommand" else x for x in more]):
            self.assertTrue(gaps(bad), bad)
        self.assertEqual(truth.silent({}, truth.subsystem(path)), ["properties"])

    def test_search_during_the_first_build(self) -> None:
        """Правка во время первой сборки: поиск, который не работает и без правок, исправным не считается."""
        good, empty = ({"kind": "ok", "text": f"с совпадениями: {n}"} for n in (602, 0))
        refusal = {"kind": "refusal", "text": "индекс не построен"}
        for calm, edited, want in ((good, good, "pass"), (good, empty, "fail"), (good, refusal, "fail"), (empty, empty, "fail"), (refusal, refusal, "fail")):
            lab, clock = Lab(None, []), iter(range(10_000))
            lab.server = lambda b, a, cache: contextlib.nullcontext(SimpleNamespace(call=lambda tool, q: calm if cache.name == "calm" else edited if tool == "search_code" else good))
            with mock.patch.object(index_checks, "time", SimpleNamespace(monotonic=lambda: next(clock), sleep=lambda s: None)), tempfile.TemporaryDirectory() as tmp:
                index_checks.startup_edit(lab, Path("нет"), lambda **kw: [], Path(tmp))
            self.assertEqual(lab.checks[-1]["status"], want, (calm["text"], edited["text"]))

    def test_tables(self) -> None:
        text = "| А | Б |\n|---|---|\n| 1 | x\\|y |\n\nтекст\n\n| В |\n|:-:|\n| 2 |\n"
        self.assertEqual(truth.tables(text), [[("А", "Б"), ("1", "x|y")], [("В",), ("2",)]])

    def test_fragments(self) -> None:
        path = "CommonModules/РаботаСЗаказами/Ext/Module.bsl"
        rows = truth.FILES[path].splitlines()
        self.assertTrue(whole.holds(path, 2, "\n".join(rows[:4])))
        self.assertFalse(whole.holds(path, 9, "\n".join(rows[:4])))
        self.assertFalse(whole.holds(path, 2, "\n".join([rows[0], "\tЧужая строка", *rows[2:4]])))

    def test_answers_of_the_wrong_shape(self) -> None:
        """Ответ не той формы роняет одну проверку, а не весь раздел."""
        lab = Lab(None, [])
        lab.args["proj"] = ["--project-root", "."]
        lab.call = lambda stand, tool, args=None, **_: Answer(stand, tool, args, {"kind": "ok", "text": "не то", "ms": 0}, [])  # type: ignore[method-assign]
        whole.run(lab)
        self.assertGreater(len(lab.checks), 20)
        self.assertEqual([c["id"] for c in lab.checks if c["status"] != "fail"], [])


class Sweep(unittest.TestCase):
    """Общая сверка удачных ответов. В answers.json записаны настоящие верные ответы сервера."""

    CALLS = json.loads((Path(__file__).parent / "answers.json").read_text(encoding="utf-8"))
    SERVICE = re.compile(r"## (Результат|Журнал)|# (Метаданные|Подписки)|### `")  # заголовки без данных и заголовок находки, у него свой тест

    def failed(self, *calls: dict) -> set[str]:
        lab = Lab(None, [])
        for i, c in enumerate(calls):
            lab.calls[str(i)] = Answer(c["stand"], c["tool"], c["args"], {"kind": "ok", "text": c["text"], "ms": 0}, [])
        sweep.run(lab)
        asked = {(c["stand"], c["args"].get("mode") or "smart") for c in calls if c["tool"] == "search_code"}
        return {c["id"] for c in lab.checks if c["status"] == "fail" and (not c["id"].startswith("search_code.") or tuple(c["id"].split(".")[2:]) in asked)}

    def test_correct_answers_pass(self) -> None:
        self.assertEqual(self.failed(*self.CALLS), set())
        self.assertEqual({c["tool"] for c in self.CALLS}, {*sweep.KINDS, "search_code"})

    def test_refusal_instead_of_answer(self) -> None:
        """Отказ вместо ответа записывается, если его не приняла ни одна проверка."""
        tree = next(c for c in self.CALLS if c["tool"] == "get_metadata_tree" and c["args"].get("filter"))
        unknown = {**tree, "args": {"filter": "Catalogs"}}
        for c, text, accepted, want in ((tree, "внутренняя ошибка", False, True), (tree, "внутренняя ошибка", True, False), (unknown, "Категории «Catalogs» нет.", False, False), (unknown, "внутренняя ошибка", False, True)):
            with self.subTest(text, args=c["args"], accepted=accepted):
                lab = Lab(None, [])
                lab.calls["0"] = a = Answer(c["stand"], c["tool"], c["args"], {"kind": "refusal", "text": text, "ms": 0}, [])
                lab.add("refusal", "Отказ назван", accepted, call=a)
                sweep.run(lab)
                self.assertEqual(lab.refused, [sweep.cid(a)] if want else [])

    def test_every_call_has_its_own_name(self) -> None:
        odd = [Answer("live", "get_metadata_tree", args, {"kind": "ok", "text": "", "ms": 0}, []) for args in ({}, None, [], {"filter": ""}, {"filter": None}, {"filter": "null"}, {"filter": 5}, {"filter": "5"})]
        self.assertEqual(len({sweep.cid(a) for a in odd}), len(odd))

    def test_full_name_and_comment(self) -> None:
        """Прошлый выпуск такие вызовы отклонял. Верный ответ на них не ошибка, а испорченный - ошибка."""
        order = next(c for c in self.CALLS if c["tool"] == "get_object_structure" and c["args"] == {"object_type": "Document", "object_name": "ЗаказПокупателя"})
        query = next(c for c in self.CALLS if c["tool"] == "execute_query" and "\n| Товар 1 " in c["text"])
        for c, args, part in ((order, {**order["args"], "object_name": "Документ.ЗаказПокупателя"}, "Документ.ЗаказПокупателя"), (query, {**query["args"], "query": "// Товары\n\n  // по складам\n" + query["args"]["query"]}, "Товар 1")):
            with self.subTest(c["tool"]):
                self.assertFalse(self.failed({**c, "args": args}))
                self.assertIn(part, c["text"])
                self.assertTrue(self.failed({**c, "args": args, "text": c["text"].replace(part, "Чужое", 1)}))
        self.assertTrue(self.failed({**order, "args": {**order["args"], "object_name": "Справочник.ЗаказПокупателя"}}))

    def test_other_spelling_of_category(self) -> None:
        """Категорию в другом написании программа может понять или не понять, но чужую показать не должна."""
        right = next(c for c in self.CALLS if c["tool"] == "get_metadata_tree" and c["args"].get("filter") in sweep.tree())
        kind = next(k for k in m.KINDS.values() if k.many == right["args"]["filter"])
        for name in (kind.ru, kind.en, kind.folder, kind.many.lower()):
            other = {**right, "args": {"filter": name}}
            with self.subTest(name):
                self.assertFalse(self.failed(other))
                self.assertFalse(self.failed({**other, "text": f'Категории "{name}" нет.'}))
                self.assertTrue(self.failed({**other, "text": right["text"].replace("\n- ", "\n- Чужое", 1)}))
                self.assertTrue(self.failed({**other, "args": {"filter": next(k.ru for k in m.KINDS.values() if k.many in sweep.tree() and k != kind)}}))
        self.assertTrue(self.failed({**right, "text": f'Категории "{kind.many}" нет.'}))

    def test_hidden_catalogs(self) -> None:
        """Число скрытых справочников можно не называть, но названное верно и стоит только там, где справочники показаны."""
        calls = {c["args"].get("filter"): c for c in self.CALLS if c["tool"] == "get_metadata_tree"}
        for name, n, right in ((None, 1, True), ("Справочник", 1, True), (None, 7, False), ("Справочник", 0, False), ("Документы", 1, False)):
            text = calls[name]["text"].replace("\n\n", f"\n\nСкрыто справочников присоединённых файлов: {n}\n\n", 1)
            self.assertEqual(not self.failed({**calls[name], "text": text}), right, (name, n))

    def test_escaped_signs(self) -> None:
        c = next(c for c in self.CALLS if c["tool"] == "find_event_subscriptions")
        self.assertEqual(self.failed({**c, "text": c["text"] + "\n\\u0026"}), {"answers.escape"})

    def test_every_line_is_compared(self) -> None:
        """Строка с данными повторена, пропала или изменена: сверка этого ответа не проходит."""
        count = 0
        for c in self.CALLS:
            lines = c["text"].split("\n")
            for i, x in enumerate(lines):
                if self.SERVICE.match(x) or not re.match(r"\s*- |#|\| [^|]|\*\*20|\t", x) or c["tool"] == "find_event_subscriptions":
                    continue
                for what, new in (("пропала", []), ("дважды", [x, x]), ("изменена", [re.sub(r"\w+(?=\W*$)", "Чужое", x)])):
                    if new == [x] or (not new and c["tool"] == "search_code"):  # фрагмент кода может быть и короче
                        continue
                    count += 1
                    with self.subTest(what, tool=c["tool"], args=c["args"], line=x):
                        self.assertTrue(self.failed({**c, "text": "\n".join([*lines[:i], *new, *lines[i + 1:]])}))
        self.assertGreater(count, 300)

    def test_answer_to_another_call(self) -> None:
        """Верный, но чужой ответ того же инструмента."""
        for c in self.CALLS:
            for other in self.CALLS:
                if c["tool"] == other["tool"] != "search_code" and c["stand"] == other["stand"] and c["text"] != other["text"]:
                    with self.subTest(c["tool"], args=c["args"], other=other["args"]):
                        self.assertTrue(self.failed({**c, "text": other["text"]}))

    def test_wrong_place_in_code(self) -> None:
        c = next(c for c in self.CALLS if c["tool"] == "search_code" and c["args"].get("mode") == "exact")
        for rx, new in ((r"(?m)^(### `)[^`]+", r"\1ОбщийМодуль.Нет.Модуль"), (r"\(строка (\d+)", lambda x: f"(строка {int(x[1]) + 1}"), (r"(?m)^(Файл в выгрузке `)[^`]+", r"\1CommonModules/Нет/Ext/Module.bsl")):
            self.assertRegex(c["text"], rx)
            self.assertTrue(self.failed({**c, "text": re.sub(rx, new, c["text"], count=1)}), rx)

    def test_verdict_in_other_words(self) -> None:
        good, bad = (next(c for c in self.CALLS if c["tool"] == "validate_query" and ("ОШИБКА" in c["args"]["query"]) is x) for x in (False, True))
        for text, ok in (("## Результат проверки\n\nЗапрос корректен", True), ("Запрос корректен.", True), ("❌ Запрос некорректен.", False), ("Запрос не корректен", False), ("Проверено", False)):
            self.assertEqual(not self.failed({**good, "text": text}), ok, text)
            self.assertTrue(self.failed({**bad, "text": text}), text)

    def test_missing_object(self) -> None:
        """На имя, которого в базе нет, удачный ответ неверен."""
        c = next(c for c in self.CALLS if c["args"].get("object_name") == "ЗаказПокупателя")
        self.assertTrue(self.failed({**c, "args": {**c["args"], "object_name": "ЗаказПокупателя#1"}, "text": "# `` (``)"}))

    def test_both_languages(self) -> None:
        """smart находит слово языка в обоих написаниях."""
        for word, other in (("ВЫБРАТЬ", "select"), ("StrFind", "СтрНайти")):
            path, rows = next((p, sweep.file_lines(t)) for p, t in sweep.random_dump().items() if p.endswith(".bsl") and other in t and word not in t)
            n = next(i for i, x in enumerate(rows) if other in x)
            c = {"stand": "rnd", "tool": "search_code", "args": {"query": word}, "text": f"### `{sweep.module_name(path)}` (строка {n + 1})\nФайл в выгрузке `{path}`\n```bsl\n{rows[n]}\n```"}
            self.assertEqual(self.failed(c), set())
            self.assertTrue(self.failed({**c, "args": {"query": "НетТакогоСлова"}}))

    def test_new_section_and_field(self) -> None:
        """Ответ дополнили: сверка его не бракует."""
        for c in self.CALLS:
            if c["tool"] == "get_object_structure":
                self.assertEqual(self.failed({**c, "text": c["text"].rstrip() + "\n\n## Новый раздел\n\n- **Новое** - значение\n"}), set(), c["args"])
            if c["tool"] == "get_event_log":
                self.assertEqual(self.failed({**c, "text": re.sub(r"(?m)^(- Пользователь: .*)$", r"\1\n- Новое поле: значение", c["text"])}), set())


if __name__ == "__main__":
    unittest.main()
