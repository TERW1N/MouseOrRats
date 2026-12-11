# DatsEscape — Архитектура Go-бота и процесс разработки

Единый технический каркас, спроектированный совместно с Astra 6.2 Ultra, Astra 6.0 Ultra и Claude Opus 5.5 так, чтобы **V0 собрался за 20–30 минут** и без переписывания вырос до **V1 → V2 → Final**.

---

## 1. Структура репозитория

```text
/Users/terwin/Documents/DatsGame
├── docs/
│   ├── DatsEscape.pdf       # Исходный регламент
│   ├── openapi.yml          # Живой Swagger-контракт
│   ├── STRATEGY.md          # Итоговая стратегия
│   ├── ARCHITECTURE.md      # Этот документ
│   ├── TEST_PLAN.md         # План тестовых раундов и экспериментов
│   └── SPEC_V0.md           # Готовое ТЗ для Astra 6.2 Max на сборку V0
├── cmd/
│   └── bot/main.go          # Точка входа, флаги, загрузка .env и config.json
├── internal/
│   ├── api/                 # HTTP Keep-Alive клиент, rate-limiter (3 rps), Swagger DTO
│   ├── game/                # Доменные типы, координаты, константы направлений, контракты
│   ├── rules/               # Валидатор команд, фазы хода, проверка путей/рывка/коллизий
│   ├── world/               # Persistent-карта раунда, ловушки (N+6), шары, оценка центра/выхода, belief map
│   ├── strategy/            # Планировщики V0 / V1 / V2 (чистая функция World -> TickDecision)
│   ├── runner/              # Игровой цикл, фазовая синхронизация по nextTurnIn, /api/rounds, дедлайны
│   └── record/              # Raw JSONL рекордер (байты + DTO + diff неизвестных полей) и оффлайн-реплей
├── configs/
│   └── bot.json             # Hot-reload параметры стратегии (веса, пороги, флаги)
├── tools/
│   └── viewer.html          # Однофайловый HTML5 Canvas визуализатор JSONL-реплеев
├── logs/                    # Записи раундов (*.jsonl) — в .gitignore
└── .env                     # DATS_TOKEN и DATS_BASE_URL — в .gitignore
```

---

## 2. Ключевые контракты Go (`internal/game`)

Планировщик обязан оставаться **чистой детерминированной функцией**, отделённой от сети, чтобы любой ход из `logs/*.jsonl` можно было воспроизвести локально в юнит-тестах за миллисекунды:

```go
type Point struct{ X, Y int }

type World struct {
    RoundID       string
    TurnNo        int
    NextTurnInSec float64
    RoundEndAt    time.Time      // из /api/rounds
    ObservedTurn  time.Duration  // измеренный фактический темп хода
    Arena         Snapshot       // текущий снимок /api/arena
    Map           *Grid          // накопленная карта (сбрасывается при смене RoundID)
    Exit          ExitEstimate   // гипотеза центра + подтверждённые клетки выхода
    Expedition    ExpeditionStat // номер похода, стартовый размер отряда, потери L, ход в спавне
    ScoreEst      int            // оценка текущего счёта S (и синхронизация с /api/logs)
    History       *Tracker       // история врагов по enemy.id, таймстампы лута, ловушки N+6, шары
}

type TickDecision struct {
    RoundID       string
    TurnNo        int
    Mice          []MouseAction
    Recall        bool
    ChangeRespawn bool // по умолчанию false
    DebugNotes    map[string]string // пишется только в локальный JSONL, не на сервер
}

type Planner interface {
    Decide(ctx context.Context, w *World, cfg Config) TickDecision
}

type Recorder interface {
    Append(ev Exchange) error
}
```

### Обязательный конвейер каждого хода
`GET /api/arena` → `record.Append(raw)` → `world.Update(snapshot)` → `planner.Decide(ctx, world, cfg)` (жёсткий дедлайн, например `350 мс`, с fallback) → `rules.ValidateAndSanitize(world, decision)` → `POST /api/move` → `record.Append(moveReq/Resp)`.

---

## 3. Сетевая надёжность и лимит 3 req/s

