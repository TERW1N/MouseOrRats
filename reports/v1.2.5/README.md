# V1.2.5 Release Report — Scout Rim-Hunter Survival (`16 → 0` losses) & Full Dots Review Closure (`4034` pts)

- **Spec:** [docs/SPEC_V1_2_5.md](../../docs/SPEC_V1_2_5.md) (reviewed by **Astra 6.2 Ultra**, implemented by **Astra 6.2 Max**)
- **Date:** 2026-12-12 02:50 MSK

## Key Changes
1. **Scout & Courier Anti-Dash Survival (`internal/strategy/planner.go`, `prefix.go`):**
   - Removed the `m.Pocket.Coins >= 2` gate on `face threat` in `defend()` so ANY mouse (`0+` coins) facing a lethal current-turn dash (`standDmg >= m.HP`, since `Heal`/`Facing` execute before `Dash` while `Move` executes after) heals or turns to face the attacker; survivable hits still permit safe movement away.
   - Evaluated next-turn `dashDmg = incoming(DashHits[end], arrivalFacing, armored)` BEFORE `tier` comparison (including exact target `tier == -1`) in `choosePrefix` and `fallback`: lethal landings are strictly worst-tier for ALL mice (`0+` coins), while survivable dash crossings prefer a safe bypass first and otherwise allow a bounded-penalty face-first breakthrough instead of trapping scouts in `wait`.
2. **RTT Jump Backoff & Limiter Token Double-Count Fix (`internal/runner/runner.go`, `internal/api/client.go`):**
   - Added temporary `postBackoff >= 300ms` on initiated `POST /move` `DeadlineExceeded` (excluding outer `ctx` cancel and limiter wait), active until `2` consecutive warm `POST` successes (`postRTT() = max(p95, postBackoff)`).
   - Stopped double-counting `PostMoveDelay()` on top of `PreMoveLogDelay()` when gating early `/api/logs` (preserving `PostMoveDelay()` in `planDeadline`).
3. **Loop Detector Fix (`internal/strategy/routes.go`):**
   - Separated `ABAB` (`age == 2`) from `age >= 3` (`>= 3` distinct cells required), so `A, A, B, A` (`hold → dodge → return`) and single `A, B, A` dodges no longer trigger 40-turn loot-disabling `escape`.
4. **Wide 5-in-a-Row Spawn Room & Clean-Checkout Fixture (`internal/game/spawn.go`, `testdata/sample_arena.json`):**
   - Generalized `RoomGap` and `outsideRoom` (with `crossed` persistence) for wide spawn rooms (`18529 T150`: `x=693..697, y=133`, **5/5 exit in 1 turn, 100 HP**).
   - Replaced all 6 `docs/sample_arena.json` test reads across 5 packages with a clean tracked 845-byte `testdata/sample_arena.json`, achieving **100% `go test -race ./...` PASS on a fresh `git clone`**.

## Verification Gate
- `gofmt -w cmd internal`, `go vet ./...`, `go test -race -count=1 ./...` (including fresh clean clone without `docs/sample_arena.json`): **100% PASS**
- Rim-hunter (`coins = 0/1`) paired encounters: **32 encounters, losses `16 → 0`, stalls `0`**
- `18529 T150` wide 5-in-a-row spawn: **5/5 exit in 1 turn, 100 HP**, door re-entry blocked
- Benchmarks (`< 15 ms` limit): `BenchmarkPlanFiveMice911` **`7.73 ms/op`**, `BenchmarkChangingMapFiveMiceEnemies911` **`8.02 ms/op`**

## Paired A/B (`-profile live -diameter 823 -teams 70 -turns 900 -seed 42 -rounds 4 -workers 4`)

| Version | Seeds 42 / 43 / 44 / 45 | Total Score | Coins Delivered | Tournament Pts | Enemy Losses | Spawn Losses | Invalid Moves |
|---|---|---:|---:|---:|---:|---:|---:|
| **V1.2.4** (`bin/sim`) | 1472 / 815 / 1129 / 593 | 4009 | 271 | 600 | 1 | 0 | 0 |
| **V1.2.5** (`bin/sim.new`) | **1393 / 445 / 1071 / 1125** | **4034 (+25)** | **276 (+5)** | **600 (4/4 1st)** | **0** | **0** | **0** |
