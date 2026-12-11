# V1.2.4 Release Report — Reused-UUID Respawn Reset, Live Spawn-Damage Parsing & `W ? W` Magnet Fix (`4009` pts!)

- **Spec:** [docs/SPEC_V1_2_4.md](../../docs/SPEC_V1_2_4.md) (reviewed by **Astra 6.2 Ultra**, implemented by **Astra 6.2 Max**)
- **Date:** 2026-12-12 02:15 MSK

## Key Changes
1. **Reused-UUID Respawn Reset & Live Log Parsing (`internal/world/tracker.go`, `internal/world/geometry.go`):**
   - Resets `MouseSpawn`, `MouseSpawnGroup`, `MouseSpawnStart` (and updates `Expedition.Number`/`StartTurn`) on `0 → k` squad respawn, individual absent-ID return, or confirmed `respawned ... in respawn room` server log (binding `tripStartAt` to server `when`, handling the `-97ms` lead vs `ObservedAt - RTT` observed on `18528 T345`).
   - Does NOT falsely reset outside mice walking along the rim (`18528 f94d84` 28-cell rim walk preserved as `SpawnOutside`).
   - Matches BOTH live `"took 10 spawn damage for overstaying (HP 90)"` and sim `"took spawn damage"` (`strings.Contains(msg, "spawn damage")`), while preserving subsequent confirmed exits and deferring `MouseSpawn` mutations when trip boundaries are ambiguous.
2. **Eliminated the `W ? W` Wall-Shadow Magnet (`internal/strategy/gridnav.go`, `prefix.go`, `planner.go`, `routes.go`):**
   - Raised `bucketCount = 1024` (retaining zero-alloc `[:0]` slice clearing) and `pinchUnknownCost = 650` (`650 + 300 = 950 < 1024` safe for Dial's buckets).
   - Replaced fragile `% trapPenalty` / `/ trapPenalty * trapPenalty` arithmetic with clean `baseCost(i)` everywhere — including **`bypassWaypoint` (`prefix.go:301`)**, which previously scored `# ? #` wall shadows as cheap `+3` fog!
   - Separately A/B-tested `fogCost = 13` vs `fogCost = 15`: **`fogCost = 13`** won decisively (`4009` vs `2963` pts, `600` vs `508` tournament pts) while passing the real replayed `18525 T491` courier bypass test!

## Verification Gate
- `gofmt -w cmd internal` & `go vet ./...`: **PASS**
- `go test -race -count=1 ./...`: **100% PASS** (all 11 packages), including:
  - `18525 T491` full-history replay: 7-coin courier at `[192, 485]` immediately steps South `[192,486] → [192,487]` (baseline turned back North to `[192,480]`).
  - `18528` Room 136 reused-UUID simulation: all **5/5** mice get the new `SpawnGroup` and exit in **1 turn with 100 HP** (plus missing-0-frame gap test, `-97ms` `respawned` binding, live `"took 10 spawn damage"` format, and `f94d84` rim-walk non-reset test).
  - Dial wrap-around across `1024` + `pinchUnknownCost (650) + trapPenalty (300) = 950` stability test.
- Benchmarks (`< 15 ms` limit):
  - `BenchmarkPlanFiveMice911`: **`4.45 ms/op`**
  - `BenchmarkChangingMapFiveMiceEnemies911`: **`4.57 ms/op`**

## Paired A/B (`-profile live -diameter 823 -teams 70 -turns 900 -seed 42 -rounds 4 -workers 4`)

| Version | Seeds 42 / 43 / 44 / 45 | Total Score | Coins Delivered | Tournament Pts | Spawn Deaths | Invalid Moves |
|---|---|---:|---:|---:|---:|---:|
| **V1.2.3** (`bin/sim`) | 1349 / 637 / 1093 / 593 | 3672 | 251 | 600 | 0 | 0 |
| **V1.2.4 (`fogCost=13`)** (`bin/sim.new`) | **1472 / 815 / 1129 / 593** | **4009 (+337)** | **271 (+20)** | **600 (4/4 1st)** | **0** | **0** |
| *(V1.2.4 `fogCost=15`, rejected)* | 1030 / 646 / 1186 / 101 | 2963 | 202 | 508 | 0 | 0 |
