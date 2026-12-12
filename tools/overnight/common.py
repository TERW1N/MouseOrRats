"""Shared macOS primitives for the overnight operator. Python 3.9, stdlib only."""
import argparse
import contextlib
import fcntl
import json
import os
from pathlib import Path
import re
import signal
import stat
import subprocess
import tempfile
import time

REPO_ROOT = Path("/Users/terwin/Documents/DatsGame")
BOT_BIN = REPO_ROOT / "bin/bot"
BOT_NEW = REPO_ROOT / "bin/bot.new"
BOT_PREV = REPO_ROOT / "bin/bot.prev"
SIM_BIN = REPO_ROOT / "bin/sim"
SIM_NEW = REPO_ROOT / "bin/sim.new"
SIM_PREV = REPO_ROOT / "bin/sim.prev"
CONFIG = REPO_ROOT / "configs/bot.json"
LOGS = REPO_ROOT / "logs"
DEPLOY_LOCK = "/tmp/dats_bot_deploy.lock"
GIT_LOCK = "/tmp/dats_git.lock"
WATCHDOG_LOCK = "/tmp/dats_watchdog.lock"
GATE_LOCK = "/tmp/dats_eval_gate.lock"
GATE_RECEIPT = LOGS / "overnight_gate.json"
META = LOGS / "bot_deploy_meta.json"
PYTHON = "/usr/bin/python3"
BOT_SCRIPT = REPO_ROOT / "tools/overnight/deploy_bot.py"
WATCHDOG_SCRIPT = REPO_ROOT / "tools/overnight/watchdog.py"
VIEWER_SCRIPT = REPO_ROOT / "tools/live_viewer.py"
AUTOPUSH_SCRIPT = REPO_ROOT / "tools/auto_push_logs.py"
MAX_BYTES = 50_000_000
# These literal fragments let the publication guard inspect its own source.
SECRET_PATTERNS = ["X-Auth" + "-Token", "sk" + "-", "DATS_" + "TOKEN", "OPENAI_" + "API_KEY"]
BUCKET_SECONDS = 2.5


def forbidden_path(path):
    return any(p in (".env", ".git", "bin", "known_exit.json") or p.startswith(".env.")
               for p in (part.casefold() for part in Path(path).parts))


@contextlib.contextmanager
def file_lock(path, timeout=5.0):
    """Keep one inode for the lock's lifetime, including between invocations."""
    fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW | os.O_NONBLOCK, 0o600)
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid():
            raise OSError("unsafe lock file: " + str(path))
        deadline = time.monotonic() + timeout
        while True:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise TimeoutError("lock busy: " + str(path)) from None
                time.sleep(min(0.05, remaining))
        yield
    finally:
        os.close(fd)


def atomic_write(path, data):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, name = tempfile.mkstemp(dir=path.parent, prefix="." + path.name + ".", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as out:
            out.write(data)
            out.flush()
            os.fsync(out.fileno())
        os.replace(name, path)
    finally:
        Path(name).unlink(missing_ok=True)


def write_json(path, value):
    atomic_write(path, json.dumps(value, ensure_ascii=False, allow_nan=False, indent=2) + "\n")


def read_json(path, default=None):
    path = Path(path)
    if path.is_symlink() or any(s.casefold() == ".env" or s.casefold().startswith(".env.")
                                for s in path.parts):
        raise ValueError("unsafe JSON input")
    try:
        with path.open(encoding="utf-8") as stream:
            value = json.load(stream)
    except FileNotFoundError:
        return default
    if not isinstance(value, dict):
        raise ValueError("expected a JSON object in " + Path(path).name)
    return value


def run_bounded(args, timeout, *, cwd=REPO_ROOT, env=None):
    """Kill the whole child group on timeout (Go tools and Git can fork)."""
    with subprocess.Popen(args, cwd=cwd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, start_new_session=True, env=env) as proc:
        try:
            out, err = proc.communicate(timeout=timeout)
        except BaseException:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            # A daemonized grandchild may retain a pipe after leaving this group.
            # Waiting for pipe EOF here would turn a bounded gate into an unlimited wait.
            proc.stdout.close()
            proc.stderr.close()
            proc.wait(timeout=2)
            raise
        return subprocess.CompletedProcess(args, proc.returncode, out, err)


def _ps_command(args, deadline):
    remaining = deadline - time.monotonic()
    if remaining <= 0:
        raise TimeoutError("process inventory timed out")
    p = subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True, timeout=remaining)
    if p.returncode:
        raise RuntimeError("process inventory unavailable (" + Path(args[0]).name + ")")
    return os.fsdecode(p.stdout)


def _matching_path(pid, raw, expected, deadline):
    if raw.startswith("/"):
        return raw == str(expected)
    if "/" not in raw and raw != expected.name:
        return False
    # ps does not give cwd. Resolve only plausible relative executable/script names.
    if Path(raw).name != expected.name:
        return False
    if expected == BOT_BIN and "/" not in raw:
        images = _ps_command(["/usr/sbin/lsof", "-a", "-p", str(pid), "-d", "txt", "-Fn"], deadline)
        return "n" + str(expected) in images.splitlines()
    cwd_rows = _ps_command(["/usr/sbin/lsof", "-a", "-p", str(pid), "-d", "cwd", "-Fn"], deadline)
    for row in cwd_rows.splitlines():
        if row.startswith("n/"):
            return os.path.normpath(os.path.join(row[1:], raw)) == str(expected)
    raise RuntimeError("cannot determine working directory of candidate PID " + str(pid))


