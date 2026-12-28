"""Сверка ответов целиком: любая порча записи в ответе должна быть видна. Сервер не нужен."""

from __future__ import annotations

import contextlib
import copy
import json
import re
import tempfile
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from typing import Any, Callable, Iterator
from unittest import mock

from m1c import checks, effects, index_checks, model as m, sweep, truth, whole
from m1c.lab import Answer, Lab
from test_stops import tail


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
    return [untold(v) for v in want if not isinstance(v, truth.Maybe)] if isinstance(want, list) else want


class Whole(unittest.TestCase):
    def every(self, want: dict) -> None:
        full = json.loads(json.dumps(told(want)))
        for good in (full, untold(want)):
            self.assertEqual(truth.gaps(good, want), [])
        self.assertEqual(truth.silent(full, want), [])
        count = 0
        for got in spoiled(full):
            count += 1
            self.assertTrue(truth.gaps(got, want) or truth.silent(got, want), got)
        self.assertGreater(count, 5)

    def test_every_summary(self) -> None:
        for o in m.OBJECTS:
            with self.subTest(o.ru):
                self.every(truth.summary(o))
        self.every(truth.configuration())
        self.every(truth.subsystem(["Продажи", "Розница"]))
        self.every(truth.subsystem(["Продажи"], args={"kind": "subsystem", "name": "Продажи", "subsystem_content_offset": 1, "subsystem_content_limit": 2}))
        o = m.BY_NAME["Catalog", "Контрагенты"]
        first, rest = (truth.summary(o, {"predefined_offset": n, "predefined_limit": 1})["predefined"] for n in (0, 1))
        self.assertEqual((first["items"] + rest["items"], first["total"]), (truth.summary(o)["predefined"]["items"][:2], len(truth.summary(o)["predefined"]["items"])))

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

    def test_channel_is_named_or_not(self) -> None:
        """Прежнее предупреждение называет только вид части, новое - ещё и имя."""
        o = next(o for o in m.OBJECTS if o.kind == "IntegrationService")
        d, note = told(truth.summary(o)), "unsupported child node: IntegrationServiceChannel"
        channel = re.search(r"<IntegrationServiceChannel [^>]*><Properties><Name>(\w+)", o.kids)[1]
        for w, right in ((note, True), (f"{note}: {channel}", True), (f"{note}: Чужой", False), ("unsupported child node: Command", False), (f"unsupported child node: Command: {channel}", False), (None, False)):
            self.assertEqual(truth.unshown(o, {**d, "warnings": [w] if w else []}) == [], right, w)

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
        """Поиск без правок сверяется с файлами, а поиск после правок - только если без них он исправен."""
        rows = "".join(f"### `М{n}` (строка 1)\nФайл в выгрузке `{n}.bsl`\n" for n in range(50))
        good, part, empty = ({"kind": "ok", "text": f"## Строк с совпадениями: {n}\n{rows * bool(n)}"} for n in (602, 601, 0))
        refusal = {"kind": "refusal", "text": "индекс не построен"}
        for calm, edited, want in ((good, good, ["pass", "pass"]), *((good, x, ["pass", "fail"]) for x in (part, empty, refusal)), *((x, x, ["fail", "skip"]) for x in (part, empty, refusal)), (empty, good, ["fail", "skip"])):
            lab, clock = Lab(None, []), iter(range(10_000))
            lab.server = lambda b, a, cache: contextlib.nullcontext(SimpleNamespace(call=lambda tool, q: calm if cache.name == "calm" else edited if tool == "search_code" else good))
            with mock.patch.object(index_checks, "time", SimpleNamespace(monotonic=lambda: next(clock), sleep=lambda s: None)), tempfile.TemporaryDirectory() as tmp:
                index_checks.startup_edit(lab, Path("нет"), lambda **kw: [], Path(tmp))
            self.assertEqual([c["status"] for c in lab.checks], want, (calm["text"], edited["text"]))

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
        self.assertGreater(len(lab.checks), 15)
        self.assertEqual([c["id"] for c in lab.checks if c["status"] != "fail"], [])

    def test_refusal_is_not_a_right_answer(self) -> None:
        """Программа отказывает на всё. Проходят только проверки, которые отказа и ждут."""
        lab = Lab(None, [])
        for p in effects.EFFECTS:
            lab.schema.setdefault(p.tool, {"inputSchema": {"properties": {}}})["inputSchema"]["properties"][p.param] = {"type": "string"}
        lab.call = lambda stand, tool, args=None, **_: Answer(stand, tool, args, {"kind": "refusal", "text": "внутренняя ошибка", "ms": 0}, [])  # type: ignore[method-assign]
        for step in (checks.effects, checks.objects, checks.offline, checks.subsystems, checks.portable, checks.forms, checks.queries, index_checks.modules, index_checks.differential, index_checks.methods, index_checks.display):
            checks.guard(lab, step)
        waits = ("names.subsystem.missing.", "get_form_structure.no_forms.", "execute_query.parameters.name.", "execute_query.select_only", "get_event_log.period.order", "help_add.manifest_path.effect")
        self.assertEqual([c["id"] for c in lab.checks if c["status"] == "pass" and not c["id"].startswith(waits)], [])
        self.assertLessEqual({"search_code.offset.effect", "metadata_summary.parts.synonym", "search_code.all_of.comment", "search_code.context.size"}, {c["id"] for c in lab.checks})

    def objects(self, spoil: Callable[[str, dict], dict]) -> list[dict[str, Any]]:
        """Проверки объектов, когда сводки верные, а spoil их портит. Остальные инструменты отказывают."""
        lab = Lab(None, [])

        def call(stand: str, tool: str, args: Any = None, **_: Any) -> Answer:
            o = m.BY_NAME.get((args.get("object_type"), args.get("name"))) if tool == "metadata_summary" else None
            data = spoil(o.kind, told(truth.summary(o, args))) if o else {}
            return Answer(stand, tool, args, {"kind": "ok" if o else "refusal", "text": f"```json\n{json.dumps(data, ensure_ascii=False)}\n```", "ms": 0}, [])
        lab.call = call  # type: ignore[method-assign]
        checks.objects(lab)
        return lab.checks

    def test_strange_section_stays_inside_its_kind(self) -> None:
        """Раздел сводки другой формы не обрывает проверки остальных видов."""
        others = lambda rows: {c["id"]: c["status"] for c in rows if not c["id"].startswith(("kind.Document.", "scanner.crash", "metadata_summary."))}  # noqa: E731
        fine = others(self.objects(lambda kind, d: d))
        self.assertGreater(len(fine), 100)
        for key in ("reference_lists", "type_properties", "types", "common_content", "properties", "warnings", "attributes", "table_parts"):
            for value in (5, [5], [[]], "x"):
                rows = self.objects(lambda kind, d: {**d, key: value} if kind == "Document" else d)
                self.assertEqual(others(rows), fine, (key, value))
                self.assertFalse([c for c in rows if c["cause"] == "scanner-crash"], (key, value))
                if key in truth.summary(m.BY_NAME["Document", "ЗаказПокупателя"]):    # остальных разделов у документа нет, и лишний виден в сравнении версий
                    self.assertTrue([c for c in rows if c["status"] == "fail" and c["id"].startswith("kind.Document.сводка")], (key, value))

    def test_silence_about_details_is_noticed(self) -> None:
        """Верный ответ может не назвать синоним, но если раньше он был, пропажу видит своя проверка."""
        status = lambda spoil: next(c["status"] for c in self.objects(spoil) if c["id"] == "metadata_summary.parts.synonym")  # noqa: E731
        self.assertEqual(status(lambda kind, d: d), "pass")
        for key, kind in (("attributes", "Document"), ("dimensions", "InformationRegister"), ("table_parts", "Document"), ("accounting_flags", "ChartOfAccounts")):
            self.assertEqual(status(lambda k, d: {**d, key: [{n: v for n, v in x.items() if n != "synonym"} for x in d[key]]} if k == kind else d), "fail", key)


