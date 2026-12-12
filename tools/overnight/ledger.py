"""Persistent overnight queue. Exit 2 is the instruction to park and advance."""
import argparse
import datetime as dt
import json
import sys
import time

import common as c

TASKS = {
    "M1": "Зафиксировать базу и принять передачу V1.3",
    "M2": "Сверить live-hard и калибровку live-finals",
    "M3": "Проверить выход из тупиков и маршрут курьера",
    "M4": "Проверить сдачу груза и потери по походам",
    "M5": "Проверить защиту курьера по живым доставкам",
    "M6": "Свести результаты, откаты и кандидата к фризу",
}
LIMIT = 25 * 60
MAX_ATTEMPTS = 2
PARK = "MUST_PARK_AND_ADVANCE"
TERMINAL = {"done", "parked"}


def state_path(root):
    return root / "logs/overnight_ledger.json"


def load(root):
    state = c.read_json(state_path(root), {"tasks": {}})
    tasks = state["tasks"]
    for key, title in TASKS.items():
        tasks.setdefault(key, {"id": key, "status": "pending", "attempts": 0, "history": []})
        tasks[key]["title"] = title
        if tasks[key]["status"] not in TERMINAL | {"pending", "running"}:
            raise ValueError("invalid task status: " + key)
    return state


def elapsed(task, now):
    start = task.get("started_at")
    return max(0, int(now - start)) if start is not None else 0


def park_reason(task, now):
    if task.get("must_park"):
        return task["must_park"]
    if elapsed(task, now) >= LIMIT:
        return "25-minute limit"
    if task["attempts"] > MAX_ATTEMPTS:
        return "attempt limit"
    return None


def description(task, now):
    result = {k: task[k] for k in ("id", "title", "status", "attempts")}
    result["elapsed_s"] = elapsed(task, task.get("finished_at", now))
    reason = park_reason(task, now) if task["status"] not in TERMINAL else None
    if reason:
        result.update(action=PARK, reason=reason)
    return result


def next_task(root=c.REPO_ROOT, now=None):
    tasks = load(root)["tasks"]
    now = time.time() if now is None else now
    for key in TASKS:
        if tasks[key]["status"] not in TERMINAL:
            return description(tasks[key], now)
    return {"done": True}


def remaining_seconds(root):
    """Offline checks share the active task's wall-clock allowance across retries."""
    if not state_path(root).exists():
        return None
    tasks = load(root)["tasks"]
    now = time.time()
    for key in TASKS:
        task = tasks[key]
        if task["status"] == "running":
            if park_reason(task, now):
                return 0.0
            return max(0.0, LIMIT - max(0.0, now - task["started_at"]))
    return None


def cell(value):
    return str(value).replace("\\", "\\\\").replace("|", "\\|").replace("\r", " ").replace("\n", " ")


def report(root, state):
    rows = ["# Утренний отчёт MID_TEAM", "",
            "| Этап | Статус | Попытки | Итог или причина парковки | Метрики |",
            "| --- | --- | ---: | --- | --- |"]
    for key, title in TASKS.items():
        t = state["tasks"][key]
        metrics = json.dumps(t["metrics"], ensure_ascii=False, allow_nan=False) if "metrics" in t else ""
        rows.append("| " + " | ".join(map(cell, (key + " · " + title, t["status"], t["attempts"],
                                                 t.get("summary", t.get("reason", "")), metrics))) + " |")
    rows.extend(["", "## История попыток", ""])
    for key in TASKS:
        for attempt in state["tasks"][key]["history"]:
            stamp = dt.datetime.fromtimestamp(attempt["at"], dt.timezone.utc).strftime("%H:%M:%S UTC")
            rows.append("- {} · {} · {}".format(key, stamp, cell(attempt["hypothesis"])))
    c.atomic_write(root / "docs/MORNING_REPORT.md", "\n".join(rows) + "\n")


def execute(args, root, now):
    if args.action == "next":
        return 0, next_task(root, now)
    if args.action == "check":
        result = description(load(root)["tasks"][args.id], now)
        return (2 if result.get("action") == PARK else 0), result

    path = state_path(root)
    path.parent.mkdir(parents=True, exist_ok=True)
    with c.file_lock(path.with_suffix(".lock")):
        state = load(root)
        tasks = state["tasks"]
        if args.action in ("init", "report"):
            c.write_json(path, state)
            report(root, state)
            return 0, {"tasks": list(TASKS), "report": "docs/MORNING_REPORT.md"}
        task = tasks[args.id]
        if task["status"] in TERMINAL:
            if (args.action, task["status"]) in (("done", "done"), ("park", "parked")):
                report(root, state)
                return 0, description(task, now)
            raise ValueError("task already closed: " + args.id)
        if next(k for k in TASKS if tasks[k]["status"] not in TERMINAL) != args.id:
            raise ValueError("operate on the task returned by next")
        reason = park_reason(task, now)
        if args.action == "start" and task["attempts"] >= MAX_ATTEMPTS:
            reason = reason or "two attempts already started"
        if reason and args.action != "park":
            task["must_park"] = reason
            c.write_json(path, state)
            return 2, description(task, now)
        if args.action == "start":
            hypothesis = args.hypothesis.strip()
            if not hypothesis:
                raise ValueError("empty hypothesis")
            task.setdefault("started_at", now)
            task["history"].append({"at": now, "hypothesis": hypothesis})
            task.update(status="running", attempts=task["attempts"] + 1)
        elif args.action == "done":
            if task["status"] != "running" or not args.summary.strip():
                raise ValueError("done requires a started task and a summary")
            metrics = json.loads(args.metrics)
            if not isinstance(metrics, dict):
                raise ValueError("metrics must be a JSON object")
            json.dumps(metrics, allow_nan=False)
            task.update(status="done", finished_at=now, summary=args.summary.strip(), metrics=metrics)
        else:
            if not args.reason.strip():
                raise ValueError("empty parking reason")
            task.update(status="parked", finished_at=now, reason=args.reason.strip())
        c.write_json(path, state)
        report(root, state)
        return 0, description(task, now)


def main(argv=None, root=c.REPO_ROOT, now=None):
    parser = argparse.ArgumentParser()
    sub = parser.add_subparsers(dest="action", required=True)
    for name in ("init", "next", "report", "start", "check", "done", "park"):
        cmd = sub.add_parser(name)
        if name in ("start", "check", "done", "park"):
            cmd.add_argument("id", choices=TASKS)
        if name == "start":
            cmd.add_argument("--hypothesis", required=True)
        if name == "done":
            cmd.add_argument("--summary", required=True)
            cmd.add_argument("--metrics", required=True)
        if name == "park":
            cmd.add_argument("--reason", required=True)
    args = parser.parse_args(argv)
    try:
        code, result = execute(args, root, time.time() if now is None else now)
    except (KeyError, ValueError, OSError) as exc:
        code, result = 1, {"error": str(exc)}
    print(json.dumps(result, ensure_ascii=False))
    return code


if __name__ == "__main__":
    sys.exit(main())
