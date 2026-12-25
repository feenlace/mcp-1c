"""Что останавливает выпуск, а что нет. Без сервера и сети: python -m unittest discover tests/release_scan"""

from __future__ import annotations

import contextlib
import copy
import hashlib
import http.client
import io
import json
import os
import socket
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import scan
from m1c import checks, release, report, stands, static_go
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
                  "enum": lambda s: s["t"]["params"]["tz"].update(enum=["a"]), "required": lambda s: s["t"]["required"].append("tz")}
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


class Codes(unittest.TestCase):
    """Код возврата целиком: что разрешает выпуск, что нет."""

    def run_scan(self, new: dict, *old: dict | Exception) -> tuple[int, str]:
        """Новая версия 1.1.0 против 1.0.0. old - отчёт прошлой версии или то, чем закончилась попытка его получить."""
        out = io.TextIOWrapper(io.BytesIO(), encoding="utf-8")
        with tempfile.TemporaryDirectory() as tmp, contextlib.ExitStack() as stack:
            (binary := Path(tmp, "mcp-1c")).write_bytes(b"")
            for p in (mock.patch.object(sys, "argv", ["scan.py", "--binary", str(binary), "--out", tmp]), mock.patch.object(release, "binary_version", return_value="1.1.0"),
                      mock.patch.object(release, "published", return_value="1.0.0"), mock.patch.object(scan, "scan", return_value=new), mock.patch.object(scan, "save", return_value=[]),
                      mock.patch.object(scan, "by_version", side_effect=old), mock.patch.object(scan.signal, "signal"), contextlib.redirect_stdout(out)):
                stack.enter_context(p)
            code = scan.main()
        out.flush()
        return code, out.buffer.getvalue().decode("utf-8")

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
        return {c["id"].split(".", 2)[2] for c in lab.checks if c["status"] == "fail" and c["id"].startswith("names.subsystem.") and c["id"].count(".") == 3}

    def test_every_shown_name_is_checked(self) -> None:
        every = {"get_object_structure.dump", "metadata_summary.dump", "get_object_structure.live"}
        self.assertEqual(self.failed({}), set())
        self.assertEqual(self.failed({"Продажи.Розница": "Продажи.Неверная.Розница", "Продажи.Розница.Касса": "Продажи.Касса"}), every, "верные Продажи и Склад рядом не выручают")
        self.assertEqual(self.failed({"Продажи.Розница.Касса": "Продажи.Касса"}), every)
        for o in ("Склады", "Контрагенты"):  # второй ответ называет верный корень
            self.assertEqual(self.failed({}, root={(o, "Продажи.Розница"): "Закупки"}), every)

    def test_short_names_of_old_versions(self) -> None:
        self.assertEqual(self.failed({}, short=True), set())
        self.assertEqual(self.failed({"Продажи.Розница.Касса": "Кассы"}, short=True), {"get_object_structure.dump", "metadata_summary.dump", "get_object_structure.live"})
        self.assertEqual(checks.located("Администрирование", "Продажи"), "Продажи.Администрирование")
        self.assertEqual(checks.located("Администрирование", "Администрирование"), "Администрирование")
        for name, root in (("Касса", "Склад"), ("Продажи.Касса", "Продажи"), ("Продажи.Розница", "Склад")):
            self.assertIsNone(checks.located(name, root), (name, root))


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

    def test_wrong_checksum_is_unavailable(self) -> None:
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(release, "checksums", return_value={release.asset(): "0"}), mock.patch.object(release, "fetch", return_value=b"x"), mock.patch("builtins.print"):
            self.assertRaisesRegex(release.Unavailable, "SHA-256", release.get, "1.0.0", Path(tmp))
            self.assertEqual(list(Path(tmp).rglob("*")), [])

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
