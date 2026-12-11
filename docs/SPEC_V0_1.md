# ТЗ на патч V0.1 (срочные правки по чату организаторов + аудит V0)

Цель: быстро и чисто внести 6 критических правок поверх V0 (без переписывания архитектуры) перед первым боевым прогоном `bin/bot` на `games-test.datsteam.dev`.

Обязательно прочитать перед правками:
- `docs/CHAT_INSIGHTS.md`
- `internal/world/hazards.go`, `internal/world/tracker.go`, `internal/world/tracker_test.go`
- `internal/strategy/planner.go`, `internal/strategy/planner_test.go`
- `internal/runner/runner.go`, `internal/runner/runner_test.go`
- `tools/viewer.html`

---

## 6 обязательных правок

### 1. Скорость шара: `4 → 6` клеток/ход
- В `internal/world/hazards.go`: заменить `for range 4` на `for range 6` (вынести константу `game.BallSpeed = 6`).
- В `tools/viewer.html`: прогнозируемый след активного шара рисовать на **6** шагов с отскоком от стены (а не на 4).
- В `internal/world/tracker_test.go`: обновить и расширить тест — на открытой прямой опасны клетки 1..6 (5-я и 6-я опасны, 7-я безопасна); проверить отскок от стены на 6 шагов и что `active: false` не помечает опасных клеток.

### 2. Баг `DashDanger`: враг с `ImmunityTurns > 0` всё ещё может атаковать!
- В `internal/world/hazards.go`: убрать пропуск `enemy.ImmunityTurns != 0` при расчёте `w.DashDanger` (оставить пропуск только для `enemy.DashCooldown != 0`). По правилам иммунитет снимается при первой атаке соперника, значит он МОЖЕТ сделать рывок по нам!
- Добавить юнит-тест в `internal/world/tracker_test.go`, подтверждающий, что враг с `ImmunityTurns > 0` и `DashCooldown == 0` создаёт `DashDanger`.

### 3. Выход `5×5` (одновременная эвакуация нескольких мышей) + сохранение ориентира выхода между раундами
- По подтверждению организатора Victor: выход — это зона `5×5`, координаты которой **постоянны между раундами** (а стены, ловушки, лут и проходы меняются!).
- В `internal/world/tracker.go`:
  - При смене `roundId` (`t.reset`) сбрасывать `Grid`, `Loot`, `TrapsKnown`, `Visits`, `Spawns`, `Expedition`, **но сохранять в `Tracker` (и персистить в `logs/known_exit.json`, если настроен путь/по умолчанию в рабочей директории при запуске `runner`) подтверждённые клетки выхода как `knownExitAnchor` (`Estimate.Center` со стартовым приоритетом `reason: "persisted exit"`)**!
  - Если подтверждена хотя бы 1 клетка выхода `c`, помечать её как `ExitConfirmed` и расширять список кандидатов/целей внутри квадрата, содержащего `c` (если подтверждено ≥2 клетки выхода, вычислять ограничивающий прямоугольник в пределах `5×5`!).
- В `internal/strategy/planner.go` (`returnHome`):
  - Распределять возвращающихся курьеров по **разным** достижимым клеткам среди известных `Confirmed` (а если их меньше, чем возвращающихся мышей — пробовать соседние непроверенные клетки `Floor` в радиусе Чебышёва ≤ 2 вокруг подтверждённой клетки выхода, чтобы одновременно сдавать несколько мышей за 1 ход и быстро открыть весь квадрат `5×5`!).
  - Парковку в 1 клетке использовать только как fallback, если свободных/достижимых клеток выхода не осталось.
- В `internal/strategy/planner_test.go`: добавить тест на одновременную эвакуацию `≥ 2` мышей в разные клетки зоны `5×5` за 1 ход и тест сохранения ориентира выхода при смене `roundId` со сбросом стен/ловушек.

