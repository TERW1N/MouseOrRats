#!/usr/bin/env python3
"""Zero-API-quota server patch & balance drift sentinel for DatsEscape.

Checks every 8 minutes:
1. Static diff of live openapi.yml vs docs/openapi.yml (no token quota used).
2. Latest live JSONL frames recorded by bin/bot + logs/live_summary.json for any
   change in map size, squad size, base/boots speed, immunityTurns, damage values
   in /api/logs, unknownKeys, invalidMoves, or new log message templates.

Exits 0 with 'PATCH_SENTINEL: OK' when no changes are detected;
Exits 2 with 'PATCH_SENTINEL: DRIFT_DETECTED' and details when any change appears.
"""
import argparse
import difflib
import glob
import json
import os
import re
import sys
import urllib.request
from pathlib import Path

REPO = Path("/Users/terwin/Documents/DatsGame")
DOCS_OPENAPI = REPO / "docs" / "openapi.yml"
LOGS_DIR = REPO / "logs"
SUMMARY_FILE = LOGS_DIR / "live_summary.json"
STATE_FILE = LOGS_DIR / "patch_sentinel_state.json"
DEFAULT_BASE_URL = "https://games-test.datsteam.dev"
NON_ROUND_LOGS = {"deploy_history.jsonl", "overnight_rounds.jsonl", "rd_cycles.jsonl"}

EXPECTED_BASE_SPEED = 8
EXPECTED_BOOTS_SPEED = 10
EXPECTED_SQUAD = 7
EXPECTED_FIRST_IMMUNITY = 7
EXPECTED_BALL_DMG = {75}
EXPECTED_HATCH_DMG = {50}
EXPECTED_SPAWN_DMG = {10}
EXPECTED_DASH_DMG = {0, 20, 30, 50}


def check_openapi(base_url):
    alerts = []
    openapi_url = base_url.rstrip("/") + "/static/ratrace/docs/openapi/openapi.yml"
    try:
        req = urllib.request.Request(openapi_url, headers={"User-Agent": "MID_TEAM-sentinel/1.0"})
        with urllib.request.urlopen(req, timeout=6) as resp:
            live_text = resp.read().decode("utf-8", errors="replace")
    except Exception as exc:
        return [f"openapi fetch error ({openapi_url}): {exc}"], ""

    local_text = DOCS_OPENAPI.read_text(encoding="utf-8", errors="replace") if DOCS_OPENAPI.exists() else ""
    if live_text != local_text:
        diff = list(difflib.unified_diff(
            local_text.splitlines(), live_text.splitlines(),
            fromfile="docs/openapi.yml", tofile="live openapi.yml", n=2
        ))
        alerts.append(f"OPENAPI CHANGED ({len(diff)} diff lines)")
        return alerts, "\n".join(diff[:60])
    return alerts, ""


