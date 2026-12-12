"""Independent supervisor. One tick can mutate live state; tests replace all process operations."""
import argparse
import datetime as dt
import json
import os
import subprocess
import sys
import time
import uuid

import common as c

WINDOW = 20 * 60
INTERVAL = 30
ERRORS = (OSError, ValueError, RuntimeError, KeyError, subprocess.SubprocessError)


def log(message):
    timestamp = dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds")
    with (c.LOGS / "overnight_watchdog.log").open("a", encoding="utf-8") as stream:
        stream.write(timestamp + " " + message + "\n")


def append_round(summary):
    path = c.LOGS / "overnight_rounds.jsonl"
    fields = ("roundId", "turnNo", "coinsDelivered", "minDistToCenter", "evacuated", "lossEvents",
              "trips", "n429", "invalidMoves", "unknownKeys")
    row = {k: summary[k] for k in fields if k in summary}
    row.update(observed_at=time.time(), source="last_watchdog_sample")
    with path.open("a+b") as stream:
        # Repair an interrupted append. The lock serializes the only writer.
        end = stream.seek(0, os.SEEK_END)
        stream.seek(max(0, end - 16384))
        tail = stream.read()
        if tail and not tail.endswith(b"\n"):
            n = tail.rfind(b"\n") + 1
            stream.truncate(end - len(tail) + n)
            tail = tail[:n]
        if tail and json.loads(tail.splitlines()[-1]).get("roundId") == row["roundId"]:
            return  # crash between append and state checkpoint
        stream.write(json.dumps(row, ensure_ascii=False, separators=(",", ":")).encode() + b"\n")
        stream.flush()
        os.fsync(stream.fileno())


def health_reason(meta, summary, state):
    if meta.get("state") != "active":
        return None
    since = meta["deployed_at"]
    if isinstance(since, str):
        since = dt.datetime.fromisoformat(since.replace("Z", "+00:00")).timestamp()
    if not isinstance(since, (float, int)) or not 0 <= time.time() - since <= WINDOW:
        return None
    if not summary or not c.BOT_PREV.is_file():
        return None
    deployment = meta["deployment_id"]
    health = state.get("health") or {}
    if health.get("id") != deployment:
        health = {"id": deployment, "last": meta["baseline_summary"],
                  "counts": {"n429": 0, "invalidMoves": 0, "spawn": 0}}
    delta = c.counter_delta(health["last"], summary)
    for key, n in delta.items():
        health["counts"][key] += n
    health["last"] = summary
    state["health"] = health
    for key, threshold in (("n429", 5), ("invalidMoves", 3), ("spawn", 4)):
        if health["counts"][key] >= threshold:
            return "watchdog {} +{}".format(key, health["counts"][key])
    return None


def supervise():
    pids = c.find_bot_pids()
    if len(pids) > 1:
        keeper = c.oldest_pid(pids)
        log("CRITICAL multiple bots {}: keeping oldest PID {}".format(pids, keeper))
        c.stop_pids(c.find_bot_pids, set(pids) - {keeper})
        if c.find_bot_pids() != [keeper]:
            raise RuntimeError("could not establish one surviving bot")
    elif not pids:
        if c.BOT_BIN.is_file():
            log("no bot: restarting after limiter pause")
            time.sleep(c.BUCKET_SECONDS)
            if not c.find_bot_pids():
                log("started bot PID " + str(c.start_bot()))
        else:
            log("CRITICAL no bot and no installed executable")
    if not c.find_viewer_pids():
        log("started viewer PID " + str(c.start_viewer()))


def inspect_tick():
    meta = c.read_json(c.META, {})
    if "deployed_at" in meta and ("state" not in meta or not meta.get("deployment_id")):
        # A minimal deployment record contains only timestamp, SHA, baseline and PID.
        meta.setdefault("state", "rolled_back" if meta.get("rolled_back") else "active")
        if not meta.get("deployment_id"):
            meta["deployment_id"] = uuid.uuid4().hex
        c.write_json(c.META, meta)
    if meta.get("state") in ("canary", "rolling_back"):
        # A deploy cannot still own the lock. Recover its journal after an interrupted swap.
        return meta.get("deployment_id"), "watchdog: interrupted " + meta["state"]
    supervise()
    summary = c.read_json(c.LOGS / "live_summary.json")
    if not summary or not summary.get("roundId"):
        return None
    state_file = c.LOGS / "overnight_watchdog_state.json"
    state = c.read_json(state_file, {})
    prev = state.get("last_summary")
    if prev and prev["roundId"] != summary["roundId"]:
        append_round(prev)
    state["last_summary"] = summary
    reason = health_reason(meta, summary, state)
    c.write_json(state_file, state)
    return (meta["deployment_id"], reason) if reason else None


def tick():
    try:
        with c.file_lock(c.DEPLOY_LOCK, timeout=0):
            request = inspect_tick()
    except TimeoutError:
        return
    if request:
        deployment, reason = request
        log("CRITICAL " + reason)
        # Re-check the generation inside deploy_bot after it takes the lock itself.
        cmd = [c.PYTHON, str(c.BOT_SCRIPT), "--rollback", "--reason", reason]
        if deployment is not None:
            cmd.extend(["--if-deployment", deployment])
        res = c.run_bounded(cmd, 55)
        if res.returncode:
            raise RuntimeError("rollback command failed: " + res.stderr.decode(errors="replace")[-300:])


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument("--once", action="store_true")
    args = parser.parse_args(argv)
    try:
        with c.file_lock(c.WATCHDOG_LOCK, timeout=0):
            while True:
                start = time.monotonic()
                try:
                    tick()
                except ERRORS as exc:
                    log("ERROR " + str(exc))
                    if args.once:
                        return 1
                if args.once:
                    return 0
                time.sleep(max(0, INTERVAL - (time.monotonic() - start)))
    except TimeoutError:
        print("watchdog already running", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
