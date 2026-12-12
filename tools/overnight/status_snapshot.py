"""Read-only, bounded status snapshot. Emit one UTF-8 JSON line."""
import json
import math
import os
from pathlib import Path
import re
import stat
import subprocess
import threading
import time

import common as c
import ledger

LIMIT = 2500
STAMP = re.compile(r"_(?:\d{8}T\d+(?:\.\d+)?Z)$")
PID_KEYS = ("bot_pids", "viewer_pids", "watchdog_pids", "autopush_pids")
FIELDS = ("max_turn", "min_dist", "coins_delivered", "evacuated", "losses")
# A recording may contain a truncated final line after a crash.
MAX_LINE = 512 * 1024


def git_state(root):
    result = subprocess.run(["git", "--no-optional-locks", "status", "--porcelain=v2", "--branch",
                             "--untracked-files=all", "-z"], cwd=root, capture_output=True, timeout=.65)
    if result.returncode:
        raise RuntimeError("git status unavailable")
    files = iter(result.stdout.split(b"\0"))
    branch = head = None
    count = 0
    for item in files:
        if item.startswith(b"# branch.head "):
            branch = os.fsdecode(item[14:])
        elif item.startswith(b"# branch.oid "):
            head = os.fsdecode(item[13:])[:8]
        elif item[:2] in (b"? ", b"1 ", b"2 ", b"u "):
            count += 1
            if item.startswith(b"2 "):
                next(files, None)  # rename's second NUL-delimited path
    return {"branch": branch, "head_short": head, "dirty_files_count": count}


def as_number(value):
    return type(value) in (float, int) and math.isfinite(value)


def keep_number(mapping, key, value, combine=max):
    if as_number(value):
        old = mapping.get(key)
        mapping[key] = value if old is None else combine(old, value)


