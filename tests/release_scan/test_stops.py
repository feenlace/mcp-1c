"""Что останавливает выпуск, а что нет. Без сервера и сети: python -m unittest discover tests/release_scan"""

from __future__ import annotations

import contextlib
import copy
import hashlib
import http.client
import io
import json
import os
import re
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
from email.message import Message
from pathlib import Path
from types import SimpleNamespace
from typing import Callable
from unittest import mock

import scan
from m1c import checks, index_checks, release, report, stands, static_go, sweep, truth, whole
from m1c.fake1c import Fake1C
from m1c.lab import Answer, Lab, fields
from m1c.server import Server


def check(cid: str, status: str = "pass", **kw) -> dict:
    return {"id": cid, "title": cid, "status": status, "tool": None, "param": None, "area": "answer", "sev": "major", "cause": cid, "actual": "", **kw}


def rep(version: str, *checks: dict) -> dict:
    schema = {"t": {"description": "", "required": ["q"], "params": {p: {"type": "string", "description": "", "enum": []} for p in ("q", "tz")}}}
    answer = {"tool": "t", "args": {}, "answer": "{}", "fields": ["rows", "rows[].line", "rows[].path"]}
    return {"version": version, "calls": 1, "seconds": 1, "checks": [check("server.alive"), *checks], "schema": schema, "answers": {"t {}": answer}}


CRASH = dict(status="fail", cause="scanner-crash", actual="AttributeError")
SELF = ("scanner.damage", "scanner.effects")  # самопроверки сканера


def blind(cid: str, status: str = "fail") -> dict:
    return check(cid, status, cause="scanner", area="source", actual="порча не замечена")


class Stops(unittest.TestCase):
    def setUp(self) -> None:
        self.old = rep("1.0.0", check("a"), check("b"), check("t.tz.type", tool="t", param="tz"))
        self.new = copy.deepcopy(self.old)
        self.new["version"] = "1.1.0-local"

    def why(self, accept: tuple = ()) -> dict:
        return scan.stops(self.new, self.old, report.compare(self.new, self.old), list(accept))[1]

    def drop(self, cid: str) -> None:
        self.new["checks"] = [c for c in self.new["checks"] if c["id"] != cid]

    def test_same(self) -> None:
        self.assertEqual(self.why(), {})

    def test_regressed(self) -> None:
        self.new["checks"][1]["status"] = "fail"
        self.assertEqual(set(self.why()), {"a"})

    def test_old_failure_does_not_stop(self) -> None:
        for r in (self.old, self.new):
            r["checks"][1]["status"] = "fail"
        self.assertEqual(self.why(), {})

    def test_vanished(self) -> None:
        self.drop("b")
        self.assertEqual(set(self.why()), {"b"})

    def test_answer_is_not_asked_any_more(self) -> None:
        """Вызов был собран из имени в прошлом ответе. Сама порча в таком ответе выпуск останавливает."""
        cid = "get_object_structure.every.live.Subsystem.Касса"
        self.old["checks"].append(check(cid))
        self.assertEqual(self.why(), {})
        self.new["refused"] = [cid]
        self.assertEqual(set(self.why()), {cid}, "вызов остался, но теперь отклонён")
        self.new["checks"].append(check(cid, "fail"))
        self.assertEqual(set(self.why()), {cid})

    def test_skipped_now(self) -> None:
        self.new["checks"][2]["status"] = "skip"
        self.assertEqual(set(self.why()), {"b"})
        self.old["checks"][2]["status"] = "skip"
        self.assertEqual(self.why(), {}, "не выполнялась и раньше")

    def test_new_param_without_check_does_not_stop(self) -> None:
        self.new["checks"].append(check("t.extra.effect", "skip", tool="t", param="extra"))
        self.assertEqual(self.why(), {})

    def test_source_checks_do_not_stop(self) -> None:
        for r in (self.old, self.new):
            r["checks"] += [check("contract.x.handler", area="source"), check("contract.y.used", area="source")]
        self.new["checks"][-1]["status"] = "fail"
        self.assertEqual(self.why(), {})
        self.drop("contract.x.handler")
        self.assertEqual(self.why(), {}, "запуск без --source")

    def test_param_gone_is_named_once(self) -> None:
        del self.new["schema"]["t"]["params"]["tz"]
        self.drop("t.tz.type")
        self.assertEqual(set(self.why()), {"schema.t.tz"})

    def test_type_and_required(self) -> None:
        self.new["schema"]["t"]["params"]["tz"]["type"] = "integer"
        self.new["schema"]["t"]["required"].append("tz")
        self.assertEqual(self.why(), {"schema.t.tz": "изменилось: тип; стал обязательным"})

    def test_requirement_lifted_does_not_stop(self) -> None:
        self.old["checks"].append(check("t.q.required", tool="t", param="q"))
        self.new["schema"]["t"]["required"] = []
        self.assertEqual(self.why(), {})

    def test_enum(self) -> None:
        was, now = (r["schema"]["t"]["params"]["tz"] for r in (self.old, self.new))
        was["enum"], now["enum"] = ["a", "b"], ["a", "b", "c"]
        self.assertEqual(self.why(), {}, "новое значение никому не мешает")
        now["enum"] = ["a"]
        self.assertEqual(self.why(), {"schema.t.tz": "больше не принимает: b"})
        was["enum"] = []
        self.assertEqual(self.why(), {"schema.t.tz": "принимает только значения из списка"}, "раньше годилось любое")
        for status, took, want in (("fail", ["a"], {"schema.t.tz"}), ("pass", ["a"], set()), ("pass", ["a", "b"], {"schema.t.tz"}), ("pass", [], {"schema.t.tz"})):
            for r in (self.old, self.new):
                r["took"] = {"t.tz": took} if status == "pass" else {}
                r["checks"] = [c for c in r["checks"] if c["id"] != "t.tz.enum"] + [check("t.tz.enum", status, tool="t", param="tz")]
            self.assertEqual(set(self.why()), want, f"неизвестное значение: {status}, приняты {took}, в списке только a")
            twin = copy.deepcopy(self.new)
            report.confirm(self.new, twin, self.old)
            self.assertEqual((set(self.why()), self.new["unstable"]), (want, []))

    def test_values_the_version_took(self) -> None:
        """Принятые значения собираются по удачным вызовам, и только у параметра, где проверено неизвестное."""
        lab = Lab(None, [])
        for n, (value, kind) in enumerate((("orphans", "ok"), ("containing", "ok"), ("нет", "refusal"), (5, "ok"))):
            lab.calls[str(n)] = Answer("dump", "t", {"tz": value, "q": "x"}, {"kind": kind, "text": "", "ms": 0}, [])
        lab.add("t.tz.enum", "Неизвестное значение", True, tool="t", param="tz")
        self.assertEqual(report.took(lab), {"t.tz": ["containing", "orphans"]})

    def test_server_did_not_start_is_named_alone(self) -> None:
        self.old["checks"].append(check("server.start"))
        self.new.update(schema={}, checks=[check("server.start", "fail")])
        down, why = scan.stops(self.new, self.old, report.compare(self.new, self.old), [])
        self.assertEqual((down, why), (["server.start"], {}))

    def test_enum_lifted_does_not_stop(self) -> None:
        self.old["schema"]["t"]["params"]["tz"]["enum"] = ["a", "b"]
        self.old["checks"].append(check("t.tz.enum", tool="t", param="tz"))
        self.assertEqual(self.why(), {})

    def test_new_requirement_explains_lost_checks(self) -> None:
        self.new["schema"]["t"]["required"].append("tz")
        self.old["checks"].append(check("t.q.type", tool="t", param="q"))
        self.assertEqual(set(self.why()), {"schema.t.tz"})

    def test_tool_gone(self) -> None:
        self.new["schema"] = {}
        self.drop("t.tz.type")
        self.assertEqual(set(self.why()), {"schema.t"})

    def test_new_optional_param_does_not_stop(self) -> None:
        self.new["schema"]["t"]["params"]["extra"] = {"type": "string", "description": "", "enum": []}
        self.assertEqual(self.why(), {})

    def test_field_gone(self) -> None:
        self.new["answers"]["t {}"]["fields"] = ["rows", "rows[].path"]
        self.assertEqual(set(self.why()), {"field.t.rows[].line"})
        self.new["answers"]["t {}"]["fields"] = ["items"]
        self.assertEqual(set(self.why()), {"field.t.rows"})

    def test_field_moved_to_another_answer(self) -> None:
        """Пустой список полей - это тоже ответ: поле могло перейти в него или из него."""
        for r, first, second in ((self.old, ["a"], []), (self.new, [], ["a"])):
            r["answers"] = {key: {"tool": "t", "args": {}, "answer": key, "fields": f} for key, f in (("t 1", first), ("t 2", second))}
        self.assertEqual(self.why(), {})
        self.new["answers"]["t 2"]["fields"] = []
        self.assertEqual(set(self.why()), {"field.t.a"})

    def test_build_without_a_number(self) -> None:
        """Сборке без номера версии паспорту назвать нечего. Остальные поля и сборки с номером проверяются как раньше."""
        for line, fields_now, want in (("mcp-1c dev", ["edition"], set()), ("mcp-1c dev", [], {"field.environment_passport.edition"}), ("mcp-1c v1.31.0", ["edition"], {"field.environment_passport.product_version"})):
            for r, f in ((self.old, ["edition", "product_version"]), (self.new, fields_now)):
                r["answers"]["p"] = {"tool": "environment_passport", "args": {}, "answer": "{}", "fields": f}
            self.new["version_line"] = line
            self.assertEqual(set(self.why()), want, (line, fields_now))

    def test_all_fields_gone(self) -> None:
        self.new["answers"]["t {}"]["fields"] = []
        self.assertEqual(set(self.why()), {"field.t.rows"})

    def test_failed_answer_has_no_fields(self) -> None:
        self.new["answers"]["t {}"]["fields"] = None
        self.assertEqual(self.why(), {})

    def test_check_broken_by_answer(self) -> None:
        self.new["checks"].append(check("scanner.crash.f.1", **CRASH))
        self.assertEqual(set(self.why()), {"scanner.crash.f.1"})
        self.old["checks"].append(check("scanner.crash.f.1", **CRASH))
        self.assertEqual(self.why(), {}, "сломана и на прошлой версии: дело в сканере")

    def test_source_parser_does_not_stop(self) -> None:
        self.new["checks"].append(check("scanner.crash.f.1", **CRASH, area="source"))
        self.assertEqual(self.why(), {})

    def test_accepted(self) -> None:
        del self.new["schema"]["t"]["params"]["tz"]
        self.drop("t.tz.type")
        entry = {"id": "schema.t.tz", "baseline": "1.0.0", "reason": "не нужен"}
        self.assertEqual(self.why((entry,)), {})
        self.assertEqual(self.new["verdict"]["accepted"], {"schema.t.tz": "не нужен"})
        self.assertEqual(set(self.why(({**entry, "baseline": "0.9.0"},))), {"schema.t.tz"}, "запись для другой версии")


