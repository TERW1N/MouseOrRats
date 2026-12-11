#!/usr/bin/env python3
"""Publish finished DatsEscape recordings from main. Requires Python 3.9+ and Git."""
import argparse
import calendar
from contextlib import contextmanager
from dataclasses import dataclass
import io
import json
import logging
import math
import os
from pathlib import Path
import re
import shutil
import signal
import stat
import subprocess
import tempfile
import threading
import time


LIMIT = 50_000_000
INDEX = "logs/INDEX.md"
SUMMARY = "logs/live_summary.json"
TRAILER = "DatsEscape-Log-Publisher: 1"
SECRET = re.compile(rb"X-Auth-Token|sk-|DATS_TOKEN|OPENAI_API_KEY|ghp_|github_pat_", re.I)
NAME = re.compile(r"[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*\.jsonl\Z")
STAMP = re.compile(r"(\d{8}T\d{6})(?:\.(\d{1,9}))?Z\Z")
GITHUB = re.compile(r"(?:https://github\.com/|ssh://git@github\.com/|git@github\.com:)"
                    r"TERW1N/MouseOrRats(?:\.git)?/?", re.ASCII | re.I)
HEADER = "| Round ID | File | Size | Turns | Trips | MinDist | MaxCoins | Delivered | Evacs | Ball/Hatch/Enemy Losses | n429 / Invalid |"
LOG = logging.getLogger("auto_push_logs")


class Problem(Exception):
    """A diagnostic safe to print without exposing file contents or Git credentials."""


class Busy(Problem):
    """Another writer or a concurrent filesystem change. Retry on the next tick."""


def git(cwd, *args, env=None, data=None, check=True):
    settings = os.environ.copy()
    for key in ("GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
                "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE"):
        settings.pop(key, None)
    settings.update(GIT_TERMINAL_PROMPT="0", GIT_LITERAL_PATHSPECS="1")
    settings.update(env or {})
    op = args[0]
    try:
        result = subprocess.run(
            ["git", "--no-optional-locks", *args],
            cwd=cwd, env=settings, input=data if data is not None else b"",
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60,
        )
    except subprocess.TimeoutExpired:
        raise Problem(f"git {op} timed out") from None
    if check and result.returncode:
        # Git diagnostics can echo remote credentials, log contents or unsafe paths.
        raise Problem(f"git {op} failed (exit {result.returncode})")
    return result


def output(cwd, *args, **kwargs):
    return git(cwd, *args, **kwargs).stdout


def paths(raw):
    return {os.fsdecode(item) for item in raw.split(b"\0") if item}


def forbidden(name):
    return any(p in (".env", "known_exit.json", "bin") or p.startswith(".env.")
               for p in name.casefold().split("/"))


def match_file(name):
    return (NAME.fullmatch(name) and not name.startswith("lobby_")
            and not SECRET.search(os.fsencode(name)))


def allowed(name):
    return name in (INDEX, SUMMARY) or (
        name.startswith("logs/") and match_file(name[5:]) and not forbidden(name))


def check_bytes(data, limit):
    if len(data) >= limit:
        raise Problem(f"size reaches the exclusive limit of {limit} bytes")
    if SECRET.search(data):
        raise Problem("secret marker detected")


def strict_json(data):
    def bad_constant(_):
        raise ValueError("invalid JSON constant")
    return json.loads(data.decode("utf-8"), parse_constant=bad_constant)


def signature(s):
    return s.st_dev, s.st_ino, s.st_size, s.st_mtime_ns, s.st_ctime_ns


@contextmanager
def regular_file(path):
    # Never follow links to credentials or block if a candidate is swapped for a FIFO.
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        if not stat.S_ISREG(os.fstat(f.fileno()).st_mode):
            raise Problem("expected a regular file")
        yield f


def read_safe(path, limit, expected=None):
    with regular_file(path) as f:
        before = signature(os.fstat(f.fileno()))
        if expected is not None and expected != before:
            raise Busy("file changed during inspection")
        if before[2] >= limit:
            raise Problem(f"size reaches the exclusive limit of {limit} bytes")
        data = f.read(before[2] + 1)
        if len(data) != before[2] or signature(path.lstat()) != before:
            raise Busy("file changed during inspection")
    check_bytes(data, limit)
    return data


