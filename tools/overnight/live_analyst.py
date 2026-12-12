#!/usr/bin/env python3
"""Continuous Live-Log Analyst powered by Astra 6.3 Persistent Fast (read-only).

Detects newly completed live .jsonl rounds, matches each round against
logs/deploy_history.jsonl (tagging PURE vs MIXED model version), invokes
Astra 6.3 Persistent Fast (read-only) with full codebase + previous insight
context, and writes crisp insights to logs/live_insights/<round>.md & LATEST.md.
"""
import argparse
import glob
import json
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path

REPO = Path("/Users/terwin/Documents/DatsGame")
LOGS = REPO / "logs"
OUT_DIR = LOGS / "live_insights"
STATE_FILE = LOGS / "live_analyst_state.json"
HISTORY_FILE = LOGS / "deploy_history.jsonl"
CODEX_BIN = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"


def load_json(path: Path, default):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception:
        return default


def load_history():
    rows = []
    if HISTORY_FILE.exists():
        for line in HISTORY_FILE.read_text(encoding="utf-8").splitlines():
            line = line.strip()
            if line:
                try:
                    rows.append(json.loads(line))
                except Exception:
                    pass
    rows.sort(key=lambda r: r.get("epoch", 0))
    return rows


def round_bounds(jsonl_path: Path):
    first_ts, last_ts, max_turn, round_id, max_mice, delivered, evacs = None, None, 0, "", 0, 0, 0
    st = jsonl_path.stat()
    try:
        with jsonl_path.open("r", encoding="utf-8", errors="ignore") as f:
            for line in f:
                if '"kind":"arena"' in line or '"kind":"tick_summary"' in line:
                    try:
                        row = json.loads(line)
                    except Exception:
                        continue
                    t = row.get("turnNo") or 0
                    if t > max_turn:
                        max_turn = t
                    if not round_id and row.get("roundId"):
                        round_id = row["roundId"]
                    if row.get("kind") == "arena":
                        resp = row.get("rawResp") or {}
                        mice = resp.get("mice") or []
                        if len(mice) > max_mice:
                            max_mice = len(mice)
                    elif row.get("kind") == "tick_summary":
                        dbg = row.get("debug") or {}
                        c = dbg.get("coinsDelivered") or 0
                        if c > delivered:
                            delivered = c
    except Exception:
        pass
    # Infer start/end epoch from mtime and max_turn (~1.5s/turn)
    end_ep = st.st_mtime
    start_ep = end_ep - max(60.0, max_turn * 1.5)
    return {
        "file": str(jsonl_path),
        "name": jsonl_path.name,
        "round_id": round_id or jsonl_path.name.split("_")[0],
        "max_turn": max_turn,
        "max_mice": max_mice,
        "delivered": delivered,
        "start_ep": start_ep,
        "end_ep": end_ep,
        "size_mb": round(st.st_size / 1_000_000, 2),
    }


def match_version(info, history):
    if not history:
        return "unknown", "unknown", "unknown"
    start_ep, end_ep = info["start_ep"], info["end_ep"]
    start_ver = history[0]
    for h in history:
        if h.get("epoch", 0) <= start_ep:
            start_ver = h
    end_ver = history[0]
    for h in history:
        if h.get("epoch", 0) <= end_ep:
            end_ver = h
    if start_ver["version"] == end_ver["version"] and start_ver.get("git_sha") == end_ver.get("git_sha"):
        return end_ver["version"], end_ver.get("git_sha", ""), "PURE"
    return f"{start_ver['version']}->{end_ver['version']}", f"{start_ver.get('git_sha','')}->{end_ver.get('git_sha','')}", "MIXED"


