"""Serialized hot swap, fresh offline gate, live canary and atomic rollback."""
import argparse
import math
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time
import uuid

import common as c
import eval_gate
import ledger


def executable(path):
    return path.is_file() and not path.is_symlink() and os.access(path, os.X_OK)


def backup(source, destination):
    if not executable(source):
        raise ValueError("missing executable: " + str(source))
    fd, temp = tempfile.mkstemp(dir=destination.parent, prefix="." + destination.name + ".")
    os.close(fd)
    try:
        shutil.copy2(source, temp)
        with open(temp, "rb") as stream:
            os.fsync(stream.fileno())
        os.replace(temp, destination)
    finally:
        Path(temp).unlink(missing_ok=True)


def quiesce():
    c.stop_pids(c.find_bot_pids, c.find_bot_pids())
    if c.find_bot_pids():
        raise RuntimeError("bot still running after stop")
    time.sleep(c.BUCKET_SECONDS)
    if c.find_bot_pids():
        raise RuntimeError("another bot started during rate-limit pause")


def live_stamp():
    try:
        info = (c.LOGS / "live_summary.json").stat()
        return info.st_ino, info.st_mtime_ns, info.st_size
    except FileNotFoundError:
        return None


def canary(pid, seconds, baseline, old_stamp):
    until = time.monotonic() + seconds
    fresh = False
    last = baseline
    counts = {"n429": 0, "invalidMoves": 0}
    while True:
        if c.find_bot_pids() != [pid]:
            raise RuntimeError("canary lost unique PID")
        stamp = live_stamp()
        if stamp not in (None, old_stamp):
            current = c.read_json(c.LOGS / "live_summary.json")
            delta = c.counter_delta(last, current)
            for key in counts:
                counts[key] += delta[key]
            keys = current.get("unknownKeys") or []
            if not isinstance(keys, list):
                raise ValueError("malformed unknownKeys")
            if set(keys) - set((baseline or {}).get("unknownKeys") or []):
                raise RuntimeError("canary observed new unknownKeys")
            if counts["n429"] >= 3 or counts["invalidMoves"] >= 1:
                raise RuntimeError("canary counters: " + str(counts))
            old_stamp, last = stamp, current
            fresh = True
        remaining = until - time.monotonic()
        if remaining <= 0:
            break
        time.sleep(min(5., remaining))
    if not fresh:
        raise RuntimeError("no fresh live summary during canary")


def rollback(reason, expected=None):
    """Caller owns DEPLOY_LOCK. Tag the transaction before changing binaries."""
    meta = c.read_json(c.META, {})
    if expected is not None and (meta.get("deployment_id") != expected
                                 or meta.get("state") not in ("active", "canary", "rolling_back")):
        return  # A newer promotion or rollback won the race with the watchdog.
    previous_state = meta.get("state")
    if expected is None and previous_state not in ("canary", "rolling_back") and not executable(c.BOT_PREV):
        raise ValueError("no executable bin/bot.prev to restore")
    meta.setdefault("deployment_id", uuid.uuid4().hex)
    meta.update(state="rolling_back", rollback_reason=reason, rollback_at=time.time())
    c.write_json(c.META, meta)
    try:
        if not executable(c.BOT_PREV):
            if previous_state == "canary":
                quiesce()
                if c.BOT_BIN.exists():
                    os.replace(c.BOT_BIN, c.BOT_NEW)
            raise ValueError("no executable bin/bot.prev to restore")
        if meta.get("sim_restore") and not executable(c.SIM_PREV):
            raise ValueError("missing paired simulator backup")
        quiesce()
        # Retain the recovery copy so an interrupted rollback is retryable.
        backup(c.BOT_PREV, c.BOT_BIN)
        meta["pid"] = c.start_bot()
        if meta.get("sim_restore"):
            backup(c.SIM_PREV, c.SIM_BIN)
            meta["sim_restore"] = False
        meta.update(state="rolled_back", rolled_back=True)
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        meta.update(state="rollback_failed", rollback_error=str(exc))
        raise
    finally:
        c.write_json(c.META, meta)