1. **Чистый HTTP + Keep-Alive:** по умолчанию `http://games-test.datsteam.dev` (на финал проверить `http://games.datsteam.dev`, при редиректе/ошибке авто-fallback на `https://`). Один переиспользуемый `http.Client` с `MaxIdleConnsPerHost: 4`, `IdleConnTimeout: 90s`.
2. **Жёсткий токен-бакет на `2.8 req/s` (запас под лимит 3 req/s):**
   - Базовый цикл хода = ровно **2 запроса**: `GET /api/arena` + `POST /api/move` (`~1.33 req/s` при ходе `1.5s`).
   - **Никакого агрессивного поллинга!** После `POST /api/move` спим `nextTurnIn + jitter` (калибруемые `40..80 мс` до смены `turnNo`). Если `turnNo` ещё не сменился — короткий backoff `120 мс → 200 мс → 350 мс` строго через лимитер.
   - `GET /api/rounds` вызывается 1 раз на старте и раз в `60 с` (чтобы знать точный `endAt` и не прозевать старт нового раунда).
   - `GET /api/logs` в бою вызывается **только** по триггеру: `reason == "invalid"`, исчезновение мыши при подозрении на эвакуацию, или раз в `10–15` ходов в тестовом режиме — никогда в ущерб `arena/move`!
3. **Строгий локальный валидатор (`internal/rules`):**
   Перед каждым `POST /api/move` проверяет каждую мышь:
   - Ортогональность шагов (`|dx|+|dy| == 1`), отсутствие разрывов и диагоналей, `len(path) <= speed` (для обычного хода).
   - Отсутствие шагов в известную стену, вход в известный спавн или на активную ловушку (если есть обход).
   - Уникальность `id`, правильные `roundId`/`turnNo`, взаимная исключительность `path` / `facing` / `heal` / `target`.
   - Для `target` (рывок): цель есть в `enemy[]`, наша мышь в `seenBy`, `dashCooldown == 0`, последний шаг совпадает с исходным `facing`, число шагов до цели ≤ допустимой дальности (с учётом `boost` и наличия сыра).
   - Если у мыши невалидный приказ — безопасный fallback (валидный укороченный путь или ожидание), **ноль `reason: "invalid"` на сервере!**

---

## 4. Рекордер и визуализатор (`internal/record` + `tools/viewer.html`)

- **Raw-first JSONL:** для каждого обмена (`rounds`, `arena`, `move`, `logs`) пишется одна строка JSON:
  - `ts`, `endpoint`, `httpStatus`, `latencyMs`, `parseErr`, `rawReq`, `rawResp`, `unknownKeys` (рекурсивный diff против известной схемы Swagger!), `decisionDebug`.
  - Это гарантирует, что если сервер добавит/изменит любое поле (`exit`, `score`, `lastPath`, `bags.*`), мы мгновенно увидим это в первом же логе.
- **Визуализатор `tools/viewer.html`:** открывается локально в браузере без бэкенда, загружает `.jsonl` и рисует:
  - Открытую карту (стены, клетки, известные спавны, оценку центра и подтверждённый выход).
  - Наших мышей (HP, монеты, экипировка, стрелка `facing`, запланированный путь, отладочная цель).
  - Врагов (`teamId`, HP, монеты, броня, `dashCooldown`, конус/зона угрозы рывка).
  - Ловушки (с обратным отсчётом `N+6`), шары (позиция + `facing` + траектория), монеты, сыр, предметы, мешки.
  - Панель метрик раунда: `Net Points / 100 turns`, пропуски ходов, `moves[].reason`, причины смертей.

---

## 5. Live-штаб на финале: Go-движок + Astra Fast 6.2 (утверждено консилиумом)

Одобрено единогласно (Gemini + Astra 6.2 Ultra + Claude Opus 5.5): на каждом ходе (`1.5 с`) работает **только** детерминированный Go-движок (`<10 мс/ход`), а **Astra Fast 6.2** выступает как live-командир через компактную телеметрию (`logs/live_summary.json` ≤ 2000 байт) и валидированный hot-reload `configs/bot.json`.

### 5.1. Интерфейс штаба (3 подкоманды `bin/bot`, при желании оборачиваются в тонкий MCP)
1. `bin/bot hq summary` — читает `logs/live_summary.json` (≤ 2000 байт, окно до 30 ходов текущей ревизии конфига).
2. `bin/bot hq stats` — читает кэшированную дельту публичной таблицы `/stats` (без расхода лимита игрового токена!).
3. `bin/bot hq patch --base-rev N ...` / `bin/bot hq rollback` — единственный способ менять `configs/bot.json`.

