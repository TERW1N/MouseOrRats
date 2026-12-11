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
PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 8765

LIVE_INJECT = r"""
// === LIVE STREAM OVERLAY (injected by tools/live_viewer.py) ===
(() => {
  const bar = document.createElement("div");
  bar.id = "liveBar";
  bar.style.cssText = "position:fixed;bottom:14px;left:14px;z-index:9999;display:flex;align-items:center;gap:10px;padding:7px 12px;border-radius:10px;background:rgba(16,22,26,.92);border:1px solid rgba(151,237,208,.35);color:#dce8e5;font:12px/1.3 ui-monospace,SFMono-Regular,Menlo,monospace;box-shadow:0 6px 20px rgba(0,0,0,.45);backdrop-filter:blur(6px);flex-wrap:wrap;max-width:calc(100vw - 340px)";
  bar.innerHTML = `
    <button id="lvToggle" style="cursor:pointer;border:none;border-radius:6px;padding:4px 9px;font:inherit;font-weight:700;background:#1f6f54;color:#d8fff1">● LIVE</button>
    <select id="lvFile" style="background:#0f171b;color:#dce8e5;border:1px solid #35474e;border-radius:6px;padding:3px 6px;font:inherit;max-width:240px"></select>
    <label style="display:flex;align-items:center;gap:4px;cursor:pointer"><input id="lvFollow" type="checkbox" checked> Follow</label>
    <label style="display:flex;align-items:center;gap:4px;cursor:pointer"><input id="lvAutoCenter" type="checkbox"> Lock Cam</label>
    <label style="display:flex;align-items:center;gap:4px;cursor:pointer"><input id="lvAutoRound" type="checkbox" checked> Auto-Round</label>
    <span id="lvStat" style="color:#97edd0">connecting…</span>
  `;
  document.body.appendChild(bar);

  let liveOn = true;
  let currentFile = "";
  let byteOffset = 0;
  let byTurn = new Map();
  let firstCentered = false;
  let polling = false;

  const lvToggle = document.getElementById("lvToggle");
  const lvFile = document.getElementById("lvFile");
  const lvFollow = document.getElementById("lvFollow");
  const lvAutoCenter = document.getElementById("lvAutoCenter");
  const lvAutoRound = document.getElementById("lvAutoRound");
  const lvStat = document.getElementById("lvStat");

  lvToggle.onclick = () => {
    liveOn = !liveOn;
    lvToggle.textContent = liveOn ? "● LIVE" : "○ PAUSED";
    lvToggle.style.background = liveOn ? "#1f6f54" : "#444c52";
    if (liveOn) pollOnce();
  };

  lvFile.onchange = () => {
    lvAutoRound.checked = false;
    switchFile(lvFile.value);
  };

  // If user manually drags slider backward, pause Follow so they can inspect history
  el("slider").addEventListener("input", () => {
    if (Number(el("slider").value) < frames.length - 1) lvFollow.checked = false;
  });
  el("prev").addEventListener("click", () => { lvFollow.checked = false; });

  function resetStream(fname) {
    currentFile = fname;
    byteOffset = 0;
    byTurn = new Map();
    frames = [];
    index = -1;
    memory = null;
    priorRound = null;
    firstCentered = false;
    el("empty").hidden = true;
    el("filename").classList.remove("issue");
    el("filename").textContent = "LIVE · " + fname;
  }

  async function switchFile(fname) {
    if (!fname) return;
    pause();
    resetStream(fname);
    await pullChunk();
  }

  function ingestLines(text) {
    let added = 0, updatedLast = false;
    for (const line of text.split(/\r?\n/)) {
      if (!line.trim()) continue;
      let r;
      try { r = JSON.parse(line); } catch { continue; }
      const a = r.rawResp;
      const good = r.httpStatus >= 200 && r.httpStatus < 300 && !r.parseErr && !r.debug?.error;
      const isArena = r.kind === "arena" && good && a && typeof a === "object" && typeof a.roundId === "string";
      const id = isArena ? a.roundId : r.roundId;
      const turn = isArena ? a.turnNo : r.turnNo;
      if (id == null || turn == null) continue;
      const k = JSON.stringify([id, turn]);
      if (!byTurn.has(k)) {
        byTurn.set(k, {id, turn, keys: new Set(), warnings: [], paths: [], debug: {}});
      }
      const f = byTurn.get(k);
      for (const u of r.unknownKeys || []) f.keys.add(u);
      if (r.parseErr) f.warnings.push(r.kind + " · " + r.parseErr);
      if (r.debug?.error) f.warnings.push(r.kind + " · " + r.debug.error);
      if (isArena) {
        if (!f.arena) {
          frames.push(f);
          added++;
        }
        f.arena = a;
        f.ts = Date.parse(r.ts);
        f.rtt = r.latencyMs;
      }
      if (r.kind === "move" && r.rawReq?.mice) {
        f.paths = r.rawReq.mice;
        if (frames.length && frames[frames.length - 1] === f) updatedLast = true;
      }
      if (r.kind === "tick_summary") {
        f.debug = r.debug || {};
        f.warnings.push(...(f.debug.warnings || []));
        if (frames.length && frames[frames.length - 1] === f) updatedLast = true;
      }
    }
    return {added, updatedLast};
  }

  async function pullChunk() {
    if (!currentFile) return;
    const res = await fetch(`/api/chunk?file=${encodeURIComponent(currentFile)}&offset=${byteOffset}`);
    if (!res.ok) return;
    const data = await res.json();
    if (data.reset) {
      resetStream(currentFile);
      return pullChunk();
    }
    byteOffset = data.offset;
    if (data.text) {
      const {added, updatedLast} = ingestLines(data.text);
      if (frames.length > 0) {
        if (!firstCentered) {
          show(frames.length - 1);
          center();
          firstCentered = true;
        } else if (lvFollow.checked) {
          if (added > 0) {
            show(frames.length - 1);
            if (lvAutoCenter.checked) center();
          } else if (updatedLast && index === frames.length - 1) {
            sidebar(frames[index]);
            draw();
          }
        } else {
          controls();
        }
      }
    }
  }

  async function pollOnce() {
    if (polling) return;
    polling = true;
    try {
      const res = await fetch("/api/status");
      if (!res.ok) return;
      const st = await res.json();
      const prevSel = lvFile.value;
      const names = st.files || [];
      if (names.join("|") !== Array.from(lvFile.options).map(o => o.value).join("|")) {
        lvFile.innerHTML = names.map(n => `<option value="${n}">${n}</option>`).join("");
        if (currentFile && names.includes(currentFile)) lvFile.value = currentFile;
      }
      const newest = names[0] || "";
      if (!currentFile && newest) {
        lvFile.value = newest;
        await switchFile(newest);
      } else if (lvAutoRound.checked && newest && newest !== currentFile) {
        lvFile.value = newest;
        await switchFile(newest);
      } else if (currentFile) {
        await pullChunk();
      }
      if (st.summary) {
        const s = st.summary;
        lvStat.textContent = `turn ${s.turnNo} · dist ${Math.round(s.minDistToCenter || 0)} · cells ${s.knownCells} · traps ${s.knownTraps} · coins ${s.coinsCarried}/${s.coinsDelivered} · trips ${s.trips} · rtt ${Math.round(s.rttP95Ms || 0)}ms`;
      } else if (frames.length) {
        const last = frames[frames.length - 1];
        lvStat.textContent = `turn ${last.turn} · frames ${frames.length}`;
      }
    } catch (err) {
      lvStat.textContent = "poll error: " + err.message;
    } finally {
      polling = false;
    }
  }

  setInterval(() => { if (liveOn) pollOnce(); }, 1000);
  pollOnce();
})();
"""


