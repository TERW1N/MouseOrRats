#!/usr/bin/env python3
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

ROOT = Path(__file__).resolve().parent.parent
LOGS_DIR = ROOT / "logs"
VIEWER_HTML = ROOT / "tools" / "viewer.html"

LIVE_INJECT = r"""
// === LIVE STREAM OVERLAY (injected by tools/live_viewer.py) ===
(() => {
  const bar = document.createElement("div");
  bar.id = "liveBar";
  bar.innerHTML = `
    <button id="lvToggle" aria-pressed="true" title="Приостановить загрузку данных">● LIVE</button>
    <select id="lvFile" aria-label="Запись раунда"></select>
    <label class="check" title="Переходить к последнему ходу после обновления"><input id="lvFollow" type="checkbox" checked>За ходом</label>
    <label class="check" title="Открывать новые раунды автоматически"><input id="lvAutoRound" type="checkbox" checked>Автораунд</label>
    <span id="lvStat" role="status">Подключение…</span>
  `;
  el("liveSlot").append(bar);
  const lvToggle = el("lvToggle"), lvFile = el("lvFile"), lvStat = el("lvStat");
  const lvFollow = el("lvFollow"), lvAutoRound = el("lvAutoRound");
  let liveOn = true, currentFile = "", byteOffset = 0, byTurn = new Map(), polling = false;

  function statusText(text, error = false) {
    lvStat.textContent = text;
    lvStat.title = text;
    lvStat.classList.toggle("issue",error);
  }
  function setLive(on) {
    liveOn = on;
    lvToggle.textContent = on ? "● LIVE" : "○ Пауза";
    lvToggle.setAttribute("aria-pressed",String(on));
    lvToggle.title = on ? "Приостановить загрузку данных" : "Вернуться к трансляции";
  }
  function deployBadge(deploy) {
    const badge = el("deploy");
    badge.hidden = !deploy?.version && !deploy?.git_sha;
    badge.textContent = deploy?.version || deploy?.git_sha?.slice(0,8) || "";
    badge.title = ["Сейчас запущено",deploy?.version,deploy?.git_sha].filter(Boolean).join(" · ");
  }
  onLocalFile = () => {
    setLive(false);
    lvFile.selectedIndex = -1;
    lvFollow.checked = false;
    currentFile = "";
    byTurn = new Map();
    liveSummary = null;
    deployBadge(null);
    statusText("Локальный файл");
  };
  onInspect = () => { lvFollow.checked = false; };
  lvToggle.onclick = () => {
    setLive(!liveOn);
    if (!liveOn) {
      loading++; // Ignore an in-flight chunk even if it finishes after pause.
      statusText("Пауза");
      return;
    }
    if (!currentFile) {
      lvAutoRound.checked = lvFollow.checked = true;
      statusText("Подключение…");
    }
    pollOnce();
  };
  lvFollow.onchange = () => {
    if (lvFollow.checked && currentFile && frames.length) {
      pause();
      show(frames.length-1);
    }
  };
  lvAutoRound.onchange = () => { if (liveOn && lvAutoRound.checked) pollOnce(); };
  lvFile.onchange = () => {
    lvAutoRound.checked = false;
    switchFile(lvFile.value).catch(err => statusText(err.message,true));
  };

  function resetStream(fname) {
    loading++;
    currentFile = fname;
    byteOffset = 0;
    byTurn = new Map();
    liveSummary = null;
    resetView([],"");
    el("emptyTitle").textContent = "Ожидание арены";
    el("emptyHint").textContent = fname;
    statusText("Загрузка…");
  }
  async function switchFile(fname) {
    if (!fname) return;
    resetStream(fname);
    lvFile.value = fname;
    await pullChunk();
  }

  function ingestLines(text) {
    let added = 0, updatedLast = false, rebuildAt = Infinity;
    for (const line of text.split(/\r?\n/)) {
      if (!line.trim()) continue;
      let r;
      try { r = JSON.parse(line); } catch { continue; }
      const n = frames.length;
      const f = ingestExchange(r,byTurn,frames);
      if (!f) continue;
      if (frames.length > n) added++;
      if (f.frameNo < 0 || f.frameNo > index || !memory) continue;
      // An arena can be displayed before this tick's log, move or debug response.
      // Incorporate those in place. Only older corrections require a replay.
      if (f.frameNo < index || r.kind === "arena") rebuildAt = Math.min(rebuildAt,f.frameNo);
      if (priorRound !== f.id) continue;
      if (r.kind === "logs") applyLogTraps(f,memory);
      if (r.kind === "arena" && f.arena) rememberEvacuationCells(f,memory);
      if (frames[index] === f) {
        updatedLast = true;
        if (r.kind === "tick_summary") rememberDebug(f,memory);
        if (r.httpStatus === 429) memory.n429++;
        if (r.httpStatus && Number.isFinite(r.latencyMs)) memory.rtts.push(r.latencyMs);
        for (const k of f.keys) memory.keys.add(k);
      }
    }
    return {added,updatedLast,rebuildAt};
  }

  async function pullChunk() {
    if (!currentFile) return;
    // A manual file selection may overlap a timer tick at the same offset.
    const seq = loading, file = currentFile, offset = byteOffset;
    const res = await fetch("/api/chunk?file="+encodeURIComponent(file)+"&offset="+offset);
    if (seq !== loading || offset !== byteOffset) return;
    if (!res.ok) throw Error("Чанк · HTTP "+res.status);
    const data = await res.json();
    if (seq !== loading || offset !== byteOffset) return;
    if (data.reset) {
      resetStream(file);
      return pullChunk();
    }
    if (data.text) {
      const {added,updatedLast,rebuildAt} = ingestLines(data.text);
      byteOffset = data.offset;
      if (frames.length) {
        el("empty").hidden = true;
        if (updatedLast || rebuildAt <= index) clearCheckpoints(Math.min(index,rebuildAt));
        const next = index < 0 || (lvFollow.checked && added) ? frames.length-1 : index;
        if (rebuildAt <= index || next !== index) show(next,rebuildAt <= index);
        else if (updatedLast) {
          sidebar(frames[index]);
          invalidate();
        } else if (added) summary(frames[index]);
        controls();
      }
    }
    const last = frames[frames.length-1];
    statusText(last ? "T"+last.turn+" · "+frames.length+" кадр." : "Жду арену");
  }

  function updateFiles(names) {
    const changed = names.length !== lvFile.options.length ||
      names.some((n,i) => n !== lvFile.options[i].value);
    if (!changed) return;
    const options = names.map(name => {
      const match = /^(.*?)_\d{8}T(\d{2})(\d{2})(\d{2})/.exec(name);
      const label = match ? match[1]+" · "+match[2]+":"+match[3]+":"+match[4]+"Z" : name;
      const option = new Option(label,name);
      option.title = name;
      return option;
    });
    lvFile.replaceChildren(...options);
    if (currentFile) lvFile.value = currentFile;
  }
  async function pollOnce() {
    if (polling || !liveOn) return;
    polling = true;
    let seq = loading;
    try {
      const res = await fetch("/api/live/status");
      if (seq !== loading) return;
      if (!res.ok) throw Error("Статус · HTTP "+res.status);
      const st = await res.json();
      if (seq !== loading) return;
      deployBadge(st.deploy);
      const names = st.files || [], newest = names[0];
      updateFiles(names);
      if (newest && (!currentFile || (lvAutoRound.checked && newest !== currentFile))) {
        resetStream(newest);
        lvFile.value = newest;
        seq = loading;
      }
      if (!currentFile) {
        statusText("Нет раундов");
        return;
      }
      liveSummary = currentFile === newest ? st.summary : null;
      await pullChunk();
      if (seq === loading && frames.length && index === frames.length-1) summary(frames[index]);
    } catch (err) {
      if (seq === loading) statusText(err.message,true);
    } finally {
      polling = false;
    }
  }
  setInterval(pollOnce,1000);
  pollOnce();
})();
"""


