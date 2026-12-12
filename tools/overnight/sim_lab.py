#!/usr/bin/env python3
"""Continuous Simulator Hypothesis Lab powered by Astra 6.3 Persistent Fast.

Reads queued hypotheses from logs/live_insights/hypotheses_queue.jsonl (fed by
live_analyst.py AND the orchestrator), tests ONE hypothesis at a time inside an
isolated git worktree (/tmp/dats_sim_lab) against its clean HEAD on
`-profile live-finals-7x7-s8` (42..49 + unseen holdout 58..65, -workers 3), and
saves confirmed winning patches to logs/sim_lab/patches/<id>.patch + CONFIRMED.md.
"""
import argparse
import fcntl
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

REPO = Path("/Users/terwin/Documents/DatsGame")
LOGS = REPO / "logs"
QUEUE_FILE = LOGS / "live_insights" / "hypotheses_queue.jsonl"
LAB_DIR = LOGS / "sim_lab"
PATCH_DIR = LAB_DIR / "patches"
RESULTS_FILE = LAB_DIR / "results.jsonl"
CONFIRMED_MD = LAB_DIR / "CONFIRMED.md"
WORKTREE = Path("/tmp/dats_sim_lab")
LOCK_FILE = Path("/tmp/dats_sim_lab.lock")
CODEX_BIN = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"


def load_jsonl(path: Path):
    rows = []
    if path.exists():
        for line in path.read_text(encoding="utf-8").splitlines():
            line = line.strip()
            if line:
                try:
                    rows.append(json.loads(line))
                except Exception:
                    pass
    return rows


def append_jsonl(path: Path, obj: dict):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a", encoding="utf-8") as f:
        f.write(json.dumps(obj, ensure_ascii=False) + "\n")


def sync_worktree():
    head = subprocess.check_output(["git", "-C", str(REPO), "rev-parse", "HEAD"], text=True).strip()
    if WORKTREE.exists():
        # Clean reset to current main HEAD
        subprocess.run(["git", "-C", str(WORKTREE), "reset", "--hard", head], check=False, capture_output=True)
        subprocess.run(["git", "-C", str(WORKTREE), "clean", "-fd"], check=False, capture_output=True)
        cur = subprocess.run(["git", "-C", str(WORKTREE), "rev-parse", "HEAD"], capture_output=True, text=True)
        if cur.returncode == 0 and cur.stdout.strip() == head:
            return head
        subprocess.run(["git", "-C", str(REPO), "worktree", "remove", "--force", str(WORKTREE)], check=False, capture_output=True)
        shutil.rmtree(WORKTREE, ignore_errors=True)
    subprocess.run(["git", "-C", str(REPO), "worktree", "prune"], check=False, capture_output=True)
    subprocess.run(["git", "-C", str(REPO), "worktree", "add", "--detach", str(WORKTREE), head], check=True)
    return head


def next_pending():
    queue = load_jsonl(QUEUE_FILE)
    done_ids = {r.get("id") for r in load_jsonl(RESULTS_FILE) if r.get("id")}
    # Prioritize higher priority number first, then FIFO
    pending = [q for q in queue if q.get("id") not in done_ids]
    pending.sort(key=lambda q: (-int(q.get("priority", 5)), q.get("ts", "")))
    return pending[0] if pending else None


