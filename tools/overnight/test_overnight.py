"""Run with /usr/bin/python3 -m unittest discover -s tools/overnight -v."""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest
from unittest import mock

import common as c
import deploy_bot
import eval_gate as gate
import ledger
import status_snapshot as status
import watchdog

HERE = Path(__file__).resolve().parent
REAL_ROOT = c.REPO_ROOT


class Sandbox(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name).resolve()
        self.stack = contextlib.ExitStack()
        self.addCleanup(self.stack.close)

    def patch(self, obj, key, **kwargs):
        return self.stack.enter_context(mock.patch.object(obj, key, **kwargs))

    def install_paths(self):
        values = dict(REPO_ROOT=self.root, CONFIG=self.root / "configs/bot.json",
                      LOGS=self.root / "logs", META=self.root / "logs/bot_deploy_meta.json",
                      GATE_RECEIPT=self.root / "logs/overnight_gate.json")
        for key, file in (("BOT_BIN", "bot"), ("BOT_NEW", "bot.new"), ("BOT_PREV", "bot.prev"),
                          ("SIM_BIN", "sim"), ("SIM_NEW", "sim.new"), ("SIM_PREV", "sim.prev")):
            values[key] = self.root / "bin" / file
        for name in ("DEPLOY_LOCK", "GATE_LOCK", "WATCHDOG_LOCK", "GIT_LOCK"):
            values[name] = str(self.root / (name + ".lock"))
        for key, value in values.items():
            self.patch(c, key, new=value)
        for folder in (c.LOGS, c.CONFIG.parent, c.BOT_BIN.parent):
            folder.mkdir()

    def cli_json(self, func, *args, **kwargs):
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf), contextlib.redirect_stderr(io.StringIO()):
            code = func(*args, **kwargs)
        return code, json.loads(buf.getvalue())


class CommonTest(Sandbox):
    def test_exact_processes_and_relative_cwd(self):
        listing = "\n".join([
            "1 /bin/sh -c " + str(c.BOT_BIN), "2 " + str(c.BOT_BIN) + " -config abc",
            "3 " + str(c.BOT_NEW), "4 /other/bin/bot", "5 ./bin/bot", "6 ./bin/bot",
            "7 /usr/bin/python3 -u " + str(c.VIEWER_SCRIPT) + " 8765",
            "8 /usr/bin/python3 -c " + str(c.AUTOPUSH_SCRIPT), "9 git log " + str(c.WATCHDOG_SCRIPT),
            "10 /usr/bin/python3 " + str(c.WATCHDOG_SCRIPT) + " --once",
            "11 /usr/bin/python3 " + str(c.VIEWER_SCRIPT) + " 8770",
            "12 /usr/bin/python3 tools/auto_push_logs.py --interval 20",
            "13 /usr/bin/python3 /other/tools/auto_push_logs.py",
            "14 /usr/bin/python3 " + str(c.VIEWER_SCRIPT)])
        def ps(args, _):
            if args[0] == "/bin/ps":
                self.assertIn("pid=,command=", args)
                return listing
            return "p5\nn" + (str(REAL_ROOT) if args[3] in ("5", "12") else "/foreign")
        self.patch(c, "_ps_command", side_effect=ps)
        self.assertEqual(c.process_table(), {"bot_pids": [2, 5], "viewer_pids": [7, 14],
                         "autopush_pids": [12], "watchdog_pids": [10]})

    def test_inventory_failure_never_implies_empty(self):
        self.patch(c, "_ps_command", side_effect=PermissionError("ps unavailable"))
        with self.assertRaises(PermissionError):
            c.find_bot_pids()

    def test_oldest_survives_pid_wrap(self):
        self.patch(c, "_ps_command", return_value="8 00:02\n55555 1-02:30:01\n100 01:02")
        self.assertEqual(c.oldest_pid([8, 55555, 100]), 55555)

    def test_stuck_pid_escalates_after_five_seconds_and_spares_bystander(self):
        inventory = [91, 92]
        clock = [0.0]
        sent = []
        def deliver(pid, sig):
            sent.append((pid, sig, clock[0]))
            if sig == c.signal.SIGKILL:
                inventory.remove(pid)
        self.patch(time, "monotonic", side_effect=lambda: clock[0])
        self.patch(time, "sleep", side_effect=lambda t: clock.__setitem__(0, clock[0] + t))
        self.patch(os, "kill", side_effect=deliver)
        c.stop_pids(lambda: list(inventory), [91, 111])
        self.assertEqual([(pid, sig) for pid, sig, _ in sent],
                         [(91, c.signal.SIGTERM), (91, c.signal.SIGKILL)])
        self.assertGreaterEqual(sent[1][2], 5)
        self.assertEqual(inventory, [92])

    def test_lock_is_exclusive_and_reusable(self):
        path = self.root / "lock"
        with c.file_lock(path):
            with self.assertRaises(TimeoutError), c.file_lock(path, timeout=0):
                self.fail()
        with c.file_lock(path, timeout=0):
            self.assertTrue(path.is_file())

    def test_bot_command_uses_absolute_paths_and_unique_pid(self):
        self.install_paths()
        self.patch(c, "find_bot_pids", side_effect=[[], [90]])
        start = self.patch(c, "detached", return_value=90)
        self.assertEqual(c.start_bot(), 90)
        start.assert_called_once_with([str(c.BOT_BIN), "-config", str(c.CONFIG),
                                      "-record-dir", str(c.LOGS)], c.LOGS / "bot_stdout.log")

    def test_timeout_reaps_benign_child(self):
        start = time.monotonic()
        with self.assertRaises(subprocess.TimeoutExpired):
            c.run_bounded([c.PYTHON, "-c", "import time; time.sleep(10)"], .08, cwd=self.root)
        self.assertLess(time.monotonic() - start, 2)