def arena_turn(row):
    if (row.get("kind") != "arena" or not 200 <= row.get("httpStatus", 200) < 300
            or row.get("parseErr") or (row.get("debug") or {}).get("error")):
        return None
    turn = (row.get("rawResp") or {}).get("turnNo", row.get("turnNo"))
    return turn if type(turn) is int and turn >= 0 else None


def terminal_arena(path, size):
    """Typically the last arena and its move/summary fit in the last 16 KiB."""
    with regular_file(path) as f:
        window = 16384
        while size:
            start = max(0, size - window)
            f.seek(start)
            if start:
                f.readline(size - start)  # Drop the incomplete first line.
            lines = f.read(size - f.tell()).splitlines()
            for line in reversed(lines):
                if b'"arena"' not in line:
                    continue
                turn = arena_turn(strict_json(line))
                if turn is not None:
                    return turn >= 899
            if not start:
                break
            window *= 2
    return False


def loss_cause(message):
    msg = message.lower()
    fatal = any(word in msg for word in ("died", "killed", "eliminated", "crushed",
                                          "(hp 0/", "(hp 0)"))
    if fatal and "rolling ball" in msg:
        return 0
    if fatal and "hatch" in msg:
        return 1
    if "killed by a hit" in msg or "killed by an enemy" in msg:
        return 2
    return None


@dataclass
class Metrics:
    turns: int
    trips: int
    distance: str
    coins: int
    delivered: int
    evacs: int
    losses: str
    n429: int
    invalid: int


