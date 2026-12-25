"""Стенды: один и тот же эталон, но сервер подключён по-разному."""

from __future__ import annotations

import re
import subprocess
from pathlib import Path

from . import index_checks, model as m
from .fake1c import FAULTS, Fake1C
from .project import project_files
from .lab import Lab
from .server import clean_env, write

TITLES = {"dump": "только выгрузка", "live": "только база", "both": "база и выгрузка", "odd": "необычная выгрузка", "rnd": "случайные модули", "ext": "выгрузка с расширением внутри", "cfe": "выгрузка одного расширения", "proj": "база и папка проекта", "read": "папка проекта, только чтение"}


def flags(binary: Path, cache: Path) -> set[str]:
    """Какие ключи знает эта версия: у старых нет --stdio."""
    cache.mkdir(parents=True, exist_ok=True)
    r = subprocess.run([str(binary), "--help"], capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=30, stdin=subprocess.DEVNULL, env=clean_env(cache))
    return set(re.findall(r"^\s+-([a-z][a-z-]*)", r.stdout + r.stderr, re.M))


class Args:
    """Ключи запуска для этой версии."""

    def __init__(self, binary: Path, ws: Path, nowhere: str):
        self.known, self.nowhere = flags(binary, ws / "cache_help"), nowhere

    def __call__(self, base: str = "", dump: Path | None = None, project: Path | None = None, *more: str) -> list[str]:
        out = []
        if "stdio" in self.known:
            out += ["--stdio", "--no-mcp-env"]
        else:  # такая версия без --base идёт на localhost:8080, а там может быть чужая служба
            base = base or self.nowhere
        if base:
            out += ["--base", base]
        if dump:
            out += ["--dump", str(dump)]
        if project:
            out += ["--project-root", str(project)]
        return [*out, *more]


def build(lab: Lab, binary: Path, ws: Path, fake: Fake1C) -> Args:
    args = Args(binary, ws, fake.nowhere)
    dump = write(ws / "dump", m.dump_files())
    project = write(ws / "project", project_files())
    lab.start("dump", binary, args(dump=dump), ws)
    if not lab.schema:
        return args  # не запустился первый, не запустятся и остальные
    lab.start("ext", binary, args(dump=write(ws / "dump_ext", {**m.dump_files(), **m.extension_files("extensions/Доработки/")})), ws)
    lab.start("cfe", binary, args(dump=write(ws / "dump_cfe", m.extension_files())), ws)
    lab.start("odd", binary, args(dump=write(ws / "dump_odd", index_checks.odd_files())), ws)
    lab.start("rnd", binary, args(dump=write(ws / "dump_rnd", index_checks.random_dump())), ws)
    lab.start("live", binary, args(base=fake.url("ok")), ws)
    lab.start("both", binary, args(base=fake.url("ok"), dump=dump), ws)
    lab.start("proj", binary, args(base=fake.url("ok"), project=project), ws)
    if "project-read-only" in args.known:
        lab.start("read", binary, [*args(base=fake.url("ok"), project=project), "--project-read-only"], ws)
    for mode in FAULTS:
        lab.start(mode, binary, [*args(base=fake.url(mode)), "--request-timeout", "1"], ws)
    return args
