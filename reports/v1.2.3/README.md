# V1.2.3 Release Report — Spawn-Room Self-Walling Fix, Adaptive POST Deadline & 2-Turn Loop Breaker

- **Spec:** [docs/SPEC_V1_2_3.md](../../docs/SPEC_V1_2_3.md) (reviewed by **Astra 6.2 Ultra**, implemented by **Astra 6.2 Max**)
- **Date:** 2026-12-12 01:52 MSK

## Key Changes
1. **3-State Spawn Lifecycle (`SpawnUnknown / SpawnInside / SpawnOutside`) & Unified Step Predicate (`CanMouseStep`):**
   - Eliminated the `Spawn → Floor → Spawn` self-walling bug inside `3×3` spawn rooms (`18524` `T722`/`T877`, `18525` `54` spawn deaths including `T298–318`).
   - Kept a single reverse `FlatNav.wave` (`< 15 ms` budget intact) while routing `SpawnInside` mice out via `localSearch` toward real exterior cells (`Kind != Spawn && nav.distance < unreachable`) without starving narrow-door queues.
   - Strict authoritative `game.Spawn` marking only (confirmed spawn starts, `took spawn damage`, `cannot enter respawn room`); zero blind auto-painting.
   - `SpawnOutside` mice are strictly forbidden from re-entering any spawn room (including their own `SpawnGroup`) in both planner and `rules.ValidateAndSanitize`.
2. **Adaptive `POST /move` Budget (`internal/runner/runner.go`, `internal/api/limiter.go`):**
   - Replaced cold `GET /arena` `raw.Latency` subtraction (`1370ms` spike on `18525 T1`) with warm `POST /move` p95 RTT + `PostMoveDelay()` token wait reserve; skips early `/api/logs` under tight deadlines so `POST /move` lands on time even on steady `300ms` links.
   - Improved `fallback()` to use `CanMouseStep` and prefer exiting spawn toward center.
3. **2-Turn Ping-Pong Loop Detector (`internal/strategy/routes.go`):**
   - Breaks zero-progress `A → B → A → B` loops (`18522 T146–154`) while preserving single-turn ball dodges (`A → B → A`).

## Verification Gate
- `gofmt -w cmd internal` & `go vet ./...`: **PASS**
- `go test -race -count=1 ./...`: **174/174 tests PASS** (all 11 packages), including:
  - `18524/T722` narrow-door gap: **5/5** mice exit in **3 turns**, 100 HP.
  - `18525` unmarked back-cells: **5/5** mice exit in **4 turns**, 100 HP.
  - Shared-door two-mouse test (`SpawnInside` exits via `Floor → Spawn → Floor`, `SpawnOutside` blocked by planner & validator).
  - Cold `T1` (`1370ms`) gives planner `1.15s`; sustained `300ms` RTT + `80ms` limiter skips `/logs` and sends `POST /move` on time.
  - `18522` `A→B→A→B` loop broken, single `A→B→A` dodge preserved.
- Benchmarks (`< 15 ms` limit):
  - `BenchmarkPlanFiveMice911`: **`10.45 ms/op`**
  - `BenchmarkChangingMapFiveMiceEnemies911`: **`12.03 ms/op`**

## Paired A/B (`-profile live -diameter 823 -teams 70 -turns 900 -seed 42 -rounds 4 -workers 4`)

| Version | Total Score | Coins Delivered | Evacuations | Tournament Pts | Losses (H/B/E/S/R) | Invalid Moves |
|---|---:|---:|---:|---:|---|---:|
| **V1.2.2** (`bin/sim`) | 3336 | 228 | 48 | 600 (4/4 1st) | 43 / 16 / 1 / **0** / 10 | 0 |
| **V1.2.3** (`bin/sim.new`) | **3672 (+336)** | **251 (+23)** | **54 (+6)** | **600 (4/4 1st)** | **31 / 9 / 2 / 0 / 6** | **0** |
