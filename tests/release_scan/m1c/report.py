"""Сборка отчёта, сравнение с прошлой версией, HTML-карта и черновики issue."""

from __future__ import annotations

import datetime
import json
import platform
import re
from pathlib import Path
from typing import Any

from . import model
from .causes import cause
from .effects import GROUPS
from .lab import AREAS, SOURCES, Lab
from .stands import TITLES

HERE = Path(__file__).resolve().parent
SEV = {"crit": 0, "major": 1, "minor": 2}
SERVER = ("server.start", "server.alive")


def read(path: Path) -> dict[str, Any] | None:
    """Готовый отчёт. None, если файл оборван или это не отчёт сканера: сравнивать пришлось бы с пустотой."""
    try:
        rep = json.loads(path.read_text(encoding="utf-8"))
        good = isinstance(rep["version"], str) and rep["checks"] and all({"id", "status", "cause", "area"} <= set(c) for c in rep["checks"])
        good = good and all(isinstance(rep[k], dict) and rep[k] and all(isinstance(v, dict) for v in rep[k].values()) for k in ("schema", "answers"))
    except (ValueError, KeyError, TypeError):
        return None
    return rep if good else None


def cut(rep: dict[str, Any]) -> list[str]:
    """Почему отчёт неполный: упал сервер, сломалась проверка или не прошла самопроверка сканера. Такому отчёту верить нельзя."""
    return [c["title"] for c in rep["checks"] if c["status"] == "fail" and (c["id"] in SERVER or blind(c) or c["cause"] == "scanner-crash" and c["area"] != "source")]


def blind(c: dict[str, Any]) -> bool:
    """Самопроверка сканера. Её сбой значит, что проверено не всё, а в самой программе ничего не отвалилось."""
    return c["cause"] == "scanner"


def took(lab: Lab) -> dict[str, list[str]]:
    """Какие значения принял параметр, у которого проверено неизвестное: по удачным вызовам."""
    asked = [(c["tool"], c["param"]) for c in lab.checks if c["id"].endswith(".enum")]
    return {f"{tool}.{p}": sorted({a.args[p] for a in lab.calls.values() if a.ok and a.tool == tool and isinstance(a.args, dict) and isinstance(a.args.get(p), str)}) for tool, p in asked}


def build(lab: Lab, static: dict[str, Any], ws: Path, version: str, version_line: str, seconds: float) -> dict[str, Any]:
    seen: dict[str, int] = {}
    for c in lab.checks:
        n = seen[c["id"]] = seen.get(c["id"], 0) + 1
        if n > 1:
            c["id"] += f"#{n}"
        c["at"] = c.get("at") or default_at(c, static)
        if not c["at"]:
            del c["at"]
    return {"format": 1, "version": version, "version_line": version_line, "platform": f"{platform.system()} {platform.machine()}",
            "date": datetime.datetime.now().astimezone().isoformat(timespec="minutes"), "seconds": round(seconds, 1), "calls": len(lab.calls),
            "schema": {n: {"description": t.get("description") or "", "params": {p: {"type": kind(s), "description": s.get("description") or "", "enum": enum(s)} for p, s in lab.params(n).items()},
                           "required": lab.required(n)} for n, t in sorted(lab.schema.items())},
            "static": static, "checks": sorted(lab.checks, key=lambda c: c["id"]), "answers": lab.snap, "refused": lab.refused, "took": took(lab)}


def default_at(c: dict[str, Any], static: dict[str, Any]) -> str | None:
    t = static.get("tools", {}).get(c.get("tool") or "")
    if t:
        p = t["params"].get(c.get("param") or "", {})
        return p.get("at") or p.get("declared") or f"{t['handler']['file']}:{t['handler']['line']}"
    t = static.get("tables", {}).get(c.get("table") or "")
    if t and t["writers"]:
        return f"{t['writers'][0]['file']}:{t['writers'][0]['line']}"
    return None