class TwoRuns(unittest.TestCase):
    def test_flaky_is_marked_and_not_fixed(self) -> None:
        old = rep("1.0.0", check("a"), check("b", "fail"))
        one, two = rep("1.1.0", check("a", "fail"), check("b", "fail")), rep("1.1.0", check("a"), check("b"))
        report.confirm(one, two)
        self.assertEqual({c["id"] for c in one["checks"] if c.get("flaky")}, {"a", "b"})
        diff = report.compare(one, old)
        self.assertEqual((diff["regressed"], diff["fixed"]), ([], []))

    def test_skip_does_not_excuse(self) -> None:
        one, two = rep("1.1.0", check("a", "fail")), rep("1.1.0", check("a", "skip"))
        report.confirm(one, two)
        self.assertEqual(one["checks"][0]["status"], "fail")

    def test_schema_changed_once(self) -> None:
        """Параметр, тип или значение, пропавшие в одном прогоне из двух, выпуск не останавливают."""
        old = rep("1.0.0")
        old["schema"]["t"]["params"]["tz"]["enum"] = ["a", "b"]
        broken = {"schema.t": lambda s: s.pop("t"), "schema.t.tz": lambda s: s["t"]["params"].pop("tz"), "type": lambda s: s["t"]["params"]["tz"].update(type="integer"),
                  "enum": lambda s: s["t"]["params"]["tz"].update(enum=["a"]), "closed": lambda s: s["t"]["params"]["q"].update(enum=["a"]), "required": lambda s: s["t"]["required"].append("tz")}
        for name, spoil in broken.items():
            for runs in ((1, 0), (0, 1), (1, 1)):
                one, two = (rep("1.1.0") for _ in runs)
                for r, bad in zip((one, two), runs):
                    r["schema"] = copy.deepcopy(old["schema"])
                    if bad:
                        spoil(r["schema"])
                report.confirm(one, two, old)
                diff = report.compare(one, old)
                with self.subTest(name, runs=runs):
                    self.assertEqual((len(scan.stops(one, old, diff, [])[1]), len(diff["unstable"])), (1, 0) if all(runs) else (0, 1))
                    self.assertEqual("Нестабильно, только в одном прогоне" in report.summary(one, diff), not all(runs))

    def test_field_lost_once_or_twice(self) -> None:
        answer = lambda *fields: {"k": {"tool": "t", "args": {}, "stand": "dump", "answer": "", "fields": list(fields)}}  # noqa: E731
        old = rep("1.0.0")
        old["answers"] = answer("a", "b")
        for runs in ((1, 0), (0, 1), (1, 1)):
            one, two = (rep("1.1.0") for _ in runs)
            for r, bad in zip((one, two), runs):
                r["answers"] = answer(*("a",) if bad else ("a", "b"))
            report.confirm(one, two, old)
            diff = report.compare(one, old)
            with self.subTest(runs=runs):
                self.assertEqual((list(scan.stops(one, old, diff, [])[1]), [s["id"] for s in diff["unstable"]]), (["field.t.b"], []) if all(runs) else ([], ["field.t.b"]))

    def test_skipped_once_or_twice(self) -> None:
        old = rep("1.0.0", check("a"))
        for first, second, stop in (("skip", "skip", {"a"}), ("skip", "pass", set()), ("pass", "skip", set())):
            one, two = rep("1.1.0", check("a", first)), rep("1.1.0", check("a", second))
            report.confirm(one, two, old)
            with self.subTest(first=first, second=second):
                self.assertEqual((set(scan.stops(one, old, report.compare(one, old), [])[1]), "flaky" in one["checks"][0]), (stop, not stop))

    def test_answer_failed_once_takes_fields_from_second_run(self) -> None:
        for first, second, want in ((None, ["a"], ["a"]), (["a"], ["b"], ["a", "b"]), (None, None, None)):
            one, two = rep("1.1.0"), rep("1.1.0")
            one["answers"]["t {}"]["fields"], two["answers"]["t {}"]["fields"] = first, second
            report.confirm(one, two)
            self.assertEqual(one["answers"]["t {}"]["fields"], want)

    def test_broken_once_takes_checks_from_second_run(self) -> None:
        old = rep("1.0.0", check("a"), check("b"))
        one, two = rep("1.1.0", check("scanner.crash.f.1", **CRASH)), rep("1.1.0", check("a"), check("b"))
        report.confirm(one, two)
        self.assertEqual(scan.stops(one, old, report.compare(one, old), [])[1], {})

    def test_broken_twice_at_different_lines(self) -> None:
        old = rep("1.0.0", check("a"))
        one, two = (rep("1.1.0", check("a"), check(f"scanner.crash.f.{n}", **CRASH)) for n in (1, 2))
        report.confirm(one, two)
        self.assertEqual(set(scan.stops(one, old, report.compare(one, old), [])[1]), {"scanner.crash.f.1"})

    def test_skipped_then_failed(self) -> None:
        """После сбоя шага следующие пропускаются. Шаг, который не прошёл ни в одном прогоне, - сбой."""
        old = rep("1.0.0", check("a"), check("b"))
        one, two = rep("1.1.0", check("a", "fail"), check("b", "skip")), rep("1.1.0", check("a"), check("b", "fail"))
        report.confirm(one, two)
        self.assertEqual(set(scan.stops(one, old, report.compare(one, old), [])[1]), {"b"})

    def test_failed_only_in_second_run_is_unstable(self) -> None:
        one, two = rep("1.1.0", check("a", "fail"), check("b")), rep("1.1.0", check("a"), check("b", "fail"))
        report.confirm(one, two)
        self.assertEqual([c["id"] for c in one["checks"] if c.get("flaky")], ["a", "b"])

    def test_crash_of_separate_server_stays(self) -> None:
        old, crash = rep("1.0.0", check("cache.crash")), check("cache.crash", "fail", crash=True)
        for one, two in ((crash, check("cache.crash")), (check("cache.crash"), crash), (check("cache.crash", "skip"), crash)):
            new = rep("1.1.0", dict(one))
            report.confirm(new, rep("1.1.0", dict(two)))
            with self.subTest(one["status"]):
                self.assertEqual((scan.stops(new, old, report.compare(new, old), [])[1], "flaky" in new["checks"][1]), ({"cache.crash": "работало и перестало"}, False))

    def test_server_crash_stays(self) -> None:
        old, full, cut = rep("1.0.0", check("a")), rep("1.1.0", check("a")), rep("1.1.0")
        cut["checks"][0]["status"] = "fail"
        report.crashed(full, cut)
        down, why = scan.stops(full, old, report.compare(full, old), [])
        self.assertEqual((down, why), (["server.alive"], {}))


    def test_both_versions_crashed(self) -> None:
        """Прошлая версия упала так же: сборка всё равно не проверена, публиковать её нельзя."""
        for cid in report.SERVER:
            old, new = (rep(v, check(cid, "fail")) for v in ("1.0.0", "1.1.0"))
            with self.subTest(cid):
                self.assertIn(cid, scan.stops(new, old, report.compare(new, old), [])[0])

    def test_cut_report_is_noticed(self) -> None:
        self.assertEqual(report.cut(rep("1.0.0", check("a", "fail"), check("scanner.crash.f.1", **CRASH, area="source"))), [])
        for c in (check("server.start", "fail"), check("scanner.crash.f.1", **CRASH), *map(blind, SELF)):
            self.assertEqual(report.cut(rep("1.0.0", c)), [c["title"]])


