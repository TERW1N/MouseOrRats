# ТЗ на V1.2.4 — Сброс `SpawnState` при переиспользовании UUID на респавне (`18528 T345`) + устранение «магнита `W ? W`» (`pinchUnknownCost = 650`)

Спецификация обновлена с учётом обязательного ревью **Astra 6.2 Ultra** (все 3 замечания включены) по живым логам `18528-fa04ec` (`V1.2.3`) и `18525-68941e` (`T474–T507`).

---

## 1. P0-фикс: переиспользование UUID мышей сервером между походами (`18528 T345–T365`)

### Подтверждённый живой факт (`18528` на `V1.2.3`)
- При респавне (`0 → 5` на `T345` в комнате 136) сервер возродил 5 мышей **с теми же 5 UUID**, что в Походе 1.
- Все **3 из 3** `SpawnInside` мышей вышли чисто со 100 HP. Но **2 мыши (`58a1ec`, `38d2be`)** сохранили `SpawnOutside` из Похода 1 (и исторической строки `/api/logs`) и погибли в спавне.
- Кроме того, **ревью Astra 6.2 Ultra выявило критический баг парсинга:** живой сервер пишет **`took 10 spawn damage for overstaying (HP 90)`**, а код `tracker.go:856,898` искал строго подстроку `"took spawn damage"`, поэтому на живом сервере событие урона от спавна вообще не срабатывало!

### Требуемое исправление (`internal/world/geometry.go`, `internal/world/tracker.go`)
1. **Сброс походного состояния спавна ТОЛЬКО по авторитетным сигналам респавна (поправка ревью №2 — без ложного сброса по `dist > 20` у края!):**
   - **НЕ** сбрасывать `SpawnOutside → SpawnInside` по эвристике смещения `> 20` у периметра (на живом `18528` мышь `f94d84` за `T4→T10` прошла `28` клеток вдоль края со `100 HP` и пустым карманом!).
   - Хранить в `Tracker` границы текущего похода: `tripStartTurn int`, `tripStartAt time.Time` (серверная метка UTC рождения отряда, сбрасывается при смене `roundId` и при новом походе!).
   - **Сбрасывать состояние (`clear(w.MouseSpawn)`, `clear(w.MouseSpawnGroup)`, `clear(w.MouseSpawnStart)`, обновление `Expedition.Number` / `Expedition.StartTurn` и `tripStartTurn = s.TurnNo`, `tripStartAt = time.Time{}`)** в следующих случаях:
     1. **`0 → k` респавн отряда** (`prev.RoundID == s.RoundID && prevAlive == 0 && curAlive > 0`),
     2. **Появление отдельной мыши, которой не было среди живых в `prev.Mice`** (`prev.RoundID == s.RoundID && !prevAliveByID[m.ID]` и `m.HP == 100 && m.ImmunityTurns == 0 && m.Pocket == 0 && m.Equipment == 0`): сбросить `delete` только для этого `m.ID` ДО `updateMouseSpawn`,
     3. **Подтверждённая строка `/api/logs` `respawned ... in respawn room`**, чьё серверное время `when` новее предыдущего похода (и `turn` относится к текущему кадру/разрыву после `prev`): привязать `t.tripStartAt = when` и при наличии разрыва (`0`-кадр был пропущен сетью!) сбросить старый `SpawnOutside` у возродившейся когорты и заново подтвердить новую комнату!