def kind(s: dict[str, Any]) -> str:
    t = s.get("type") or next((x.get("type") for x in s.get("anyOf", []) if x.get("type") != "null"), None) or "любой"
    if isinstance(t, list):
        t = next((x for x in t if x != "null"), "любой")
    if t == "array":
        return f"array<{kind(s.get('items') or {})}>"
    return t


def enum(s: dict[str, Any]) -> list[Any]:
    return s.get("enum") or (s.get("items") or {}).get("enum") or []


# ─────────────────────────── сравнение версий ───────────────────────────────

def picky(rep: dict[str, Any] | None) -> dict[str, list[str]]:
    """Параметры, у которых версия отклоняла неизвестное значение, даже если списка в схеме нет, и значения, которые она приняла."""
    values = (rep or {}).get("took", {})
    return {c["id"][:-5]: values.get(c["id"][:-5], []) for c in (rep or {}).get("checks", []) if c["id"].endswith(".enum") and c["status"] == "pass"}


def confirm(rep: dict[str, Any], again: dict[str, Any], old: dict[str, Any] | None = None) -> None:
    """Сбоем считается то, что не прошло оба раза, и падение отдельного сервера в любом из них. Остальное помечается как нестабильное."""
    was = old["schema"] if old else {}
    known = picky(old)
    lost = {(s["id"], s["what"]): s for r in (rep, again) for s in changes(was, r["schema"], known) if s["bad"]}
    rep["schema"] = agreed(was, rep["schema"], again["schema"])
    twice = {(s["id"], s["what"]) for s in changes(was, rep["schema"], known)}
    rep["unstable"] = [s for k, s in lost.items() if k not in twice]
    mine, other = {c["id"] for c in rep["checks"]}, {c["id"]: c for c in again["checks"]}
    place = lambda c: c["id"].rsplit(".", 1)[0]  # noqa: E731 - последняя часть - номер строки, а сломаться проверка могла в разных
    broken = {place(c) for c in again["checks"] if c["cause"] == "scanner-crash"}
    for c in rep["checks"]:
        twin = other.get(c["id"])
        if c["cause"] == "scanner-crash" and place(c) in broken:
            continue
        if twin and (c.get("crash") and twin["status"] != "fail" or twin.get("crash") and c["status"] != "fail"):
            c.update({} if c.get("crash") else twin, note="Случилось в одном из двух прогонов.")
        elif c["status"] == "fail" and (twin["status"] == "pass" if twin else c["cause"] == "scanner-crash"):
            c.update(status="pass", flaky=True, note="Из двух прогонов прошла в одном.")
        elif twin and twin["status"] == "fail" and c["status"] == "skip":  # не прошла ни разу
            c.update(twin)
        elif twin and {c["status"], twin["status"]} == {"pass", "skip"}:
            c.update(twin if c["status"] == "skip" else {}, flaky=True, note="Из двух прогонов выполнилась в одном.")
        elif twin and twin["status"] == "fail" and c["status"] == "pass":
            c.update(flaky=True, note="Из двух прогонов прошла в одном.")
    # Если проверка сломалась один раз, следующие за ней в первом прогоне не выполнились: берём их из второго.
    rep["checks"] = sorted(rep["checks"] + [c for i, c in other.items() if i not in mine and c["cause"] != "scanner-crash"], key=lambda c: c["id"])
    gone = {f["id"]: f for r in (rep, again) for f in lost_fields(old, r)} if old else {}
    rep["answers"] = {**again["answers"], **rep["answers"]}
    for key, a in rep["answers"].items():
        both = [f for f in (a.get("fields"), again["answers"].get(key, {}).get("fields")) if f is not None]
        a["fields"] = sorted(set().union(*both)) if both else None
    still = {f["id"] for f in lost_fields(old, rep)} if old else set()
    rep["unstable"] += [{**f, "what": "нет ни в одном ответе"} for i, f in gone.items() if i not in still]