def list_jsonl_files():
    if not LOGS_DIR.is_dir():
        return []
    files = sorted(
        LOGS_DIR.glob("*.jsonl"),
        key=lambda p: p.stat().st_mtime,
        reverse=True,
    )
    return [p.name for p in files]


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
            html = VIEWER_HTML.read_text(encoding="utf-8")
            idx = html.rfind("</script>")
            if idx != -1:
                html = html[:idx] + LIVE_INJECT + "\n" + html[idx:]
            raw = html.encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return

        if parsed.path == "/api/status":
            summary = None
            sp = LOGS_DIR / "live_summary.json"
            if sp.is_file():
                try:
                    summary = json.loads(sp.read_text(encoding="utf-8"))
                except Exception:
                    summary = None
            self.send_json({"files": list_jsonl_files(), "summary": summary})
            return

        if parsed.path == "/api/chunk":
            qs = parse_qs(parsed.query)
            fname = os.path.basename((qs.get("file") or [""])[0])
            offset = int((qs.get("offset") or ["0"])[0] or "0")
            fpath = LOGS_DIR / fname
            if not fname.endswith(".jsonl") or not fpath.is_file():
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
    server = ThreadingHTTPServer(("127.0.0.1", PORT), Handler)
    print(f"Live viewer listening at http://127.0.0.1:{PORT}/", flush=True)
    server.serve_forever()