class LedgerTest(Sandbox):
    def run_cmd(self, *args, now=1000, expected=0):
        code, result = self.cli_json(ledger.main, list(args), self.root, now)
        self.assertEqual(code, expected, result)
        return result

    def test_two_attempts_then_park_and_advance(self):
        self.assertEqual(self.run_cmd("init")["tasks"], list(ledger.TASKS))
        self.assertEqual(self.run_cmd("next")["id"], "M1")
        for a in (1, 2):
            result = self.run_cmd("start", "M1", "--hypothesis", "route " + str(a), now=1000+a)
            self.assertEqual(result["attempts"], a)
        self.assertNotIn("action", self.run_cmd("check", "M1", now=1010))
        denied = self.run_cmd("start", "M1", "--hypothesis", "third", expected=2)
        self.assertEqual(denied["action"], ledger.PARK)
        self.assertEqual(self.run_cmd("check", "M1", expected=2)["action"], ledger.PARK)
        self.run_cmd("park", "M1", "--reason", "regression on 46")
        self.run_cmd("init")
        self.assertEqual(self.run_cmd("next")["id"], "M2")
        self.run_cmd("start", "M2", "--hypothesis", "safety")
        self.run_cmd("done", "M2", "--summary", "accepted", "--metrics", '{"score": 301}')
        report = self.root / "docs/MORNING_REPORT.md"
        report.unlink()
        self.run_cmd("report")
        text = report.read_text()
        for word in ("regression on 46", "parked", "accepted", "301", "route 2"):
            self.assertIn(word, text)
        self.run_cmd("init")
        self.assertEqual(self.run_cmd("next")["id"], "M3")

    def test_time_is_per_task_and_survives_restart(self):
        self.run_cmd("init")
        self.run_cmd("start", "M1", "--hypothesis", "a")
        self.run_cmd("start", "M1", "--hypothesis", "b", now=2490)
        self.run_cmd("init", now=2495)
        self.run_cmd("check", "M1", now=2499)
        self.assertEqual(self.run_cmd("check", "M1", now=2500, expected=2)["action"], ledger.PARK)
        self.run_cmd("done", "M1", "--summary", "late", "--metrics", "{}", now=2501, expected=2)
        self.assertEqual(self.run_cmd("next", now=2505)["action"], ledger.PARK)

    def test_terminal_queue_and_read_only_next(self):
        self.run_cmd("next")
        self.assertFalse(ledger.state_path(self.root).exists())
        for key in ledger.TASKS:
            self.run_cmd("park", key, "--reason", "no evidence")
        self.assertEqual(self.run_cmd("next"), {"done": True})
        self.run_cmd("start", "M1", "--hypothesis", "reopen", expected=1)

    def test_bad_metrics_do_not_close_stage(self):
        self.run_cmd("start", "M1", "--hypothesis", "x")
        for raw in ("[]", "NaN", '{"n":NaN}', "{"):
            self.run_cmd("done", "M1", "--summary", "x", "--metrics", raw, expected=1)
        self.assertEqual(self.run_cmd("next")["status"], "running")


