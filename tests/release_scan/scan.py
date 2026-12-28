#!/usr/bin/env python3
"""Карта mcp-1c: что отвалилось в инструментах, параметрах, ответах и индексе кода.

  python scan.py                                   последний выпуск против предыдущего
  python scan.py --release 1.30.1 --baseline 1.25.1
  python scan.py --binary ./mcp-1c --source . --baseline 1.30.1

Код возврата: 0 - ничего не отвалилось, 1 - отвалилось, 2 - сервер упал, 3 - сравнение неполное
(прошлый выпуск не скачался, самопроверка сканера не прошла), 4 - сбой сканера. Выпуск разрешает только 0.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import signal
import sys
import tempfile
import time
import traceback
import urllib.error
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

if sys.version_info < (3, 9):
    sys.exit("Нужен Python 3.9 или новее.")

from m1c import checks, index_checks, release, report, selftest, stands, static_go, sweep
from m1c.fake1c import Fake1C
from m1c.lab import Lab
from m1c.server import Server

HERE = Path(__file__).resolve().parent
LIMIT = 360 if os.environ.get("GITHUB_ACTIONS") else 1800  # секунд на прогон. Задача в GitHub Actions живёт 20 минут, а прогонов до трёх


def known() -> list[dict]:
    return json.loads((HERE / "known_issues.json").read_text(encoding="utf-8"))


def accepted() -> list[dict]:
    """Намеренные изменения. Запись действует, пока сравниваем с версией baseline, потом её можно удалить."""
    out = json.loads((HERE / "accepted_changes.json").read_text(encoding="utf-8"))
    for n, e in enumerate(out, 1):
        if not all(isinstance(e.get(k), str) and e[k].strip() for k in ("id", "baseline", "reason")):
            raise SystemExit(f"accepted_changes.json, запись {n}: нужны id, baseline и reason")
    return out


def scan(binary: Path, source: Path | None, version: str, keep: bool) -> dict:
    started = time.monotonic()
    Server.until = started + LIMIT
    ws = Path(tempfile.mkdtemp(prefix="m1c-")).resolve()
    line = release.binary_version(binary)
    print(f"Проверяю {line} ({binary})", flush=True)
    fake = Fake1C()
    lab = Lab(fake, known())
    static: dict = {"tools": {}, "tables": {}}
    try:
        try:
            args = stands.build(lab, binary, ws, fake)
        except Exception as exc:  # noqa: BLE001 - не ответил на --help, завис на запуске или прислал ответ не той формы
            lab.add("server.start", "Сервер запускается", False, area="tool", sev="crit", cause="server-down", expected="процесс отвечает на initialize", actual=f"{type(exc).__name__}: {exc}")
            return report.build(lab, static, ws, version, line, time.monotonic() - started)
        lab.add("server.start", "Сервер запускается", bool(lab.schema), area="tool", sev="crit", cause="server-down", expected="список инструментов в ответе tools/list", actual="\n".join(f"{n}: {s.tail(400)}" for n, s in lab.stands.items())[:1500])
        if not lab.schema:
            return report.build(lab, static, ws, version, line, time.monotonic() - started)
        with ThreadPoolExecutor(3) as pool:
            jobs = [pool.submit(checks.guard, lab, f, binary, args, ws) for f in (index_checks.incremental, index_checks.startup_edit, index_checks.layouts)]
            checks.run(lab)
            for step in (index_checks.modules, index_checks.differential, index_checks.combined, index_checks.methods, index_checks.display):
                checks.guard(lab, step)
            checks.guard(lab, sweep.run)
            checks.guard(lab, checks.internals)
            checks.guard(lab, selftest.run, binary, args, ws)
            if source:
                checks.guard(lab, lambda _: static.update(static_go.run(lab, source)), area="source")
            for j in jobs:
                j.result()
        checks.guard(lab, index_checks.protocol, binary, args, ws)
        return report.build(lab, static, ws, version, line, time.monotonic() - started)
    finally:
        lab.close()
        fake.close()
        if keep:
            print(f"Временная папка сохранена: {ws}")
        else:
            shutil.rmtree(ws, ignore_errors=True)


def by_version(version: str, args: argparse.Namespace) -> dict:
    """Отчёт версии: готовый из results или новый прогон."""
    path = args.out / version / "report.json"
    if path.is_file() and not args.fresh and (rep := report.read(path)) and not report.cut(rep):
        return rep
    binary, source = release.get(version, args.cache)
    started = time.monotonic()
    rep = scan(binary, source, version, args.keep)
    if report.cut(rep) and time.monotonic() - started < LIMIT / 4:  # сбой бывает разовым; зависшую версию второй раз не ждём
        rep = scan(binary, source, version, args.keep)
    save(rep, None, args.out / version, not args.no_map)
    return rep


def save(rep: dict, diff: dict | None, folder: Path, page: bool = True) -> list[Path]:
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "report.json").write_text(json.dumps(rep, ensure_ascii=False, separators=(",", ":")), encoding="utf-8")
    (folder / "summary.txt").write_text(report.summary(rep, diff) + "\n", encoding="utf-8")
    if page:
        report.html(rep, diff, folder / "map.html")
    else:
        (folder / "map.html").unlink(missing_ok=True)  # карта прошлого прогона не подходит к новому отчёту
    return report.drafts(rep, diff, folder / "new_issues")


def stops(rep: dict, base: dict | None, diff: dict | None, accept: list[dict]) -> tuple[list[str], dict[str, str]]:
    """Из-за чего выпуск нельзя публиковать: (сервер упал, {id: что не так}). Итог остаётся в rep["verdict"].

    Проверки исходного кода не в счёт: они зависят от того, как написан код, а не от ответов."""
    was = {c["id"]: c["status"] for c in base["checks"]} if base else {}
    by = {c["id"]: c for c in rep["checks"]}
    down = [i for i in report.SERVER if by.get(i, {}).get("status") == "fail"]  # и если прошлая версия упала так же: проверить сборку не вышло
    found = [(c["id"], f"проверка сломалась на ответе, {c['actual']}") for c in rep["checks"]
             if c["cause"] == "scanner-crash" and c["status"] == "fail" and c["area"] != "source" and c["id"] not in was]
    if diff and "server.start" not in down:  # не запустился: остальное только следствие
        found += [(i, "работало и перестало") for i in diff["regressed"] if by[i]["area"] != "source" and i not in down]
        found += [(s["id"], s["what"]) for s in diff["schema"] if s["bad"]]
        found += [(f["id"], "больше нет ни в одном ответе") for f in diff["fields"]]
        if not down:  # после падения не выполнилось почти всё, причина уже названа
            found += [(c["id"], "проверка раньше проходила, а теперь не выполнилась") for c in diff["vanished"]]
    why: dict[str, str] = {}
    for i, text in found:
        why[i] = f"{why[i]}; {text}" if i in why else text
    old = diff["old"].removesuffix("-local") if diff else None
    fine = {e["id"]: e["reason"] for e in accept if e["baseline"] == old and e["id"] in why}
    why = {i: text for i, text in why.items() if i not in fine}
    rep["verdict"] = {"down": down, "stops": why, "accepted": fine}
    return down, why


def previous(args: argparse.Namespace, number: str) -> dict:
    """Отчёт версии, с которой сравниваем."""
    if args.baseline and args.baseline.endswith(".json"):
        if rep := report.read(Path(args.baseline)):
            return rep
        raise release.Unavailable(f"В файле {args.baseline} нет отчёта сканера: он пустой, оборван или другого вида.")
    prev = (args.baseline or "").lstrip("v") or release.published(number or None)
    return by_version(prev, args)


def main() -> int:
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))  # чтобы убрать за собой и при отмене прогона
    for s in (sys.stdout, sys.stderr):
        s.reconfigure(encoding="utf-8", errors="replace")
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--release", metavar="X.Y.Z", help="версия выпуска; по умолчанию последняя")
    ap.add_argument("--binary", type=Path, help="своя сборка mcp-1c вместо выпуска")
    ap.add_argument("--source", type=Path, help="исходники этой сборки: корень репозитория с файлом go.mod")
    ap.add_argument("--baseline", metavar="X.Y.Z|report.json|no", help="с чем сравнить; по умолчанию предыдущий выпуск с готовыми программами, no — не сравнивать")
    ap.add_argument("--out", type=Path, default=HERE / "results", help="папка отчётов")
    ap.add_argument("--cache", type=Path, default=HERE / "cache", help="папка скачанных выпусков")
    ap.add_argument("--no-map", action="store_true", help="не делать карту: останутся отчёт, сводка и код возврата")
    ap.add_argument("--fresh", action="store_true", help="прогнать прошлую версию заново, даже если её отчёт уже есть")
    ap.add_argument("--keep", action="store_true", help="не удалять временную папку")
    args = ap.parse_args()
    args.out, args.cache = args.out.resolve(), args.cache.resolve()
    accept = accepted()
    if args.baseline and args.baseline.endswith(".json") and not Path(args.baseline).is_file():
        ap.error(f"нет файла {args.baseline}")

    if args.binary:
        if not args.binary.is_file():
            ap.error(f"нет файла {args.binary}")
        if args.source and not (args.source / "go.mod").is_file():
            ap.error(f"в {args.source} нет файла go.mod")
        binary, source = args.binary.resolve(), args.source.resolve() if args.source else None
        found = re.search(r"\d+\.\d+\.\d+", release.binary_version(binary))
        number = found.group() if found else ""
        version = (number or "0.0.0") + "-local"
    else:
        number = version = args.release.lstrip("v") if args.release else release.published()
        binary, source = release.get(version, args.cache)

    rep = scan(binary, source, version, args.keep)  # раньше прошлой версии: упавшую сборку видно и без сравнения
    base, gaps = None, []
    if args.baseline != "no":
        try:
            base = previous(args, number)
        except (release.Unavailable, urllib.error.HTTPError) as exc:
            failed = sum(c["status"] == "fail" for c in rep["checks"])
            gaps.append(f"Сравнить не с чем, новые сбои не отличить от прежних. Всего не прошло проверок: {failed}. {exc}")
    diff = report.compare(rep, base) if base else None
    down, broken = stops(rep, base, diff, accept)
    if down or broken or report.cut(rep):
        print(f"Не прошло то, что проходило раньше: {len(down) + len(broken)}." if down or broken else f"Сравнение неполное: {'; '.join(report.cut(rep))}.", "Проверяю ещё раз, чтобы отсеять случайность.", flush=True)
        again = scan(binary, source, version, args.keep)
        down_again = stops(again, base, None, accept)[0]
        if down and not down_again:
            rep, again = again, rep  # показываем прогон, который дошёл до конца
        if down or down_again:
            report.crashed(rep, again)  # по оборванному прогону остальное не перепроверить
        else:
            report.confirm(rep, again, base)
        diff = report.compare(rep, base) if base else None
        down, broken = stops(rep, base, diff, accept)
    # Разбор исходников нужен карте, на ответы сервера он не влияет: о его сбоях и находках только сообщаем.
    broken_map = [c for c in rep["checks"] if c["cause"] == "scanner-crash" and c["area"] == "source" and c["status"] == "fail"]
    gaps += [("Не прошла самопроверка сканера: " if report.blind(c) else "") + f"{c['title']}. {c['actual']}"
             for c in rep["checks"] if (report.blind(c) or c["cause"] == "scanner-crash") and c["status"] == "fail" and c not in broken_map]
    notes = [f"карта неполная, разбор исходников сломался. {c['actual']}" for c in broken_map]
    by = {c["id"]: c for c in rep["checks"]}
    notes += [f"исходный код: {by[i]['title']}. {by[i].get('actual', '')}"[:300] for i in (diff["regressed"] if diff else []) if by[i]["area"] == "source" and by[i] not in broken_map]
    if base and report.cut(base):
        gaps.append(f"Отчёт прошлой версии {base['version']} неполный, сравнению с ним верить нельзя. Не прошло: {'; '.join(report.cut(base))}")
    rep.update(gaps=gaps, notes=notes)
    new = save(rep, diff, args.out / version, not args.no_map)
    print()
    print(report.summary(rep, diff))
    print("" if args.no_map else f"\nКарта: {args.out / version / 'map.html'}")
    if new:
        print(f"Черновики issue по новым причинам ({len(new)}): {args.out / version / 'new_issues'}")
    return 2 if down else 1 if broken else 3 if gaps else 0


if __name__ == "__main__":
    try:
        code = main()
    except SystemExit as exc:
        if isinstance(exc.code, str):
            print(exc.code, file=sys.stderr)
        elif exc.code != 2:  # с кодом 2 argparse выходит при ошибке в ключах, а здесь 2 - упавший сервер
            raise
        code = 4
    except release.Unavailable as exc:  # не скачалась сама проверяемая версия
        print(exc, file=sys.stderr)
        code = 4
    except Exception:  # noqa: BLE001 - код 1 значит «отвалилось», сбой сканера с ним путать нельзя
        traceback.print_exc()
        code = 4
    sys.exit(code)
