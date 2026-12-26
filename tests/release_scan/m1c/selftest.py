"""Проверка самих проверок: на испорченных данных они обязаны сработать."""

from __future__ import annotations

from pathlib import Path
from typing import Any

from . import checks, index_checks, model as m
from .effects import EFFECTS
from .lab import Lab
from .server import write

DAMAGE = {
    "Documents/ЗаказПокупателя.xml": ("<Name>Срочный</Name>", "<Name>Срочно</Name>"), "Documents/ЗаказПокупателя/Forms/ФормаДокумента/Ext/Form.xml": ('name="Срочный"', 'name="Другое"'),
    "Subsystems/Склад.xml": ("Catalog.Склады", "Catalog.Договоры"), "CommonModules/РаботаСЗаказами/Ext/Module.bsl": ("МаркерТекстаЗапроса", "Другое"),
    "EventSubscriptions/ПередЗаписьюЗаказа.xml": ("DocumentObject.ЗаказПокупателя", "DocumentObject.Оплата"), "Configuration.xml": ("<Bot>Помощник</Bot>", ""),
}
MUST_FAIL = ["kind.Document.сводка", "get_form_structure.elements", "analyze_subsystems.orphans", "module.CommonModules/РаботаСЗаказами/Ext/Module.bsl.found", "find_event_subscriptions.direct"]


def run(lab: Lab, binary: Path, args: Any, ws: Path) -> None:
    blind = []
    for e in EFFECTS:
        if not lab.has(e.tool, e.param) or e.test is None or e.param in lab.required(e.tool):
            continue
        b = lab.call(e.stand, e.tool, e.rest)
        try:
            if e.test(b, b):
                blind.append(f"{e.tool}.{e.param}")
        except Exception:  # noqa: BLE001 — на ответе без параметра проверка и не должна проходить
            pass
    lab.add("scanner.effects", "Проверки параметров не проходят без самого параметра", not blind, area="source", sev="minor", cause="scanner", expected="каждая отличает ответ с параметром от ответа без него", actual=", ".join(blind))
    # испорченная выгрузка: те же проверки на новом стенде
    files = m.dump_files()
    for rel, (a, b) in DAMAGE.items():
        assert a in files[rel], rel
        files[rel] = files[rel].replace(a, b)
    bad = Lab(lab.fake, [])
    try:
        root = write(ws / "dump_bad", files)
        bad.start("dump", binary, args(dump=root), ws / "bad")
        for name in ("live", "ext", "cfe"):
            bad.stands[name], bad.args[name], bad.locks[name] = lab.stands[name], lab.args[name], lab.locks[name]
        index_checks.ready(bad.stands["dump"])
        for step in (checks.objects, checks.offline, checks.subsystems, checks.forms, index_checks.modules):
            step(bad)
        failed = {c["id"] for c in bad.checks if c["status"] == "fail"}
        missed = [i for i in MUST_FAIL if i not in failed and any(c["id"] == i for c in lab.checks) and next(c for c in lab.checks if c["id"] == i)["status"] == "pass"]
        lab.add("scanner.damage", "Проверки замечают испорченную выгрузку", not missed, area="source", sev="minor", cause="scanner", expected="сбои: " + ", ".join(MUST_FAIL), actual="не заметили: " + ", ".join(missed))
    finally:
        if "dump" in bad.stands:
            lab.check(bad.stands["dump"])
            bad.stands["dump"].close()