def check_latest_live_log():
    alerts = []
    summary = {}
    if SUMMARY_FILE.exists():
        try:
            summary = json.loads(SUMMARY_FILE.read_text(encoding="utf-8"))
        except Exception as exc:
            alerts.append(f"live_summary parse error: {exc}")

    if summary.get("unknownKeys"):
        alerts.append(f"unknownKeys detected: {summary['unknownKeys']}")
    if int(summary.get("invalidMoves", 0)) > 0:
        alerts.append(f"invalidMoves={summary['invalidMoves']}")
    if int(summary.get("n429", 0)) > 0:
        alerts.append(f"n429={summary['n429']}")
    spawn_losses = int((summary.get("lossEvents") or {}).get("spawn", 0))
    if spawn_losses > 0:
        alerts.append(f"spawn losses={spawn_losses}")

    files = sorted(
        (p for p in LOGS_DIR.glob("*.jsonl") if p.name not in NON_ROUND_LOGS and "_" in p.name),
        key=lambda p: p.stat().st_mtime,
    )
    if not files:
        return alerts, {}

    latest = files[-1]
    sizes = set()
    max_mice = 0
    speed_pairs = set()
    enemy_speed_pairs = set()
    max_immunity = 0
    evac_counts = set()
    ball_dmgs, hatch_dmgs, spawn_dmgs, dash_dmgs = set(), set(), set(), set()
    unknown_log_msgs = []
    seen_msgs = set()
    turn_min, turn_max = None, None
    round_id = ""

    # Read first 20 lines (to capture initial full-squad spawn) + last 600 lines
    all_lines = latest.read_text(encoding="utf-8", errors="replace").splitlines()
    lines = all_lines[:20] + all_lines[-600:] if len(all_lines) > 620 else all_lines
    for line in lines:
        try:
            rec = json.loads(line)
        except Exception:
            continue
        if rec.get("unknownKeys"):
            alerts.append(f"record unknownKeys: {rec['unknownKeys']}")
        kind = rec.get("kind")
        raw = rec.get("rawResp")
        if kind == "arena" and isinstance(raw, dict):
            round_id = raw.get("roundId", round_id)
            t = raw.get("turnNo")
            if isinstance(t, int):
                turn_min = t if turn_min is None else min(turn_min, t)
                turn_max = t if turn_max is None else max(turn_max, t)
            if raw.get("size"):
                sizes.add(tuple(raw["size"]))
            mice = raw.get("mice") or []
            if len(mice) > max_mice:
                max_mice = len(mice)
            for m in mice:
                boots = (m.get("equipment") or {}).get("boots", 0)
                if m.get("speed") is not None:
                    speed_pairs.add((m["speed"], boots))
                imm = m.get("immunityTurns", 0) or 0
                if imm > max_immunity:
                    max_immunity = imm
            for e in raw.get("enemy") or []:
                boots = (e.get("equipment") or {}).get("boots", 0)
                if e.get("speed") is not None:
                    enemy_speed_pairs.add((e["speed"], boots))
            ec = raw.get("evacuationCells")
            if isinstance(ec, list) and len(ec) > 0:
                evac_counts.add(len(ec))
        elif kind == "logs" and isinstance(raw, list):
            for entry in raw:
                msg = str(entry.get("message", ""))
                if not msg or msg in seen_msgs:
                    continue
                seen_msgs.add(msg)
                m_ball = re.search(r"rolling ball.*damage\s+(\d+)", msg, re.I)
                m_hatch = re.search(r"hatch.*damage\s+(\d+)", msg, re.I)
                m_spawn = re.search(r"took\s+(\d+)\s+spawn damage", msg, re.I)
                m_dash = re.search(r"(?:hit in the dash.*damage|was hit in the (?:front|side|back) for)\s+(\d+)", msg, re.I)
                if m_ball:
                    ball_dmgs.add(int(m_ball.group(1)))
                elif m_hatch:
                    hatch_dmgs.add(int(m_hatch.group(1)))
                elif m_spawn:
                    spawn_dmgs.add(int(m_spawn.group(1)))
                elif m_dash:
                    dash_dmgs.add(int(m_dash.group(1)))
                elif not any(k in msg.lower() for k in (
                    "picked up", "healed", "ate ", "evacuated", "teleport", "cap shattered",
                    "armor", "crushed by a rolling ball", "died", "killed", "spawn",
                    "cannot enter", "recalled", "dropped", "blocked", "absorbed",
                    "dashed", "fell into a hatch", "hit by", "defeated", "eliminated",
                    "path limited to", "move truncated", "is taken by another mouse",
                    "pushed", "turned", "moved", "out of bounds", "no path", "in the front",
                    "in the side", "in the back", "immunity", "left on the ground"
                )):
                    if len(unknown_log_msgs) < 5:
                        unknown_log_msgs.append(msg[:140])

    # Check balance invariants (ignore low max_mice on freshly rotated mid-round log files)
    if max_mice > EXPECTED_SQUAD or (max_mice > 0 and max_mice != EXPECTED_SQUAD and turn_min is not None and turn_max is not None and (turn_min <= 5 or turn_max - turn_min >= 80)):
        alerts.append(f"SQUAD SIZE CHANGED: max_mice={max_mice} (expected {EXPECTED_SQUAD})")
    for spd, boots in sorted(speed_pairs):
        want = EXPECTED_BOOTS_SPEED if boots > 0 else EXPECTED_BASE_SPEED
        if spd != want:
            alerts.append(f"OUR SPEED CHANGED: speed={spd} with boots={boots} (expected {want})")
    for spd, boots in sorted(enemy_speed_pairs):
        want = EXPECTED_BOOTS_SPEED if boots > 0 else EXPECTED_BASE_SPEED
        if spd != want:
            alerts.append(f"ENEMY SPEED CHANGED: speed={spd} with boots={boots} (expected {want})")
    if max_immunity > EXPECTED_FIRST_IMMUNITY + 1:
        alerts.append(f"IMMUNITY CHANGED: max_immunity={max_immunity} (expected <= {EXPECTED_FIRST_IMMUNITY})")
    if ball_dmgs and not ball_dmgs.issubset(EXPECTED_BALL_DMG):
        alerts.append(f"BALL DAMAGE CHANGED: {sorted(ball_dmgs)}")
    if hatch_dmgs and not hatch_dmgs.issubset(EXPECTED_HATCH_DMG):
        alerts.append(f"HATCH DAMAGE CHANGED: {sorted(hatch_dmgs)}")
    if spawn_dmgs and not spawn_dmgs.issubset(EXPECTED_SPAWN_DMG):
        alerts.append(f"SPAWN DAMAGE CHANGED: {sorted(spawn_dmgs)}")
    if dash_dmgs and not dash_dmgs.issubset(EXPECTED_DASH_DMG):
        alerts.append(f"DASH DAMAGE CHANGED: {sorted(dash_dmgs)}")
    if evac_counts and evac_counts != {25}:
        alerts.append(f"EVACUATION CELL COUNT CHANGED: {sorted(evac_counts)}")
    if unknown_log_msgs:
        alerts.append(f"NEW LOG TEMPLATES: {unknown_log_msgs}")

    stats = {
        "file": latest.name,
        "roundId": round_id or summary.get("roundId", ""),
        "turns": [turn_min, turn_max],
        "sizes": [list(s) for s in sorted(sizes)],
        "maxMice": max_mice,
        "ourSpeeds": sorted(list(p) for p in speed_pairs),
        "enemySpeeds": sorted(list(p) for p in enemy_speed_pairs),
        "maxImmunity": max_immunity,
        "ballDmgs": sorted(ball_dmgs),
        "hatchDmgs": sorted(hatch_dmgs),
        "dashDmgs": sorted(dash_dmgs),
    }
    return alerts, stats


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--base-url", default=os.environ.get("DATS_BASE_URL", DEFAULT_BASE_URL))
    args = parser.parse_args()
    o_alerts, o_diff = check_openapi(args.base_url)
    l_alerts, stats = check_latest_live_log()
    all_alerts = o_alerts + l_alerts
    STATE_FILE.write_text(json.dumps({"alerts": all_alerts, "stats": stats}, ensure_ascii=False, indent=2), encoding="utf-8")
    if all_alerts:
        print("PATCH_SENTINEL: DRIFT_DETECTED")
        for a in all_alerts:
            print("  ALERT:", a)
        if o_diff:
            print("--- OPENAPI DIFF ---")
            print(o_diff)
        print("STATS:", json.dumps(stats, ensure_ascii=False))
        return 2
    print("PATCH_SENTINEL: OK", json.dumps(stats, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    sys.exit(main())