def checked_sha():
    git = c.run_bounded(["git", "rev-parse", "HEAD"], 5)
    if git.returncode:
        raise RuntimeError("could not identify Git HEAD")
    return git.stdout.decode("ascii").strip()


def check_budget(minimum):
    remaining = ledger.remaining_seconds(c.REPO_ROOT)
    if remaining is not None and remaining <= minimum:
        raise ValueError("insufficient time in the 25-minute task budget")


def deploy(args):
    if args.rollback:
        with c.file_lock(c.DEPLOY_LOCK, timeout=8):
            rollback(args.reason or "manual", args.if_deployment)
        return
    if not math.isfinite(args.canary_seconds) or args.canary_seconds <= 0:
        raise ValueError("--canary-seconds must be positive")
    if not args.skip_gate:
        # Leave the watchdog available during the lengthy offline gate.
        gate = Path(__file__).with_name("eval_gate.py")
        result = subprocess.run([c.PYTHON, str(gate)], cwd=c.REPO_ROOT, timeout=1450)
        if result.returncode:
            raise RuntimeError("offline gate failed")
    with c.file_lock(c.GATE_LOCK, timeout=0), c.file_lock(c.DEPLOY_LOCK, timeout=8):
        eval_gate.fresh_receipt()
        check_budget(c.BUCKET_SECONDS + args.canary_seconds)
        if not executable(c.BOT_NEW):
            raise ValueError("no executable bin/bot.new")
        if args.promote_sim and not (executable(c.SIM_NEW) and executable(c.SIM_BIN)):
            raise ValueError("sim promotion requires both executables")
        c.find_bot_pids()  # A denied inventory must fail before any live state is changed.
        if c.BOT_BIN.exists():
            backup(c.BOT_BIN, c.BOT_PREV)
        baseline = c.read_json(c.LOGS / "live_summary.json")
        if baseline is not None:
            c.counters(baseline)
        meta = {"deployment_id": uuid.uuid4().hex, "state": "canary", "git_sha": checked_sha(),
                "deployed_at": time.time(), "baseline_summary": baseline, "pid": None,
                "sim_restore": False}
        c.write_json(c.META, meta)
        try:
            quiesce()
            old_stamp = live_stamp()
            os.replace(c.BOT_NEW, c.BOT_BIN)
            pid = c.start_bot()
            meta["pid"] = pid
            canary(pid, args.canary_seconds, baseline, old_stamp)
            check_budget(0)
            if args.promote_sim:
                backup(c.SIM_BIN, c.SIM_PREV)
                meta["sim_restore"] = True
                c.write_json(c.META, meta)
                os.replace(c.SIM_NEW, c.SIM_BIN)
            meta["state"] = "active"
            c.write_json(c.META, meta)
        except (OSError, RuntimeError, ValueError, subprocess.SubprocessError, KeyboardInterrupt) as exc:
            reason = str(exc) or "interrupted"
            rollback(reason)
            raise RuntimeError("deployment failed: " + reason) from exc


def main(argv=None):
    parser = argparse.ArgumentParser()
    choice = parser.add_mutually_exclusive_group()
    choice.add_argument("--skip-gate", action="store_true")
    choice.add_argument("--rollback", action="store_true")
    parser.add_argument("--canary-seconds", type=float, default=25)
    parser.add_argument("--promote-sim", action="store_true")
    parser.add_argument("--if-deployment", help=argparse.SUPPRESS)
    parser.add_argument("--reason", help=argparse.SUPPRESS)
    args = parser.parse_args(argv)
    try:
        deploy(args)
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(str(exc), file=sys.stderr)
        return 1
    print("rollback checked" if args.rollback else "deployed and canary passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