def agreed(old: dict[str, Any], one: dict[str, Any], two: dict[str, Any]) -> dict[str, Any]:
    """Схема инструментов по двум прогонам: несовместимость с прошлой версией остаётся, только если она есть в обоих."""
    out = {}
    for tool in sorted({**one, **two}):
        a, b = one.get(tool), two.get(tool)
        if not a or not b:
            out[tool] = a or b
            continue
        params = {}
        for p in {**a["params"], **b["params"]}:
            x, y = a["params"].get(p), b["params"].get(p)
            params[p] = x or y
            if x and y:
                was = old.get(tool, {}).get("params", {}).get(p, {}).get("type")
                every = [*x["enum"], *(v for v in y["enum"] if v not in x["enum"])] if x["enum"] and y["enum"] else []  # пусто - любое значение
                params[p] = {**x, "type": was if was in (x["type"], y["type"]) else x["type"], "enum": every}
        out[tool] = {**a, "params": params, "required": [p for p in a["required"] if p in b["required"]]}
    return out


def crashed(rep: dict[str, Any], again: dict[str, Any]) -> None:
    """Падение сервера повтором не снимается: переносим его в rep из другого прогона."""
    mine = {c["id"] for c in rep["checks"] if c["status"] == "fail"}
    bad = {c["id"]: {**c, "note": "Случилось в одном из двух прогонов."} for c in again["checks"] if c["id"] in SERVER and c["status"] == "fail" and c["id"] not in mine}
    rep["checks"] = sorted([c for c in rep["checks"] if c["id"] not in bad] + list(bad.values()), key=lambda c: c["id"])


def lost_fields(old: dict[str, Any], new: dict[str, Any]) -> list[dict[str, str]]:
    """Поля, которых больше нет ни в одном ответе инструмента. Сравниваются одинаковые вызовы, удачные в обеих версиях."""
    unnumbered = {("environment_passport", "product_version")} if not re.search(r"\d+\.\d+\.\d+", new.get("version_line", "")) else set()  # у сборки без номера версии паспорту назвать нечего
    have: dict[str, tuple[set[str], set[str]]] = {}
    for key in set(old["answers"]) & set(new["answers"]):
        x, y = old["answers"][key].get("fields"), new["answers"][key].get("fields")
        if x is not None and y is not None:  # None - ответа не было или он с ошибкой, [] - ответ есть, но полей в нём нет
            was, now = have.setdefault(new["answers"][key]["tool"], (set(), set()))
            was.update(x)
            now.update(y)
    out = []
    for tool, (was, now) in sorted(have.items()):
        lost = was - now
        # вместе с полем пропадает и всё вложенное: называем только верхнее
        out += [{"id": f"field.{tool}.{f}", "tool": tool, "field": f} for f in sorted(lost) if (tool, f) not in unnumbered and not any(f.startswith((p + ".", p + "[]")) for p in lost)]
    return out


def changes(old: dict[str, Any], new: dict[str, Any], known: dict[str, list[str]] | None = None) -> list[dict[str, Any]]:
    """Чем отличаются схемы инструментов. bad - прежний вызов больше не пройдёт. known - результат picky() для прошлой версии."""
    schema = []
    for t in sorted(set(old) | set(new)):
        x, y = old.get(t), new.get(t)
        if not x or not y:
            schema.append({"tool": t, "what": "новый инструмент" if y else "инструмент убран", "bad": not y})
            continue
        for p in sorted(set(x["params"]) | set(y["params"])):
            m, n = x["params"].get(p), y["params"].get(p)
            if not m or not n:
                schema.append({"tool": t, "param": p, "what": "новый параметр" if n else "параметр убран", "bad": not n or p in y["required"]})
            else:
                for key, title in (("type", "тип"), ("enum", "список значений"), ("description", "описание")):
                    if m[key] != n[key]:
                        had = m["enum"] or (known or {}).get(f"{t}.{p}", [])    # без списка в схеме - то, что прошлая версия приняла
                        lost = [v for v in had if v not in n["enum"]] if key == "enum" and n["enum"] else []
                        closed = key == "enum" and not had    # годилось любое значение, остался список
                        what = "больше не принимает: " + ", ".join(map(str, lost)) if lost else "принимает только значения из списка" if closed else f"изменилось: {title}"
                        schema.append({"tool": t, "param": p, "what": what, "bad": key == "type" or closed or bool(lost), "old": m[key], "new": n[key]})
        for p in sorted(set(x["required"]) ^ set(y["required"])):
            if p in x["params"] and p in y["params"]:
                schema.append({"tool": t, "param": p, "what": "стал обязательным" if p in y["required"] else "больше не обязателен", "bad": p in y["required"]})
        if x["description"] != y["description"]:
            schema.append({"tool": t, "what": "изменилось описание инструмента", "bad": False, "old": x["description"], "new": y["description"]})
    for s in schema:
        s["id"] = ".".join(["schema", s["tool"], *([s["param"]] if s.get("param") else [])])
    return schema