def observe(line, result, trips):
    if b'"tick_summary"' not in line and b'"arena"' not in line:
        return
    row = json.loads(line)
    if not isinstance(row, dict) or row.get("parseErr"):
        return
    debug = row.get("debug") or {}
    if debug.get("error"):
        return
    if row.get("kind") == "arena":
        if not 200 <= row.get("httpStatus", 200) < 300:
            return
        data = row.get("rawResp") or row
        if not isinstance(data, dict):
            return
        size = data.get("size")
        if isinstance(size, list) and len(size) == 2 and all(as_number(v) and v > 0 for v in size):
            for mouse in data.get("mice") or []:
                pos = mouse.get("position")
                if isinstance(pos, list) and len(pos) == 2 and all(as_number(v) for v in pos):
                    keep_number(result, "min_dist",
                                math.hypot(pos[0] - size[0] // 2, pos[1] - size[1] // 2), min)
    elif row.get("kind") == "tick_summary":
        data = debug
        trip = debug.get("expedition") or {}
        number = trip.get("number")
        if type(number) is int and number > 0:
            counts = trips.setdefault(number, {})
            for key, source in (("coins_delivered", "deliveredCoins"), ("evacuated", "evacuated"),
                                ("losses", "losses")):
                keep_number(counts, key, trip.get(source))
    else:
        return
    rid = data.get("roundId") or row.get("roundId")
    if isinstance(rid, str) and rid:
        result["round_id"] = rid
    for source in (row, data):
        keep_number(result, "max_turn", source.get("turnNo"))
        keep_number(result, "min_dist", source.get("minDistToCenter"), min)
        keep_number(result, "coins_delivered", source.get("coinsDelivered"))
        keep_number(result, "evacuated", source.get("evacuated"))
        events = source.get("lossEvents")
        if isinstance(events, dict) and all(as_number(v) for v in events.values()):
            keep_number(result, "losses", sum(events.values()))
        else:
            keep_number(result, "losses", source.get("losses"))


def inspect_log(path, size, rid, deadline):
    result = dict.fromkeys(FIELDS)
    result.update(file=path.name, size_mb=round(size / 1_000_000, 3), round_id=rid)
    trips = {}
    partial = False
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            raise ValueError("not a regular recording")
        # Recover the latest turn even when the budget cannot cover a very large log.
        if size > 65536:
            stream.seek(size - 65536)
            stream.readline(65536)
            for line in stream.read(65536).splitlines():
                try:
                    observe(line, result, trips)
                except (ValueError, TypeError, AttributeError):
                    partial = True
            stream.seek(0)
        while stream.tell() < size:
            if time.monotonic() >= deadline:
                partial = True
                break
            line = stream.readline(MAX_LINE)
            if not line:
                break
            if len(line) == MAX_LINE and not line.endswith(b"\n"):
                partial = True
                break
            try:
                observe(line, result, trips)
            except (ValueError, TypeError, AttributeError):
                partial = True
    for key in ("coins_delivered", "evacuated", "losses"):
        counts = [t[key] for t in trips.values() if key in t]
        if counts:
            keep_number(result, key, sum(counts))
    if result["min_dist"] is not None:
        result["min_dist"] = round(result["min_dist"], 2)
    if partial:
        result["partial"] = True
    return result


def recorded_id(path):
    """Noncanonical recording names need evidence of the round inside the file."""
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            return None
        for line in stream.read(65536).splitlines():
            try:
                row = json.loads(line)
                body = row.get("rawResp") if row.get("kind") == "arena" else None
                rid = (body or {}).get("roundId") or row.get("roundId")
            except (ValueError, AttributeError):
                continue
            if isinstance(rid, str) and rid:
                return rid
    return None


def recordings(root, round_id, deadline):
    candidates = []
    for path in (root / "logs").glob("*.jsonl"):
        if path.name.startswith(("lobby_", "overnight_")) or c.forbidden_path(path.name):
            continue
        try:
            info = path.lstat()
        except FileNotFoundError:
            continue
        if stat.S_ISREG(info.st_mode):
            candidates.append((info.st_mtime_ns, path, info.st_size))
    selected = []
    for mtime, path, size in sorted(candidates, reverse=True):
        if time.monotonic() >= deadline:
            break
        try:
            rid = STAMP.sub("", path.stem) if STAMP.search(path.stem) else recorded_id(path)
        except OSError:
            continue  # a different process rotated this recording since the directory scan
        if rid and (time.time() - mtime / 1e9 > 60 or (round_id and rid != round_id)):
            selected.append((path, rid, size))
            if len(selected) == 3:
                break
    output = []
    for i, (path, rid, size) in enumerate(selected):
        now = time.monotonic()
        budget = max(0., deadline - now) / (len(selected) - i)
        try:
            output.append(inspect_log(path, size, rid, now + budget))
        except (OSError, ValueError):
            output.append(dict(dict.fromkeys(FIELDS), file=path.name, round_id=rid,
                               size_mb=round(size / 1_000_000, 3), partial=True))
    return output


def live_summary(root):
    path = root / "logs/live_summary.json"
    summary = c.read_json(path)
    if summary is not None:
        summary["age_seconds"] = round(max(0, time.time() - path.stat().st_mtime), 1)
    return summary


def snapshot(root=c.REPO_ROOT):
    deadline = time.monotonic() + .90
    result = {"processes": dict.fromkeys(PID_KEYS), "warnings": [], "live_summary": None,
              "recent_completed_logs": [], "git": dict.fromkeys(("branch", "head_short", "dirty_files_count")),
              "next_task": None}
    completed = {}

    def read_recordings():
        summary = live_summary(root)
        completed["live_summary"] = summary  # Keep it even when a recording is slow to open.
        return recordings(root, (summary or {}).get("roundId"), deadline - .04)

    jobs = {"processes": lambda: c.process_table(.55), "git": lambda: git_state(root),
            "recent_completed_logs": read_recordings, "next_task": lambda: ledger.next_task(root)}

    def run(key, func):
        try:
            completed[key] = func()
        except (OSError, ValueError, TypeError, KeyError, RuntimeError, subprocess.SubprocessError):
            pass  # Unavailable inventory is unknown; it is never a zero process count.

    threads = [threading.Thread(target=run, args=item, daemon=True) for item in jobs.items()]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join(max(0., deadline - time.monotonic()))
    for key in (*jobs, "live_summary"):
        if key not in completed:
            result["warnings"].append(key + " unavailable")
        else:
            result[key] = completed[key]
    bots = result["processes"]["bot_pids"]
    if bots is not None and len(bots) != 1:
        result["warnings"].append("expected one bot, found " + str(len(bots)))
    if result["processes"]["autopush_pids"]:
        result["warnings"].append("auto-push active: Git conflict with Dots")
    return result


def encode(result):
    def pack():
        return json.dumps(result, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
    def fits():
        return len(pack().encode("utf-8")) + 1 <= LIMIT
    if not fits():
        result["warnings"].append("snapshot shortened to 2500 bytes")
        summary = result["live_summary"] or {}
        keys = ("roundId", "turnNo", "age_seconds", "coinsDelivered", "lossEvents", "n429",
                "invalidMoves", "unknownKeys", "minDistToCenter")
        result["live_summary"] = {k: summary[k] for k in keys if k in summary}
        if isinstance(result["live_summary"].get("unknownKeys"), list):
            unknown = result["live_summary"]["unknownKeys"]
            result["live_summary"]["unknownKeys"] = [str(v)[:40] for v in unknown[:3]]
    if not fits():
        for key, pids in result["processes"].copy().items():
            if isinstance(pids, list) and len(pids) > 8:
                result["processes"][key] = pids[:8]
                result["processes"][key + "_count"] = len(pids)
        for row in result["recent_completed_logs"]:
            row["file"] = row["file"][:72]
            row["round_id"] = str(row["round_id"])[:40]
    if not fits():
        # Pathological field sizes must never break the wire contract.
        result["live_summary"] = {"age_seconds": result["live_summary"].get("age_seconds"),
                                  "truncated": True}
        result["next_task"] = {k: (result["next_task"] or {}).get(k) for k in ("id", "status", "done")}
        if not fits():
            result["git"]["branch"] = None
            for row in result["recent_completed_logs"]:
                row["file"] = row["file"][:20]
                row["round_id"] = str(row["round_id"])[:12]
    return pack()


if __name__ == "__main__":
    print(encode(snapshot()))
