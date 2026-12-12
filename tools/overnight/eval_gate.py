"""Run bounded Go checks and paired simulator trials. JSON on stdout."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import time

import common as c
import ledger

GO = "/opt/homebrew/bin/go"
GOFMT = "/opt/homebrew/bin/gofmt"
BENCHES = ("BenchmarkPlanFiveMice911", "BenchmarkChangingMapFiveMiceEnemies911",
           "BenchmarkPinchFallback911")
COLUMNS = ("Rank Team Score TP Net/100 Delivery AvgTrip Kills Loss(H/B/E/S/R) Invalid Evacs "
           "WallStops DeliveredCoins").split()
HARD_COLUMNS = "FirstExitTurn MinDist Explored EnemyLosses(0-1/2+)".split()
FINALS_COLUMNS = "EnemyDeaths(Edge/Middle/Center) GrossCoinDrops(Ball/Hatch/Enemy)".split()
FINALS_KEYS = ("enemy_deaths_edge", "enemy_deaths_middle", "enemy_deaths_center",
               "gross_coins_dropped_ball", "gross_coins_dropped_hatch", "gross_coins_dropped_enemy")
PROFILE_COLUMNS = {"default": COLUMNS, "live": COLUMNS,
                   "live-hard": COLUMNS + HARD_COLUMNS,
                   "live-finals": COLUMNS + HARD_COLUMNS + FINALS_COLUMNS}
RECEIPT_TTL = 600
SEED_HEADER = re.compile(r"Seed (-?\d+), diameter (\d+), (\d+) turns")


def parse_sim(output, first_seed=None, profile=None):
    rounds = {}
    current = None
    header = None
    seen = set()
    layout = None
    for line in output.splitlines():
        line = line.strip()
        seed = SEED_HEADER.fullmatch(line)
        if seed:
            current, diameter, turns = map(int, seed.groups())
            if current in seen:
                raise ValueError("duplicate simulator seed")
            if first_seed is not None and (diameter, turns) != (823, 900):
                raise ValueError("unexpected simulator dimensions")
            seen.add(current)
            header = None
            continue
        if line == "Tournament":
            current = header = None
            continue
        if current is None:
            continue
        cells = line.split()
        if cells[:2] == ["Rank", "Team"]:
            if cells not in PROFILE_COLUMNS.values():
                raise ValueError("unknown simulator table layout")
            if profile is not None and cells != PROFILE_COLUMNS.get(profile):
                raise ValueError("simulator table does not match requested profile " + profile)
            if layout is not None and cells != layout:
                raise ValueError("simulator table changed between seeds")
            layout = header = cells
        elif len(cells) >= 2 and cells[1] == "our-0":
            if not header or len(cells) != len(header) or current in rounds:
                raise ValueError("invalid or duplicate our-0 result")
            row = dict(zip(header, cells))
            losses = list(map(int, row["Loss(H/B/E/S/R)"].split("/")))
            if len(losses) != 5 or min(losses) < 0:
                raise ValueError("invalid H/B/E/S/R loss breakdown")
            values = {"spawn": losses[3], "invalid": int(row["Invalid"]), "losses": sum(losses),
                      "evacuated": int(row["Evacs"]), "coins": int(row["DeliveredCoins"])}
            if FINALS_COLUMNS[0] in row:
                triples = [list(map(int, row[col].split("/"))) for col in FINALS_COLUMNS]
                if any(len(parts) != 3 for parts in triples):
                    raise ValueError("invalid live-finals metric breakdown")
                values.update(zip(FINALS_KEYS, triples[0] + triples[1]))
            if min(values.values()) < 0:
                raise ValueError("negative simulator counter")
            rounds[current] = dict(values, score=int(row["Score"]))
    if not rounds or seen != rounds.keys():
        raise ValueError("missing seed or our-0 result")
    if first_seed is not None and seen != set(range(first_seed, first_seed + 4)):
        raise ValueError("expected exactly four consecutive requested seeds")
    return {"seeds": rounds, "total": {key: sum(row[key] for row in rounds.values())
                                       for key in next(iter(rounds.values()))}}


def parse_bench(output):
    samples = {name: [] for name in BENCHES}
    units = {"ns": 1e-6, "us": 1e-3, "µs": 1e-3, "μs": 1e-3, "ms": 1., "s": 1000.}
    for line in output.splitlines():
        cols = line.split()
        if not cols:
            continue
        name = re.sub(r"-\d+$", "", cols[0]).split("/", 1)[0]
        if name not in samples:
            continue
        pairs = [(float(cols[i - 1]), units[unit[:-3]]) for i, unit in enumerate(cols[2:], 2)
                 if unit.endswith("/op") and unit[:-3] in units]
        if len(pairs) != 1:
            raise ValueError("missing or ambiguous benchmark timing: " + name)
        value, factor = pairs[0]
        ms = value * factor
        if not 0 <= ms < 15.0:
            raise ValueError("{}: {:.3f} ms/op (limit < 15)".format(name, ms))
        samples[name].append(ms)
    missing = [name for name, values in samples.items() if not values]
    if missing:
        raise ValueError("missing benchmarks: " + ", ".join(missing))
    return {name: max(values) for name, values in samples.items()}


def verdict(runs, allow_equal=False):
    issues = []
    scores = {}
    for run in runs:
        profile, seed = run["profile"], run["seed"]
        base, new = run["base"]["total"], run["new"]["total"]
        if (profile, seed) in scores:
            raise ValueError("duplicate A/B group")
        scores[profile, seed] = base["score"], new["score"]
        for key in ("spawn", "invalid"):
            if new[key]:
                issues.append("{} {}..{}: {}={}".format(profile, seed, seed + 3, key, new[key]))
    total_base = total_new = 0
    for seed in (42, 46):
        base, new = scores["live-hard", seed]
        total_base += base
        total_new += new
        drop = base - new
        if drop > 25 and drop * 100 > 5 * abs(base):
            issues.append("live-hard {}..{}: score {} -> {}".format(seed, seed + 3, base, new))
    if total_new < total_base or (total_new == total_base and not allow_equal):
        issues.append("live-hard 42..49: score {} -> {}".format(total_base, total_new))
    base, new = scores["live", 42]
    if (base - new) * 100 > 3 * abs(base):
        issues.append("live 42..45: score {} -> {}".format(base, new))
    return issues


def step(name, args, timeout, steps, deadline=None):
    started = time.monotonic()
    if deadline is not None:
        timeout = min(timeout, deadline - started)
        if timeout <= 0:
            raise RuntimeError("25-minute ledger deadline reached")
    try:
        r = c.run_bounded(args, timeout)
    except subprocess.TimeoutExpired:
        raise RuntimeError("{} timed out after {:.2f}s".format(name, timeout)) from None
    finally:
        steps.append({"step": name, "seconds": round(time.monotonic() - started, 2)})
    if r.returncode:
        lines = (r.stdout + r.stderr).decode("utf-8", "replace").splitlines()
        # Never echo raw simulation records, credentials or request headers.
        tail = [line[:250] for line in lines if not any(s in line for s in c.SECRET_PATTERNS)][-4:]
        raise RuntimeError("{} exited {}: {}".format(name, r.returncode, " / ".join(tail)))
    return r.stdout.decode("utf-8")


def artifacts(base, new, config):
    result = {}
    for name, path in (("bot", c.BOT_NEW), ("base", base), ("new", new), ("config", config)):
        if path.is_symlink() or not path.is_file():
            raise ValueError("missing regular artifact: " + str(path))
        digest = hashlib.sha256()
        with path.open("rb") as stream:
            for block in iter(lambda: stream.read(1024 * 1024), b""):
                digest.update(block)
        result[name] = {"path": str(path), "sha256": digest.hexdigest()}
    return result


def fresh_receipt():
    receipt = c.read_json(c.GATE_RECEIPT, {})
    age = time.time() - receipt.get("passed_at", 0)
    if receipt.get("verdict") != "PASS" or not 0 <= age <= RECEIPT_TTL:
        raise ValueError("a fresh PASS (last 10 minutes) is required")
    if receipt.get("artifacts") != artifacts(c.SIM_BIN, c.SIM_NEW, c.CONFIG):
        raise ValueError("artifacts or configuration differ from the accepted gate")
    return receipt


def project_path(path):
    path = c.REPO_ROOT / path
    if any(part.casefold() == ".env" or part.casefold().startswith(".env.")
           for part in path.resolve().parts + path.parts):
        raise ValueError("credential path refused")
    return path.absolute()


def gate(args, result):
    base, new, config = map(project_path, (args.sim_base, args.sim_new, args.config))
    if new.resolve() == base.resolve() or (new.exists() and base.exists() and new.samefile(base)):
        raise ValueError("baseline and candidate simulator must be distinct")
    if not args.skip_build and new != c.SIM_NEW:
        raise ValueError("build output is bin/sim.new; use --skip-build for a different input")
    remaining = ledger.remaining_seconds(c.REPO_ROOT)
    deadline = time.monotonic() + remaining if remaining is not None else None

    def run(name, command, timeout):
        return step(name, command, timeout, result["steps"], deadline)

    if run("gofmt -l", [GOFMT, "-l", "cmd", "internal"], 30).strip():
        if args.strict_fmt:
            raise ValueError("gofmt reports unformatted files")
        run("gofmt -w", [GOFMT, "-w", "cmd", "internal"], 30)
    run("vet", [GO, "vet", "./..."], 90)
    run("race", [GO, "test", "-race", "-count=1", "./..."], 180)
    timing = run("bench", [GO, "test", "-run=^$", "-bench=" + "|".join(BENCHES),
                           "-benchtime=3x", "./internal/strategy"], 90)
    result["bench_ms_per_op"] = parse_bench(timing)
    if not args.skip_build:
        for pkg, path, live in (("bot", c.BOT_NEW, c.BOT_BIN), ("sim", c.SIM_NEW, c.SIM_BIN)):
            if path.is_symlink() or (path.exists() and live.exists() and path.samefile(live)):
                raise ValueError("unsafe build output: " + str(path))
            run("build " + pkg, [GO, "build", "-o", str(path), "./cmd/" + pkg], 90)
    before = artifacts(base, new, config)
    groups = [(args.profile, 42), (args.profile, 46), ("live", 42)]
    if args.extra_profile:
        for seed in (42, 46):
            if (args.extra_profile, seed) not in groups:
                groups.append((args.extra_profile, seed))
    for profile, seed in groups:
        group = {"profile": profile, "seed": seed}
        for side, sim in (("base", base), ("new", new)):
            cmd = [str(sim), "-config", str(config), "-profile", profile, "-diameter", "823",
                   "-teams", "70", "-turns", "900", "-rounds", "4", "-workers", "4", "-seed", str(seed)]
            out = run("{} {} {}".format(profile, seed, side), cmd, 120)
            group[side] = parse_sim(out, seed, profile)
        result["runs"].append(group)
    result["issues"] = verdict(result["runs"], args.allow_equal)
    if artifacts(base, new, config) != before:
        result["issues"].append("artifacts or configuration changed during comparison")
    if deadline is not None and time.monotonic() >= deadline:
        result["issues"].append("25-minute ledger deadline reached")
    if not result["issues"]:
        c.write_json(c.GATE_RECEIPT, {"verdict": "PASS", "passed_at": time.time(),
                                     "artifacts": before, "allow_equal": args.allow_equal,
                                     "extra_profile": args.extra_profile})
        result["verdict"] = "PASS"


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument("--sim-base", default="bin/sim")
    parser.add_argument("--sim-new", default="bin/sim.new")
    parser.add_argument("--config", default="configs/bot.json")
    parser.add_argument("--profile", choices=["live-hard"], default="live-hard")
    parser.add_argument("--extra-profile", default="")
    parser.add_argument("--strict-fmt", action="store_true")
    parser.add_argument("--skip-build", action="store_true")
    parser.add_argument("--allow-equal", action="store_true")
    parser.add_argument("--dry-run-parse", metavar="FILE")
    args = parser.parse_args(argv)
    result = {"verdict": "FAIL", "steps": [], "runs": [], "issues": []}
    try:
        if args.dry_run_parse:
            data = project_path(args.dry_run_parse).read_text(encoding="utf-8")
            print(json.dumps(parse_sim(data)))
            return 0
        with c.file_lock(c.GATE_LOCK, timeout=0):
            c.GATE_RECEIPT.unlink(missing_ok=True)
            gate(args, result)
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError) as exc:
        result["issues"].append(str(exc))
    print(json.dumps(result, ensure_ascii=False))
    for run in result["runs"]:
        print("{} {}..{}: {} -> {} points".format(run["profile"], run["seed"], run["seed"] + 3,
              run["base"]["total"]["score"], run["new"]["total"]["score"]), file=sys.stderr)
    print(result["verdict"], *result["issues"], sep="\n", file=sys.stderr)
    return int(result["verdict"] != "PASS")


if __name__ == "__main__":
    sys.exit(main())