class PreviousRelease(unittest.TestCase):
    def test_failed_start_is_repeated(self) -> None:
        """Прошлая версия один раз не запустилась: без повтора сравнивать было бы не с чем."""
        cut, full = rep("1.0.0", check("server.start", "fail")), rep("1.0.0", check("a"))
        for runs, seconds, want in (([cut, full], 1, full), ([full], 1, full), ([cut], scan.LIMIT, cut)):
            with self.subTest(len(runs)), tempfile.TemporaryDirectory() as tmp, mock.patch.object(scan, "scan", side_effect=runs), \
                    mock.patch.object(scan, "save"), mock.patch.object(release, "get", return_value=(None, None)), \
                    mock.patch("time.monotonic", side_effect=[0, seconds]):
                self.assertIs(scan.by_version("1.0.0", mock.Mock(out=Path(tmp), fresh=False)), want)

    def test_blind_report_is_not_taken_from_disk(self) -> None:
        """Самопроверка не прошла в сохранённом отчёте: версия проверяется заново."""
        for cid in SELF:
            for status, again in (("fail", [rep("1.0.0", blind(cid)), rep("1.0.0", blind(cid, "pass"))]), ("fail", [rep("1.0.0", blind(cid))] * 2), ("pass", [])):
                with self.subTest(cid, status=status), tempfile.TemporaryDirectory() as tmp, mock.patch.object(scan, "scan", side_effect=again) as run, \
                        mock.patch.object(scan, "save"), mock.patch.object(release, "get", return_value=(None, None)):
                    Path(tmp, "1.0.0").mkdir()
                    Path(tmp, "1.0.0", "report.json").write_text(json.dumps(rep("1.0.0", blind(cid, status))), encoding="utf-8")
                    got = scan.by_version("1.0.0", mock.Mock(out=Path(tmp), fresh=False))
                    self.assertEqual((run.call_count, report.cut(got)), (len(again), report.cut(again[-1]) if again else []))


    def test_damaged_report_is_not_taken_from_disk(self) -> None:
        """Сохранённый отчёт оборван, пуст или без ответов: версия проверяется заново, а годный берётся готовым."""
        good, fresh = rep("1.0.0", check("a")), rep("1.0.0", check("b"))
        for text, again in ((json.dumps(good), False), ("{}", True), ("null", True), ("", True), (json.dumps(good)[:-9], True), (json.dumps({**good, "answers": {}}), True)):
            with self.subTest(text[:40]), tempfile.TemporaryDirectory() as tmp, mock.patch.object(scan, "scan", return_value=fresh), mock.patch.object(scan, "save"), mock.patch.object(release, "get", return_value=(None, None)):
                Path(tmp, "1.0.0").mkdir()
                Path(tmp, "1.0.0", "report.json").write_text(text, encoding="utf-8")
                self.assertEqual(scan.by_version("1.0.0", mock.Mock(out=Path(tmp), fresh=False)), fresh if again else good)


