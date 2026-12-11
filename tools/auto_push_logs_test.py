"""Offline integration tests for the publishing daemon, including real fetch/rebase/push."""
from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from tools import auto_push_logs as publisher


SCRIPT = Path(publisher.__file__).resolve()


def arena(rid, turn, coins=1, pos=(8, 9), invalid=False):
    return {"kind": "arena", "roundId": rid, "turnNo": turn, "httpStatus": 200,
            "rawResp": {"roundId": rid, "turnNo": turn, "size": [11, 11],
                        "mice": [{"position": pos, "pocket": {"coins": coins}}],
                        "moves": [{"reason": "invalid"}] if invalid else []}}


def trip(number, delivered, evacs):
    return {"kind": "tick_summary", "debug": {"expedition": {
        "number": number, "deliveredCoins": delivered, "evacuated": evacs}}}


class PublisherTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(dir="/tmp", prefix="test-dats-publish-")
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name).resolve()
        self.remote = self.base / "origin.git"
        self.repo = self.base / "operator"
        self.logs = self.repo / "logs"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        self.env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1", GIT_ALLOW_PROTOCOL="file",
                        GIT_AUTHOR_NAME="Tests", GIT_AUTHOR_EMAIL="tests@example.invalid",
                        GIT_COMMITTER_NAME="Tests", GIT_COMMITTER_EMAIL="tests@example.invalid",
                        PYTHONDONTWRITEBYTECODE="1")
        self.git("init", "--bare", "--initial-branch=main", str(self.remote), cwd=self.base)
        self.git("clone", str(self.remote), str(self.repo), cwd=self.base)
        self.logs.mkdir()
        (self.repo / "project.txt").write_text("baseline\n")
        self.git("add", "--", "project.txt")
        self.git("commit", "-m", "baseline")
        self.git("push", "-u", "origin", "main")
        self.initial = self.git("rev-parse", "HEAD")

    def git(self, *args, cwd=None):
        run = subprocess.run(["git", *args], cwd=cwd or self.repo, env=self.env,
                             capture_output=True, text=True, timeout=20)
        self.assertEqual(run.returncode, 0, run.stderr)
        return run.stdout.strip()

    def once(self, *args, rc=0):
        run = subprocess.run([sys.executable, str(SCRIPT), "--repo", str(self.repo), "--once", *args],
                             env=self.env, capture_output=True, text=True, timeout=30)
        self.assertEqual(run.returncode, rc, run.stderr)
        return run.stderr + run.stdout

    def recording(self, rid, minute, *records):
        path = self.logs / f"{rid}_20261211T20{minute:02}00.000000001Z.jsonl"
        path.write_bytes(b"".join(json.dumps(r).encode() + b"\n" for r in records))
        return path

    def published(self):
        return set(self.git("ls-tree", "-r", "--name-only", "main", cwd=self.remote).splitlines())

    def dots(self):
        clone = self.base / "dots"
        self.git("clone", str(self.remote), str(clone), cwd=self.base)
        return clone

    def test_fresh_lobby_empty_and_same_round_restart(self):
        first = self.recording("same_id", 1, arena("same_id", 899), arena("same_id", 30))
        self.recording("same_id", 2, arena("same_id", 31))
        self.recording("lobby", 3, {"kind": "rounds", "turnNo": 999})
        self.recording("empty", 0)
        (self.logs / "live_summary.json").write_text('{"turnNo":999}')
        self.once()
        self.assertEqual(self.initial, self.git("rev-parse", "HEAD"))
        self.assertFalse((self.logs / "INDEX.md").exists())
        old = time.time() - 70
        os.utime(first, (old, old))
        self.once()
        self.assertEqual(self.published(), {"project.txt", "logs/" + first.name,
                                            publisher.INDEX, publisher.SUMMARY})

    def test_empty_new_round_closes_previous_recording(self):
        done = self.recording("old", 1, arena("old", 20))
        self.recording("next", 2)
        self.once()
        self.assertEqual(self.published(), {"project.txt", "logs/" + done.name, publisher.INDEX})

    def test_rotation_metrics_and_idempotent_push(self):
        rid = "old_id"
        events = [{"time": "1", "message": "Mouse a was crushed by a rolling ball"},
                  {"time": "2", "message": "Mouse a died at [1 2]"},
                  {"time": "3", "message": "Mouse b fell into a hatch and died"},
                  {"time": "4", "message": "Mouse c was killed by a hit"}]
        old = self.recording(rid, 3, arena(rid, 50, 8, invalid=True), arena(rid, 50, 8, invalid=True),
                             arena(rid, 51, 6, pos=(8, 5)), trip(1, 4, 1), trip(1, 4, 1),
                             trip(2, 2, 1), {"kind": "move", "httpStatus": 429},
                             {"kind": "logs", "httpStatus": 200, "rawResp": events},
                             {"kind": "logs", "httpStatus": 200, "rawResp": events})
        active = self.recording("new", 4, arena("new", 1))
        # A copy/touch can change mtime; the recorder's UTC timestamp still orders rounds.
        os.utime(old, None)
        inode, active_bytes = active.stat().st_ino, active.read_bytes()
        summary = self.logs / "live_summary.json"
        summary.write_text('{"roundId":"new","coinsDelivered":9001}')
        (self.repo / "untracked.go").write_text("local")
        self.once()
        self.assertEqual(self.published(), {"project.txt", "logs/" + old.name,
                                            publisher.INDEX, publisher.SUMMARY})
        table = self.git("show", "main:logs/INDEX.md", cwd=self.remote)
        self.assertIn(f"| {rid} | [{old.name}]({old.name}) | {old.stat().st_size} | "
                      "2 | 2 | 3.0 | 8 | 6 | 2 | 1/1/1 | 1 / 1 |", table)
        self.assertEqual(self.git("log", "-1", "--format=%s", cwd=self.remote),
                         "logs: round old_id (turns=2, minDist=3.0, delivered=6, losses=1/1/1)")
        before = self.git("rev-parse", "HEAD")
        summary.write_text('{"roundId":"new","turnNo":10}')
        self.once()
        self.assertEqual(before, self.git("rev-parse", "main", cwd=self.remote))
        self.assertEqual(before, self.git("rev-parse", "HEAD"))
        self.assertEqual((inode, active_bytes), (active.stat().st_ino, active.read_bytes()))
        self.assertFalse(self.git("diff", "--cached", "--name-only"))

    def test_terminal_dry_run_and_no_push(self):
        path = self.recording("last", 4, arena("last", 898),
                              {"kind": "arena", "turnNo": 899, "httpStatus": 429},
                              {"kind": "move", "turnNo": 999})
        self.once()
        self.assertFalse((self.logs / "INDEX.md").exists())
        # Put the last successful arena well outside a typical tail read.
        with path.open("ab") as out:
            out.write(json.dumps(arena("last", 899)).encode() + b"\n")
            out.write(json.dumps({"kind": "move", "padding": "x" * 70000}).encode() + b"\n")
        self.assertIn(path.name, self.once("--dry-run"))
        self.assertFalse((self.logs / "INDEX.md").exists())
        self.assertEqual(self.initial, self.git("rev-parse", "HEAD"))
        self.once("--no-push")
        self.assertIn(path.name, (self.logs / "INDEX.md").read_text())
        self.assertEqual(self.initial, self.git("rev-parse", "main", cwd=self.remote))
        self.once()
        self.assertIn("logs/" + path.name, self.published())

    def test_secrets_size_boundary_truncation_and_symlinks(self):
        safe = self.recording("ok", 1, arena("ok", 899))
        for i, marker in enumerate(("sk-", "X-Auth-Token", "dats_token", "OPENAI_API_KEY",
                                    "ghp_", "github_pat_")):
            self.recording(f"bad{i}", 2, {"note": marker + "NEVER_ECHO_VALUE"})
        for n in (1024, 1025):
            (self.logs / f"size_{n}.jsonl").write_bytes(b"x" * n)
        (self.logs / "partial_1.jsonl").write_bytes(b'{"kind":')
        private = self.base / "private"
        private.write_text("NEVER_ECHO_VALUE")
        (self.logs / "link_1.jsonl").symlink_to(private)
        (self.logs / "live_summary.json").write_text('{"note":"ghp_NEVER_ECHO_VALUE"}')
        out = self.once("--idle-seconds", "0", "--max-bytes", "1024")
        self.assertIn("secret marker", out)
        self.assertIn("exclusive limit", out)
        self.assertNotIn("NEVER_ECHO_VALUE", out)
        self.assertEqual(self.published(), {"project.txt", "logs/" + safe.name, publisher.INDEX})
        self.assertEqual(len((self.logs / "INDEX.md").read_text().splitlines()), 3)

    def test_bad_json_summary_is_skipped(self):
        for n, value in enumerate(('[1]', '{"invalid":NaN}', '{"partial":')):
            with self.subTest(value=value):
                (self.logs / "live_summary.json").write_text(value)
                self.recording(f"r{n}", n, arena(f"r{n}", 899))
                self.assertIn("invalid JSON summary", self.once())
                self.assertNotIn(publisher.SUMMARY, self.published())

    def test_existing_index_and_git_operations_are_untouched(self):
        path = self.recording("done", 1, arena("done", 899))
        foo = self.repo / "foo.go"
        foo.write_text("package local\n")
        self.git("add", "--", "foo.go")
        foo.write_text("package still_editing\n")
        index = self.repo / ".git/index"
        before = index.read_bytes()
        self.assertIn("staged changes", self.once())
        self.assertEqual(before, index.read_bytes())
        self.assertEqual(self.git("show", ":foo.go"), "package local")
        self.assertEqual(self.git("diff", "--cached", "--name-only"), "foo.go")
        self.git("restore", "--staged", "--", "foo.go")
        for marker in ("MERGE_HEAD", "REBASE_HEAD", "index.lock", "rebase-merge", "rebase-apply"):
            with self.subTest(marker=marker):
                guard = self.repo / ".git" / marker
                if marker.startswith("rebase-"):
                    guard.mkdir()
                else:
                    guard.write_text("owned by operator")
                self.assertIn("in progress", self.once())
                if guard.is_dir():
                    guard.rmdir()
                else:
                    self.assertEqual(guard.read_text(), "owned by operator")
                    guard.unlink()
        self.git("checkout", "-b", "developer")
        self.assertIn("branch main", self.once())
        self.git("checkout", "--detach")
        self.assertIn("branch main", self.once())
        self.assertFalse((self.logs / "INDEX.md").exists())
        self.assertNotIn("logs/" + path.name, self.published())
        self.assertEqual(self.initial, self.git("rev-parse", "HEAD"))

    def test_index_bootstrap_and_changed_tracked_fragment(self):
        older = self.recording("same", 1, arena("same", 10))
        newer = self.recording("same", 2, arena("same", 899))
        self.git("add", "--", "logs")
        self.git("commit", "-m", "existing recordings")
        self.git("push", "origin", "main")
        self.once("--idle-seconds", "0")
        table = (self.logs / "INDEX.md").read_text()
        self.assertLess(table.index(newer.name), table.index(older.name))
        self.assertEqual(self.git("diff", "--name-only", "HEAD^", "HEAD"), publisher.INDEX)
        with older.open("ab") as out:
            out.write(json.dumps(arena("same", 11)).encode() + b"\n")
        self.once("--idle-seconds", "0")
        self.assertIn("logs/" + older.name, self.git("diff", "--name-only", "HEAD^", "HEAD"))
        self.assertEqual(self.git("rev-parse", "HEAD"), self.git("rev-parse", "main", cwd=self.remote))

    def test_push_failure_is_retried_without_another_recording(self):
        self.recording("retry", 2, arena("retry", 899))
        self.git("config", "receive.hideRefs", "refs/heads/main", cwd=self.remote)
        self.assertIn("git push failed", self.once(rc=1))
        pending = self.git("rev-parse", "HEAD")
        self.assertNotEqual(self.initial, pending)
        self.assertEqual(self.initial, self.git("rev-parse", "main", cwd=self.remote))
        self.git("config", "--unset", "receive.hideRefs", cwd=self.remote)
        self.once()
        self.assertEqual(pending, self.git("rev-parse", "main", cwd=self.remote))
        self.assertEqual(pending, self.git("rev-parse", "origin/main"))

    def test_rebase_preserves_dots_open_recorder_and_unstaged_work(self):
        done = self.recording("done", 2, arena("done", 899))
        active = self.recording("active", 3, arena("active", 1))
        self.git("add", "--", str(active))
        self.git("commit", "-m", "operator snapshot of the active file")
        self.git("push", "origin", "main")
        other = self.dots()
        with active.open("ab") as writer:
            writer.write(json.dumps(arena("active", 2)).encode() + b"\n")
            writer.flush()
            inode, data = active.stat().st_ino, active.read_bytes()
            (self.repo / "project.txt").write_text("developer is typing\n")
            self.once("--no-push")
            (other / "dots.txt").write_text("merged by Dots\n")
            self.git("add", "dots.txt", cwd=other)
            self.git("commit", "-m", "Dots analysis", cwd=other)
            self.git("push", "origin", "main", cwd=other)
            for key in ("GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL"):
                self.env.pop(key)
            self.git("config", "user.name", "Operator")
            self.git("config", "user.email", "operator@example.invalid")
            self.git("config", "user.useConfigOnly", "true")
            self.once()
            self.assertEqual((inode, data), (active.stat().st_ino, active.read_bytes()))
            writer.write(b'{"kind":"rounds"}\n')
        self.assertTrue(active.read_bytes().endswith(b'{"kind":"rounds"}\n'))
        self.assertEqual((self.repo / "dots.txt").read_text(), "merged by Dots\n")
        self.assertEqual((self.repo / "project.txt").read_text(), "developer is typing\n")
        self.assertEqual(self.git("show", "main:project.txt", cwd=self.remote), "baseline")
        self.assertEqual(set(self.git("diff", "--name-only").splitlines()),
                         {"project.txt", "logs/" + active.name})
        self.assertEqual(self.git("rev-parse", "HEAD"), self.git("rev-parse", "main", cwd=self.remote))
        self.assertIn("logs/" + done.name, self.published())

    def test_rebase_conflict_stays_in_disposable_clone(self):
        other = self.dots()
        path = self.recording("conflict", 1, arena("conflict", 899))
        self.once("--no-push")
        pending = self.git("rev-parse", "HEAD")
        (other / "logs").mkdir()
        (other / "logs" / path.name).write_text('{"different":true}\n')
        self.git("add", "--", "logs", cwd=other)
        self.git("commit", "-m", "Dots version", cwd=other)
        self.git("push", "origin", "main", cwd=other)
        self.assertIn("git pull failed", self.once(rc=1))
        self.assertEqual(pending, self.git("rev-parse", "HEAD"))
        self.assertFalse(self.git("status", "--porcelain"))
        self.assertFalse((self.repo / ".git/rebase-merge").exists())
        self.git("revert", "--no-edit", "HEAD", cwd=other)
        self.git("push", "origin", "main", cwd=other)
        self.once()
        self.assertEqual(self.git("show", "main:logs/" + path.name, cwd=self.remote),
                         path.read_text().strip())

    def test_local_developer_commits_are_never_pushed(self):
        (self.repo / "code.go").write_text("package local")
        self.git("add", "code.go")
        self.git("commit", "-m", "private work in progress")
        self.recording("safe", 1, arena("safe", 899))
        self.assertIn("developer commit", self.once(rc=1))
        self.assertEqual(self.initial, self.git("rev-parse", "main", cwd=self.remote))
        self.assertTrue((self.logs / "INDEX.md").is_file())

    def test_operator_can_stage_while_the_daemon_prepares_its_snapshot(self):
        self.recording("done", 1, arena("done", 899))
        (self.repo / "foo.go").write_text("package local\n")
        with patch.dict(os.environ, self.env, clear=True), redirect_stdout(io.StringIO()):
            repo = publisher.Repository(self.repo)
            commit = repo.commit

            def stage_before_commit(*args):
                self.git("add", "--", "foo.go")
                commit(*args)

            with patch.object(repo, "commit", side_effect=stage_before_commit):
                rows = publisher.Catalog().completed(self.logs, 60, publisher.LIMIT)
                with self.assertRaisesRegex(publisher.Busy, "staged changes"):
                    publisher.publish_local(repo, self.initial, rows,
                                            SimpleNamespace(max_bytes=publisher.LIMIT, dry_run=False))
        self.assertEqual(self.git("diff", "--cached", "--name-only"), "foo.go")
        self.assertEqual(self.initial, self.git("rev-parse", "HEAD"))
        self.assertFalse((self.logs / "INDEX.md").exists())

    def test_summary_replacement_between_inspection_and_commit_cannot_leak(self):
        self.recording("done", 1, arena("done", 899))
        summary = self.logs / "live_summary.json"
        safe = b'{"roundId":"done","turnNo":899}'
        summary.write_bytes(safe)
        with patch.dict(os.environ, self.env, clear=True), redirect_stdout(io.StringIO()):
            repo = publisher.Repository(self.repo)
            commit = repo.commit

            def replace_summary(*args):
                tmp = self.logs / "writer.tmp"
                tmp.write_bytes(b'{"key":"github_pat_PRIVATE"}')
                tmp.replace(summary)
                return commit(*args)

            rows = publisher.Catalog().completed(self.logs, 60, publisher.LIMIT)
            with patch.object(repo, "commit", side_effect=replace_summary):
                publisher.publish_local(repo, self.initial, rows,
                                        SimpleNamespace(max_bytes=publisher.LIMIT, dry_run=False))
        self.once()
        self.assertEqual(self.git("show", "main:logs/live_summary.json", cwd=self.remote), safe.decode())
        self.assertEqual(summary.read_bytes(), b'{"key":"github_pat_PRIVATE"}')
        self.assertEqual(self.git("diff", "--name-only"), publisher.SUMMARY)

    def test_ref_lock_does_not_leave_an_uncommitted_index_document(self):
        self.recording("done", 1, arena("done", 899))
        lock = self.repo / ".git/refs/heads/main.lock"
        lock.write_text("operator")
        self.assertIn("git update-ref failed", self.once("--no-push", rc=1))
        self.assertEqual(lock.read_text(), "operator")
        self.assertFalse(self.git("diff", "--cached", "--name-only"))
        self.assertFalse((self.logs / "INDEX.md").exists())
        lock.unlink()
        self.once("--no-push")
        self.assertTrue((self.logs / "INDEX.md").is_file())

    def test_upstream_checkout_collision_keeps_operator_edit(self):
        other = self.dots()
        (other / "project.txt").write_text("upstream\n")
        self.git("commit", "-am", "Dots update", cwd=other)
        self.git("push", "origin", "main", cwd=other)
        (self.repo / "project.txt").write_text("working draft\n")
        self.recording("done", 1, arena("done", 899))
        self.once("--no-push")
        pending = self.git("rev-parse", "HEAD")
        self.assertIn("git read-tree failed", self.once(rc=1))
        self.assertEqual(pending, self.git("rev-parse", "HEAD"))
        self.assertEqual((self.repo / "project.txt").read_text(), "working draft\n")
        self.assertFalse(self.git("diff", "--cached", "--name-only"))
        self.assertNotIn(publisher.INDEX, self.published())

    def test_protected_paths_excluded_even_when_previously_tracked(self):
        (self.repo / ".env.test").write_text("dummy")
        self.git("add", "--", ".env.test")
        self.git("commit", "-m", "existing protected name")
        before = self.git("rev-parse", "HEAD")
        self.recording("done", 1, arena("done", 899))
        self.assertIn("protected path", self.once("--no-push", rc=1))
        self.assertEqual(before, self.git("rev-parse", "HEAD"))
        self.assertFalse(self.git("diff", "--cached", "--name-only"))
        self.assertFalse((self.logs / "INDEX.md").exists())

    def test_cache_reuses_closed_metrics_until_file_changes(self):
        path = self.recording("done", 1, arena("done", 899))
        catalog = publisher.Catalog()
        with patch.object(publisher, "metrics", wraps=publisher.metrics) as parse:
            for _ in range(2):
                self.assertEqual(len(catalog.completed(self.logs, 60, publisher.LIMIT)), 1)
            self.assertEqual(parse.call_count, 1)
            with path.open("ab") as f:
                f.write(b'{"kind":"move","httpStatus":429}\n')
            self.assertEqual(catalog.completed(self.logs, 60, publisher.LIMIT)[0][1].n429, 1)
            self.assertEqual(parse.call_count, 2)

    def test_daemon_observes_rotation_and_stops_on_sigterm(self):
        first = self.recording("first", 1, arena("first", 10))
        proc = subprocess.Popen([sys.executable, str(SCRIPT), "--repo", str(self.repo),
                                 "--interval", "0.1"], env=self.env, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL)
        try:
            self.recording("next", 2, arena("next", 1))
            deadline = time.monotonic() + 15
            while "logs/" + first.name not in self.published():
                self.assertIsNone(proc.poll())
                self.assertLess(time.monotonic(), deadline, "daemon did not publish the rotation")
                time.sleep(0.05)
            proc.send_signal(signal.SIGTERM)
            self.assertEqual(proc.wait(timeout=10), 0)
            self.assertFalse((self.repo / ".git/index.lock").exists())
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()


if __name__ == "__main__":
    unittest.main()
