# ТЗ на V0.2 — Прорыв через лабиринт 900×900 к [450, 450] + живая телеметрия

Контекст по результатам первого живого прогона V0.1 (`dats-escape-test-3`, ходы 668–738):
- Сетевая часть идеальна: `rtt=8..20ms`, `reasonErrors=0`, `0` invalid, `0` 429.
- Реальный центр карты находится около `[450, 450]` (`R ≈ 450`, подтверждено по 2 разным спавнам `[529,891]` → dist `448.0`, `[96,713]` → dist `441.0`).
- **Обнаружен главный баг V0.1:** мыши застревают в пинг-понге (прошли всего ~45 клеток за 70 ходов!), потому что `bestForage` делил вес `frontier` на `steps+1` и умножал на `0.9^turns` — в результате любой ближний неосвещённый угол стены в 4 шагах позади перебивал открытый коридор в 50 шагах ближе к центру `[450, 450]`!
- Обнаружено недокументированное поле `enemy[].walked` (`[[x,y], ...]`).
- Зафиксированы точные форматы `/api/logs`:
  - `mouse <id> teleported [117 719] -> [111 723]`
  - `mouse <id> fell into a hatch at [125 715] and took damage 50 (HP 50/100)`
  - `mouse <id> hit by rolling ball, damage 75 (HP 25/100)`
  - `mouse <id> was hit in the side for 30 from [107 717] (HP 70)`

---

## 5 точных задач на V0.2

### 1. Приор центра `[450, 450]` в конфиге (`internal/game/config.go`, `configs/bot.json`, `internal/world/geometry.go`)
- Добавить в `Config` поле `PriorCenter *game.Point` (`json:"priorCenter"`, в `configs/bot.json` задать `[450, 450]`, `initialRadius: 450`).
- В `Tracker` (`internal/world/geometry.go` / `tracker.go`): если `Confirmed` пуст и нет сохранённого `knownExitAnchor`, использовать `cfg.PriorCenter` (если задан) как `Estimate.Center` (`Valid: true, Radius: cfg.InitialRadius, Method: "prior center"`), не перезатирая его грубым `spawn corridor` лучом! (Как только подтвердится реальная клетка выхода `5×5` или сохранённый `known_exit.json`, она имеет высший приоритет).

### 2. Взвешенный A* Radial Frontier Explorer — полное устранение пинг-понга (`internal/strategy/planner.go`, `internal/strategy/search.go`, `internal/game/config.go`)
Разделить в планировщике **лут** и **разведку пути к центру**:
- **А) Подбор лута (`bestLoot`):**
  - Ищем только реальный лут (`coins`, `boots`, `belt`, `armor`, `cap`, `cheese`, незаблокированный `bag`).
  - Не уходить далеко назад ради дешёвого лута: оцениваем `lootScore = value * pow(0.92, turns) / float64(steps + 1)` и принимаем лут только если он либо **дорогая экипировка** (`boots`/`belt` в пределах `40` шагов), либо **близкий попутный лут** (`steps <= 20`, или `coins >= 2` / `bag` в пределах `28` шагов).
  - Если лут найден в пределах `mouse.Speed` шагов — заканчиваем ход **ровно на клетке лута**.