### 5.2. Контракт `logs/live_summary.json` (жёсткий предел 2000 байт)
- **Ревизия и темп:** `round`, `fromTurn`, `toTurn`, `cfgRev`, `preset`, `active`, `trips`, `meanTripTurns`, `dragTurns` (простой от 1-й до последней эвакуации похода).
- **Причины потерь и сектора вокруг выхода `5×5`:** `loss[cause][sector]` (`ball|hatch|enemy|spawn|recall|unknown` × `N|E|S|W|outside|unknown`, в пределах 6 клеток от `5×5` — ближайшая сторона по порядку NESW), `exposure[sector]` (мышь-ходы), `pending` (неподтверждённые исчезновения).
- **Экономика и таблица:** `coinUnits`, `visibleFloor` (плотность монет), `deliveredCoins`, `droppedCoins`, `stats: {score, rank, gapTo1, gapTo5, deltaScore, deltaTurns, netPer100, ageSec}`.
- **Боёвка (с V2):** `attacks`, `hits`, `kills`, `bagsLooted`, `hitsNearExit10`.
- **Здоровье бота:** `planMaxMs`, `rttP95Ms`, `n429`, `invalid`, `missed`, `knownTraps`, топ-3 `unknownKeys` + `unknownOverflow`.

### 5.3. Пресеты, ручки `configs/bot.json` и жёсткие предохранители (Guardrails)
- **Пресеты (проверенные на тестовых раундах):** `balanced`, `safe_bank`, `greedy_tempo`, `finisher_escort` — штаб выбирает пресет и делает не более **2 точечных правок** за паузу (шаг не больше `±25%` диапазона, не чаще 1 патча в минуту с проверкой `round/baseRev`).
- **Допустимо в раунде (экстренно / при смене баланса в новостях):** `preset` / `rollback`, `carryThreshold` (`1..5`), `beltCarryThreshold` (`1..7`, `>= carryThreshold`), `safetyMargin` (`2..12`), `exitPenalty.{N,E,S,W}` (`0..8` ходов штрафа на подходы к `5×5`), `weights.coins` (`5..30`), `weights.frontier` (`0..10`).
- **Только в 5-минутной паузе между раундами:** `mode ∈ {auto, forage, bank}`, `ballPadding` (`0..2`), `enableRecall`, `recallThreshold` (`2..4`), `recallRatio` (`0.5..3.0`), `healHpThreshold` (`25..75`), `finisherHpMargin` (`0..30`), `minTargetCoins` (`0..5`), `pairMaxDist` (`0..8`), `bagPriorCoins` (`0..5`).
- **НИКОГДА не отдаём LLM (инварианты в Go):** физика (`ballSpeed=6`, `N+6`, координаты), подтверждённая геометрия выхода, валидатор команд, лимитер `2.7 req/s`, токен/протокол, выход из спавна до 11-го хода, таймер эндшпиля по `endAt`.
- **Защита от самострела:** запись только `tmp + rename`, `DisallowUnknownFields()`, строгий `clamp`, активация только на границе хода, запись `cfgRev` в каждый `tick_summary`, **автооткат к `last_good_config.json`** при `≥ 2` ошибках `invalid` за 10 пробных ходов (или мгновенный ручной `rollback`).

---

## 6. Разделение ролей нашего мультимодельного стека

| Модель / Инструмент | Роль в проекте | Как вызываем |
|---|---|---|
| **Gemini 4 Neon (XHigh)** | **Оркестратор** — стратегия, ТЗ, декомпозиция, анализ логов и реплеев после каждого раунда, финальные решения | Текущий чат |
| **Codex CLI — Astra 6.2 Max** | **Основной кодер по ТЗ** — написание и рефакторинг Go-модулей, тестов и `viewer.html` | `codex exec -m gpt-6.2-astra -c model_reasoning_effort="max"` |
| **Codex CLI — Astra 6.2 Ultra / 6.0 Ultra** | **Архитектурный и тактический советник** — ревью критических алгоритмов, сложная математика, аудит багов | `codex exec -m gpt-6.2-astra` / `gpt-6-astra` с `ultra` |
| **Swarm — Claude Opus 5.5 (High)** | **Третье независимое мнение / Red-Team** — критика стратегии, поиск эксплойтов, оценка спорных фич и моделей соперников | `@strategist-opus` в Swarm UI |

> **Правило экономии токенов и скорости:** Оркестратор пишет чёткие ТЗ (как `docs/SPEC_V0.md`) и проверяет результат тестами/логами; весь объёмный код генерирует **Astra 6.2 Max**, а спорные изменения ревьюятся второй моделью до прогона на боевом сервере.