def sim_output(seed=42, hard=True, points=100, spawn=0, invalid=0, finals=False):
    # Verbatim column order, loss vector and optional hard suffix from cmd/sim's tabwriter.
    title = ("Rank  Team  Score  TP  Net/100  Delivery  AvgTrip  Kills  Loss(H/B/E/S/R)  "
             "Invalid  Evacs  WallStops  DeliveredCoins")
    if hard:
        title += "  FirstExitTurn  MinDist  Explored  EnemyLosses(0-1/2+)"
    if finals:
        title += "  " + "  ".join(gate.FINALS_COLUMNS)
    def row(name, score, deaths, moves):
        fields = "2  {}  {}  64  null  0.250  41.000  2  1/2/3/{}/5  {}  2  15  7".format(
            name, score, deaths, moves)
        return fields + ("  -  5.10  545  2/1" if hard else "") + ("  1/2/3  4/5/6" if finals else "")
    parts = ["FirstExitTurn and Explored are measured only for our-*;"] if hard else []
    for n in range(seed, seed + 4):
        parts += ["Seed {}, diameter 823, 900 turns".format(n), title, row("our-1", 9999, 9, 9),
                  row("our-0", points, spawn, invalid),
                  "Turn timing (900 turns): p95 1.241 ms, max 3.101 ms"]
    return "\n".join(parts + ["Tournament", title, row("our-0", 99999, 20, 40),
                              "Turn timing (3600 turns): p95 1.241 ms, max 3.101 ms", ""])


def comparison(bases=(1000, 1000, 1000), tested=(1010, 1010, 1000)):
    groups = []
    for i, (profile, seed) in enumerate((("live-hard", 42), ("live-hard", 46), ("live", 42))):
        def side(score):
            return {"total": {"score": score, "spawn": 0, "invalid": 0}}
        groups.append(dict(profile=profile, seed=seed, base=side(bases[i]), new=side(tested[i])))
    return groups