def find_new_completed(state):
    live = load_json(LOGS / "live_summary.json", {})
    active_round = live.get("roundId", "")
    done = set(state.get("analyzed_files", []))
    now = time.time()
    candidates = []
    for p in sorted(glob.glob(str(LOGS / "[0-9]*.jsonl")), key=os.path.getmtime):
        path = Path(p)
        if path.name in done:
            continue
        age = now - path.stat().st_mtime
        rid = path.name.split("_")[0]
        if rid == active_round and age < 90:
            continue
        if age < 45:
            continue
        if path.stat().st_size < 100_000:
            continue
        candidates.append(path)
    return candidates


def run_analyst(path: Path, info, version, sha, purity):
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    prev_latest = ""
    latest_file = OUT_DIR / "LATEST.md"
    if latest_file.exists():
        prev_latest = latest_file.read_text(encoding="utf-8")[:2000]

    prompt = f"""Ты — постоянный Live-Log аналитик команды MID_TEAM (Astra 6.3 Persistent Fast, `-s read-only`, `.env` и `.env.openai` НЕ читай!).

Только что завершился живой раунд:
- Файл: `{info['file']}` ({info['size_mb']} MB)
- Round ID: `{info['round_id']}` | Ходов: `{info['max_turn']}` | Макс. мышей: `{info['max_mice']}`
- Работавшая модель мышек: **`{version}`** (`git {sha}`, чистота раунда: **`{purity}`** — если MIXED, чётко разделяй ходы до и после переключения!).
- Предыдущие выводы (`LATEST.md`):
{prev_latest or "(нет предыдущих записей)"}

Проанализируй этот лог скриптом на Python В СВЯЗКЕ С ТЕКУЩИМ КОДОМ (`internal/strategy/`, `internal/world/`, `internal/rules/`) и ответь СТРОГО В ФОРМАТЕ <= 240 слов:
1. **Факты раунда (`{info['round_id']}`, `{version}`, `{purity}`):** доставки/монеты, `minDist`, число смертей по причинам (люк/шар/враг/спавн), `ловушки/смерть`, сколько монет выпало и от чего.
2. **Почему мы УМИРАЛИ (топ-2 корневые причины с точными ходами и строками кода!)** — что конкретно сломалось или не сработало в `{version}`?
3. **Почему мы ВЫЖИВАЛИ / ПРОДВИГАЛИСЬ (топ-1..2 работающих паттерна!)** — за счёт чего лучшие мыши раунда прошли глубже всех или выжили (сыр, кепка, `OwnSafe`, обход)?
4. **Топ-2 конкретные проверяемые гипотезы для оркестратора** (с точной привязкой к коду и оценкой влияния на доставки; НЕ предлагать микро-костыли на 1 случай!). В самом конце добавь 1–2 машиночитаемые строки строго вида:
`HYPOTHESIS: <короткий заголовок> | <конкретное изменение в коде и критерий проверки>`
"""
    safe_ver = version.replace("->", "_to_").replace("/", "_")
    out_md = OUT_DIR / f"{info['round_id']}_{safe_ver}.md"
    with tempfile.NamedTemporaryFile("w", suffix=".md", delete=False, encoding="utf-8") as tf:
        tf.write(prompt)
        prompt_path = tf.name
    try:
        cmd = [
            CODEX_BIN, "exec",
            "-m", "gpt-6.3-astra",
            "-c", "model_reasoning_effort=persistent",
            "-c", "service_tier=fast",
            "-c", "approval_policy=never",
            "-s", "read-only",
            "-C", str(REPO),
            "--skip-git-repo-check",
            "--ephemeral",
            "-o", str(out_md),
            "-",
        ]
        with open(prompt_path, "rb") as pin:
            res = subprocess.run(cmd, stdin=pin, capture_output=True, timeout=360)
        if res.returncode != 0 or not out_md.exists() or out_md.stat().st_size == 0:
            err = (res.stderr or res.stdout).decode("utf-8", errors="ignore")[-400:]
            raise RuntimeError(f"codex analyst failed (rc={res.returncode}): {err}")
        body = out_md.read_text(encoding="utf-8").strip()
        header = f"# Live Insight · {info['round_id']} · {version} ({purity}, {sha})\n_Analyzed at {time.strftime('%Y-%m-%d %H:%M:%S')}_\n\n"
        full = header + body + "\n"
        out_md.write_text(full, encoding="utf-8")
        latest_file.write_text(full, encoding="utf-8")
        with (OUT_DIR / "feed.jsonl").open("a", encoding="utf-8") as ff:
            ff.write(json.dumps({
                "ts": time.strftime("%Y-%m-%dT%H:%M:%S"),
                "round_id": info["round_id"],
                "file": info["name"],
                "version": version,
                "sha": sha,
                "purity": purity,
                "max_turn": info["max_turn"],
                "max_mice": info["max_mice"],
                "report": str(out_md),
            }, ensure_ascii=False) + "\n")
        qfile = OUT_DIR / "hypotheses_queue.jsonl"
        h_idx = 0
        for line in body.splitlines():
            s = line.strip()
            if s.upper().startswith("HYPOTHESIS:"):
                payload = s.split(":", 1)[1].strip()
                title, spec = (payload.split("|", 1) + [""])[:2]
                h_idx += 1
                with qfile.open("a", encoding="utf-8") as qf:
                    qf.write(json.dumps({
                        "ts": time.strftime("%Y-%m-%dT%H:%M:%S"),
                        "id": f"live_{info['round_id'].split('-')[0]}_h{h_idx}",
                        "title": title.strip()[:120],
                        "spec": (spec.strip() or title.strip()) + f"\n(Источник: живой раунд {info['round_id']}, модель {version} {purity}, полный разбор в {out_md})",
                        "source": f"live_analyst:{info['round_id']}",
                        "priority": 7,
                    }, ensure_ascii=False) + "\n")
        return out_md, full
    finally:
        try:
            os.unlink(prompt_path)
        except OSError:
            pass


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--once", action="store_true", help="Analyze latest unanalyzed completed round and exit")
    ap.add_argument("--bootstrap-skip-old", action="store_true", help="Mark rounds before 18555 as already analyzed")
    ap.add_argument("--watch", action="store_true", help="Run continuously polling every 60s")
    args = ap.parse_args()

    state = load_json(STATE_FILE, {"analyzed_files": []})
    if args.bootstrap_skip_old:
        done = set(state.get("analyzed_files", []))
        for p in sorted(glob.glob(str(LOGS / "[0-9]*.jsonl"))):
            name = Path(p).name
            rid = name.split("-")[0]
            if rid.isdigit() and int(rid) < 18555:
                done.add(name)
        state["analyzed_files"] = sorted(done)
        STATE_FILE.write_text(json.dumps(state, indent=2), encoding="utf-8")
        print(f"Bootstrapped state: skipped {len(done)} older logs (<18555).")
        if not args.once and not args.watch:
            return

    while True:
        state = load_json(STATE_FILE, {"analyzed_files": []})
        history = load_history()
        cands = find_new_completed(state)
        if cands:
            # Always analyze the newest completed round first to stay fresh
            target = cands[-1]
            info = round_bounds(target)
            ver, sha, purity = match_version(info, history)
            print(f"[live_analyst] Analyzing {target.name} ({ver}, {purity})...", flush=True)
            out_md, full = run_analyst(target, info, ver, sha, purity)
            # Mark analyzed (and skip older queued ones only if we already processed target)
            done = set(state.get("analyzed_files", []))
            done.add(target.name)
            state["analyzed_files"] = sorted(done)
            STATE_FILE.write_text(json.dumps(state, indent=2), encoding="utf-8")
            print(f"[live_analyst] DONE -> {out_md}", flush=True)
            print(full, flush=True)
        else:
            print("[live_analyst] No new completed rounds yet.", flush=True)
        if not args.watch:
            break
        time.sleep(60)


if __name__ == "__main__":
    main()