2. **Привязка `applySpawnLog` к серверной метке рождения отряда и живой формат `spawn damage` (поправки ревью №1 и №2):**
   - `ObservedAt` уже учитывает `sched.offset`, но на сервере строка `respawned` может быть на `~97 мс` раньше `ObservedAt - RTT` кадра `T345` (`loggedTrapTurn` может вернуть `T344` для отряда, появившегося на `T345`).
   - Поэтому:
     - При обработке `respawned ... in respawn room`: если строка относится к рождению текущего похода (`turn == t.tripStartTurn || turn == t.tripStartTurn-1`, либо подтверждает когорту после пропуска `0`-кадра), сохранять её серверную метку **`t.tripStartAt = when`**!
     - Для `cannot enter respawn room`: мутировать `w.MouseSpawn[id] = game.SpawnOutside` **ТОЛЬКО** если строка достоверно относится к **текущему походу** (`turn >= t.tripStartTurn` при `turn >= 0`, либо при `turn < 0` только если `!t.tripStartAt.IsZero() && !when.IsZero() && !when.Before(t.tripStartAt)`). **Пока граница похода неоднозначна — НЕ менять статус UUID `MouseSpawn[id]`!** (При этом разметка геометрии `observeSpawn(p)` с известными координатами остаётся допустимой — геометрия комнаты постоянна весь раунд.)
     - **Живой + симуляторный формат урона от спавна:** вместо `strings.Contains(msg, "took spawn damage")` использовать **`strings.Contains(msg, "spawn damage")`** (ловит и живой `"took 10 spawn damage for overstaying (HP 90)"`, и симуляторный `"took spawn damage"`!).
     - Для актуального (`turn >= t.tripStartTurn` или `!t.tripStartAt.IsZero() && !when.Before(t.tripStartAt)`) события `"spawn damage"`: привязывать `confirmRoom` к позиции мыши **в момент события** (уточняя `SpawnGroup` новой комнаты), и переводить `w.MouseSpawn[id] = game.SpawnInside` **ТОЛЬКО если на текущем кадре `w.Mice` мышь жива и ещё НЕ имеет подтверждённого последующего выхода** (`m.ImmunityTurns == 0` и `m.Position.Dist(eventPos) <= 12`).
3. **Страховка в `confirmRoom`:** при свежем респавне после сброса `MouseSpawnGroup[id]` и `MouseSpawnStart[id]` всегда привязываются к **новой** комнате, а не к комнате Похода 1.

---

## 2. Фикс планирования пути в тумане (`gridnav.go`, `prefix.go`, `planner.go`, `routes.go`)

### Подтверждённый живой факт (`18523`–`18525`)
- Истинная извилистость живого лабиринта (`18523`): **`1.68×`** (~`130–140` ходов до `[411, 411]`), но реальный перепробег бота — `1.7×–2.8×`.
- **67 из 67 (`100.00%`)** открытых внутренних `# ? #` в `18525` — стены (`0` проходов на `> 70 000` клеток!). Но `pinchUnknownCost = 180` (`18` шагов) + `bypassWaypoint` (`prefix.go:301`, оценивающий `# ? #` как обычный туман `+3`!) заставляли курьера `c00d2d` кружить `33` хода (`T474–T507`) ради проверки одной пропущенной клетки стены `[196, 478]`.

### Требуемое исправление (с учётом поправки ревью Astra 6.2 Ultra №3)
1. **`bucketCount = 1024` и `pinchUnknownCost = 650` (`internal/strategy/gridnav.go`):**
   - Максимальный вес ребра `650 + 300 = 950 < 1024` — маска Dial `& (bucketCount - 1)` 100% безопасна, `settledThrough` и `limit` абсолютные.
   - **Сохранить очистку бакетов через `n.buckets[b] = n.buckets[b][:0]`** (НЕ использовать `clear(n.buckets)` — не переаллоцировать слайсы!).
2. **Чистый `baseCost(i int) int32` везде вместо хрупкого `% trapPenalty` / `/ trapPenalty * trapPenalty`:**
   - В `gridnav.go` добавить метод `baseCost(i int) int32` (убирает `spawnFlag` и вычитает `trapPenalty`, если `n.activeTraps[n.point(i)]`), и заменить `% trapPenalty` / `/ trapPenalty * trapPenalty` в `sync` (`gridnav.go:287`) и `refreshFog` (`gridnav.go:402`: `cost + trap`).
   - Проверить и перевести на `baseCost(i)` ВСЕ проверки `pinchUnknownCost` в `gridnav.go`, `planner.go:91`, `routes.go`, и **`prefix.go:301` (`bypassWaypoint`)**!
   - **В `bypassWaypoint` (`prefix.go:301-304`):** вместо `cost += fogCost - floorCost` использовать **`cost += int64(n.baseCost(i) - floorCost)`** (чтобы `# ? #` не притягивал локальный обход как «дешёвый туман `+3`»!).