def compare(new: dict[str, Any], old: dict[str, Any]) -> dict[str, Any]:
    a, b = {c["id"]: c for c in old["checks"]}, {c["id"]: c for c in new["checks"]}
    failed = lambda c: c and c["status"] == "fail"  # noqa: E731
    out: dict[str, Any] = {"old": old["version"], "new": new["version"],
                           "regressed": [i for i, c in b.items() if failed(c) and not blind(c) and i in a and a[i]["status"] == "pass"],
                           "appeared": [i for i, c in b.items() if failed(c) and not blind(c) and i not in a],
                           "fixed": [i for i, c in a.items() if failed(c) and not blind(c) and i in b and b[i]["status"] == "pass" and not b[i].get("flaky")]}
    schema = changes(old["schema"], new["schema"], picky(old))

    # Без инструмента или параметра, а также с новым обязательным параметром часть проверок не выполнить.
    # Причина уже названа в schema, поэтому сами проверки отдельно не перечисляем.
    whole = {s["tool"] for s in schema if s["bad"] and ("param" not in s or s["param"] in new["schema"][s["tool"]]["required"])}
    changed = {(s["tool"], s["param"]) for s in schema if s["bad"] and "param" in s}
    eased = {f"{t}.{p}.required" for t, x in old["schema"].items() if t in new["schema"] for p in x["required"] if p not in new["schema"][t]["required"]}
    eased |= {f"{s['tool']}.{s['param']}.enum" for s in schema if s["what"] == "изменилось: список значений" and not s["new"]}
    # Часть вызовов собрана из имён в прошлых ответах, поэтому сверка «every» может исчезнуть вместе с вызовом. Другое дело,
    # когда вызов остался, а вместо ответа пришёл отказ.
    vanished = [{k: c.get(k) for k in ("id", "title", "tool", "table")} for i, c in a.items()
                if c["status"] == "pass" and c["area"] != "source" and (b[i]["status"] == "skip" if i in b else ".every." not in i or i in new.get("refused", ())) and i not in eased and c.get("tool") not in whole and (c.get("tool"), c.get("param")) not in changed]
    answers = []
    for key in sorted(set(old["answers"]) & set(new["answers"])):
        x, y = old["answers"][key], new["answers"][key]
        if x["answer"] == y["answer"]:
            continue
        answers.append({"tool": y["tool"], "args": y["args"], "old": x["answer"][:2500], "new": y["answer"][:2500], "stand": y["stand"], "delta": delta(x["answer"], y["answer"])})
    out.update(schema=schema, unstable=new.get("unstable", []), vanished=vanished, fields=lost_fields(old, new), answers=answers)
    return out


def delta(old: str, new: str) -> list[str]:
    x, y = old.split("\n"), new.split("\n")
    return [f"− {i}"[:220] for i in x if i.strip() and i not in set(y)][:8] + [f"+ {i}"[:220] for i in y if i.strip() and i not in set(x)][:8]