def metrics(data):
    turns, events, trips = set(), set(), {}
    nearest, losses = math.inf, [0, 0, 0]
    coins = n429 = invalid = 0
    for line in io.BytesIO(data):
        row = strict_json(line)
        status = row.get("httpStatus", 200)
        n429 += status == 429
        body = row.get("rawResp")
        turn = arena_turn(row)
        if turn is not None and turn not in turns:
            turns.add(turn)
            arena = body or row
            mice = arena.get("mice") or []
            coins = max(coins, sum((m.get("pocket") or {}).get("coins", 0) for m in mice))
            invalid += sum(m.get("reason") == "invalid" for m in arena.get("moves") or [])
            size = arena.get("size")
            if size and len(size) == 2 and min(size) > 0:
                for m in mice:
                    x, y = m["position"]
                    nearest = min(nearest, math.hypot(x - size[0] // 2, y - size[1] // 2))
        elif row.get("kind") == "tick_summary":
            trip = (row.get("debug") or {}).get("expedition") or {}
            number = trip.get("number", 0)
            if number > 0:
                d, e = trips.get(number, (0, 0))
                trips[number] = max(d, trip.get("deliveredCoins", 0)), max(e, trip.get("evacuated", 0))
        elif (row.get("kind") == "logs" and 200 <= status < 300 and isinstance(body, list)
              and not row.get("parseErr") and not (row.get("debug") or {}).get("error")):
            for event in body:
                key = event.get("time"), event["message"]
                if key in events:
                    continue
                events.add(key)
                cause = loss_cause(key[1])
                if cause is not None:
                    losses[cause] += 1
    return Metrics(len(turns), max(trips, default=0), f"{nearest:.1f}" if math.isfinite(nearest) else "—",
                   coins, sum(d for d, _ in trips.values()), sum(e for _, e in trips.values()),
                   "/".join(map(str, losses)), n429, invalid)


@dataclass
class Recording:
    path: Path
    rid: str
    opened: int
    stamp: tuple

    @property
    def rel(self):
        return "logs/" + self.path.name


def recordings(folder):
    if folder.is_symlink() or not folder.is_dir():
        raise Problem("logs/ must be a local directory")
    result = []
    for p in folder.glob("*.jsonl"):
        if p.name.startswith("lobby_"):
            continue
        if not match_file(p.name):
            LOG.warning("Rejected a JSONL with an unsafe filename")
            continue
        s = p.lstat()
        if not stat.S_ISREG(s.st_mode):
            LOG.warning("Rejected %s (not a regular file)", p.name)
            continue
        rid, sep, suffix = p.stem.rpartition("_")
        opened = s.st_mtime_ns
        match = STAMP.fullmatch(suffix)
        if match:
            try:
                seconds = calendar.timegm(time.strptime(match[1], "%Y%m%dT%H%M%S"))
            except (ValueError, OverflowError):
                LOG.warning("Rejected %s (invalid UTC timestamp)", p.name)
                continue
            opened = seconds * 10**9 + int((match[2] or "0").ljust(9, "0"))
        result.append(Recording(p, rid if sep else p.stem, opened, signature(s)))
    return sorted(result, key=lambda r: (r.opened, r.path.name), reverse=True)


class Catalog:
    def __init__(self):
        self.cache = {}

    def completed(self, folder, idle, limit):
        files = recordings(folder)
        self.cache = {r.path: self.cache[r.path] for r in files if r.path in self.cache}
        latest = {}
        for r in files:
            latest.setdefault(r.rid, r.opened)
        # Only the two newest distinct round IDs can establish a rotation.
        newest = list(latest.items())[:2]
        now = time.time_ns()
        rows = []
        for r in files:
            if not r.stamp[2]:
                continue
            cached = self.cache.get(r.path)
            if cached and cached[0] == r.stamp:
                if cached[1] is not None:
                    rows.append((r, cached[1]))
                continue
            try:
                if r.stamp[2] >= limit:
                    raise Problem(f"size reaches the exclusive limit of {limit} bytes")
                rotated = any(rid != r.rid and opened > r.opened for rid, opened in newest)
                if not rotated and now - r.stamp[3] < idle * 10**9:
                    if not terminal_arena(r.path, r.stamp[2]):
                        continue
                result = metrics(read_safe(r.path, limit, r.stamp))
            except (Busy, FileNotFoundError):
                continue
            except OSError as exc:
                LOG.warning("Cannot read %s (%s); will retry", r.path.name, exc.strerror)
                continue
            except (Problem, ValueError, TypeError, KeyError, AttributeError, IndexError,
                    RecursionError, OverflowError) as exc:
                why = str(exc) if isinstance(exc, Problem) else "invalid or unreadable JSONL"
                LOG.warning("Rejected %s (%s)", r.path.name, why)
                result = None
            self.cache[r.path] = r.stamp, result
            if result is not None:
                rows.append((r, result))
        return rows


def markdown(rows):
    lines = [HEADER, "|" + "---|" * 11]
    for r, m in rows:
        name = r.path.name
        lines.append(f"| {r.rid} | [{name}]({name}) | {r.stamp[2]} | {m.turns} | {m.trips} | "
                     f"{m.distance} | {m.coins} | {m.delivered} | {m.evacs} | {m.losses} | "
                     f"{m.n429} / {m.invalid} |")
    return ("\n".join(lines) + "\n").encode()


def subject(r, m):
    return (f"logs: round {r.rid} (turns={m.turns}, minDist={m.distance}, "
            f"delivered={m.delivered}, losses={m.losses})")


def check_summary(data):
    try:
        if not isinstance(strict_json(data), dict):
            raise ValueError()
    except (ValueError, RecursionError):
        raise Problem("invalid JSON summary") from None


class Repository:
    def __init__(self, repo):
        self.root = repo.resolve()
        if Path(os.fsdecode(output(repo, "rev-parse", "--show-toplevel").rstrip(b"\n"))) != self.root:
            raise Problem("--repo must be the worktree root")
        self.gitdir = Path(os.fsdecode(output(repo, "rev-parse", "--absolute-git-dir").rstrip(b"\n")))
        self.index = self.gitdir / "index"
        self.lock = self.gitdir / "index.lock"

    def ready(self, locked=False):
        if output(self.root, "branch", "--show-current").strip() != b"main":
            raise Busy("waiting for branch main")
        markers = ["MERGE_HEAD", "REBASE_HEAD", "rebase-apply", "rebase-merge",
                   "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer"]
        if not locked:
            markers.append("index.lock")
        if any((self.gitdir / name).exists() for name in markers):
            raise Busy("Git operation in progress")
        if output(self.root, "diff", "--cached", "--ita-visible-in-index", "--name-only", "-z"):
            raise Busy("user has staged changes")
        if any(map(forbidden, paths(output(self.root, "ls-files", "-z")))):
            raise Problem("protected path in the Git index")
        return output(self.root, "rev-parse", "HEAD").decode().strip()

    @contextmanager
    def transaction(self, base):
        # Use Git's own lock convention. Git commands below write a private copy
        # of the index. A failed check leaves the operator's index byte-for-byte intact.
        try:
            fd = os.open(self.lock, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o666)
        except FileExistsError:
            raise Busy("Git index is locked") from None
        installed = False
        try:
            os.close(fd)
            if self.ready(locked=True) != base:
                raise Busy("main advanced while preparing the publication")
            shutil.copyfile(self.index, self.lock)
            yield {"GIT_INDEX_FILE": str(self.lock), "GIT_DIR": str(self.gitdir)}
            os.replace(self.lock, self.index)
            installed = True
        finally:
            if not installed:
                self.lock.unlink(missing_ok=True)

    def advance(self, base, new):
        output(self.root, "update-ref", "-m", "publish match recordings",
               "refs/heads/main", new, base)

    def commit(self, base, directory, names, message, validate):
        with self.transaction(base) as env:
            validate()
            stage = dict(env, GIT_WORK_TREE=str(directory))
            output(directory, "add", "--", *names, env=stage)
            staged = paths(output(directory, "diff", "--cached", "--no-renames", "--name-only",
                                  "-z", base, env=stage))
            tracked = paths(output(directory, "ls-files", "-z", env=stage))
            if staged - set(names) or any(map(forbidden, tracked)):
                raise Problem("unexpected or protected path in the index")
            if not staged:
                return False
            for name in staged:
                # Detect clean filters (including LFS) changing the inspected bytes.
                blob = output(directory, "rev-parse", ":" + name, env=stage)
                if blob != output(directory, "hash-object", "--no-filters", "--", name, env=stage):
                    raise Problem("a Git filter changed the inspected content")
            tree = output(directory, "write-tree", env=stage).decode().strip()
            new = output(self.root, "commit-tree", tree, "-p", base, data=message.encode()).decode().strip()
            validate()
            live_index = self.root / INDEX
            # Refresh stat data against the recorder's inodes, not the temporary
            # copies. This keeps later git status calls from rehashing old logs.
            output(self.root, "update-index", "-q", "--refresh", env=env)
            with tempfile.NamedTemporaryFile(dir=live_index.parent, prefix=".INDEX-", suffix=".tmp",
                                             delete=False) as out:
                tmp = Path(out.name)
            try:
                shutil.copyfile(directory / INDEX, tmp)
                self.advance(base, new)
                try:
                    os.replace(tmp, live_index)
                except OSError:
                    self.advance(new, base)
                    raise
            finally:
                tmp.unlink(missing_ok=True)
        return True


def publish_local(repo, base, rows, opts):
    if not rows:
        return False
    dirty = {os.fsdecode(entry[3:]) for entry in output(
        repo.root, "status", "--porcelain=v1", "-z", "--untracked-files=all",
        "--no-renames", "--", "logs/").split(b"\0") if entry}
    tracked = paths(output(repo.root, "ls-files", "-z", "--", "logs/"))
    rows = [(r, m) for r, m in rows if r.rel in dirty or r.rel in tracked]
    if not rows:
        return False
    changed = [(r, m) for r, m in rows if r.rel in dirty]
    table = markdown(rows)
    dest = repo.root / INDEX
    previous = read_safe(dest, opts.max_bytes) if os.path.lexists(dest) else None
    if not changed and previous == table and INDEX not in dirty:
        return False
    if INDEX in dirty and previous not in (None, table):
        raise Busy("logs/INDEX.md has a local edit")
    check_bytes(table, opts.max_bytes)
    summary = None
    if SUMMARY in dirty:
        try:
            summary = read_safe(repo.root / SUMMARY, opts.max_bytes)
            check_summary(summary)
        except (Problem, OSError) as exc:
            LOG.warning("Rejected %s (%s)", SUMMARY, exc if isinstance(exc, Problem) else "unreadable")
            summary = None
    names = [r.rel for r, _ in changed] + [INDEX]
    if summary is not None:
        names.append(SUMMARY)
    lead = (changed or rows)[0]
    message = subject(*lead) + "\n\n" + "\n".join(
        f"{r.path.name}  {subject(r, m)}" for r, m in changed) + "\n\n" + TRAILER + "\n"
    print(("dry-run: " if opts.dry_run else "") + subject(*lead), *names, sep="\n  ", flush=True)
    if opts.dry_run:
        return True

    def validate():
        if (repo.root / "logs").is_symlink():
            raise Busy("logs directory changed")
        for r, _ in rows:
            if signature(r.path.lstat()) != r.stamp:
                raise Busy("recording changed during publication")
        current = read_safe(dest, opts.max_bytes) if os.path.lexists(dest) else None
        if current != previous:
            raise Busy("logs/INDEX.md changed during publication")

    with tempfile.TemporaryDirectory(prefix="dats-log-stage-") as temp:
        directory = Path(temp)
        (directory / "logs").mkdir()
        for r, _ in changed:
            (directory / r.rel).write_bytes(read_safe(r.path, opts.max_bytes, r.stamp))
        (directory / INDEX).write_bytes(table)
        if summary is not None:
            (directory / SUMMARY).write_bytes(summary)
        return repo.commit(base, directory, names, message, validate)


def origin_url(repo, push=False):
    args = ["remote", "get-url"] + (["--push"] if push else []) + ["--all", "origin"]
    urls = os.fsdecode(output(repo, *args)).splitlines()
    if len(urls) == 1:
        url = urls[0]
        if GITHUB.fullmatch(url):
            return url
        # Local bare repositories are also valid destinations for offline tests.
        local = Path(url.removeprefix("file://"))
        if not local.is_absolute():
            local = repo / local
        if local.is_dir() and output(local, "rev-parse", "--is-bare-repository").strip() == b"true":
            return str(local.resolve())
    raise Problem("origin must identify the team repository or a local bare test repository")


def verify_outgoing(work, limit):
    """Rebase can change blobs. Validate the actual outgoing history before pushing."""
    if any(map(forbidden, paths(output(work, "ls-tree", "-rz", "--name-only", "main")))):
        raise Problem("protected path in main")
    checked = set()
    for line in output(work, "rev-list", "--parents", "origin/main..main").splitlines():
        rev, *parents = line.decode().split()
        message = output(work, "log", "-1", "--format=%B", rev).rstrip()
        if (len(parents) != 1 or not message.startswith(b"logs: round ") or SECRET.search(message)
                or not message.endswith(b"\n\n" + TRAILER.encode())):
            raise Problem("outgoing main includes a developer commit; waiting for its owner to push")
        changed = paths(output(work, "diff-tree", "-r", "-z", "--no-renames", "--name-only", "--no-commit-id",
                               parents[0], rev))
        if not changed or not all(map(allowed, changed)):
            raise Problem("unexpected outgoing paths")
        tree = output(work, "ls-tree", "-lz", rev, "--", *sorted(changed))
        found = set()
        for entry in tree.split(b"\0")[:-1]:
            info, name = entry.split(b"\t", 1)
            mode, kind, oid, size = info.split()
            name = os.fsdecode(name)
            if mode != b"100644" or kind != b"blob" or int(size) >= limit:
                raise Problem(f"rejected outgoing mode or size for {name}")
            found.add(name)
            key = oid, name == SUMMARY
            if key not in checked:
                data = output(work, "cat-file", "blob", oid.decode())
                check_bytes(data, limit)
                if name == SUMMARY:
                    check_summary(data)
                checked.add(key)
        if found != changed:
            raise Problem("outgoing log deletion requires operator review")


def sync(repo, opts):
    base = repo.ready()
    ref = "refs/remotes/origin/main"
    old = git(repo.root, "rev-parse", "--verify", "--quiet", ref, check=False).stdout.strip().decode()
    pending = output(repo.root, "log", "-1", "--format=%H", "--grep=^" + TRAILER + "$",
                     old + ".." + base if old else base)
    if not pending:
        return
    fetch_url, push_url = origin_url(repo.root), origin_url(repo.root, push=True)
    if fetch_url != push_url and (fetch_url.startswith("/") or push_url.startswith("/")):
        raise Problem("local fetch and push destinations must match")
    if opts.dry_run:
        LOG.info("dry-run: pending log commit; would pull --rebase and push origin main")
        return

    # Autostashing a tracked, open JSONL in the real worktree can unlink the
    # recorder's inode. Only the disposable clone ever runs pull --autostash.
    with tempfile.TemporaryDirectory(prefix="dats-log-sync-") as temp:
        work = Path(temp) / "publication"
        output(repo.root, "clone", "--quiet", "--shared", "--single-branch", "--no-tags",
               "-b", "main", "-o", "source", "--", str(repo.root), str(work))
        if output(work, "rev-parse", "HEAD").decode().strip() != base:
            raise Busy("main advanced during clone")
        # A rebase needs a committer even when identity is configured only in
        # the operator's repository (or by a conditional Git include).
        for key in ("user.name", "user.email"):
            identity = git(repo.root, "config", "--get", key, check=False)
            if identity.returncode == 0:
                output(work, "config", key, os.fsdecode(identity.stdout.rstrip(b"\n")))
        output(work, "remote", "add", "origin", fetch_url)
        if push_url != fetch_url:
            output(work, "remote", "set-url", "--push", "origin", push_url)
        if origin_url(work) != fetch_url or origin_url(work, push=True) != push_url:
            raise Problem("the temporary clone resolves origin to a different destination")
        try:
            output(work, "pull", "--rebase", "--autostash", "origin", "main")
        except Problem:
            if any((work / ".git" / s).exists() for s in ("rebase-merge", "rebase-apply")):
                output(work, "rebase", "--abort")
                LOG.warning("Rebase aborted in the temporary clone; local commit is pending")
            raise
        verify_outgoing(work, opts.max_bytes)
        new = output(work, "rev-parse", "main").decode().strip()
        if new != base:
            output(repo.root, "fetch", "--no-tags", "--no-write-fetch-head", str(work), new)
            with repo.transaction(base) as env:
                updates = paths(output(repo.root, "diff", "--no-renames", "--name-only", "-z", base, new))
                for name in updates:
                    if (name == SUMMARY or name.startswith("logs/") and name.endswith(".jsonl")):
                        if os.path.lexists(repo.root / name):
                            raise Busy("upstream changes an existing recorder file; waiting for reconciliation")
                # Two-tree checkout has the same local-edit collision checks as
                # fast-forward merge. Other dirty and untracked files stay in place.
                output(repo.root, "read-tree", "-m", "-u", base, new, env=env)
                try:
                    repo.advance(base, new)
                except Problem:
                    output(repo.root, "read-tree", "-m", "-u", new, base, env=env)
                    raise
        if repo.ready() != new:
            raise Busy("main changed before push")
        # 'main' here is pinned to the verified commit even if the operator
        # commits in the real worktree while Git is waiting on the network.
        output(work, "push", "--no-follow-tags", "origin", "main")
        output(repo.root, "update-ref", ref, new, old or "0" * len(new))
        LOG.info("Published main at %s", new[:12])


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--interval", type=float, default=20, help="seconds between checks (default 20)")
    parser.add_argument("--idle-seconds", type=float, default=60, help="quiet period (default 60 seconds)")
    parser.add_argument("--once", action="store_true", help="run one check and exit")
    parser.add_argument("--dry-run", action="store_true", help="print the local plan without writing or syncing")
    parser.add_argument("--no-push", action="store_true", help="commit locally without contacting origin")
    parser.add_argument("--max-bytes", type=int, default=LIMIT, help="exclusive per-file size limit")
    opts = parser.parse_args(argv)
    if not 0 < opts.interval <= threading.TIMEOUT_MAX:
        parser.error("--interval is outside the supported timer range")
    if not math.isfinite(opts.idle_seconds) or opts.idle_seconds < 0:
        parser.error("--idle-seconds must be finite and nonnegative")
    if not 0 < opts.max_bytes <= LIMIT:
        parser.error(f"--max-bytes must be between 1 and {LIMIT}")
    logging.basicConfig(format="%(levelname)s %(message)s", level=logging.INFO)
    stop = threading.Event()
    for sig in (signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, lambda *_: stop.set())
    catalog = Catalog()
    while not stop.is_set():
        rc = 0
        try:
            repo = Repository(opts.repo)
            base = repo.ready()
            rows = catalog.completed(repo.root / "logs", opts.idle_seconds, opts.max_bytes)
            planned = publish_local(repo, base, rows, opts)
            if opts.dry_run:
                if not planned:
                    print("dry-run: no completed changes to commit", flush=True)
                elif not opts.no_push:
                    origin_url(repo.root)
                    origin_url(repo.root, push=True)
                    print("dry-run: would pull --rebase and push origin main after the commit", flush=True)
            if not opts.no_push:
                sync(repo, opts)
        except Busy as exc:
            LOG.info("Skipped: %s", exc)
        except (Problem, OSError) as exc:
            LOG.error("%s; retry on next check", exc if isinstance(exc, Problem) else exc.strerror)
            rc = 1
        if opts.once:
            return rc
        stop.wait(opts.interval)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