def process_table(timeout=3.0):
    deadline = time.monotonic() + timeout
    listing = _ps_command(["/bin/ps", "-axo", "pid=,command=", "-ww"], deadline)
    groups = {name: [] for name in ("bot_pids", "viewer_pids", "autopush_pids", "watchdog_pids")}
    scripts = {VIEWER_SCRIPT.name: ("viewer_pids", VIEWER_SCRIPT),
               AUTOPUSH_SCRIPT.name: ("autopush_pids", AUTOPUSH_SCRIPT),
               WATCHDOG_SCRIPT.name: ("watchdog_pids", WATCHDOG_SCRIPT)}
    for line in listing.splitlines():
        words = line.split()
        if len(words) < 2 or not words[0].isdecimal():
            continue
        pid, exe, args = int(words[0]), words[1], words[2:]
        if Path(exe).name == BOT_BIN.name:
            if _matching_path(pid, exe, BOT_BIN, deadline):
                groups["bot_pids"].append(pid)
            continue
        if re.fullmatch(r"pythonw?(?:\d+(?:\.\d+)*)?", Path(exe).name, re.I):
            while args and args[0] in ("-u", "-B", "-E", "-I", "-O", "-OO", "-s", "-S", "--"):
                args = args[1:]
            if not args:
                continue
            script, args = args[0], args[1:]
        else:
            script = exe
        entry = scripts.get(Path(script).name)
        if entry and (entry[0] != "viewer_pids" or args in ([], ["8765"])):
            if _matching_path(pid, script, entry[1], deadline):
                groups[entry[0]].append(pid)
    return {key: sorted(value) for key, value in groups.items()}


def find_bot_pids():
    return process_table()["bot_pids"]


def find_viewer_pids():
    return process_table()["viewer_pids"]


def find_autopush_pids():
    return process_table()["autopush_pids"]


def find_watchdog_pids():
    return process_table()["watchdog_pids"]


def oldest_pid(pids):
    # PIDs can wrap. BSD etime is [[days-]hh:]mm:ss.
    rows = _ps_command(["/bin/ps", "-p", ",".join(map(str, pids)), "-o", "pid=,etime="],
                       time.monotonic() + 2)
    ages = []
    for row in rows.splitlines():
        pid, elapsed = row.split()
        days, sep, clock = elapsed.rpartition("-")
        age = 0
        for part in clock.split(":"):
            age = age * 60 + int(part)
        if int(pid) in pids:
            ages.append((age + (int(days) * 86400 if sep else 0), -int(pid)))
    if not ages:
        raise RuntimeError("processes disappeared before age check")
    return -max(ages)[1]


def stop_pids(find, targets, *, term_grace=5.0, escalate=True):
    targets = set(targets)
    phases = [(signal.SIGTERM, term_grace)]
    if escalate:
        phases.append((signal.SIGKILL, 1.0))
    for sig, grace in phases:
        live = targets.intersection(find())
        if not live:
            return
        for pid in sorted(live):
            if pid > 1 and pid != os.getpid() and pid in find():
                try:
                    os.kill(pid, sig)
                except ProcessLookupError:
                    pass
        until = time.monotonic() + grace
        while targets.intersection(find()) and time.monotonic() < until:
            time.sleep(0.1)
    if targets.intersection(find()):
        raise RuntimeError("matching processes are still running")


def detached(args, logfile):
    with logfile.open("ab", buffering=0) as out:
        return subprocess.Popen(args, cwd=REPO_ROOT, start_new_session=True,
                                stdin=subprocess.DEVNULL, stdout=out, stderr=out).pid


def start_bot():
    if find_bot_pids():
        raise RuntimeError("bot appeared before start")
    pid = detached([str(BOT_BIN), "-config", str(CONFIG), "-record-dir", str(LOGS)],
                   LOGS / "bot_stdout.log")
    if find_bot_pids() != [pid]:
        raise RuntimeError("started bot PID did not match unique process")
    return pid


def start_viewer():
    existing = find_viewer_pids()
    if existing:
        return existing[0]
    pid = detached([PYTHON, str(VIEWER_SCRIPT), "8765"], LOGS / "overnight_viewer.log")
    if pid not in find_viewer_pids():
        raise RuntimeError("viewer exited during startup")
    return pid


def counters(summary):
    """Require actual telemetry before treating a zero as a measured zero."""
    if not isinstance(summary, dict) or not summary.get("roundId"):
        raise ValueError("live summary has no round")
    events = summary.get("lossEvents")
    values = {"n429": summary.get("n429"), "invalidMoves": summary.get("invalidMoves"),
              "spawn": events.get("spawn", 0) if isinstance(events, dict) else None}
    if any(type(v) is not int or v < 0 for v in values.values()):
        raise ValueError("invalid live counters")
    return values


def counter_delta(baseline, current):
    now = counters(current)
    if not baseline or current["roundId"] != baseline.get("roundId"):
        return now
    before = counters(baseline)
    return {k: value - before[k] if value >= before[k] else value for k, value in now.items()}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["stop-autopush"])
    parser.parse_args()
    with file_lock(GIT_LOCK):
        # The publisher handles TERM after finishing its current index transaction.
        stop_pids(find_autopush_pids, find_autopush_pids(), term_grace=65, escalate=False)
        if find_autopush_pids():
            raise RuntimeError("auto-push is still running")
    print("auto-push stopped")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, subprocess.SubprocessError) as exc:
        raise SystemExit(str(exc))