# ─────────────────────────── группы по причинам ─────────────────────────────

def groups(rep: dict[str, Any], diff: dict[str, Any] | None) -> list[dict[str, Any]]:
    reg = set(diff["regressed"]) if diff else set()
    out: dict[str, dict[str, Any]] = {}
    for c in rep["checks"]:
        if c["status"] != "fail":
            continue
        g = out.setdefault(c["cause"], {"cause": c["cause"], **cause(c["cause"]), "checks": [], "sev": "minor", "regressed": 0, "new": 0})
        if g["title"] == c["cause"]:
            g["title"] = c["title"]
        g["checks"].append(c["id"])
        g["sev"] = min(g["sev"], c["sev"], key=SEV.get)
        g["regressed"] += c["id"] in reg
        g["new"] += not c.get("known")
    return sorted(out.values(), key=lambda g: (-g["regressed"], g["kind"] != "bug", SEV[g["sev"]], -len(g["checks"])))


def summary(rep: dict[str, Any], diff: dict[str, Any] | None) -> str:
    n = {s: sum(c["status"] == s for c in rep["checks"]) for s in ("pass", "fail", "skip")}
    lines = [f"Версия {rep['version']}: проверок {len(rep['checks'])}, порядок {n['pass']}, сбои {n['fail']}, без проверки {n['skip']}. Вызовов {rep['calls']}, {rep['seconds']} с."]
    by = {c["id"]: c for c in rep["checks"]}
    verdict = rep.get("verdict") or {"down": [], "stops": {}, "accepted": {}}
    lines += [f"Проверено не всё: {' '.join(text.split())}" for text in rep.get("gaps", [])]
    lines += [f"Замечание: {' '.join(text.split())}" for text in rep.get("notes", [])]
    if diff:
        lines.append(f"По сравнению с {diff['old']}: отвалилось {len(diff['regressed'])}, новые сбои {len(diff['appeared'])}, исправлено {len(diff['fixed'])}, "
                     f"изменений в схеме {len(diff['schema'])}, изменившихся ответов {len(diff['answers'])}.")
        tools: dict[str, int] = {}
        for i in (i for i in diff["regressed"] if i not in SERVER):
            k = by[i].get("tool") or by[i].get("table") or by[i]["title"]
            k += " (исходный код, выпуск не останавливает)" if by[i]["area"] == "source" else ""
            tools[k] = tools.get(k, 0) + 1
        for k, v in sorted(tools.items(), key=lambda x: -x[1]):
            lines.append(f"  отвалилось  {k}: {v}")
    for i in verdict["down"]:
        lines.append(f"  сервер упал  {by[i]['title']}. {by[i].get('note', '')}".rstrip())
        lines += [f"    {x}" for x in by[i].get("actual", "")[:900].splitlines()[:8]]
    other = [(i, why) for i, why in verdict["stops"].items() if not diff or i not in diff["regressed"]]
    if other:
        lines.append(f"Кроме того, выпуск останавливают: {len(other)}. Если изменение намеренное, впишите id в accepted_changes.json.")
        lines += [f"  {i}: {why}" for i, why in other[:20]] + ([f"  и ещё {len(other) - 20}, все в report.json"] if len(other) > 20 else [])
    lines += [f"Принято намеренно  {i}: {why}" for i, why in verdict["accepted"].items()]
    flaky = [c["id"] for c in rep["checks"] if c.get("flaky")]
    if flaky:
        lines.append(f"Нестабильно, прошли только в одном прогоне из двух: {len(flaky)}. {', '.join(flaky[:10])}" + (" …" if len(flaky) > 10 else ""))
    lines += [f"Нестабильно, только в одном прогоне из двух  {s['id']}: {s['what']}" for s in rep.get("unstable", [])]
    lines.append("")
    for g in groups(rep, diff):
        mark = "отвалилось" if g["regressed"] else {"crit": "ошибка!", "major": "ошибка", "minor": "мелочь"}[g["sev"]] if g["kind"] == "bug" else "улучшение"
        lines.append(f"  {mark:<11} {g['regressed'] or len(g['checks']):>3}  {g['title']}" + ("" if g["new"] else "  (уже описано)"))
    return "\n".join(lines)


