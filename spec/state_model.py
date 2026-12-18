#!/usr/bin/env python3
"""Исполняемая эталонная модель выкладки с миграцией.

Перебирает все сочетания: стратегия, отказ или падение executor на каждом шаге,
частично применённая миграция, отказ restore. Проверяет инварианты канона.
Это модель алгоритма, а не доказательство корректности кода.
"""
import itertools, sys

GUARDED = ["maintenance_on", "stop_writers", "fence_db", "backup", "migrate",
           "start_candidate", "health", "switch", "open", "observe"]
EXPAND = ["backup", "migrate", "verify_old", "start_candidate", "health", "open", "observe"]

class Crash(Exception): pass
class Fail(Exception): pass

def new_world():
    return dict(schema="old", code="old", maint=False, old_running=True, opened=False,
                new_writes=False, lost_writes=False, backup=False, journal=[])

def apply(w, step, partial):
    if step == "maintenance_on": w["maint"] = True
    elif step == "stop_writers": w["old_running"] = False
    elif step == "backup": w["backup"] = True
    elif step == "migrate":
        assert w["backup"], "I1: миграция без проверенного бэкапа"
        w["schema"] = "partial" if partial else "new"
        if partial: raise Fail(step)
    elif step == "open":
        w.update(code="new", maint=False, opened=True, old_running=False, new_writes=True)

def restore(w):
    if w["new_writes"]: w["lost_writes"] = True
    w["schema"] = "old"

def compensate(w, strategy, restore_fails):
    """Решение принимается только по журналу и наблюдаемым фактам."""
    j = w["journal"]
    if "open" in j:  # намерение открыть трафик записано: считаем, что открыт
        if strategy == "expand":
            w.update(code="old", maint=False, old_running=True)
            return "ROLLED_BACK"
        w["maint"] = True
        return "NEEDS_HUMAN"
    if strategy == "expand":
        if w["schema"] == "partial": return "NEEDS_HUMAN"
        w.update(code="old", old_running=True)
        return "FAILED_SAFE"
    if "migrate" in j:
        if restore_fails: return "NEEDS_HUMAN"
        restore(w)
    w.update(code="old", old_running=True, maint=False)
    return "FAILED_SAFE"

def run(strategy, fail_at, kind, restore_fails):
    steps = GUARDED if strategy == "guarded" else EXPAND
    w = new_world()
    try:
        for s in steps:
            w["journal"].append(s)           # намерение пишется до действия
            if s == fail_at and kind == "crash_before": raise Crash
            if s == fail_at and kind == "fail": raise Fail(s)
            apply(w, s, partial=(s == fail_at and kind == "partial"))
            if s == fail_at and kind == "crash_after": raise Crash
        return w, "SUCCEEDED"
    except (Crash, Fail):
        return w, compensate(w, strategy, restore_fails)

def check(strategy, w, end):
    assert not w["lost_writes"], "I3: стёрты записи после открытия трафика"
    if end in ("SUCCEEDED", "FAILED_SAFE", "ROLLED_BACK"):
        assert not w["maint"], "I4: заглушка осталась после завершения"
        ok = {("old", "old"), ("new", "new")}
        if strategy == "expand": ok.add(("old", "new"))
        assert (w["code"], w["schema"]) in ok, f"I2: код {w['code']} и схема {w['schema']}"
    else:
        assert w["maint"] or strategy == "expand", "I5: NEEDS_HUMAN без заглушки"

def main():
    n, bad = 0, []
    for strategy in ("guarded", "expand"):
        steps = GUARDED if strategy == "guarded" else EXPAND
        kinds = ["fail", "crash_before", "crash_after", "partial"]
        for s, k, rf in itertools.product([None] + steps, kinds, (False, True)):
            if k == "partial" and s != "migrate": continue
            n += 1
            try:
                w, end = run(strategy, s, k, rf); check(strategy, w, end)
            except AssertionError as e:
                bad.append(f"{strategy} {s} {k} restore_fails={rf}: {e}")
    print("\n".join(bad) or f"OK: {n} сценариев, инварианты I1–I5 соблюдены")
    return bool(bad)

if __name__ == "__main__":
    sys.exit(main())
