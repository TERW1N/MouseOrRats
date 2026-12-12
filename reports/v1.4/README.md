# V1.4 Release Report — `7` мышей `< 15 мс/ход` (`6.31 мс`), порядок мышей, `C01` (`3.7×` на `live-finals`) и `C16` (`BagBlocked`)

- **Спецификация:** [`docs/SPEC_V1_4.md`](../../docs/SPEC_V1_4.md) (ревью **Astra 6.2 Ultra Fast**)
- **Проверки:** `gofmt`, `go vet ./...`, `go test -race -count=1 ./...` (**11/11 пакетов PASS**, включая `Test18530T127Room215`, 7 мышей `18553 T1` `3×3`, узкий спавн 7/7, перестановки порядка `arena.Mice`, иммунитет `7` и `8`, `C16` `18542 T730→T761` и `18538 T39–41`, `18532 T172` `84→77`).
- **Бенчмарки на `7` мышах (`911×911`, Apple M1, лимит `< 15 мс/ход`):**
  - `BenchmarkFullTickSevenMice911` (`UpdateTimed → Decide → ValidateAndSanitize`): **`6.309 ms/op`**
  - `BenchmarkPlanSevenMice911`: **`5.763 ms/op`**
  - `BenchmarkChangingMapSevenMiceEnemies911`: **`6.075 ms/op`**
  - `BenchmarkPinchFallbackSevenMice911`: **`3.865 ms/op`**
  - `BenchmarkMacroBFS911`: **`0.085 ms/op`**, **`0 allocs/op`**

## Парный A/B `V1.3` (`bin/sim.v13`) vs `V1.4` (`bin/sim`) (`823×823`, 70 команд, 900 ходов)

| Профиль / блок сидов | V1.3 | V1.4 | Дельта |
|---|---:|---:|---:|
| `-profile live-finals` `42..45` | `0` / `0` мон / `0` эв | **`236`** / **`16`** / **`3`** (`119` TP) | **`+236` (`0` spawn/inv)** |
| `-profile live-finals` `46..49` | `1` / `0` мон / `4` эв | **`246`** / **`18`** / **`3`** (`102` TP) | **`+245` (`0` spawn/inv)** |
| `-profile live-finals` `50..53` *(unseen)* | `259` / `18` мон / `5` эв | **`471`** / **`32`** / **`8`** (`150` TP, `#1` на seed 50!) | **`+212` (+82%, `0` spawn/inv)** |
| **Итого 12 сидов `live-finals` (`42..53`)** | **`260` / `18` / `9`** | **`953` / `66` / `14` (`371` TP)** | **`+693` (`3.7×` рост!)** |
| `-profile live` (`42..45`) | `4407` / `300` / `60` | **`4459`** *(новый рекорд!)* | **`+52` (`0` spawn/inv)** |
| `-profile live-hard` (`42..49`, старый FoW) | `1330` (`758+572`) | `1103` (`494+609`) | компромисс ради честного FoW (`0` spawn/inv) |