3. **Раздельная проверка весов и воспроизведение `18525 T491` (поправка ревью №3):**
   - **Сначала** воспроизвести реальную историю из `logs/18525-68941e_20261211T213732.362564000Z.jsonl` до `T491` (в тесте — через компактную фикстуру/геометрию реальных кадров вокруг `T474–T492` или прямой реплей лога!) и проверить, что с `pinchUnknownCost = 650` + фиксом `bypassWaypoint` курьер на `T491` в `[192, 485]` **действительно идёт на юг (в обход блока), а не разворачивается в `[196, 479]`**!
   - **Затем отдельно** прогнать парный A/B на `-profile live -diameter 823` (сиды `42..45`, 70 команд, 900 ходов, `-workers 4`) для `fogCost = 13` vs `fogCost = 15` (при `pinchUnknownCost = 650`), и оставить `fogCost` с лучшим результатом по очкам/монетам и без регресса на `18525 T491`!

---

## 3. Критерии приёмки V1.2.4

1. Сборка строго в **`bin/bot.new`** и **`bin/sim.new`** (не трогать работающий `bin/bot` и текущий `bin/sim`!).
2. `/opt/homebrew/bin/gofmt -w cmd internal`, `/opt/homebrew/bin/go vet ./...`, `/opt/homebrew/bin/go test -race -count=1 ./...` — **100% PASS**.
3. Обязательные новые регрессионные тесты:
   - **Переиспользование 5 UUID между походами (`18528 T340→T345→T356`):** Поход 1 (все 5 `SpawnOutside` + историческое `cannot enter respawn room`) → `0` мышей → Поход 2 с **теми же 5 UUID** в новой комнате 136 → все **`5/5` получают `SpawnInside`** с новой `SpawnGroup` и выходят за `<= 4` хода со `100 HP`!
   - **Ложный сброс исключён (`18528 f94d84`):** мышь `SpawnOutside` прошла `28` клеток вдоль периметра со `100 HP` и пустым карманом при пропуске кадров — остаётся `SpawnOutside` (НЕ сбрасывается в `SpawnInside`!).
   - **Серверная метка `respawned` (`-97ms`) и живой формат `took 10 spawn damage for overstaying (HP 90)`:**
     - `respawned` на `97ms` раньше `ObservedAt - RTT` корректно привязывает `tripStartAt` (даже при пропуске кадра `0` мышей!).
     - Устаревший `cannot enter respawn room` (или неоднозначная граница) НЕ меняет `MouseSpawn[id]`.
     - Актуальный живой `"took 10 spawn damage for overstaying (HP 90)"` переводит оставшуюся в комнате мышь в `SpawnInside`, но НЕ затирает последующий подтверждённый выход (`ImmunityTurns > 0` / `dist > 12`).
   - **Dial wrap-around `> 1024` + `pinchUnknownCost (650) + trapPenalty (300) = 950`:** точные расстояния при переходе `current` через `1024` и многократном `sync`/`refreshFog` без накопления стоимости.
   - **Регресс `bypassWaypoint` + `18525 T491`:** `# ? #` не оценивается как `+3` туман; на реальной геометрии `18525 T491` курьер в `[192, 485]` делает первый шаг на юг, а не обратно к `[196, 478]`.
4. `BenchmarkPlanFiveMice911` и `BenchmarkChangingMapFiveMiceEnemies911` **`< 15 мс/ход`**.
5. **Парный A/B (`-profile live -diameter 823`, сиды `42..45`, 70 команд, 900 ходов, `-workers 4`):** сравнение `fogCost=13` vs `fogCost=15`, выбор лучшего, `0` смертей в спавне, `0` невалидных команд, не хуже `V1.2.3` (`3672` / `251` / `600`).
6. Никогда не читать и не печатать `.env` / `.env.openai`.