def list_jsonl_files():
    if not LOGS_DIR.is_dir():
        return []
    files = []
    for path in LOGS_DIR.glob("*.jsonl"):
        # The supervisor writes other JSONL files between rounds.
        if path.stem in {"deploy_history", "overnight_rounds", "rd_cycles"} or path.name.startswith("lobby_"):
            continue
        try:
            if path.is_file() and not path.is_symlink():
                files.append((path.stat().st_mtime_ns, path.name))
        except OSError:
            continue
    return [name for _, name in sorted(files, reverse=True)]


def read_object(name):
    try:
        data = json.loads((LOGS_DIR / name).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def live_status():
    meta = read_object("bot_deploy_meta.json") or {}
    deploy = {k: meta[k] for k in ("version", "git_sha") if isinstance(meta.get(k), str)}
    return {"files": list_jsonl_files(), "summary": read_object("live_summary.json"), "deploy": deploy or None}


def render_html():
    html = VIEWER_HTML.read_text(encoding="utf-8")
    before, closing, after = html.rpartition("</script>")
    return before + LIVE_INJECT + "\n" + closing + after if closing else html


class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        return

    def send_json(self, obj, status=200):
        raw = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        parsed = urlparse(self.path)
        if parsed.path in ("/", "/viewer.html"):
            raw = render_html().encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return

        if parsed.path in ("/api/status", "/api/live/status"):
            self.send_json(live_status())
            return

        if parsed.path == "/api/chunk":
            qs = parse_qs(parsed.query)
            fname = os.path.basename((qs.get("file") or [""])[0])
            try:
                offset = int((qs.get("offset") or ["0"])[0] or "0")
                if offset < 0:
                    raise ValueError
            except ValueError:
                self.send_json({"error": "invalid offset"}, status=400)
                return
            fpath = LOGS_DIR / fname
            if not fname.endswith(".jsonl") or fpath.is_symlink() or not fpath.is_file():
                self.send_json({"error": "file not found"}, status=404)
                return
            size = fpath.stat().st_size
            if offset > size:
                self.send_json({"reset": True, "offset": 0, "text": ""})
                return
            with fpath.open("rb") as f:
                f.seek(offset)
                chunk = f.read(size - offset)
            nl = chunk.rfind(b"\n")
            if nl == -1:
                self.send_json({"offset": offset, "text": ""})
                return
            complete = chunk[: nl + 1]
            self.send_json(
                {
                    "offset": offset + len(complete),
                    "text": complete.decode("utf-8", errors="replace"),
                }
            )
            return

        self.send_response(404)
        self.end_headers()


if __name__ == "__main__":
    PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 8765
    server = ThreadingHTTPServer(("127.0.0.1", PORT), Handler)
    print(f"Live viewer listening at http://127.0.0.1:{PORT}/", flush=True)
    server.serve_forever()
