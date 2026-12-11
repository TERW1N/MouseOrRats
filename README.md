# MouseOrRats (`MID_TEAM` — DatsEscape)

Go-бот с нулевыми внешними зависимостями (`< 15 мс/ход`), ускоренный локальный симулятор (`cmd/sim`) и live-визуализатор (`tools/live_viewer.py` + `tools/viewer.html`) для геймтона **DatsEscape** (DatsTeam).

## Структура
- `cmd/bot`, `internal/{api,game,rules,world,strategy,runner,record}` — игровой бот.
- `cmd/sim`, `internal/sim` — локальный ускоренный симулятор арены и парного A/B.
- `configs/bot.json` — горяче-перезагружаемый конфиг стратегии.
- `tools/viewer.html`, `tools/live_viewer.py` — офлайн и live-просмотрщик JSONL-логов.
- `docs/`, `reports/`, `AGENTS.md` — стратегия, архитектура, спецификации и отчёты приёмки.