def run_hypothesis(item: dict):
    LAB_DIR.mkdir(parents=True, exist_ok=True)
    PATCH_DIR.mkdir(parents=True, exist_ok=True)
    head = sync_worktree()
    base_cache = LAB_DIR / f"base_7x7_s8_{head[:8]}.txt"
    hid = item["id"]
    out_md = LAB_DIR / f"{hid}_report.md"

    prompt = f"""Ты — автономный исследователь-экспериментатор Sim Lab команды MID_TEAM (**Astra 6.3 Persistent Fast**, `-s workspace-write`).
Ты работаешь в **изолированном git worktree `{WORKTREE}`** (база `main` HEAD `{head[:8]}`).
НИКОГДА не читай `.env` / `.env.openai`, не трогай живой `/Users/terwin/Documents/DatsGame/bin/bot` и не ходи в игровой API!

### Проверяемая гипотеза `{hid}` (источник: {item.get('source', 'orchestrator')})
- **Название:** {item.get('title', '')}
- **Описание / ТЗ:**
{item.get('spec', '')}

### Строгий протокол проверки (лимит: 1 чистая реализация + 1 доводка, <= 18 мин!)
0. До правок собери базу из чистого HEAD в изолированном worktree: `/opt/homebrew/bin/go build -o bin/sim.new ./cmd/sim && cp bin/sim.new bin/sim.base`. Установленный в основном репозитории `bin/sim` может ещё не поддерживать новый баланс.
1. Реализуй ТОЛЬКО эту гипотезу чисто и минимально в `{WORKTREE}` (+ целевой юнит/регрессионный тест, сохранив 18545 T323 и 18551 T566!).
2. Прогони проверки:
   - `/opt/homebrew/bin/gofmt -w cmd internal`
   - `/opt/homebrew/bin/go vet ./...`
   - `/opt/homebrew/bin/go test -race -count=1 ./internal/strategy ./internal/world ./internal/rules ./internal/game`
   - Бенчмарки семи мышей: `/opt/homebrew/bin/go test -run=^$ -bench='^(BenchmarkFullTickSevenMice911|BenchmarkFullTickSevenMice911Speed8|BenchmarkPlanSevenMice911)$' -benchtime=5x ./internal/strategy`. Проверь наличие всех трёх результатов и каждый строго **`< 15 ms/op`**.
3. Собери кандидата в том же worktree: `/opt/homebrew/bin/go build -o bin/sim.new ./cmd/sim`.
4. Прогони **честный парный A/B** кандидата `bin/sim.new` против базы `bin/sim.base` на **`-profile live-finals-7x7-s8 -diameter 823 -teams 70 -turns 900 -rounds 4 -workers 3 -timing=false`** (СТРОГО последовательно по одному запуску, чтобы не грузить RAM!):
   - Используй готовые блоки базы из `{base_cache}` для этого HEAD. Добавляй туда только недостающие блоки с указанием сидов.
   - Основной блок: `-seed 42` (`42..45`) и `-seed 46` (`46..49`).
   - Отложенный экзамен (ТОЛЬКО если кандидат выиграл `42..49`!): `-seed 58` (`58..61`) и `-seed 62` (`62..65`).
5. **Жёсткий вердикт (первая строка ответа СТРОГО `VERDICT: CONFIRMED` или `VERDICT: REJECTED`):**
   - `CONFIRMED` ТОЛЬКО если: `0` spawn, `0` invalid, `BenchmarkFullTickSevenMice911 < 15 ms/op`, `BenchmarkFullTickSevenMice911Speed8 < 15 ms/op`, `go test -race` PASS, И кандидат уверенно побеждает базу по **очкам и сданным монетам** на `42..49` И не проседает (или растёт!) на незнакомом экзамене `58..65`!
   - Иначе — `VERDICT: REJECTED` (и честно напиши в 3 строках, почему гипотеза не сработала).

Выведи таблицу `Base vs Candidate` по блокам `42..45`, `46..49`, `58..65` (очки / монеты / эвакуации / потери H/B/E/S/R / invalid), время каждого бенчмарка и список изменённых файлов.
"""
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
            "-s", "workspace-write",
            "-C", str(WORKTREE),
            "--skip-git-repo-check",
            "--ephemeral",
            "-o", str(out_md),
            "-",
        ]
        with open(prompt_path, "rb") as pin:
            res = subprocess.run(cmd, stdin=pin, capture_output=True, timeout=1200)
        body = out_md.read_text(encoding="utf-8").strip() if out_md.exists() else ""
        confirmed = res.returncode == 0 and "VERDICT: CONFIRMED" in body[:300]
        patch_path = ""
        if confirmed:
            # Stage untracked new test files too via intent-to-add so git diff captures everything cleanly
            subprocess.run(["git", "-C", str(WORKTREE), "add", "-N", "internal", "cmd", "configs", "testdata"], check=False, capture_output=True)
            diff_out = subprocess.check_output(["git", "-C", str(WORKTREE), "diff", "HEAD"], text=True)
            if diff_out.strip():
                pfile = PATCH_DIR / f"{hid}.patch"
                pfile.write_text(diff_out, encoding="utf-8")
                patch_path = str(pfile)
                with CONFIRMED_MD.open("a", encoding="utf-8") as cf:
                    cf.write(f"\n## [{time.strftime('%H:%M:%S')}] CONFIRMED `{hid}` · {item.get('title','')}\n")
                    cf.write(f"- Base HEAD: `{head[:8]}` · Patch: `{patch_path}` · Report: `{out_md}`\n\n")
                    cf.write(body + "\n\n---\n")
            else:
                confirmed = False
        append_jsonl(RESULTS_FILE, {
            "ts": time.strftime("%Y-%m-%dT%H:%M:%S"),
            "id": hid,
            "title": item.get("title", ""),
            "base_head": head[:8],
            "status": "CONFIRMED" if confirmed else "REJECTED",
            "patch": patch_path,
            "report": str(out_md),
            "rc": res.returncode,
        })
        print(f"[sim_lab] {hid} -> {'CONFIRMED' if confirmed else 'REJECTED'} (patch={patch_path or 'none'})", flush=True)
        return confirmed, out_md, patch_path
    finally:
        try:
            os.unlink(prompt_path)
        except OSError:
            pass


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    enq = sub.add_parser("enqueue")
    enq.add_argument("--id", required=True)
    enq.add_argument("--title", required=True)
    enq.add_argument("--spec", required=True)
    enq.add_argument("--source", default="orchestrator")
    enq.add_argument("--priority", type=int, default=5)

    sub.add_parser("list")
    rn = sub.add_parser("run-next")
    rn.add_argument("--watch", action="store_true")

    args = ap.parse_args()
    if args.cmd == "enqueue":
        append_jsonl(QUEUE_FILE, {
            "ts": time.strftime("%Y-%m-%dT%H:%M:%S"),
            "id": args.id,
            "title": args.title,
            "spec": args.spec,
            "source": args.source,
            "priority": args.priority,
        })
        print(f"Enqueued {args.id}: {args.title}")
        return

    if args.cmd == "list":
        done = {r["id"]: r["status"] for r in load_jsonl(RESULTS_FILE) if "id" in r}
        for q in load_jsonl(QUEUE_FILE):
            print(f"[{done.get(q['id'], 'PENDING'):9}] P{q.get('priority',5)} {q['id']} — {q['title']} ({q.get('source','')})")
        return

    if args.cmd == "run-next":
        LOCK_FILE.parent.mkdir(parents=True, exist_ok=True)
        with open(LOCK_FILE, "w") as lf:
            try:
                fcntl.flock(lf, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                print("[sim_lab] Another sim_lab run is already active; skipping.")
                return
            while True:
                item = next_pending()
                if not item:
                    print("[sim_lab] No pending hypotheses in queue.")
                    if not args.watch:
                        return
                    time.sleep(60)
                    continue
                run_hypothesis(item)
                if not args.watch:
                    return
                time.sleep(15)


if __name__ == "__main__":
    main()