class Sweep(unittest.TestCase):
    """Общая сверка удачных ответов. В answers.json записаны настоящие верные ответы сервера."""

    CALLS = json.loads((Path(__file__).parent / "answers.json").read_text(encoding="utf-8"))
    SERVICE = re.compile(r"## (Результат|Журнал)|# (Количество|Метаданные|Подписки|Подсистемы|Объекты|Форма)|### `|#+ (Элементы|События|Команды|Обработчики|Реквизиты)\b.* (формы|событий|элементов)$")  # заголовки без данных и заголовок находки, у него свой тест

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

    def test_other_spelling_of_kind(self) -> None:
        """Вид написан по-русски, строчными или повторён перед именем: ответ сверяется с тем же объектом."""
        right = next(c for c in self.CALLS if c["tool"] == "metadata_summary" and c["args"].get("object_type") == "Document")
        for more in ({"object_type": "документ"}, {"object_type": "Документы"}, {"name": "Документ.ЗаказПокупателя"}):
            other, k = {**right, "args": {**right["args"], **more}}, next(iter(more))
            other["text"] = right["text"].replace(json.dumps(right["args"][k], ensure_ascii=False), json.dumps(more[k], ensure_ascii=False), 1)
            with self.subTest(more):
                self.assertFalse(self.failed(other))
                self.assertTrue(self.failed({**other, "text": other["text"].replace("Контрагент", "Чужое")}))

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

    def test_lost_details_are_noticed(self) -> None:
        """Общая сверка разрешает не называть число скрытых, расширение формы и вид обработчика. Когда они пропали, об этом говорит своя проверка."""
        form = next(c for c in self.CALLS if c["stand"] == "cfe")
        tree = next(c for c in self.CALLS if c["tool"] == "get_metadata_tree" and not c["args"])
        kinds = truth.form(m.FORM_EXT)
        rows = [*(f"- {x} (callType: `{kind}`)" for x, kind in [*kinds["события"], *(y for v in kinds["команды"].values() for y in v)] if kind)]
        full = "\n".join([re.sub(r"^- .*\n", "", form["text"], flags=re.M), *rows, f"> XML формы `др_Форма` прочитан из расширения `{m.EXT_CONF['name']}`."])
        counted = tree["text"].replace("\n\n", "\n\nСкрыто справочников присоединённых файлов: 1\n\n", 1)
        for step, c, cid, good, bad in ((checks.forms, form, "get_form_structure.extension.owner", full, [full.replace(m.EXT_CONF["name"], ""), full.split("\n>")[0]]),
                                        (checks.forms, form, "get_form_structure.extension.call_type", full, [full.replace(x, x.split(" (callType")[0]) for x in rows]),
                                        (checks.subsystems, tree, "get_metadata_tree.hidden.summary", counted, [re.sub(r"^Скрыто.*\n", "", counted, flags=re.M)])):
            for text, want in ((good, "pass"), *((x, "fail") for x in bad)):
                lab = Lab(None, [])

                def call(stand: str, tool: str, args: Any = None, **_: Any) -> Answer:
                    mine = (stand, tool, args) == (c["stand"], c["tool"], c["args"])
                    return Answer(stand, tool, args, {"kind": "ok" if mine else "refusal", "text": text if mine else "", "ms": 0}, [])
                lab.call = call  # type: ignore[method-assign]
                step(lab)
                self.assertEqual(next(x["status"] for x in lab.checks if x["id"] == cid), want, (cid, text[-300:]))

    def test_escaped_signs(self) -> None:
        c = next(c for c in self.CALLS if c["tool"] == "find_event_subscriptions")
        self.assertEqual(self.failed({**c, "text": c["text"] + "\n\\u0026"}), {"answers.escape"})

    def test_every_line_is_compared(self) -> None:
        """Строка с данными повторена, пропала или изменена: сверка этого ответа не проходит."""
        count = 0
        for c in self.CALLS:
            lines = c["text"].split("\n")
            for i, x in enumerate(lines):
                if self.SERVICE.match(x) or not re.match(r"\s*- |#|\| [^|]|\*\*20|\t", x) or c["tool"] in ("find_event_subscriptions", "metadata_summary"):  # ответы в JSON проверяют другие тесты
                    continue
                for what, new in (("пропала", []), ("дважды", [x, x]), ("изменена", [re.sub(r"\w+(?=\W*$)", "Чужое", x)])):
                    if new == [x] or (not new and (c["tool"] == "search_code" or "**др_Печать**" in x)):  # фрагмент кода может быть и короче, а о втором обработчике команды говорит своя проверка
                        continue
                    count += 1
                    with self.subTest(what, tool=c["tool"], args=c["args"], line=x):
                        self.assertTrue(self.failed({**c, "text": "\n".join([*lines[:i], *new, *lines[i + 1:]])}))
        self.assertGreater(count, 300)

    def test_every_value_of_a_summary_is_compared(self) -> None:
        count = 0

        def places(x: Any) -> Iterator[tuple[Any, Any]]:
            for k, v in list(x.items() if isinstance(x, dict) else enumerate(x)):
                yield from places(v) if isinstance(v, (dict, list)) and v else [(x, k)]
        for c in (c for c in self.CALLS if c["tool"] == "metadata_summary"):
            block = re.search(r"```json\n(.*?)\n```", c["text"], re.S)[1]
            data = json.loads(block)
            for x, k in places(data):
                right, count = x[k], count + 1
                x[k] = "Чужое"
                with self.subTest(args=c["args"], key=k, value=right):
                    self.assertTrue(self.failed({**c, "text": c["text"].replace(block, json.dumps(data, ensure_ascii=False))}))
                x[k] = right
        self.assertGreater(count, 80)

    def test_answer_to_another_call(self) -> None:
        """Верный, но чужой ответ того же инструмента."""
        for c in self.CALLS:
            for other in self.CALLS:
                if c["tool"] == other["tool"] != "search_code" and c["stand"] == other["stand"] and c["text"] != other["text"]:
                    with self.subTest(c["tool"], args=c["args"], other=other["args"]):
                        self.assertTrue(self.failed({**c, "text": other["text"]}))

    def test_unreadable_line_about_subsystems(self) -> None:
        """Строка без дефиса, без корня или со словами вместо подсистемы не пропускается ни в одном ответе."""
        for c in (c for c in self.CALLS if c["tool"] == "analyze_subsystems"):
            for text in (c["text"].rstrip() + "\nНетТакой\n", c["text"].rstrip() + "\n- НетТакой (корень: Продажи)\n", *(c["text"].replace(x, y, 1) for x in re.findall(r"^- .*$", c["text"], re.M)[:1] for y in (x[2:], x.split(" (")[0][2:]))):
                with self.subTest(args=c["args"], stand=c["stand"], text=text[-80:]):
                    self.assertTrue(self.failed({**c, "text": text}))

    def test_other_case_of_a_subsystem(self) -> None:
        """Имя в другом регистре программа может понять. Верный ответ тогда не ошибка, чужой - ошибка."""
        c = next(c for c in self.CALLS if c["stand"] == "dump" and c["args"] == {"object_name": "Продажи", "object_type": "Subsystem"})
        for name in ("продажи", "ПРОДАЖИ", "подсистема.продажи"):
            other = {**c, "args": {**c["args"], "object_name": name}}
            self.assertFalse(self.failed(other), name)
            self.assertTrue(self.failed({**other, "text": other["text"].replace("Розница", "Чужая")}), name)

    def test_summary_of_a_large_subsystem(self) -> None:
        """Стенд с необычной выгрузкой: у него своя подсистема, её сводка сверяется с его файлами."""
        for args in ({"kind": "subsystem", "name": "Большая"}, {"kind": "object", "object_type": "Subsystem", "name": "Большая", "subsystem_content_offset": 500, "subsystem_content_limit": 500}):
            right = told(truth.subsystem(["Большая"], None, args, sweep.dumps()["odd"]))
            swapped = [right["content"][1], right["content"][0], *right["content"][2:]]
            for more, fine in (({}, True), ({"name": "Чужая"}, False), ({"sources": [{**right["sources"][0], "path": "Subsystems/Чужая.xml"}]}, False), ({"content": right["content"][:-1]}, False), ({"content": swapped}, False), ({"children": ["Подсистема.Большая.Чужая"]}, False)):
                text = f"```json\n{json.dumps({**right, **more}, ensure_ascii=False)}\n```"
                self.assertEqual(not self.failed({"stand": "odd", "tool": "metadata_summary", "args": args, "text": text}), fine, (args, list(more)))

    def test_wrong_method_in_all_of(self) -> None:
        """all_of называет метод, его строки и файл: каждое должно быть верным."""
        c = next(c for c in self.CALLS if c["args"].get("mode") == "all_of")
        for old, new in (("ВыбратьПоУмолчанию", "Чужой"), ("ОбщийМодуль.Сложный", "ОбщийМодуль.РаботаСЗаказами"), ("Сложный/Ext", "РаботаСЗаказами/Ext"), ("строки 4", "строки 5"), ("1 из 2", "2 из 3"), ("Показано методов: 1", "Показано методов: 2"),
                         ("`ВыбратьПоУмолчанию`, строки 4–11", "`EnglishName`, строки 15–20"), ("Частичных совпадений: 1", "Частичных совпадений: 2"), ("состава: 0", "состава: 1"), (" Не хватает: `ЛожнаяВКомментарии`.", "")):
            self.assertIn(old, c["text"])
            self.assertTrue(self.failed({**c, "text": c["text"].replace(old, new, 1)}), old)
        row = next(x for x in c["text"].splitlines(True) if x.startswith("- "))
        twice = c["text"].replace(row, row * 2).replace("совпадений: 1", "совпадений: 2").replace("методов: 1", "методов: 2")
        self.assertTrue(self.failed({**c, "text": twice}), "один метод показан дважды")
        nothing = "Полных совпадений по проверенным методам выбранного состава: 0.\nЧастичных совпадений: 0.\nНичего не найдено по проверенным методам выбранного состава.\nПоказано методов: 0.\n"
        self.assertTrue(self.failed({**c, "text": nothing}), "метод потерян, а числа между собой сходятся")
        self.assertTrue(self.failed({**c, "text": c["text"].replace("Не хватает: `ЛожнаяВКомментарии`", "Не хватает: `Подождать`")}), "этот признак в методе есть")
        self.assertFalse(self.failed({**c, "args": {**c["args"], "terms": ["НетТакого", "НетИЭтого"]}, "text": nothing}))

    def test_methods_of_all_of(self) -> None:
        """Полные совпадения вместо неполных, и не больше limit."""
        rows = [f"- `ОбщийМодуль.Сложный.Модуль`, `{name}`, строки {at} (`CommonModules/Сложный/Ext/Module.bsl`). Найдено 2 из 2.\n" for name, at in (("БезПробелов", "24–24"), ("РазныеСтроки", "26–33"))]
        for limit, shown, fine in ((None, rows, True), (1, rows[:1], True), (None, rows[:1], False), (None, rows[:1] * 2, False), (1, rows, False)):
            c = {"stand": "dump", "tool": "search_code", "args": {"mode": "all_of", "terms": ["признакодин", "ПризнакДва"], **({"limit": limit} if limit else {})},
                 "text": f"Полных совпадений по проверенным методам выбранного состава: 2.\nПоказано методов: {len(shown)}.\n" + "".join(shown)}
            self.assertEqual(not self.failed(c), fine, (limit, len(shown)))
        for category in ("ОбщийМодуль", "Документ"):
            self.assertEqual(not self.failed({**c, "args": {"mode": "all_of", "terms": ["ПризнакОдин", "ПризнакДва"], "category": category}, "text": c["text"].replace("методов: 1", "методов: 2")}), category == "ОбщийМодуль")

    FORM = "Documents/ЗаказПокупателя/Forms/ФормаДокумента/Ext/Form/Module.bsl"

    def search(self, stand: str, args: dict, rows: list[tuple[str, int]], total: int | None = None) -> dict:
        """Ответ поиска, составленный по файлам: находки rows и число в шапке."""
        files = {p: index_checks.lines(t) for p, t in sweep.dumps()[stand].items() if p.endswith(".bsl")}
        more = lambda p: f", строк с совпадениями в модуле: {k}" if args.get("mode", "smart") == "smart" and (k := sweep.repeated(args["query"], files[p]).start) > 1 else ""  # noqa: E731
        hits = "".join(f"### `{sweep.module_name(p)}` (строка {n}{more(p)})\nФайл в выгрузке `{p}`\n```bsl\n{files[p][n - 1]}\n```\n\n" for p, n in rows)
        return {"stand": stand, "tool": "search_code", "args": args, "text": f"## Результаты поиска с совпадениями: {len(rows) if total is None else total}\n\n{hits}{tail(args, len(rows), len(rows) if total is None else total)}"}

    def test_filtered_search_is_complete(self) -> None:
        """Потерянная строка видна и при отборе, когда число в шапке уменьшено вместе с ней."""
        q = "СообщитьМаркерФормы"
        rows = [(self.FORM, n) for n, x in enumerate(index_checks.lines(truth.FILES[self.FORM]), 1) if q in x]
        self.assertEqual(len(rows), 2)
        for more in ({"category": "Документ"}, {"category": "Documents"}, {"category": " документы "}, {"mode": "regex", "category": "Документ"}, {"module": "МодульФормы"}, {"module": " module "}, {"path": self.FORM}, {"path": self.FORM.rsplit("/", 1)[0] + "/"}, {"category": "Документ", "module": "МодульФормы"}):
            args = {"query": q, "mode": "exact", **more}
            self.assertFalse(self.failed(self.search("dump", args, rows)), more)
            self.assertTrue(self.failed(self.search("dump", args, rows[:1])), more)
            self.assertTrue(self.failed({**self.search("dump", args, []), "text": "Ничего не найдено."}), more)
            self.assertFalse(self.failed(self.search("dump", {**args, "limit": 1, "offset": 1}, rows[1:], 2)), more)
        for more in ({"category": "Справочник"}, {"category": "документ"}, {"mode": "regex", "module": "МодульОбъекта"}, {"module": "МодульОбъекта"}, {"path": "Catalogs/"}, {"namespace": "ext"}):
            self.assertTrue(self.failed(self.search("dump", {"query": q, "mode": "exact", **more}, rows)), more)
            self.assertFalse(self.failed(self.search("dump", {"query": q, "mode": "exact", **more}, [])), more)

        self.assertFalse(self.failed(self.search("dump", {"query": q, "category": "Документ"}, rows[:1])))
        self.assertTrue(self.failed(self.search("dump", {"query": q, "category": "Справочник"}, rows[:1])), "smart: модуль не проходит отбор")
        inside, outside = self.modules("dump", "Процедура", "Документ"), self.modules("dump", "Процедура", "Справочник")
        for second, good in ((inside[1], True), (outside[0], False)):
            self.assertEqual(not self.failed(self.search("dump", {"query": "Процедура", "category": "Документ", "limit": 2}, [inside[0], second], len(inside))), good)

    def test_smart_shows_every_module_with_the_word(self) -> None:
        """Слово языка считается найденным и во втором написании."""
        for q, second in (("ВЫБРАТЬ", "select"), ("StrFind", "СтрНайти")):
            files = {p: index_checks.lines(t) for p, t in sweep.dumps()["rnd"].items() if p.endswith(".bsl")}
            rows = {p: next(n for n, x in enumerate(v, 1) if index_checks.alone(q).search(x)) for p, v in files.items() if any(map(index_checks.alone(q).search, v))}
            only = [p for p in rows if q.lower() not in "\n".join(files[p]).lower()]
            self.assertTrue(only, second)
            self.assertFalse(self.failed(self.search("rnd", {"query": q, "limit": 500}, [*rows.items()])))
            self.assertTrue(self.failed(self.search("rnd", {"query": q, "limit": 500}, [x for x in rows.items() if x[0] not in only])))
            self.assertFalse(self.failed(self.search("rnd", {"query": q, "limit": 5}, [*rows.items()][:5], len(rows))))
            self.assertTrue(self.failed(self.search("rnd", {"query": q, "limit": 5}, [*rows.items()][:5], len(rows) - 1)), "число уменьшено вместе с выдачей")

    def modules(self, stand: str, q: str, category: str = "") -> list[tuple[str, int]]:
        """Модули со словом запроса и первая такая строка в каждом: верная выдача smart."""
        code = {p: index_checks.lines(t) for p, t in sweep.dumps()[stand].items() if p.endswith(".bsl") and sweep.chosen(p, {"category": category})}
        return [(p, n) for p, v in code.items() if (n := next((n for n, x in enumerate(v, 1) if index_checks.whole(q).search(x)), 0))]

    def test_smart_shows_a_module_once(self) -> None:
        """Второй строкой того же модуля пропажу другого не закрыть: ни при limit, ни в полной выдаче, ни вместе с числом в шапке."""
        q, code = "Процедура", index_checks.lines(truth.FILES[self.FORM])
        first, second = [n for n, x in enumerate(code, 1) if index_checks.whole(q).search(x)][:2]
        for args in ({"limit": 2}, {"category": "Документ"}, {}):
            rows = self.modules("dump", q, args.get("category", ""))
            rows.sort(key=lambda x: x[0] != self.FORM)
            self.assertEqual(rows[0], (self.FORM, first))
            args, size = {"query": q, **args}, min(len(rows), args.get("limit", 50))
            for shown, total, good in ((rows[:size], len(rows), True), ([rows[0], (self.FORM, second), *rows[2:size]], len(rows), False), ([*rows[:size - 1], (self.FORM, second)], len(rows), False), ([rows[0], (self.FORM, second), *rows[1:]], len(rows) + 1, False)):
                with self.subTest(args=args, total=total, shown=len(shown)):
                    self.assertEqual(not self.failed(self.search("dump", args, shown[:args.get("limit", 50)], total)), good)

    def test_smart_counts_modules_and_lines(self) -> None:
        """Число модулей в шапке и число строк в модуле не меньше и не больше, чем в файлах. Часть другого слова не в счёт."""
        q = "Контрагент"
        rows, code = self.modules("rnd", q), {p: index_checks.lines(t) for p, t in sweep.dumps()["rnd"].items() if p.endswith(".bsl")}
        part = next((p, n) for p, v in code.items() if p not in dict(rows) for n, x in enumerate(v, 1) if q.lower() in x.lower())
        ask = lambda shown, limit, total=None: self.search("rnd", {"query": q, "limit": limit}, shown, total)  # noqa: E731
        right = ask(rows, 500)
        self.assertFalse(self.failed(right))
        for bad in (ask([part, *rows[1:]], 500), ask([*rows, part], 500), ask(rows[:3], 3, len(rows) + 1), ask(rows[:3], 3, len(rows) - 1),
                    *({**right, "text": re.sub(r"(в модуле: )(\d+)", lambda x: f"{x[1]}{int(x[2]) + d}", right["text"], count=1)} for d in (1, -1)),
                    {**right, "text": re.sub(r", строк с совпадениями в модуле: \d+", "", right["text"], count=1)}):
            self.assertNotEqual(bad["text"], right["text"])
            self.assertTrue(self.failed(bad))

    def test_smart_finds_any_word_of_the_query(self) -> None:
        """Из нескольких слов достаточно одного. Слово после точки программа может и не считать отдельным: такой модуль не обязателен, но и не заменяет обязательный."""
        q = "ОкруглитьСумму СообщитьМаркерФормы"
        rows = self.modules("dump", q)
        must = [x for x in rows if any(index_checks.alone(w).search(r) for w in q.split() for r in index_checks.lines(truth.FILES[x[0]]))]
        self.assertEqual((len(must), len(rows)), (2, 3))
        for shown, good in ((rows, True), (must, True), (must[:1], False), (must[1:], False), ([x for x in rows if x != must[0]], False), ([x for x in rows if x != must[1]], False)):
            self.assertEqual(not self.failed(self.search("dump", {"mode": "smart", "query": q}, shown)), good, shown)

    def test_wrong_number_of_records(self) -> None:
        for c in (c for c in self.CALLS if c["tool"] == "count_records"):
            self.assertTrue(self.failed({**c, "text": c["text"].replace('"count": 42', '"count": 0')}))

    def test_extension_inside_the_dump(self) -> None:
        """Ответ о самом расширении вместо основной конфигурации. Пояснение о расширении ошибкой не считается."""
        lone = next(c for c in self.CALLS if c["tool"] == "analyze_subsystems" and c["args"]["action"] == "orphans")
        note = "> Диагностика: Выгрузки расширений не учтены: Доработки.\n"
        self.assertFalse(self.failed({**lone, "stand": "ext", "text": lone["text"] + "\n" + note}))
        self.assertTrue(self.failed({**lone, "stand": "ext", "text": "# Объекты вне подсистем (0)\n\nВсе объекты распределены.\n\n" + note}))
        self.assertTrue(self.failed({"stand": "ext", "tool": "metadata_summary", "args": {"kind": "configuration"}, "text": '```json\n{"name": "Доработки", "object_counts": {}}\n```'}))
        self.assertTrue(self.failed({"stand": "ext", "tool": "get_form_structure", "args": {"object_type": "Document", "object_name": "ЗаказПокупателя", "form_name": "ФормаДокумента"}, "text": "# Форма: Чужая"}))

    def test_header_without_a_number(self) -> None:
        c = next(c for c in self.CALLS if c["tool"] == "search_code" and c["args"].get("mode") == "exact")
        self.assertTrue(self.failed({**c, "text": re.sub(r"с совпадениями: \d+", "с совпадениями", c["text"], count=1)}))

    def test_subscriptions_of_an_extension(self) -> None:
        """Подписки расширения не читаются: ответ верен, только если он назван неполным."""
        for complete, right in ((False, True), (True, False)):
            data = {**told(truth.subscriptions(m.BY_NAME["Document", "ЗаказПокупателя"])), "complete": complete}
            c = {"stand": "ext", "tool": "find_event_subscriptions", "args": {"name": "ЗаказПокупателя"}, "text": f"```json\n{json.dumps(data, ensure_ascii=False)}\n```"}
            self.assertEqual(not self.failed(c), right)

    def test_invented_handler_of_a_live_form(self) -> None:
        c = next(c for c in self.CALLS if c["tool"] == "get_form_structure" and c["stand"] == "warn")
        self.assertTrue(self.failed({**c, "text": c["text"].rstrip() + "\n\n## Обработчики\n- **OnClose** → Нет()\n"}))

    def test_refused_search(self) -> None:
        """Отказ на заданный поиск - ошибка, если его не ждёт отдельная проверка. Без слов поиска отказ верен."""
        for stand, args, wrong in (("dump", {"query": "Код"}, True), ("ext", {"query": "Код", "mode": "exact"}, True), ("dump", {"mode": "all_of", "terms": ["Код"]}, True), ("dump", {}, False), ("dump", {"mode": "all_of"}, False)):
            for expected in (False, True):
                lab = Lab(None, [])
                lab.calls["0"] = a = Answer(stand, "search_code", args, {"kind": "refusal", "text": "внутренняя ошибка", "ms": 0}, [])
                lab.add("refusal", "Отказ назван", expected, call=a)
                sweep.run(lab)
                bad = [c for c in lab.checks if c["id"] == f"search_code.every.{stand}.{args.get('mode') or 'smart'}" and "отказ" in (c["actual"] or "")]
                self.assertEqual(bool(bad), wrong and not expected, (args, expected))

    def test_long_answer_is_fast(self) -> None:
        """Ответ в 200 тысяч знаков без пробелов: запись проверки занимает доли секунды, а путь временной папки убран."""
        started = time.monotonic()
        a = Answer("odd", "search_code", {}, {"kind": "ok", "text": "C:\\\\Temp\\\\m1c-ab1\\\\dump/x " + "A" * 200_000, "ms": 0}, [])
        self.assertTrue(a.short().startswith("<dump>/x AAA"), a.short(60))
        self.assertLess(time.monotonic() - started, 5)

    def test_shortened_line(self) -> None:
        """Середину длинной строки можно заменить пометкой, но начало и конец должны быть из файла."""
        for shown, right in (("Данные = \"AAA[... пропущено символов: 9 ...]BBB\";", True), ("Чужое = \"AAA[... пропущено символов: 9 ...]BBB\";", False), ("Данные = \"AAA[... пропущено символов: 9 ...]Чужое", False), ("[... пропущено ...]" * 9, False)):
            self.assertEqual(sweep.same(shown, "Данные = \"AAA" + "x" * 90 + "BBB\";"), right, shown)

    def test_wrong_place_in_code(self) -> None:
        c = next(c for c in self.CALLS if c["tool"] == "search_code" and c["args"].get("mode") == "exact")
        for rx, new in ((r"(?m)^(### `)[^`]+", r"\1ОбщийМодуль.Нет.Модуль"), (r"\(строка (\d+)", lambda x: f"(строка {int(x[1]) + 1}"), (r"(?m)^(Файл в выгрузке `)[^`]+", r"\1CommonModules/Нет/Ext/Module.bsl")):
            self.assertRegex(c["text"], rx)
            self.assertTrue(self.failed({**c, "text": re.sub(rx, new, c["text"], count=1)}), rx)

    def test_every_hit_has_a_path_and_a_fragment(self) -> None:
        """Вторая находка без пути или без кода: заголовков столько же, а проверить её нечем."""
        hit = lambda path, n: f"### `{sweep.module_name(path)}` (строка {n})\nФайл в выгрузке `{path}`\n```bsl\n{sweep.file_lines(truth.FILES[path])[n - 1]}\n```\n"  # noqa: E731
        q = "РассчитатьСумму"
        places = [(p, n) for p, t in truth.FILES.items() if p.endswith(".bsl") for n, x in enumerate(sweep.file_lines(t), 1) if q in x][:2]
        first, second = (hit(*x) for x in places)
        path, code, other = re.escape(places[1][0]), r"```bsl\n.*?\n```\n", next(p for p in truth.FILES if p.endswith(".bsl") and p != places[1][0])
        for text, right in ((second, True), (re.sub(r"Файл в .*\n", "", second), False), (re.sub(code, "", second, flags=re.S), False), (second.split("\n")[0] + "\n", False), (re.sub(path, other, second), False), (re.sub(path, "CommonModules/Нет/Ext/Module.bsl", second), False)):
            c = {"stand": "dump", "tool": "search_code", "args": {"query": q, "mode": "exact"}, "text": f"## Результаты поиска `{q}` (строк с совпадениями: 2)\n\n{first}\n{text}"}
            self.assertEqual(not self.failed(c), right, text)
        for more, text, right in (({}, first, False), ({}, "", False), ({"limit": 1}, first, True), ({"offset": 1}, second, True), ({"offset": 2}, "", True), ({"limit": 1}, first + second, False)):    # в шапке число до деления на страницы
            c = {"stand": "dump", "tool": "search_code", "args": {"query": q, "mode": "exact", **more}, "text": f"## Результаты поиска `{q}` (строк с совпадениями: 2)\n\n{text}\n{tail({'mode': 'exact', **more}, text.count('### '), 2)}"}
            self.assertEqual(not self.failed(c), right, (more, text))

    def test_pages_are_parts_of_one_list(self) -> None:
        """Строки первой страницы вместо второй, повтор между страницами и неверные числа под находками."""
        ask = {"query": "Процедура", "mode": "exact", "category": "Документ"}
        rows = [(p, n) for p, t in truth.FILES.items() if p.endswith(".bsl") and sweep.chosen(p, ask) for n, x in enumerate(index_checks.lines(t), 1) if "процедура" in x.lower()]
        full, page = self.search("dump", ask, rows), {**ask, "limit": 2, "offset": 1}
        for shown, good in ((rows[1:3], True), (rows[:2], False), (rows[2:4], False), ([rows[2], rows[1]], False)):
            answer = self.search("dump", page, shown, len(rows))
            self.assertFalse(self.failed(answer), "одна страница верна сама по себе")
            self.assertEqual(not self.failed(full, answer), good, shown)
        first = {**ask, "limit": 2}
        self.assertFalse(self.failed(self.search("dump", first, rows[:2], len(rows)), self.search("dump", {**first, "offset": 2}, rows[2:4], len(rows))))
        self.assertTrue(self.failed(self.search("dump", first, rows[:2], len(rows)), self.search("dump", {**first, "offset": 2}, rows[1:3], len(rows))), "строка есть на двух страницах")
        for call, was, now in ((page, "выдачи 2–3 из 6", "выдачи 1–3 из 6"), (page, "выдачи 2–3 из 6", "выдачи 2–4 из 6"), (page, "выдачи 2–3 из 6", "выдачи 2–3 из 7"), (page, "поиск с offset=3", "поиск с offset=1"), (page, "поиск с offset=3", "поиск с offset=0"),
                               (first, "Показано 2 из 6", "Показано 3 из 6"), (first, "Показано 2 из 6", "Показано 2 из 2"), (first, "Повторите тот же поиск с offset=2.", "")):
            answer = self.search("dump", call, rows[call.get("offset", 0):][:2], len(rows))
            self.assertIn(was, answer["text"])
            self.assertTrue(self.failed({**answer, "text": answer["text"].replace(was, now)}), (was, now))
        last = self.search("dump", {**ask, "limit": 4, "offset": 2}, rows[2:], len(rows))
        self.assertFalse(self.failed(last))
        self.assertTrue(self.failed({**last, "text": last["text"] + "Повторите тот же поиск с offset=6."}), "продолжать нечего")
        few = self.search("dump", {"query": "Процедура", "limit": 2}, self.modules("dump", "Процедура")[:2], len(self.modules("dump", "Процедура")))
        self.assertFalse(self.failed(few))
        self.assertTrue(self.failed({**few, "text": few["text"].replace("Показано 2 из", "Показано 3 из")}))

    def test_lines_with_the_word_are_counted(self) -> None:
        """Число строк в модуле: своё написание, а без него второе. Слово через точку с другим программа может не считать."""
        for q, text, right in (("ВЫБРАТЬ", ["Выбрать", "SELECT", "выбрать // select"], {2}), ("ВЫБРАТЬ", ["select", "Select 1", "Выбрать1"], {2}), ("StrFind", ["СтрНайти(А)", "Б"], {1}), ("Цена", ["Цена = 1", "Товар.Цена = Цена.Базовая", "Товар.Цена + Цена"], {2, 3}),
                               ("Цена", ["Товар.Цена"], {1}), ("Цена Товар", ["Цена", "Товар", "Нет"], {2}), ("Цена. Товар", ["Конец. Цена.", "Цена1"], {1})):
            self.assertEqual({*sweep.repeated(q, text)}, right, (q, text))

    def test_other_forms_are_named(self) -> None:
        """Перечень остальных форм объекта: по нему берут имя для следующего вызова."""
        named = next(c for c in self.CALLS if c["tool"] == "get_form_structure" and c["stand"] == "dump" and c["args"].get("form_name") == "ФормаДокумента")
        note = "другие формы: `ФормаСписка`. "
        title, rest = named["text"].split("\n", 1)
        text = f"{title}\n> Имя формы не задано. Из выгрузки выбрана форма `ФормаДокумента` (свойство `DefaultObjectForm`). У объекта в выгрузке есть и {note}Состав других форм из XML в ответ не включён.\n{rest}"
        c = {**named, "args": {k: v for k, v in named["args"].items() if k != "form_name"}, "text": text}
        self.assertFalse(self.failed(c))
        for said in ("другие формы: `ФормаДокумента`. ", "другие формы: `ФормаСписка`, `ФормаДокумента`. ", "другие формы: `ФормаСписка`, `ФормаСписка`. ", "другие формы: . ", ""):
            self.assertTrue(self.failed({**c, "text": c["text"].replace(note, said)}), said)
        self.assertFalse(self.failed(named), "форма названа, перечень не нужен")
        self.assertTrue(self.failed({**named, "text": c["text"].replace(note, "другие формы: `Чужая`. ")}))

    def test_patterns_are_all_there(self) -> None:
        """Раздел полного списка пропал, повторился или заменён соседним, хотя с selection он показан верно."""
        names = ["Документ", "Элемент справочника", "Список", "Обработка или отчёт", "Последовательные шаги"]
        test = next(x for x in effects.EFFECTS if x.tool == "form_patterns").test
        say = lambda *rows: SimpleNamespace(text="# Паттерны\n\n" + "\n".join(f"## {x}\n\nтекст" for x in rows))  # noqa: E731
        for full, good in ((names, True), ([*names, "Новый"], True), ([x for x in names if x != "Список"], False), ([*names, "Список"], False), (["Элемент справочника" if x == "Список" else x for x in names], False)):
            self.assertEqual(test(say("Список"), say(*full)), good, full)
        self.assertFalse(test(say("Список", "Документ"), say(*names)))

    def test_help_exact_and_partial(self) -> None:
        partial = ["СтрНайти", "СтрДлина", "СтрЗаменить", "СтрРазделить", "СтрСоединить", "СтрНачинаетсяС", "СтрЗаканчиваетсяНа"]
        for exact, names, expected in (
            (["Окр / Round"], partial, ("pass", "pass")),
            (["Окр / Round", "СокрЛП / TrimAll"], partial, ("fail", "pass")),
            (["Окр / Round"], [*partial, "СтрНайти"], ("pass", "fail")),
        ):
            with self.subTest(expected=expected):
                lab = Lab(None, [])

                def reply(stand, tool, args, **_):
                    pages = exact if args["query"] == "Окр" else [f"{name} / X" for name in names] if args["query"] == "Стр" else []
                    text = "".join(f"## {title}\nтекст {i}\n" for i, title in enumerate(pages))
                    return Answer(stand, tool, args, {"kind": "ok", "text": text, "ms": 0}, [])

                lab.call = reply  # type: ignore[method-assign]
                checks.help_pages(lab)
                got = {row["id"]: row["status"] for row in lab.checks}
                self.assertEqual((got["bsl_syntax_help.exact"], got["bsl_syntax_help.part.Стр"]), expected)

    def test_two_modules_of_one_name(self) -> None:
        """Модуль конфигурации дважды вместо модуля расширения: файлов показано столько же."""
        module, status = "CommonModules/ОбщегоНазначения/Ext/Module.bsl", {}
        for shown in (["cf/", "cfe/Доработки/"], ["cf/", "cf/"], ["cf/"]):
            lab = Lab(None, [])
            text = "".join(f"### `М` (строка 1)\nФайл в выгрузке `{x}{module}`\n" for x in shown)
            lab.server = lambda b, a, cache: contextlib.nullcontext(SimpleNamespace(call=lambda tool, q: {"kind": "ok", "text": text}))  # noqa: B023  # type: ignore[method-assign]
            with mock.patch.object(index_checks, "ready", lambda *a: True), tempfile.TemporaryDirectory() as tmp:
                index_checks.layouts(lab, Path("нет"), lambda **kw: [], Path(tmp))
            status[len(shown), len({*shown})] = next(c["status"] for c in lab.checks if c["id"] == "layout.side.both")
        self.assertEqual(status, {(2, 2): "pass", (2, 1): "fail", (1, 1): "fail"})

    def test_counted_rows_are_shown(self) -> None:
        """Число в шапке без самих строк и строка, показанная дважды, исправным поиском не считаются."""
        row = "### `М` (строка {})\n```bsl\nА = 1;\n```\n"    # как в 1.25.1, без пути файла
        say = lambda n, *at: {"kind": "ok", "text": f"## Строк с совпадениями: {n}\n" + "".join(map(row.format, at))}  # noqa: E731
        for answer, want in ((say(2, 1, 5), 2), (say(0), 0), (say(1), -1), (say(2, 1, 1), -1), (say(60, *range(50)), 60), (say(60, *range(49)), -1), ({"kind": "refusal", "text": "нет"}, -1)):
            self.assertEqual(index_checks.found(answer), want, answer["text"][:80])

    def test_verdict_in_other_words(self) -> None:
        good, bad = (next(c for c in self.CALLS if c["tool"] == "validate_query" and ("ОШИБКА" in c["args"]["query"]) is x) for x in (False, True))
        for text, ok in (("## Результат проверки\n\nЗапрос корректен", True), ("Запрос корректен.", True), ("❌ Запрос некорректен.", False), ("Запрос не корректен", False), ("Проверено", False),
                         ("Запрос не содержит ошибок.", True), ("✅ Запрос не содержит синтаксических ошибок", True), ("Ошибок нет, запрос корректен.", True), ("Ошибок не найдено.", True), ("✅ Ошибки не найдены.", True), ("Проверка прошла. Ошибок в запросе не выявлено.", True), ("**Запрос не содержит ни одной ошибки.**", True),
                         ("1С не ответила, поэтому ошибок не обнаружено. Результат неизвестен.", False), ("Ошибок не обнаружено. Результат неизвестен.", False), ("Проверка без ошибок не завершилась.", False), ("Проверка не выполнена. Ошибок не найдено.", False),
                         ("Запрос пуст, поэтому ошибок не обнаружено.", False), ("Синтаксических ошибок не обнаружено.", True), ("✅ Запрос корректен. Версию платформы определить не удалось.", True),
                         ("Запрос содержит ошибки.", False), ("Запрос корректен, но содержит синтаксические ошибки.", False), ("Запрос содержит синтаксические ошибки.", False), ("Запрос не содержит ошибок.\nНо он некорректен.", False)):
            self.assertEqual(not self.failed({**good, "text": text}), ok, text)
            self.assertTrue(self.failed({**bad, "text": text}), text)

    def test_hint_instead_of_data(self) -> None:
        """На пустой параметр, без которого не ответить, пришла подсказка. Записей в ней нет, и сверять её с эталоном нечем."""
        calls = (("execute_query", {"query": ""}), ("validate_query", {"query": ""}), ("get_form_structure", {"object_type": "Catalog", "object_name": ""}))
        for text, want in (("Укажите значение параметра {}.", set()), ("Готово", {"fail"}), ("execute_query выполнен", {"fail"}),
                           ("✅ Запрос корректен. Параметр {} пуст.\n\nпоказано строк: 1\n\n| Поле |\n|---|\n| 1 |\n\n**Заголовок:** Синоним формы", {"fail"})):
            with self.subTest(text):
                lab = Lab(None, [])
                lab.schema = {t: {"inputSchema": {"properties": {p: {} for p in args}}} for t, args in calls}
                lab.calls = {t: Answer("live", t, args, {"kind": "ok", "text": text.format([*args][-1]), "ms": 0}, []) for t, args in calls}
                sweep.run(lab)
                got = [c for c in lab.checks if ".every.live" in c["id"] or c["cause"] == "scanner-crash"]
                self.assertEqual(({c["status"] for c in got}, len(got), {c["cause"] for c in got}), (want, 3 * len(want), {"answer-wrong"} if want else set()))

    def test_scanner_fault_is_not_a_product_fault(self) -> None:
        """Эталон не посчитан: это сбой сканера, и остальные ответы он не отменяет."""
        good, lab = next(c for c in self.CALLS if c["tool"] == "validate_query" and "ОШИБКА" not in c["args"]["query"]), Lab(None, [])
        lab.calls = {t: Answer(good["stand"], t, good["args"], {"kind": "ok", "text": good["text"], "ms": 0}, []) for t in ("execute_query", "validate_query")}
        with mock.patch.dict(sweep.KINDS, {"execute_query": (("live",), sweep.table, lambda a: {}["нет такого ключа"], "")}):
            sweep.run(lab)
        self.assertEqual([(c["status"], c["cause"]) for c in lab.checks if ".every.live" in c["id"] or c["cause"] == "scanner-crash"], [("fail", "scanner-crash"), ("pass", "answer-wrong")])

    def test_answer_where_the_base_refuses(self) -> None:
        """1С на такой вызов отказывает, а программа ответила: это ошибка ответа, а не сканера."""
        for name, args in (("get_form_structure", {"object_type": "Document", "object_name": "ЗаказПокупателя?x=1"}), ("get_storage_structure", {"object_type": "Catalog", "object_name": "Договоры?x=1"}),
                           ("get_event_log", {"start_date": "вчера"}), ("execute_query", {"query": "УДАЛИТЬ"})):
            with self.subTest(name):
                lab = Lab(None, [])
                lab.calls["0"] = Answer("live", name, args, {"kind": "ok", "text": "# Готово", "ms": 0}, [])
                sweep.run(lab)
                self.assertEqual([(c["status"], c["cause"], "1С отказала" in c["actual"]) for c in lab.checks if c["tool"] == name or c["cause"] == "scanner-crash"], [("fail", "answer-wrong", True)])

    def test_missing_object(self) -> None:
        """На имя, которого в базе нет, удачный ответ неверен."""
        c = next(c for c in self.CALLS if c["args"].get("object_name") == "ЗаказПокупателя")
        self.assertTrue(self.failed({**c, "args": {**c["args"], "object_name": "ЗаказПокупателя#1"}, "text": "# `` (``)"}))

    def test_both_languages(self) -> None:
        """smart находит слово языка в обоих написаниях."""
        for word, other in (("ВЫБРАТЬ", "select"), ("StrFind", "СтрНайти")):
            path, rows = next((p, sweep.file_lines(t)) for p, t in sweep.dumps()["rnd"].items() if p.endswith(".bsl") and other in t and word not in t)
            n = next(i for i, x in enumerate(rows) if other in x)
            c = {"stand": "rnd", "tool": "search_code", "args": {"query": word, "limit": 1}, "text": f"## Найдено модулей с совпадениями: {len(self.modules('rnd', word))}\n\n### `{sweep.module_name(path)}` (строка {n + 1}, строк с совпадениями в модуле: {sweep.repeated(word, rows).start})\nФайл в выгрузке `{path}`\n```bsl\n{rows[n]}\n```"}
            self.assertEqual(self.failed(c), set())
            self.assertTrue(self.failed({**c, "args": {"query": "НетТакогоСлова", "limit": 1}}))

    def test_new_section_and_field(self) -> None:
        """Ответ дополнили: сверка его не бракует."""
        for c in self.CALLS:
            if c["tool"] == "get_object_structure":
                self.assertEqual(self.failed({**c, "text": c["text"].rstrip() + "\n\n## Новый раздел\n\n- **Новое** - значение\n"}), set(), c["args"])
            if c["tool"] == "get_event_log":
                self.assertEqual(self.failed({**c, "text": re.sub(r"(?m)^(- Пользователь: .*)$", r"\1\n- Новое поле: значение", c["text"])}), set())


if __name__ == "__main__":
    unittest.main()