class GateTest(Sandbox):
    def test_captured_stdout_from_offline_go_simulator(self):
        # Actual stdout excerpts from two short, isolated Go runs, with other teams omitted.
        hard = """Seed 42, diameter 823, 3 turns
Rank  Team            Score  TP  Net/100  Delivery  AvgTrip  Kills  Loss(H/B/E/S/R)  Invalid  Evacs  WallStops  DeliveredCoins  FirstExitTurn  MinDist  Explored  EnemyLosses(0-1/2+)
3     our-0           0      0   0.000    null      null     0      0/0/0/0/0        0        0      0          0               -              397.71   403       0/0"""
        live = """Seed 43, diameter 823, 3 turns
Rank  Team            Score  TP  Net/100  Delivery  AvgTrip  Kills  Loss(H/B/E/S/R)  Invalid  Evacs  WallStops  DeliveredCoins
2     our-0           0      0   0.000    null      null     0      0/0/0/0/0        0        0      1          0"""
        for seed, stdout in ((42, hard), (43, live)):
            parsed = gate.parse_sim(stdout)
            self.assertEqual(set(parsed["seeds"]), {seed})
            self.assertEqual(set(parsed["total"].values()), {0})

    def test_parser_real_layout_both_profiles_and_dry_cli(self):
        for hard in (True, False):
            source = self.root / "stdout"
            source.write_text(sim_output(hard=hard, spawn=4, invalid=3))
            code, result = self.cli_json(gate.main, ["--dry-run-parse", str(source)])
            self.assertEqual(code, 0)
            self.assertEqual(set(result["seeds"]), {"42", "43", "44", "45"})
            self.assertEqual(result["total"], {"score": 400, "spawn": 16, "invalid": 12,
                                               "losses": 60, "evacuated": 8, "coins": 28})

    def test_finals_layout_and_metrics_fail_closed(self):
        data = sim_output(finals=True)
        totals = gate.parse_sim(data, 42, "live-finals")["total"]
        self.assertEqual([totals[key] for key in gate.FINALS_KEYS], [4, 8, 12, 16, 20, 24])
        with self.assertRaisesRegex(ValueError, "requested profile"):
            gate.parse_sim(sim_output(), 42, "live-finals")
        with self.assertRaisesRegex(ValueError, "requested profile"):
            gate.parse_sim(data, 42, "live-hard")
        for bad in ("1/2", "1/2/3/4", "1/-2/3"):
            with self.assertRaises(ValueError):
                gate.parse_sim(data.replace("1/2/3  4/5/6", bad + "  4/5/6"), 42, "live-finals")

    def test_parser_fails_closed_on_schema_or_missing_seeds(self):
        for data in (sim_output().replace("Seed 43,", "Seed 42,"),
                     sim_output().replace("our-0", "other"), sim_output().replace("DeliveredCoins", "Coins"),
                     sim_output(seed=43), sim_output().replace("823, 900", "911, 900")):
            with self.assertRaises(ValueError):
                gate.parse_sim(data, 42)

    def test_acceptance_boundaries_and_extra_profile(self):
        self.assertEqual(gate.verdict(comparison()), [])
        for key in ("spawn", "invalid"):
            group = comparison()
            group[-1]["new"]["total"][key] = 1
            self.assertTrue(gate.verdict(group))
        for new, passes in (((1100, 949, 1000), False), ((1100, 950, 970), True),
                            ((1100, 999, 969), False), ((999, 1001, 1000), False)):
            self.assertEqual(not gate.verdict(comparison(tested=new)), passes)
        self.assertFalse(gate.verdict(comparison(tested=(999, 1001, 1000)), allow_equal=True))
        self.assertFalse(gate.verdict(comparison((200, 200, 10), (230, 175, 10))))
        self.assertTrue(gate.verdict(comparison((200, 200, 10), (230, 174, 10))))
        runs = comparison()
        extra = comparison()[0]
        extra["profile"] = "live-finals"
        extra["new"]["total"]["invalid"] = 1
        self.assertTrue(gate.verdict(runs + [extra]))

    def test_benchmark_units_ceiling_and_missing(self):
        good = "\n".join("{}-12 3 {}".format(n, v) for n, v in zip(gate.BENCHES,
                         ("14999999 ns/op", "13000 µs/op", "9.25 ms/op")))
        self.assertAlmostEqual(gate.parse_bench(good)[gate.BENCHES[0]], 14.999999)
        for data in (good.replace("14999999", "15000000"), good.splitlines()[0],
                     good.replace("13000 µs/op", "35 B/op")):
            with self.assertRaises(ValueError):
                gate.parse_bench(data)

    def test_full_gate_commands_receipt_and_stale_candidate(self):
        self.install_paths()
        c.CONFIG.write_text("{}")
        c.SIM_BIN.write_bytes(b"base")
        calls = []
        def run(cmd, timeout):
            calls.append((cmd, timeout))
            out = ""
            if "-benchtime=3x" in cmd:
                out = "\n".join(n + "-8 3 2500000 ns/op" for n in gate.BENCHES)
            if "build" in cmd:
                Path(cmd[cmd.index("-o")+1]).write_bytes(b"new")
            if "-seed" in cmd:
                seed = int(cmd[cmd.index("-seed")+1])
                profile = cmd[cmd.index("-profile")+1]
                out = sim_output(seed, profile in ("live-hard", "live-finals"),
                                 101 if cmd[0] == str(c.SIM_NEW) else 100, finals=profile == "live-finals")
            return subprocess.CompletedProcess(cmd, 0, out.encode(), b"")
        self.patch(c, "run_bounded", side_effect=run)
        code, result = self.cli_json(gate.main, ["--extra-profile", "live-finals"])
        self.assertEqual((code, result["verdict"]), (0, "PASS"))
        self.assertEqual([p[1] for p in calls[:6]], [30, 90, 180, 90, 90, 90])
        self.assertEqual(len(result["runs"]), 5)
        for args, timeout in calls[6:]:
            self.assertEqual(timeout, 120)
            self.assertEqual(args[args.index("-workers")+1], "4")
            self.assertEqual(args[args.index("-teams")+1], "70")
        self.assertEqual(gate.fresh_receipt()["extra_profile"], "live-finals")
        c.CONFIG.write_text('{"x":1}')
        with self.assertRaisesRegex(ValueError, "differ"):
            gate.fresh_receipt()
        c.CONFIG.write_text("{}")
        record = c.read_json(c.GATE_RECEIPT)
        record["passed_at"] -= 601
        c.write_json(c.GATE_RECEIPT, record)
        with self.assertRaisesRegex(ValueError, "fresh"):
            gate.fresh_receipt()
        calls.clear()
        self.assertEqual(self.cli_json(gate.main, ["--skip-build"])[0], 0)
        self.assertFalse(any("build" in cmd for cmd, timeout in calls))

    def test_strict_fmt_failure_invalidates_receipt(self):
        self.install_paths()
        c.write_json(c.GATE_RECEIPT, {"verdict": "PASS"})
        invoke = self.patch(c, "run_bounded", return_value=subprocess.CompletedProcess([], 0, b"file.go\n", b""))
        code, result = self.cli_json(gate.main, ["--strict-fmt"])
        self.assertEqual((code, result["verdict"], invoke.call_count), (1, "FAIL", 1))
        self.assertFalse(c.GATE_RECEIPT.exists())

    def test_expired_ledger_prevents_long_gate_from_starting(self):
        self.install_paths()
        self.cli_json(ledger.main, ["start", "M1", "--hypothesis", "timed"], self.root, time.time()-1501)
        cmd = self.patch(c, "run_bounded", side_effect=AssertionError("expired gate started a process"))
        code, result = self.cli_json(gate.main, [])
        self.assertEqual(code, 1)
        self.assertIn("deadline", result["issues"][0])
        cmd.assert_not_called()