### 4. Парсинг скрытых ловушек (`hatch`, `teleport`) из `/api/logs` с дедупликацией
- `trapEvents` может пропускать срабатывания люков и телепортов.
- В `internal/runner/runner.go`: выставлять `wantLogs = true` не только при `reason == "invalid"` и исчезновении мыши, но и при `m.Reason == "trap" || m.Reason == "teleport"` либо необъяснимом обрыве пути (`!m.Completed && m.Steps < m.Requested && m.Reason != "wall" && m.Reason != "border" && m.Reason != "spawn" && m.Reason != "collision"`).
- В `internal/world/tracker.go` (`ApplyLogs`):
  - Хранить `seenLogs map[string]bool` по ключу `msg.Time + "|" + msg.Message` (сбрасывается при смене `roundId`), чтобы повторное чтение последних 50 записей `/api/logs` **никогда не сдвигало `ActiveAgainTurn` (`N+6`)**.
  - Разбирать упоминания люка (`hatch`, `люк`) и телепорта (`teleport`, `телепорт`) и координаты в формате `[x y]` или `[x, y]` (как в примере PDF: `[703 819]`), внося их в `w.TrapsKnown[pos]` (если для этой клетки ещё нет записи или новый таймер позже).
  - Также если `moves[]` даёт `reason == "trap"` с `position` (а `trapEvents` пуст), вносить `*m.Position` как `hatch` с `ActiveAgainTurn = w.TurnNo - 1 + 6` (для `teleport` `moves.position` — это точка ПОСЛЕ телепортации, поэтому вход телепорта брать из `trapEvents` или `/api/logs` или `path[m.Steps]`!).
- Добавить юнит-тест в `internal/world/tracker_test.go`: люк и телепорт появляются в `TrapsKnown` при пустом `trapEvents` через `ApplyLogs`, повторный вызов `ApplyLogs` с теми же записями не сдвигает `ActiveAgainTurn`.

### 5. Не начислять фиктивный `Score` за неоднозначное исчезновение мыши
- В `internal/world/tracker.go` (`classify`):
  - Если мышь исчезла на уже **подтверждённой** клетке `ExitConfirmed` (и нет `dead`/`recalled`/`teleport`) — засчитываем `Evacuated`, `DeliveredCoins` и `Score += 15*coins + 1`.
  - Если мышь исчезла на **неподтверждённой** клетке — помещаем в `pending` (`PendingEvac`) с сохранением её `coins`, ставим `ExitCandidate`, **НО НЕ прибавляем сразу `Score` и `Evacuated`** до подтверждения (повторная сдача на той же клетке, подтверждение из `/api/logs`, или подтверждение клетки выхода). Это не даёт ложному `Score` искажать формулу `recall`!
  - Добавить счётчик `PendingDisappearances` в `Expedition`.
- Обновить соответствующие тесты в `internal/world/tracker_test.go`.

### 6. Анти-зацикливание на бесполезных мешках (`bags[]`)
- Чужие мешки приходят с нулевыми полями, пустой мешок исчезает с карты.
- В `internal/world/tracker.go`: хранить `BagBlocked map[string]map[game.Point]string` (ключ: `mouseID -> bagPos -> inventorySig(coins,cheese,boots,belt,armor,cap)`).
  - Если мышь в прошлом ходе имела ту же конечную клетку `p` (закончила ход на `p`), на `p` на текущем ходу **всё ещё лежит мешок**, и её `inventorySig` НЕ изменился по сравнению с прошлым ходом — помечаем `BagBlocked[mouse.ID][p] = inventorySig`.
  - Если мешок с `p` исчез — очищаем `p` из `BagBlocked`.
- В `internal/strategy/planner.go` (`lootValue`): если для мыши `m` и клетки `p` стоит `BagBlocked[m.ID][p] == inventorySig(m)`, бонус `w.Bag` не начисляем (0 для мешка, но если там лежат обычные монеты/предметы вне мешка — их учитываем как обычно).
- Добавить юнит-тест в `internal/strategy/planner_test.go`: неизвестный мешок привлекает мышь, а после бесполезного визита без изменения кармана/слотов мышь перестаёт на нём зацикливаться.

---

## Проверка приёмки
1. `/opt/homebrew/bin/gofmt -w cmd internal`
2. `/opt/homebrew/bin/go vet ./...`
3. `/opt/homebrew/bin/go build -o bin/bot ./cmd/bot`
4. `/opt/homebrew/bin/go test -race -v ./...` — 100% зелёные.
5. Короткий отчёт: список изменённых файлов и результаты тестов.