class Codes(unittest.TestCase):
    """Код возврата целиком: что разрешает выпуск, что нет."""

    def run_scan(self, new: dict | list[dict], *old: dict | Exception, baseline: str | None = None, keys: tuple[str, ...] = ()) -> tuple[int, str]:
        """Новая версия 1.1.0 против 1.0.0. new - отчёт или список отчётов по прогонам, old - отчёт прошлой версии или то, чем закончилась попытка его получить."""
        runs = new if isinstance(new, list) else [new] * 2
        out = io.TextIOWrapper(io.BytesIO(), encoding="utf-8")
        with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as stack:
            (binary := Path(tmp, "mcp-1c")).write_bytes(b"")
            for p in (mock.patch.object(sys, "argv", ["scan.py", "--binary", str(binary), "--out", tmp, *(["--baseline", baseline] if baseline else []), *keys]), mock.patch.object(release, "binary_version", return_value="1.1.0"),
                      mock.patch.object(release, "published", return_value="1.0.0"), mock.patch.object(scan, "scan", side_effect=runs), mock.patch.object(scan, "save", return_value=[]),
                      mock.patch.object(scan, "by_version", side_effect=old), mock.patch.object(scan.signal, "signal"), contextlib.redirect_stdout(out)):
                stack.enter_context(p)
            code = scan.main()
        out.flush()
        return code, out.buffer.getvalue().decode("utf-8")

    def test_map_can_be_switched_off(self) -> None:
        """Без карты код возврата и сводка те же, а карта прошлого прогона не остаётся."""
        new, old = rep("1.1.0-local", check("a", "fail")), rep("1.0.0", check("a"))
        (code, text), (same, short) = self.run_scan(new, old), self.run_scan(new, old, keys=("--no-map",))
        self.assertEqual((code, text.count("\nКарта: "), short.count("Карта: ")), (same, 1, 0))
        self.assertEqual([x for x in text.splitlines() if x and not x.startswith("Карта: ")], [x for x in short.splitlines() if x])
        for page in (True, False):
            with self.subTest(page), tempfile.TemporaryDirectory() as tmp, mock.patch.object(report, "html", side_effect=lambda r, d, path: path.write_text("новая", encoding="utf-8")):
                Path(tmp, "map.html").write_text("прошлая", encoding="utf-8")
                scan.save(old, None, Path(tmp), page)
                self.assertEqual([p.read_text(encoding="utf-8") for p in Path(tmp).glob("map.html")], ["новая"] if page else [])

    def test_full_comparison(self) -> None:
        self.assertEqual(self.run_scan(rep("1.1.0-local", check("a")), rep("1.0.0", check("a")))[0], 0)

    def test_incomplete_comparison_stops(self) -> None:
        cases = {"прошлый выпуск не скачался": (rep("1.1.0-local"), release.Unavailable("нет сети")), "отчёт прошлой версии оборван": (rep("1.1.0-local"), rep("1.0.0", check("server.start", "fail")))}
        for cid in SELF:
            cases[f"{cid} у новой версии"] = rep("1.1.0-local", blind(cid)), rep("1.0.0", blind(cid, "pass"))
            cases[f"{cid} у прошлой версии"] = rep("1.1.0-local", blind(cid, "pass")), rep("1.0.0", blind(cid))
        for name, (new, old) in cases.items():
            with self.subTest(name):
                code, text = self.run_scan(new, old)
                self.assertEqual((code, report.summary(new, None).count("\nПроверено не всё: "), text.count("\nПроверено не всё: ")), (3, 1, 1))

    def test_baseline_from_file(self) -> None:
        """Файл без отчёта - это неполное сравнение, а не отказ от него."""
        good = rep("1.0.0", check("a"))
        for text, want, reason in ((json.dumps(good), 0, 0), ("{}", 3, 1), ("null", 3, 1), ("[]", 3, 1), ("", 3, 1), (json.dumps(good)[:-9], 3, 1), (json.dumps({**good, "checks": []}), 3, 1), (json.dumps({**good, "checks": [{}]}), 3, 1),
                                   (json.dumps({k: v for k, v in good.items() if k != "answers"}), 3, 1), *((json.dumps({**good, k: v}), 3, 1) for k in ("answers", "schema") for v in ({}, {"t {}": None})), (None, 0, 0)):
            with self.subTest(text), tempfile.TemporaryDirectory() as tmp:
                Path(tmp, "old.json").write_text(text or "", encoding="utf-8")
                code, said = self.run_scan(rep("1.1.0-local", check("a")), baseline="no" if text is None else str(Path(tmp, "old.json")))
                self.assertEqual((code, said.count("нет отчёта сканера")), (want, reason))

    def test_failed_self_check_is_not_a_regression(self) -> None:
        """Самопроверка не прошла только у новой версии: сравнение неполное, но в программе ничего не отвалилось."""
        for cid in SELF:
            old, bad, good = rep("1.0.0", blind(cid, "pass")), rep("1.1.0-local", blind(cid)), rep("1.1.0-local", blind(cid, "pass"))
            for r in (old, bad, good):
                r.update(version_line="", platform="", date="", static={})
            with self.subTest(cid):
                code, text = self.run_scan([copy.deepcopy(bad), bad], old)
                self.assertEqual(code, 3)
                self.assertIn("\nПроверено не всё: Не прошла самопроверка сканера: ", text)
                self.assertIn("отвалилось 0, новые сбои 0", text)
                self.assertNotIn("выпуск не останавливает", text)
                self.assertNotIn("  отвалилось  ", text)
                self.assertEqual(report.compare(bad, old)["regressed"], [], "заголовок карты строится по этому списку")
                self.assertEqual(self.run_scan([copy.deepcopy(bad), good], old)[0], 0, "повтор прошёл")

    def test_source_findings_are_notes(self) -> None:
        for bad in (check("contract.x.used", "fail", area="source"), check("scanner.crash.run.1", **CRASH, area="source")):
            old = rep("1.0.0", check("contract.x.used", area="source"))
            with self.subTest(bad["id"]):
                code, text = self.run_scan(rep("1.1.0-local", bad), old)
                self.assertEqual((code, "\nЗамечание: " in text), (0, True))