class SnapshotTest(Sandbox):
    def test_current_repo_read_only_command_under_two_seconds(self):
        start = time.monotonic()
        out = subprocess.run([c.PYTHON, "-B", str(HERE / "status_snapshot.py")], cwd=self.root,
                             capture_output=True, timeout=2, check=True)
        self.assertLess(time.monotonic() - start, 2)
        self.assertLessEqual(len(out.stdout), status.LIMIT)
        data = json.loads(out.stdout)
        self.assertEqual(set(data["processes"]), set(status.PID_KEYS))
        self.assertIn("head_short", data["git"])
        self.assertIn("next_task", data)

    def test_recent_logs_real_records_and_no_sleep(self):
        folder = self.root / "logs"
        folder.mkdir()
        now = time.time()
        c.write_json(folder / "live_summary.json", {"roundId": "current"})
        for i, rid in enumerate(("current", "new", "older", "oldest", "ancient")):
            rows = [{"kind": "arena", "rawResp": {"roundId": rid, "turnNo": 800,
                     "size": [11, 11], "mice": [{"position": [8, 9]}]}}]
            for number, coins, evacs in ((1, 2, 0), (1, 4, 1), (2, 2, 2)):
                rows.append({"kind": "tick_summary", "httpStatus": 0, "turnNo": 899,
                             "debug": {"expedition": {"number": number, "losses": number,
                                       "deliveredCoins": coins, "evacuated": evacs}}})
            path = folder / (rid + "_20261212T011122.123Z.jsonl")
            path.write_text("".join(json.dumps(r) + "\n" for r in rows))
            os.utime(path, (now - i, now - i))
        (folder / "overnight_rounds.jsonl").write_text("{}\n")
        self.patch(c, "process_table", return_value={"bot_pids": [], "viewer_pids": [], "watchdog_pids": [],
                                                    "autopush_pids": [16]})
        self.patch(status, "git_state", return_value={"branch": "main", "head_short": "1234", "dirty_files_count": 0})
        self.patch(time, "sleep", side_effect=AssertionError("snapshot slept"))
        value = json.loads(status.encode(status.snapshot(self.root)))
        self.assertEqual(len(value["warnings"]), 2)
        rows = value["recent_completed_logs"]
        self.assertEqual([r["round_id"] for r in rows], ["new", "older", "oldest"])
        self.assertEqual([rows[0][key] for key in status.FIELDS], [899, 5., 6, 3, 3])
        self.assertEqual(value["next_task"]["id"], "M1")
        active = next(folder.glob("current_*.jsonl"))
        os.utime(active, (now - 61, now - 61))
        # Age >60s admits the current round if it is one of the last three recordings.
        for p in folder.glob("o*.jsonl"):
            os.utime(p, (now - 120, now - 120))
        self.assertIn("current", [r["round_id"] for r in status.snapshot(self.root)["recent_completed_logs"]])

    def test_wire_limit_with_large_utf8_summary(self):
        value = {"live_summary": {"unknownKeys": ["Я" * 400] * 10, "roundId": "Я"*3000},
                 "recent_completed_logs": [], "warnings": [], "processes": dict.fromkeys(status.PID_KEYS, []),
                 "git": {"branch": "x"*3000}, "next_task": {"id": "M1", "title": "A"*2000}}
        raw = status.encode(value).encode()
        self.assertLessEqual(len(raw) + 1, status.LIMIT)
        self.assertTrue(json.loads(raw)["warnings"])