# ─────────────────────────── черновики issue ────────────────────────────────

def drafts(rep: dict[str, Any], diff: dict[str, Any] | None, out: Path) -> list[Path]:
    """По файлу на причину, которой нет в known_issues.json. Готово к отправке как есть."""
    by = {c["id"]: c for c in rep["checks"]}
    reg = set(diff["regressed"]) if diff else set()
    files = []
    if out.is_dir():
        for p in out.glob("*.md"):
            p.unlink()
    for g in groups(rep, diff):
        fresh = [by[i] for i in g["checks"] if not by[i].get("known")]
        if not fresh or g["cause"].startswith(("scanner", "no-coverage")):
            continue
        fresh.sort(key=lambda c: (c["id"] not in reg, SEV[c["sev"]]))
        body = [f"# {g['title']}", "", f"**Версия:** {rep['version_line']}, {rep['platform']}.", "", g["why"], ""]
        if any(c["id"] in reg for c in fresh):
            body += [f"В {diff['old']} эти же вызовы работали верно.", ""]
        for c in fresh[:6]:
            body += [f"**{c['title']}**" + (f" (`{c['tool']}`)" if c.get("tool") else ""), ""]
            call = c.get("call") or {}
            if call.get("tool"):
                body += ["```json", json.dumps({"tool": call["tool"], "arguments": call["args"]}, ensure_ascii=False), "```", ""]
            elif call.get("code"):
                body += ["```", call["code"], "```", ""]
            if c.get("stand"):
                body += ["Запуск: " + TITLES.get(c["stand"], "база отвечает сбоем") + ".", ""]
            body += [f"Ожидается: {c['expected']}", "", "Сейчас:", "", "````", c["actual"][:700], "````", ""]
            if c.get("at"):
                body += [f"Код: `{c['at']}`", ""]
        rest = fresh[6:]
        if rest:
            body += ["То же самое:", "", *[f"- `{c.get('tool') or c.get('table') or c.get('lang') or c['title']}`" + (f", `{c['param']}`" if c.get("param") else "") for c in rest], ""]
        out.mkdir(parents=True, exist_ok=True)
        p = out / (re.sub(r"[^a-zA-Z0-9_.-]", "_", g["cause"]) + ".md")
        p.write_text("\n".join(body), encoding="utf-8")
        files.append(p)
    return files


# ─────────────────────────── HTML ───────────────────────────────────────────

def html(rep: dict[str, Any], diff: dict[str, Any] | None, out: Path) -> None:
    data = {k: rep[k] for k in ("version", "version_line", "platform", "date", "seconds", "calls", "schema", "checks")}
    st = rep["static"]
    data["static"] = {"tools": {n: {k: t[k] for k in ("origin", "handler", "chain", "tables", "params", "tests", "ext_tests", "docs")} for n, t in st.get("tools", {}).items()},
                      "tables": st.get("tables", {})}
    data["sources"], data["groups_of"], data["kinds"] = SOURCES, GROUPS, [[k.en, k.ru] for k in model.KINDS.values()]
    data["areas"], data["groups"], data["diff"], data["verdict"] = AREAS, groups(rep, diff), diff, rep.get("verdict")
    data["gaps"], data["notes"] = rep.get("gaps", []), rep.get("notes", [])
    text = json.dumps(data, ensure_ascii=False, separators=(",", ":")).replace("</", "<\\/").replace("<!--", "<\\!--").replace("\u2028", "\\u2028").replace("\u2029", "\\u2029")
    page = (HERE / "template.html").read_text(encoding="utf-8")
    out.write_text(page.replace("/*DATA*/null", text), encoding="utf-8")