- **Б) Направленный прорыв к центру (`bestRadialFrontier` — Weighted A\*):**
  - Если достойного ближнего лута нет, ищем среди всех достижимых `Floor`-клеток `p` из `s.order` такие, у которых есть хотя бы один ортогональный сосед `q` со статусом `game.Unknown`.
  - **Минимизируем стоимость:**
    $$F(p) = \text{steps}(m \to p) + W_{\text{radial}} \cdot \text{Manhattan}(p, \text{Center}) + \text{spreadPenalty}(p)$$
    где `W_radial = cfg.RadialWeight` (по умолчанию `2.2` в `configs/bot.json`, валидация `>= 0`), а `spreadPenalty(p)` добавляет штраф (например `+35`), если другая наша мышь уже выбрала frontier-цель в Манхэттен-радиусе `<= 14` от `p` (чтобы 5 мышей расходились по параллельным веткам к `[450, 450]`, а не толпились гуськом!).
  - **КРИТИЧЕСКОЕ ПРАВИЛО ПРОТИВ ЗАСТРЕВАНИЯ — шаг в `Unknown`:**
    Когда выбранная frontier-клетка `p` находится на расстоянии `steps < mouse.Speed` (включая `steps == 0`!), не останавливаться на `p`, а **дописывать шаг в лучшего `Unknown`-соседа `q`** (ближайшего к `Center` и не зарезервированного другой мышью)!
    - Если `q` — проход, мышь продвигается в туман и открывает новый сектор обзора.
    - Если `q` — стена, сервер обрежет ход с `reason:"wall"`, и `tracker.go` **навсегда пометит `q` как `Wall`** — клетка больше никогда не будет ложным frontier!
  - Также если `steps == 0` и у мыши `Unknown`-сосед `q`, смело шагать на `1` клетку в `q` (если в пределах `speed` — можно пройти до `p` + 1 шаг в `q`).
  - При выборе конечной клетки вдоль длинного пути к `p` (`steps > mouse.Speed`) обязательно брать полный шаг до `mouse.Speed` (если безопасен), чтобы мышь двигалась со скоростью `5..7` клеток/ход!

### 3. Добавить `enemy[].walked` в DTO и схему (`internal/api/dto.go`, `internal/api/schema.go`, `internal/game/types.go`)
- Добавить `Walked [][2]int` (`json:"walked,omitempty"`) в `api.EnemyMouse` и `[]game.Point` в `game.EnemyMouse`, добавить `"walked"` в `schema.go`, чтобы `unknownKeys` оставался пустым и сигналил только о реально новых полях.

### 4. Проверка парсера реальных `/api/logs` + тест по живым строкам (`internal/world/tracker.go`, `internal/world/tracker_test.go`)
- Убедиться и покрыть юнит-тестом, что `ApplyLogs` точно разбирает реальные строки с сервера:
  - `'mouse 5b35a094-e7a9-4f0a-8cb4-e8b742f7fb6c teleported [117 719] -> [111 723]'` → заносит **вход `[117, 719]`** (а НЕ выход `[111, 723]`!) как `teleport` в `TrapsKnown` с `N+6`.
  - `'mouse 5b35a094-e7a9-4f0a-8cb4-e8b742f7fb6c fell into a hatch at [125 715] and took damage 50 (HP 50/100)'` → заносит `[125, 715]` как `hatch` с `N+6`.
  - Отслеживать счётчики потерь/урона по причинам из логов (`ball`, `hatch`, `teleport`, `enemy`, `spawn`, `recall`) для `live_summary.json`.

### 5. Компактный `logs/live_summary.json` (<= 2000 байт) (`internal/record` / `internal/runner`)
- Раз в 5 ходов (и при завершении раунда) атомарно (`tmp + rename`) записывать `<recordDir>/live_summary.json` размером `<= 2000` байт:
  `roundId`, `turnNo`, `activeMice`, `minDistToCenter`, `bestMousePos`, `knownCells`, `knownTraps`, `confirmedExits`, `coinsCarried`, `coinsDelivered`, `trips`, `pendingDisappearances`, `damageEvents` (`ball`, `hatch`, `teleport`, `enemy`), `rttP95Ms`, `n429`, `invalidMoves`, `unknownKeys`.

---

## Проверка приёмки
1. Сборка в **`bin/bot.new`** (не трогать запущенный `bin/bot`!), чтобы мы могли атомарно переключиться:
   `/opt/homebrew/bin/go build -o bin/bot.new ./cmd/bot`
2. `/opt/homebrew/bin/gofmt -w cmd internal`
3. `/opt/homebrew/bin/go vet ./...`
4. `/opt/homebrew/bin/go test -race -v ./...` — 100% зелёные (включая новый тест, что на длинном коридоре с закутками мыши **не пинг-понгят**, а стабильно сокращают расстояние до `[450, 450]` и заходят в `Unknown`-клетки!).
5. Никогда не читать и не печатать `.env` / `.env.openai`.