class SafeGitTest(Sandbox):
    def setUp(self):
        super().setUp()
        self.repo = self.root / "work"
        self.repo.mkdir()
        # Override only the lock location in the child interpreter. Never touch the host Git lock.
        (self.root / "sitecustomize.py").write_text("import sys\nsys.path.insert(0, " + repr(str(HERE)) +
            ")\nimport common\ncommon.GIT_LOCK = " + repr(str(self.root / "git.lock")) + "\n")
        self.env = dict(os.environ, PYTHONPATH=str(self.root), PYTHONDONTWRITEBYTECODE="1",
                        GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1", GIT_TERMINAL_PROMPT="0")
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.email", "night@example.test")
        self.git("config", "user.name", "Night Test")
        self.git("commit", "--allow-empty", "-qm", "initial")

    def git(self, *args, cwd=None):
        return subprocess.run(["git", *args], cwd=cwd or self.repo, env=self.env, capture_output=True,
                              timeout=10, check=True).stdout

    def safe(self, paths, ok=False, message="night"):
        run = subprocess.run([HERE / "safe_commit.sh", message, *paths], cwd=self.repo, env=self.env,
                             capture_output=True, timeout=12)
        self.assertEqual(run.returncode, 0 if ok else 1, run.stderr)
        self.assertEqual(self.git("diff", "--cached", "--name-only"), b"")
        return run

    def test_forbidden_names_empty_set_and_path_traversal(self):
        for name in (".env", ".env.openai", "bin/bot", "misc/known_exit.json", "../outside", "."):
            self.safe([name])
        self.safe([])
        self.assertEqual(self.git("rev-list", "--count", "HEAD").strip(), b"1")

    def test_added_secret_and_exact_size_limit_clear_index(self):
        good = self.repo / "good"
        good.write_text("keep worktree")
        for i, marker in enumerate(c.SECRET_PATTERNS):
            self.git("add", "--", "good")
            path = self.repo / "file"
            path.write_text("++" + marker + "123456")
            out = self.safe(["good", "file"])
            self.assertNotIn((marker + "123456").encode(), out.stdout + out.stderr)
        large = self.repo / "huge"
        with large.open("wb") as stream:
            stream.truncate(50_000_000)
        self.safe(["huge"])
        self.assertEqual(good.read_text(), "keep worktree")

    def test_index_scan_and_clean_explicit_subdirectory(self):
        bad = self.repo / "staged"
        bad.write_text(c.SECRET_PATTERNS[1] + "123456")
        self.git("add", "--", "staged")
        bad.write_text("changed after staging")
        self.safe(["staged"])
        (self.repo / "sub").mkdir()
        (self.repo / "sub" / "literal [a]*.txt").write_text("good")
        self.safe(["sub"], ok=True)
        self.assertEqual(self.git("ls-tree", "-r", "--name-only", "HEAD").decode().splitlines(),
                         ["sub/literal [a]*.txt"])
        (self.repo / "link").symlink_to(bad)
        self.safe(["link"])
        self.git("add", "--", "staged")
        self.safe(["sub"])  # unrelated staged file never leaks into the commit

    def test_forbidden_index_object_and_already_staged_deletion(self):
        clean = self.repo / "clean"
        clean.write_text("harmless")
        oid = self.git("hash-object", "-w", "clean").decode().strip()
        self.git("update-index", "--add", "--cacheinfo", "100644," + oid + ",.env")
        self.safe(["clean"])  # No credential file is created or opened.
        self.safe(["clean"], ok=True)
        self.git("rm", "--", "clean")
        self.safe(["clean"], ok=True)
        self.assertEqual(self.git("ls-tree", "--name-only", "HEAD"), b"")

    def test_retry_push_after_local_commit_never_recommits(self):
        (self.repo / "clean").write_text("ready")
        self.safe(["--push", "clean"])  # No origin configured yet; local commit is durable.
        head = self.git("rev-parse", "HEAD")
        remote = self.root / "origin.git"
        self.git("init", "--bare", "-b", "main", str(remote))
        self.git("remote", "add", "origin", str(remote))
        self.git("push", "origin", "HEAD^:refs/heads/main")
        self.safe(["--push", "clean"], ok=True)
        self.assertEqual(self.git("rev-parse", "HEAD"), head)
        self.assertEqual(self.git("rev-parse", "main", cwd=remote), head)

    def test_isolated_rebase_push_preserves_dirty_recorder_inode(self):
        logs = self.repo / "logs"
        logs.mkdir()
        live = logs / "recording.jsonl"
        live.write_text("tracked\n")
        self.safe(["logs/recording.jsonl"], ok=True)
        remote = self.root / "origin.git"
        self.git("init", "-q", "--bare", "-b", "main", str(remote))
        self.git("remote", "add", "origin", str(remote))
        self.git("push", "-qu", "origin", "main")
        other = self.root / "other"
        self.git("clone", "-q", str(remote), str(other))
        self.git("config", "user.email", "other@example.test", cwd=other)
        self.git("config", "user.name", "Other Test", cwd=other)
        (other / "upstream").write_text("team")
        self.git("add", "--", "upstream", cwd=other)
        self.git("commit", "-qm", "colleague", cwd=other)
        self.git("push", "-q", "origin", "main", cwd=other)
        with live.open("a") as writer:
            writer.write("still recording\n")
            writer.flush()
            inode = live.stat().st_ino
            (self.repo / "clean").write_text("verified")
            self.safe(["--push", "clean"], ok=True)
            writer.write("after publication\n")
        self.assertEqual(self.git("rev-parse", "HEAD"), self.git("rev-parse", "main", cwd=remote))
        self.assertEqual((self.repo / "upstream").read_text(), "team")
        self.assertEqual(live.stat().st_ino, inode)
        self.assertEqual(live.read_text(), "tracked\nstill recording\nafter publication\n")


def summary(rid="r1", n429=0, invalid=0, spawn=0, keys=(), turn=10):
    return {"roundId": rid, "turnNo": turn, "n429": n429, "invalidMoves": invalid,
            "lossEvents": {"spawn": spawn}, "unknownKeys": list(keys)}


class OperationsTest(Sandbox):
    def setUp(self):
        super().setUp()
        self.install_paths()
        for file, data in ((c.BOT_BIN, b"old bot"), (c.BOT_NEW, b"new bot"),
                           (c.SIM_BIN, b"old sim"), (c.SIM_NEW, b"new sim")):
            file.write_bytes(data)
            file.chmod(0o700)
        c.CONFIG.write_text("{}")
        self.live = c.LOGS / "live_summary.json"
        self.initial = summary(n429=8, invalid=2)
        self.sample = self.initial
        c.write_json(self.live, self.initial)
        self.receipt()
        self.bots = [20]
        self.viewer = [21]
        self.next_pid = 30
        self.clock = 1000.
        self.events = []
        self.patch(time, "monotonic", side_effect=lambda: self.clock)
        self.patch(time, "sleep", side_effect=self.sleep)
        self.patch(c, "find_bot_pids", side_effect=lambda: sorted(self.bots))
        self.patch(c, "find_viewer_pids", side_effect=lambda: list(self.viewer))
        self.patch(c, "oldest_pid", side_effect=lambda pids: pids[-1])
        self.patch(c, "stop_pids", side_effect=self.stop)
        self.patch(c, "start_bot", side_effect=self.start_bot)
        self.patch(c, "start_viewer", side_effect=self.start_viewer)
        self.patch(deploy_bot, "checked_sha", return_value="abc123")
        self.rollback_calls = []
        self.patch(c, "run_bounded", side_effect=self.rollback_command)

    def receipt(self):
        c.write_json(c.GATE_RECEIPT, {"verdict": "PASS", "passed_at": time.time(),
                                     "artifacts": gate.artifacts(c.SIM_BIN, c.SIM_NEW, c.CONFIG)})

    def sleep(self, seconds):
        self.events.append(("sleep", seconds))
        self.clock += seconds

    def stop(self, find, targets):
        self.assertIs(find, c.find_bot_pids)
        self.events.append(("stop", sorted(targets)))
        self.bots = [p for p in self.bots if p not in targets]

    def start_bot(self):
        self.assertFalse(self.bots, "duplicate bot at startup")
        self.next_pid += 1
        self.bots.append(self.next_pid)
        self.events.append(("bot", c.BOT_BIN.read_bytes()))
        if self.sample is not None:
            c.write_json(self.live, self.sample)
        return self.next_pid

    def start_viewer(self):
        self.viewer.append(75)
        return 75

    def rollback_command(self, cmd, timeout):
        self.assertEqual(cmd[:3], [c.PYTHON, str(c.BOT_SCRIPT), "--rollback"])
        self.rollback_calls.append(cmd)
        code = self.deploy(*cmd[2:])
        return subprocess.CompletedProcess(cmd, code, b"", b"")

    def deploy(self, *args):
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            return deploy_bot.main(list(args))

    def mark_active(self):
        deploy_bot.backup(c.BOT_BIN, c.BOT_PREV)
        c.write_json(c.META, {"deployment_id": "one", "state": "active", "deployed_at": time.time(),
                             "pid": self.bots[0], "baseline_summary": self.initial})

    def test_default_gate_precedes_stop_and_failure_keeps_old_process(self):
        run = self.patch(subprocess, "run", return_value=subprocess.CompletedProcess([], 1))
        self.assertEqual(self.deploy(), 1)
        self.assertEqual(self.bots, [20])
        self.assertFalse(self.events)
        cmd = run.call_args.args[0]
        self.assertEqual((cmd[0], Path(cmd[1]).name), (c.PYTHON, "eval_gate.py"))

    def test_skip_gate_rejects_changed_binary_before_stop(self):
        c.BOT_NEW.write_bytes(b"unapproved")
        self.assertEqual(self.deploy("--skip-gate"), 1)
        self.assertEqual(self.bots, [20])
        self.assertFalse(self.events)

    def test_short_ledger_budget_preserves_running_bot(self):
        self.cli_json(ledger.main, ["start", "M1", "--hypothesis", "late"], self.root, time.time()-1495)
        self.assertEqual(self.deploy("--skip-gate"), 1)
        self.assertEqual(self.bots, [20])
        self.assertFalse(self.events)

    def test_deploy_one_canary_promote_and_manual_rollback(self):
        self.bots.append(22)
        self.assertEqual(self.deploy("--skip-gate", "--promote-sim"), 0)
        meta = c.read_json(c.META)
        self.assertEqual((meta["git_sha"], meta["pid"], meta["baseline_summary"]),
                         ("abc123", self.bots[0], self.initial))
        self.assertEqual(self.events[:3], [("stop", [20, 22]), ("sleep", 2.5), ("bot", b"new bot")])
        self.assertEqual(self.events.count(("sleep", 5.)), 5)
        self.assertEqual(c.SIM_BIN.read_bytes(), b"new sim")
        self.assertEqual(c.SIM_PREV.read_bytes(), b"old sim")
        self.assertEqual(self.deploy("--rollback", "--if-deployment", "older"), 0)
        self.assertEqual(c.BOT_BIN.read_bytes(), b"new bot")
        self.assertEqual(self.deploy("--rollback"), 0)
        self.assertEqual((c.SIM_BIN.read_bytes(), c.BOT_BIN.read_bytes()), (b"old sim", b"old bot"))
        self.assertTrue(c.read_json(c.META)["rolled_back"])
        self.assertEqual(len(self.bots), 1)

    def test_canary_rollback_on_each_trigger_and_missing_telemetry(self):
        for sample in (summary(n429=11, invalid=2), summary(n429=8, invalid=3),
                       summary(keys=["newField"]), None):
            with self.subTest(sample=sample):
                self.sample = sample
                c.BOT_NEW.write_bytes(b"new bot")
                c.BOT_NEW.chmod(0o700)
                self.receipt()
                c.write_json(self.live, self.initial)
                self.assertEqual(self.deploy("--skip-gate"), 1)
                self.assertEqual(c.BOT_BIN.read_bytes(), b"old bot")
                self.assertEqual(c.read_json(c.META)["state"], "rolled_back")
                self.assertEqual(len(self.bots), 1)
                self.assertTrue(c.SIM_NEW.exists())

    def test_watchdog_zero_duplicates_and_deploy_exclusion(self):
        self.bots, self.viewer = [], []
        self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertEqual((self.bots, self.viewer), ([31], [75]))
        self.assertIn(("sleep", 2.5), self.events)
        self.bots = [5, 31, 40]
        self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertEqual(self.bots, [40])
        self.assertIn("CRITICAL", (c.LOGS / "overnight_watchdog.log").read_text())
        self.bots.clear()
        with c.file_lock(c.DEPLOY_LOCK):
            self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertFalse(self.bots)

    def test_watchdog_counters_same_round_new_round_and_no_loop(self):
        for sample in (summary(n429=13, invalid=2), summary("new", n429=5),
                       summary("new", spawn=4), summary("new", invalid=3)):
            with self.subTest(sample=sample):
                self.mark_active()
                (c.LOGS / "overnight_watchdog_state.json").unlink(missing_ok=True)
                self.sample = sample
                c.write_json(self.live, sample)
                self.rollback_calls.clear()
                self.assertEqual(watchdog.main(["--once"]), 0)
                self.assertTrue(c.read_json(c.META)["rolled_back"])
                self.assertEqual(watchdog.main(["--once"]), 0)
                self.assertEqual(len(self.rollback_calls), 1)

    def test_watchdog_counts_increments_across_rounds_and_records_once(self):
        self.mark_active()
        c.write_json(self.live, summary(n429=10, invalid=2, turn=898))
        self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertFalse(self.rollback_calls)
        self.sample = summary("r2", n429=3)
        c.write_json(self.live, self.sample)
        self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertEqual(len(self.rollback_calls), 1)
        self.assertEqual(watchdog.main(["--once"]), 0)
        rounds = (c.LOGS / "overnight_rounds.jsonl").read_text().splitlines()
        self.assertEqual(len(rounds), 1)
        self.assertEqual(json.loads(rounds[0])["turnNo"], 898)

    def test_old_deployment_does_not_trigger_rollback(self):
        self.mark_active()
        data = c.read_json(c.META)
        data["deployed_at"] -= 1201
        c.write_json(c.META, data)
        c.write_json(self.live, summary("new", spawn=99))
        self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertFalse(self.rollback_calls)

    def test_minimal_deploy_record_also_guards_the_correct_generation(self):
        self.mark_active()
        c.write_json(c.META, {"deployed_at": watchdog.dt.datetime.now(watchdog.dt.timezone.utc).isoformat(),
                             "git_sha": "abc", "baseline_summary": self.initial, "pid": 20})
        self.sample = summary("new", spawn=4)
        c.write_json(self.live, self.sample)
        self.assertEqual(watchdog.main(["--once"]), 0)
        meta = c.read_json(c.META)
        self.assertEqual(meta["state"], "rolled_back")
        self.assertIn(meta["deployment_id"], self.rollback_calls[0])

    def test_interrupted_deployment_recovered_on_next_tick(self):
        self.mark_active()
        meta = c.read_json(c.META)
        meta["state"] = "canary"
        c.write_json(c.META, meta)
        self.assertEqual(watchdog.main(["--once"]), 0)
        self.assertEqual(c.read_json(c.META)["state"], "rolled_back")


if __name__ == "__main__":
    unittest.main()