class OldVersion(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = Fake1C()
        self.addCleanup(self.fake.close)

    def args(self, known: set[str]) -> stands.Args:
        with mock.patch.object(stands, "flags", return_value=known):
            return stands.Args(Path("x"), Path("x"), self.fake.nowhere)

    def test_never_calls_the_default_address(self) -> None:
        """Версии без --stdio всегда обращаются к базе, без --base - к localhost:8080, где может быть чужая служба."""
        old, new = self.args({"base", "dump"}), self.args({"base", "dump", "stdio"})
        self.assertIn(self.fake.nowhere, old(dump=Path("d")))
        self.assertNotIn(self.fake.nowhere, old(base=self.fake.url()))
        self.assertNotIn("--base", new(dump=Path("d")))

    def test_address_refuses(self) -> None:
        host, port = self.fake.nowhere.split("/")[2].split(":")
        self.assertRaises(OSError, socket.create_connection, (host, int(port)), 5)


class Temporary(unittest.TestCase):
    """Сервер подменён сценарием Python, поэтому работает и в Windows."""

    LOOP = "import json, os, sys, time\nsay = lambda m, r: print(json.dumps({'id': m['id'], 'result': r}), flush=True)\nfor line in sys.stdin:\n    m = json.loads(line)\n    if m['method'] == 'initialize': say(m, {})\n"

    def setUp(self) -> None:
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.ws, self.lab = Path(folder.name), Lab(None, [])

    def server(self, body: str):
        return self.lab.server(Path(sys.executable), ["-c", self.LOOP + body], self.ws / "cache")

    def test_crash_on_last_call(self) -> None:
        """Вывод закрывается раньше, чем процесс завершается: в этот миг poll() ещё пуст."""
        with self.server("    elif 'id' in m: os.close(1); time.sleep(0.5); os._exit(2)\n") as sv:
            self.assertEqual(sv.call("t", {}, 20)["kind"], "dead")
        self.assertEqual(len(self.lab.fallen), 1)

    def test_no_answer_to_last_call(self) -> None:
        with self.server("") as sv:
            sv.call("t", {}, 0.5)
        self.assertIn("нет ответа", self.lab.fallen[0])

    def test_fine(self) -> None:
        with self.server("    elif 'id' in m: print(5); say(m, {'content': []})\n") as sv:
            self.assertEqual(sv.call("t", {}, 20)["kind"], "ok")
            self.assertEqual(sv.noise, ["5\n".replace("\n", os.linesep)], "число - не сообщение протокола")
        self.assertEqual(self.lab.fallen, [])

    def test_endless_pages(self) -> None:
        with self.server("    elif 'id' in m: say(m, {'tools': [{'name': 't'}], 'nextCursor': 'x'})\n") as sv:
            self.assertEqual(sv.tools(), [])

    def test_slow_answers_do_not_outlive_the_run(self) -> None:
        with self.server("    elif 'id' in m: say(m, {'content': []})\n") as sv, mock.patch.object(Server, "until", 0):
            self.assertEqual(sv.call("t", {}, 20)["kind"], "timeout")
        self.assertIn("время прогона вышло", self.lab.fallen[0])

    def test_panic_is_named(self) -> None:
        body = "    elif 'id' in m: sys.stderr.write('panic: index out of range\\n' + 'goroutine 1\\n' * 300); sys.stderr.flush(); os._exit(2)\n"
        with self.server(body) as sv:
            (sv.cache / "server.log").write_text("ERROR другой инструмент\n" * 50, encoding="utf-8")
            sv.call("t", {}, 20)
        self.assertIn("panic: index out of range", self.lab.fallen[0])
        self.assertNotIn("другой инструмент", self.lab.fallen[0])

    def test_time_is_over(self) -> None:
        with self.server("") as sv, mock.patch.object(Server, "until", 0):
            sv.call("t", {}, 60)
            sv.proc.wait(5)
        self.assertIn("время прогона вышло", self.lab.fallen[0])


class Subsystems(unittest.TestCase):
    """Имена подсистем из ответа analyze_subsystems: проверяется каждое, а не только узнанные."""

    PATHS = {"Склады": ["Склад", "Продажи.Розница"], "Документ.Оплата": ["Продажи.Розница.Касса"], "Контрагенты": ["Продажи", "Продажи.Розница"]}

    def failed(self, change: dict[str, str], short: bool = False, root: dict[tuple[str, str], str] | None = None) -> set[str]:
        """Что не прошло, если в ответах заменить пути. Остальные инструменты отвечают верно на всё, что им передали."""
        class Fake(Lab):
            def call(self, stand: str, tool: str, args: dict, *_: object, **__: object) -> Answer:
                if tool == "analyze_subsystems":
                    text = "\n".join(f"- {change.get(p, p.split('.')[-1] if short else p)} (корень: {(root or {}).get((args['object'], p), p.split('.')[0])})" for p in Subsystems.PATHS[args["object"]])
                    return Answer(stand, tool, args, {"kind": "ok", "text": text, "ms": 0}, [])
                name = args.get("object_name") or args.get("name") or ""
                inside = next((c for p, c in checks.members() if name in (p, checks.full_name(p)) or short and p.split(".")[-1] == name), None)
                names = [checks.m.ru_name(c) for c in inside or []]
                text = json.dumps({"content": names}, ensure_ascii=False) if tool == "metadata_summary" else "## Состав\n" + "\n".join(f"- {n}" for n in names)
                return Answer(stand, tool, args, {"kind": "refusal" if inside is None else "ok", "text": text, "ms": 0}, [])

        lab = Fake(mock.Mock(), [])
        checks.portable(lab)
        return {c["id"].split(".", 2)[2] for c in lab.checks if c["status"] == "fail" and c["id"].startswith(("names.subsystem.get_", "names.subsystem.metadata_"))}

    EVERY = {"get_object_structure.dump", "metadata_summary.dump", "metadata_summary.object.dump", "get_object_structure.live"}

    def test_every_shown_name_is_checked(self) -> None:
        every = self.EVERY
        self.assertEqual(self.failed({}), set())
        self.assertEqual(self.failed({"Продажи.Розница": "Продажи.Неверная.Розница", "Продажи.Розница.Касса": "Продажи.Касса"}), every, "верные Продажи и Склад рядом не выручают")
        self.assertEqual(self.failed({"Продажи.Розница.Касса": "Продажи.Касса"}), every)
        for o in ("Склады", "Контрагенты"):  # второй ответ называет верный корень
            for root in ("Закупки", "Нет такой", ""):
                self.assertEqual(self.failed({}, root={(o, "Продажи.Розница"): root}), every, (o, root))

    def test_containing_checks_the_root(self) -> None:
        """Состав подсистем у объекта: верное имя с чужим или пустым корнем не проходит, даже если рядом верные строки."""
        target = "Report.АнализПродаж"
        paths = [p for p, objects in checks.members() if target in objects]
        self.assertIn("Закупки.Подсистема.Заявки", paths)

        def passed(lines: list[str], total: int | None = None, head: str = "## Отчет.АнализПродаж") -> bool:
            text = "\n".join([f"# Подсистемы, содержащие `{target}` ({len(paths) if total is None else total})", "", head, *lines, ""])

            class Fake(Lab):
                def call(self, stand: str, tool: str, args: dict, *_: object, **__: object) -> Answer:
                    mine = tool == "analyze_subsystems" and args["object"] == target
                    return Answer(stand, tool, args, {"kind": "ok" if mine else "refusal", "text": text if mine else "", "ms": 0}, [])

            lab = Fake(mock.Mock(), [])
            checks.objects(lab)
            return next(c for c in lab.checks if c["id"] == "kind.Report.подсистемы")["status"] == "pass"

        fine = {p: f"- {p} (корень: {p.split('.')[0]})" for p in paths}
        self.assertTrue(passed(list(fine.values())))
        for p in paths:
            for line in (f"- {p} (корень: Склад)", f"- {p} (корень: )", f"- {p}", p, f"{p} (корень: {p.split('.')[0]})"):
                self.assertFalse(passed(list({**fine, p: line}.values())), line)
            short = p.split(".")[-1]
            self.assertTrue(passed(list({**fine, p: f"- {short} (корень: {p.split('.')[0]})"}.values())), "короткое имя версий до 1.30.1")
        for line in ("- Склад (корень: )", "- (корень: Склад)", "- Склад", "  - Нет (корень: Нет)", "* Нет (корень: Нет)", "-Нет (корень: Нет)", "Нет (корень: Нет)", next(iter(fine.values()))):
            self.assertFalse(passed([*fine.values(), line]), "лишняя строка: " + line)
        self.assertFalse(passed(list(fine.values()), total=99), "число в заголовке")
        self.assertFalse(passed(list(fine.values()), head="## Отчет.Нет"), "чужой объект")

    def test_whole_lists_are_checked(self) -> None:
        """Состав подсистем во всех действиях: выгрузка и база ошибаются одинаково, поэтому сверять их друг с другом мало."""
        places: dict[str, list[str]] = {}
        for path, objects in checks.members():
            for o in objects:
                places.setdefault(checks.m.ru_name(o), []).append(path)
        outside = [o.ru for o in checks.m.OBJECTS if o.kind in checks.UNIVERSE and o.ru not in places]

        def real(args: dict) -> str:
            if args["action"] == "orphans":
                return "\n".join([f"# Объекты вне подсистем ({len(outside)})", "", *(f"- {o}" for o in outside)])
            if args["action"] == "containing":
                rows = {o: p for o, p in places.items() if args["object"] in (o, o.split(".")[1])}
                title, total = f"Подсистемы, содержащие `{args['object']}`", sum(map(len, rows.values()))
            else:
                rows = {o: p for o, p in places.items() if len({x.split(".")[0] for x in p} if args.get("cross_branch_only") else p) > 1}
                title, total = "Объекты в нескольких подсистемах", len(rows)
            return "\n".join([f"# {title} ({total})", "", *(line for o, p in rows.items() for line in (f"## {o}", *(f"- {x} (корень: {x.split('.')[0]})" for x in p), ""))])

        def failed(spoil: Callable[[str], str]) -> set[str]:
            class Fake(Lab):
                def call(self, stand: str, tool: str, args: dict, *_: object, **__: object) -> Answer:
                    return Answer(stand, tool, args, {"kind": "ok", "text": spoil(real(args)) if tool == "analyze_subsystems" else "", "ms": 0}, [])

            lab = Fake(mock.Mock(), [])
            checks.subsystems(lab)
            return {c["id"].removeprefix("analyze_subsystems.") for c in lab.checks if c["status"] == "fail" and c["id"].startswith(("analyze_subsystems.", "parity."))}

        self.assertEqual(failed(lambda t: t), set())
        every = {"orphans", "intersections", "intersections.cross_branch", "containing.Контрагенты", "containing.Документ.Оплата", "containing.Хозрасчетный"}
        for line in ("- Склад (корень: )", "- Нет (корень: Нет)", "* Справочник.Нет", "Справочник.Нет", "## Справочник.Нет"):
            self.assertEqual(failed(lambda t: t.rstrip() + "\n" + line), every, "лишняя строка: " + line)
        self.assertEqual(failed(lambda t: re.sub(r"^(# .*)\(\d+\)$", r"\1(99)", t, flags=re.M)), every, "число в заголовке")
        self.assertEqual(failed(lambda t: re.sub(r"^(- .*)$", r"\1\n\1", t, flags=re.M)), every, "каждая строка дважды")
        self.assertEqual(failed(lambda t: "\n".join(t.rstrip().split("\n")[:-1])), every, "последняя строка пропала")
        self.assertEqual(failed(lambda t: re.sub(r"^- (.*?)(?: \(корень: .*\))?$", r"\1", t, flags=re.M)), every, "строки без дефиса и корня")
        for root in ("", "Нет такой", "Закупки"):
            self.assertEqual(failed(lambda t: re.sub(r"\(корень: .*\)", f"(корень: {root})", t)), every - {"orphans"}, "корень: " + root)
        self.assertEqual(failed(lambda t: re.sub(r"^## .*$", "## Справочник.Нет", t, flags=re.M)), every - {"orphans"}, "чужой объект")

    def test_dates_in_lists(self) -> None:
        for convert, module, server, right in (('Если ТипЗнч(З) = Тип("Массив")', "", "", True), ("", "date_array", "date_array", True), ("", "date_array", "", False), ("", "", "date_array", False), ("", "", "", False)):
            self.assertEqual(static_go.dates_in_lists(convert, module, server), right, (convert, module, server))

    def test_whole_forms_are_checked(self) -> None:
        """Каждая форма, основная и названная по имени, сверяется со своим Form.xml строка за строкой."""
        table = lambda head, rows: [f"| {' | '.join(head)} |", "|" + "---|" * len(head), *(f"| {' | '.join(x.replace('|', chr(92) + '|') for x in r)} |" for r in rows), ""]  # noqa: E731

        def real(xml: str, name: str, last_action: bool, kinds: bool = False) -> str:
            f = truth.form(xml)
            more = tuple(f["связи"]) if kinds else ()  # столбцы, которых нет у прежних выпусков
            rows = [(*r, *("",) * (4 - len(r)), *(f["связи"][n][i] for n in more)) for i, r in enumerate(f["элементы"])]
            return "\n".join([f"# Форма: {name}", f"**Заголовок:** {f['заголовок']}", "", *table(("Имя", "Тип", "Заголовок", "Путь к данным", *more), rows), *(f"- {x}" + f" (callType: `{kind}`)" * bool(kinds and kind) for x, kind in f["события"]),
                              *(f"- {x}" + f" (callType: `{kind}`)" * bool(kinds and kind) for v in f["команды"].values() for x, kind in (v[-1:] if last_action else v)), "", *table(("Имя", "Типы", "Основной", "Колонки"), f["реквизиты"]),
                              *([f"Списков: {len(f['списки'])}. Текст", "", *table(("Имя реквизита", "Произвольный запрос", "Основная таблица"), f["списки"])] if f["списки"] else [])])

        forms = [(name or o.name, xml) for o in checks.m.OBJECTS for name, xml in o.forms.items()] + [("др_Форма", checks.m.FORM_EXT)]
        self.assertGreater(len(forms), 9)
        for name, xml in forms:
            def gaps(spoil: Callable[[str], str] = str, last: bool = False, kinds: bool = False) -> list[str]:
                a = Answer("dump", "get_form_structure", {}, {"kind": "ok", "text": spoil(real(xml, name, last, kinds)), "ms": 0}, [])
                return truth.gaps(whole.form(a, xml), {"форма": name, **whole.expected(xml)})

            self.assertEqual(gaps(), [], name)
            self.assertEqual(gaps(last=True), [], "один обработчик команды ждёт отдельная проверка")
            self.assertEqual(gaps(kinds=True), [], "вид обработчика, команда и родитель названы")
            self.assertTrue(gaps(lambda t: t + f"\n# Форма: {name}"), "имя формы повторено")
            row, mark = r"^(\| (?!Имя)\S.*\|)$", r"^(- .*)$"
            for what, rx, new in (("каждая строка таблицы дважды", row, r"\1\n\1"), ("строки пропали", row + r"\n", ""), ("чужая строка", row, "| Нет | Нет | Нет | Нет |"), ("лишняя строка", row, r"\1\n| Нет | Нет | Нет | Нет |"),
                                  ("каждый обработчик дважды", mark, r"\1\n\1"), ("обработчики пропали", mark + r"\n", ""), ("чужой обработчик", mark, "- **OnOpen** → Нет()"), ("другая форма", r"^# Форма: .*$", "# Форма: Нет"),
                                  ("другой заголовок", r"^(\*\*Заголовок:\*\*) .*$", r"\1 Нет")):
                self.assertTrue(gaps(lambda t: re.sub(rx, new, t, flags=re.M)), f"{name}: {what}")
            if "Form.Command." in real(xml, name, False, True):
                for rx in (r"Form\.Command\.\w+", r"(?<=\| )ГруппаШапка(?= \|$)", r"(?<=\| )(?= \|$)"):
                    self.assertTrue(gaps(lambda t: re.sub(rx, "Нет", t, count=1, flags=re.M), kinds=True), f"{name}: {rx}")
            if "Списков: 1" in real(xml, name, False):
                self.assertTrue(gaps(lambda t: t.replace("Списков: 1", "Списков: 2")), name)
        for old, new in (("`Before`", "`After`"), ("ПриОткрытииПеред() (callType: `Before`)", "ПриОткрытииПеред() (callType: `After`)"), ("`After`", "``"), ("- **др_Печать** → др_ПечатьПосле (callType: `After`)", "- **др_Печать** → др_ПечатьПеред"),
                         ("- **др_Печать** → др_ПечатьПеред", "- **др_Нет** → др_ПечатьПеред"), ("др_ПечатьПеред (", "др_Печать (")):
            self.assertIn(old, real(xml, name, False, True))
            self.assertTrue(gaps(lambda t: t.replace(old, new), kinds=True), f"{old} - {new}")
        for one, two in (("др_ПечатьПеред", "др_ПечатьПосле"), ("др_ПриОткрытииПеред", "др_ПриОткрытииПосле")):
            for kinds in (False, True):
                rows = real(xml, name, False, kinds).split("\n")
                i, j = (next(n for n, x in enumerate(rows) if y in x) for y in (one, two))
                rows[i], rows[j] = rows[j], rows[i]
                self.assertTrue(gaps(lambda _: "\n".join(rows)), f"{one} после {two}")
        mine = [("др_Форма", "Доработки")]
        for owner, said, right in ((mine, None, True), (mine, mine[0], True), (mine, ("др_Форма", "Чужое"), False), (mine, ("Чужая", "Доработки"), False), (None, mine[0], False)):
            text = real(xml, name, False, True) + ("\n> XML формы `{}` прочитан из расширения `{}`.".format(*said) if said else "")
            a = Answer("cfe", "get_form_structure", {}, {"kind": "ok", "text": text, "ms": 0}, [])
            self.assertEqual(not truth.gaps(whole.form(a, xml), {"форма": name, **whole.expected(xml, owner)}), right, (owner, said))

    def test_short_names_of_old_versions(self) -> None:
        self.assertEqual(self.failed({}, short=True), set())
        self.assertEqual(self.failed({"Продажи.Розница.Касса": "Кассы"}, short=True), self.EVERY)
        self.assertEqual(checks.located("Администрирование", "Продажи"), "Продажи.Администрирование")
        self.assertEqual(checks.located("Администрирование", "Администрирование"), "Администрирование")
        for name, root in (("Касса", "Склад"), ("Продажи.Касса", "Продажи"), ("Продажи.Розница", "Склад"), ("Склад", ""), ("", "Склад"), ("", "")):
            self.assertIsNone(checks.located(name, root), (name, root))


def tail(args: dict, shown: int, total: int) -> str:
    """Строки под находками, как их пишет программа."""
    at, more = args.get("offset") or 0, total - (args.get("offset") or 0) - shown
    if args.get("mode", "smart") == "smart":
        return f"> Показано {shown} из {total} модулей. Уточните поиск или увеличьте limit.\n" * (more > 0)
    first = f"> Позиции выдачи {at + 1}–{at + shown} из {total} строк.\n> " if at else f"> Показано {shown} из {total} строк. "
    return (first + f"Повторите тот же поиск с offset={at + shown}. Чтобы сузить поиск, укажите path и начните с offset=0.\n" * (more > 0)) if at and shown or more > 0 else ""


class Search(unittest.TestCase):
    """Поиск сверяется построчно: потерянная строка не прячется ни за повтором, ни за чужой строкой."""

    FILES = index_checks.random_dump()
    AT = "CommonModules/Случай{}/Ext/Module.bsl"

    def failed(self, query: str = "", mode: str = "", spoil: Callable = list, more: int = 0) -> tuple[set[str], list[str]]:
        """Какие проверки не прошли и что странного в ответах, если испортить находки одного запроса или число в шапке."""
        rows, lab = {p: index_checks.lines(t) for p, t in self.FILES.items() if p.endswith(".bsl")}, Lab(None, [])

        def call(stand: str, tool: str, args: dict) -> Answer:
            how, at = args.get("mode") or "smart", args.get("offset") or 0
            fits = index_checks.whole(args["query"]).search if how == "smart" else index_checks.suits(args["query"], how)
            found = [(p, n) for p, v in rows.items() for n, x in enumerate(v, 1) if fits(x)]
            if how == "smart":    # по одной строке из модуля
                found = [x for i, x in enumerate(found) if not i or found[i - 1][0] != x[0]]
            lines = lambda p: f", строк с совпадениями в модуле: {sweep.repeated(args['query'], rows[p]).start}" if how == "smart" else ""  # noqa: E731
            mine = (args["query"], how) == (query, mode)
            found = spoil(found) if mine else found
            part = found[at:at + args["limit"]]
            shown = "".join(f"\n### `{sweep.module_name(p)}` (строка {n}{lines(p)})\nФайл в выгрузке `{p}`\n```bsl\n{rows[p][n - 1]}\n```\n" for p, n in part) + tail(args, len(part), len(found))
            lab.calls[str(args)] = Answer(stand, tool, args, {"kind": "ok", "text": f"## Результаты (строк с совпадениями: {len(found) + more * mine})\n{shown}", "ms": 1}, [])
            return lab.calls[str(args)]

        with mock.patch.object(lab, "call", call):
            index_checks.differential(lab)
        return {c["id"] for c in lab.checks if c["status"] == "fail"}, [x for a in lab.calls.values() for x in sweep.strange(a, self.FILES)]

    def test_right_answers_pass(self) -> None:
        for page in (500, 40):
            with self.subTest(page=page), mock.patch.object(index_checks, "PAGE", page):
                self.assertEqual(self.failed(), (set(), []))

    def test_row_swapped_for_a_repeat(self) -> None:
        one, two = (self.AT.format(0), 3), (self.AT.format(0), 18)
        for page in (500, 40):
            with self.subTest(page=page), mock.patch.object(index_checks, "PAGE", page):
                bad, odd = self.failed("Контрагент", "exact", lambda found: [one if x == two else x for x in found])
                self.assertEqual(bad, {"search_code.exact.truth"})
                self.assertEqual(odd, [f"{one[0]}:3: показано 2 раза"])

    def test_row_swapped_for_a_foreign_one(self) -> None:
        one, two = (self.AT.format(1), 1), (self.AT.format(0), 6)
        bad, odd = self.failed("Цена", "regex", lambda found: [one if x == two else x for x in found])
        self.assertEqual(bad, {"search_code.regex.truth"})
        self.assertEqual(odd, [f"{one[0]}:1: в строке нет искомого"])

    def test_row_lost_beyond_the_first_page(self) -> None:
        with mock.patch.object(index_checks, "PAGE", 40):
            bad, _ = self.failed("Контрагент", "exact", lambda found: [*found[:-1], found[0]])
        self.assertEqual(bad, {"search_code.exact.truth"})

    def test_total_is_counted_in_files(self) -> None:
        _, odd = self.failed("Контрагент", "exact", lambda found: found[1:])
        self.assertEqual(odd, ["в шапке 157, в файлах 158"])
        bad, odd = self.failed("Контрагент", "exact", more=1)
        self.assertEqual(bad, {"search_code.exact.truth"})
        self.assertIn("в шапке 159, показано 158 вместо 159", odd)


class Page(unittest.TestCase):
    """Карта называет причину неполного сравнения до первого щелчка."""

    def test_reason_is_on_the_page(self) -> None:
        old, new = rep("1.0.0"), rep("1.1.0")
        for r in (old, new):
            r.update(version_line="", platform="", date="", static={})
        for diff in (None, report.compare(new, old)):
            with self.subTest(diff=bool(diff)), tempfile.TemporaryDirectory() as tmp:
                report.html({**new, "gaps": ["прошлый выпуск не скачался"]}, diff, Path(tmp, "map.html"))
                self.assertIn('"gaps":["прошлый выпуск не скачался"]', Path(tmp, "map.html").read_text(encoding="utf-8"))


class Summary(unittest.TestCase):
    def test_names_every_reason(self) -> None:
        old, new = rep("1.0.0", check("a", tool="t"), check("b"), check("c")), rep("1.1.0", check("a", "fail", tool="t"), check("c", flaky=True))
        diff = report.compare(new, old)
        scan.stops(new, old, diff, [{"id": "b", "baseline": "1.0.0", "reason": "убрана"}])
        text = report.summary(new, diff)
        for part in ("отвалилось  t: 1", "Принято намеренно  b: убрана", "Нестабильно, прошли только в одном прогоне из двух: 1. c"):
            self.assertIn(part, text)
        scan.stops(new, old, diff, [])
        self.assertIn("  b: проверка раньше проходила", report.summary(new, diff))



class Stands(unittest.TestCase):
    def test_passport_is_asked_alone(self) -> None:
        """На медленной базе паспорт спрашивают после остальных: в отчёт попадают только его запросы, и причины отказов свои."""
        fake, log = Fake1C(), []
        self.addCleanup(fake.close)
        lab = Lab(fake, [])

        def ask(tool: str, args: dict) -> dict:
            log.append(tool)
            for path in ("configuration", "version") if tool == "environment_passport" else ("subsystems",):
                with fake.lock:
                    fake.log.append({"mode": "slow", "method": "GET", "path": "/" + path, "body": None})
            time.sleep(0.01)
            return {"kind": "timeout", "text": "нет ответа", "ms": 0}
        lab.stands["slow"], lab.args["slow"], lab.locks["slow"] = SimpleNamespace(call=ask, alive=True), ["--base", fake.url("slow")], threading.Lock()
        lab.schema = {t: {} for t in checks.LIVE}
        checks.faults(lab)
        a = lab.call("slow", "environment_passport", {})
        self.assertEqual((log[-1], log.count("environment_passport"), {r["path"] for r in a.seen}), ("environment_passport", 1, {"/configuration"}))
        self.assertEqual({c["id"]: c.get("sent") for c in lab.checks if c["tool"]}, {f"fault.slow.{t}": "GET /configuration" if t == "environment_passport" else None for t in checks.LIVE})


class Shape(unittest.TestCase):
    def shape(self, text: str, kind: str = "ok") -> list[str]:
        return Answer("dump", "t", {}, {"kind": kind, "text": text, "ms": 0}, []).shape()

    def test_json(self) -> None:
        self.assertEqual(fields({"forms": ["a"], "rows": [{"a": 1}, {"b": {"c": None}}], "Имя склада": 1}), {"forms", "rows", "rows[].a", "rows[].b", "rows[].b.c", "*"})
        self.assertEqual(self.shape('# Сводка\n\n```json\n{"name": "x"}\n```'), ["name"])

    def test_markdown(self) -> None:
        text = "# `Заказ`\n\n## Реквизиты (3)\n- **Склад**\n\n| Имя | Тип |\n|---|---|\n| Код | Строка |\n\n```\n## не раздел\n```"
        self.assertEqual(self.shape(text), ["раздел «Реквизиты»", "столбец «Имя»", "столбец «Тип»"])

    def test_refusal_has_no_shape(self) -> None:
        self.assertIsNone(self.shape("## Не выполнено", "refusal"))

    def test_object_name_is_data(self) -> None:
        self.assertEqual(self.shape("## Справочник.Склады\n- Продажи"), ["раздел «*»"])


@unittest.skipIf(os.name == "nt", "нужен исполняемый сценарий")
class Processes(unittest.TestCase):
    def setUp(self) -> None:
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.ws = Path(folder.name)

    def program(self, body: str) -> Path:
        path = self.ws / "server"
        path.write_text(f"#!{sys.executable}\nimport json, sys, time\n{body}", encoding="utf-8")
        path.chmod(0o755)
        return path

    ANSWER = "for line in sys.stdin:\n    m = json.loads(line)\n    if m.get('method') == 'initialize': print(json.dumps({'id': m['id'], 'result': {}}), flush=True)\n"

    def test_hung_server_is_stopped(self) -> None:
        with Server(self.program(self.ANSWER), [], self.ws / "cache") as sv:
            self.assertEqual(sv.call("t", {}, 0.2)["kind"], "timeout")
            self.assertTrue(sv.alive, "один долгий ответ ещё не зависание")
            sv.call("t", {}, 0.2)
            sv.proc.wait(5)
            self.assertEqual(sv.call("t", {}, 30)["kind"], "dead")

    def test_wrong_key_is_not_a_crash(self) -> None:
        self.assertEqual(subprocess.run([sys.executable, scan.__file__, "--binary", str(self.ws / "нет")], capture_output=True, timeout=60).returncode, 4)

    def test_crash_of_temporary_server_is_remembered(self) -> None:
        lab = Lab(None, [])
        with lab.server(self.program(self.ANSWER), [], self.ws / "fine"):
            pass
        self.assertEqual(lab.fallen, [])
        with lab.server(self.program(self.ANSWER + "    else: sys.exit('panic')\n"), [], self.ws / "bad") as sv:
            sv.call("t", {}, 5)
            sv.proc.wait(5)
        self.assertEqual(len(lab.fallen), 1)
        self.assertIn("panic", lab.fallen[0])


class Network(unittest.TestCase):
    def test_failure_is_unavailable(self) -> None:
        for exc in (OSError("нет сети"), http.client.IncompleteRead(b"")):
            with self.subTest(exc), mock.patch("urllib.request.urlopen", side_effect=exc), mock.patch("time.sleep"):
                self.assertRaises(release.Unavailable, release.fetch, "https://example.invalid/")

    def test_list_of_checksums(self) -> None:
        """Сборка без программ - это только ответ 404. Пришло что-то другое - сравнивать с более старым выпуском нельзя."""
        name, sha = release.asset(), hashlib.sha256(b"program").hexdigest()
        missing = urllib.error.HTTPError("", 404, "Not Found", Message(), io.BytesIO())
        with mock.patch.object(release, "fetch", side_effect=missing):
            self.assertEqual(release.checksums("1.0.0"), {})
        missing.close()
        for body in (f"{sha}  {name}\n", f"{sha} *{name}\r\n", f"{sha.upper()}  {name}", f"\ufeff{sha}  {name}\n", f"# суммы\n{sha}\t{name} \n"):
            with self.subTest(body), mock.patch.object(release, "fetch", return_value=body.encode()):
                self.assertEqual(release.checksums("1.0.0"), {name: sha})
        for data in (b"", b"<!DOCTYPE html><title>Sign in</title>", b"\xff\xfe\x00", sha[:40].encode() + b"  " + name.encode()):
            with self.subTest(data), mock.patch.object(release, "fetch", return_value=data):
                self.assertRaisesRegex(release.Unavailable, "checksums.txt", release.checksums, "1.0.0")

    def test_wrong_checksum_is_unavailable(self) -> None:
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(release, "checksums", return_value={release.asset(): "0"}), mock.patch.object(release, "fetch", return_value=b"x"), mock.patch("builtins.print"):
            self.assertRaisesRegex(release.Unavailable, "SHA-256", release.get, "1.0.0", Path(tmp))
            self.assertEqual(list(Path(tmp).rglob("*")), [])

    def test_cached_program_is_checked(self) -> None:
        """Подменённая в кэше программа и программа без отметки о сверке скачиваются заново."""
        name = release.asset()
        good = {name: hashlib.sha256(b"program").hexdigest()}
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(release, "checksums", return_value=good), mock.patch.object(release, "fetch", return_value=b"program") as fetch, \
                mock.patch.object(release, "sources", return_value=None), mock.patch("builtins.print"):
            binary, mark = Path(tmp) / "v1.0.0" / name, Path(tmp) / "v1.0.0" / f"{name}.sha256"
            for downloads, spoil in ((1, lambda: None), (1, lambda: None), (2, lambda: binary.write_bytes(b"bad")), (3, mark.unlink), (4, lambda: mark.write_bytes(b"\xff\xfe")), (5, binary.unlink)):
                if downloads > 1:
                    spoil()
                self.assertEqual(release.get("1.0.0", Path(tmp))[0].read_bytes(), b"program")
                self.assertEqual(fetch.call_count, downloads)

    def test_cut_download_then_good_one(self) -> None:
        """Обрезанный файл не остаётся в кэше, и следующая попытка скачивает его заново."""
        good = {release.asset(): hashlib.sha256(b"program").hexdigest()}
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(release, "checksums", return_value=good), mock.patch.object(release, "fetch", side_effect=[b"prog", b"program", release.Unavailable("нет сети")]), mock.patch("builtins.print") as said:
            self.assertRaises(release.Unavailable, release.get, "1.0.0", Path(tmp))
            binary, source = release.get("1.0.0", Path(tmp))
            self.assertEqual((binary.read_bytes(), source), (b"program", None), "без исходников сравнить ответы можно")
            self.assertTrue(said.call_args.args[0].startswith("Замечание: "))


if __name__ == "__main__":
    unittest.main()
