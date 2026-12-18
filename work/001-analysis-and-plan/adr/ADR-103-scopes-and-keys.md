# ADR-103. Скоуп как именованный набор прав; ключ ссылается на скоуп

**Статус:** Proposed · **Дата:** 17.12.2026
**Связано:** IQD-KEY-001…006, IQD-SEC-002, AQ-MCP-005, AQ-KEY-002, AQ-KEY-005

## Контекст
Канон: роль (`monitor`/`operator`) + `products_json` + флаг `logs_read` внутри ключа. Владелец
просит: «у ключа должны быть свойства: full access / только мониторинг / только конкретный продукт»,
«создал продукт, создал для него скоуп; я беру ключ через этот скоуп».

## Решение
**Scope** — хранимый объект: `name`, `role` (`monitor` | `operator`), `products` (список или `*`),
`environments` (список или `*`), `capabilities` (набор строк из закрытого списка):
`logs:read`, `deploy:execute`, `deploy:rollback`, `db:migrate`, `db:backup`, `db:restore`,
`maintenance`, `actions:run`, `release:register`.
**Ключ** ссылается на **один** scope (`scope_id`) и имеет собственный `expires_at`.

Пресеты в UI (в скобках — capabilities):
- **Full deploy** — role `operator`, `products *`, все capabilities кроме `db:restore` (restore всегда требует H).
- **Deploy this product** — `operator`, `products: [p]`, `environments: [production]`, без `db:restore`.
- **Monitoring only** — `monitor`, `products: [p]` или `*`, только `logs:read`.
- **Read-only triage** — `monitor`, без логов (без данных).
Полный список — в дашборде «Создать ключ»; можно выбрать «custom».

**Жёсткие ограничения (не ослабляются):**
- scope не может быть шире создателя: `AQ-KEY-002` (создатель-человек не ограничен; агентские
  ключи не создаются через MCP вообще, IQD-SEC-002). Поэтому в IQD `AQ-KEY-002` выполняется тривиально:
  **MCP-инструмента создания ключей нет** (IQD-06: «Гранты, ключи, секреты недоступны через MCP»).
- `db:restore` и смена корней доверия **не входят ни в один scope**: только подпись человека (IQD-DB-015, IQD-SEC-004).
- scope-объект сам входит в аудит: создание/изменение/удаление — события `scope.create/update/delete`.
- Чужой объект → `NOT_FOUND` (IQD-KEY-006, AQ-KEY-005), никогда `403`.

## Схема
```sql
CREATE TABLE scopes (
  scope_id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE,
  role TEXT NOT NULL CHECK (role IN ('monitor','operator')),
  products_json TEXT NOT NULL,      -- '["*"]' или '["p1","p2"]'
  environments_json TEXT NOT NULL,
  capabilities_json TEXT NOT NULL,  -- '["logs:read","deploy:execute"]'
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
-- api_keys: scope_id TEXT NOT NULL REFERENCES scopes(scope_id)
```

## Последствия
- `products_json`/`logs_read` из `api_keys` уходят в scope; уникальность ключа — prefix + hmac.
- Изменение scope действует на все ключи этого scope со следующего вызова (пересчёт в `serve`
  по ledger; executor **повторно** читает scope — IQD-ARCH-003).
- Компрометация scope → отзыв всех его ключей одной кнопкой.

## Проверка
`T-KEY-010` матрица scope × инструмент × продукт (заполнена в ворке 004);
`T-KEY-011` monitor-ключ на `deploy_release` → `FORBIDDEN`; `T-KEY-012` ключ `products:[p2]` на `p1`
→ `NOT_FOUND`; `T-KEY-013` ключ не может получить `db:restore` (нет в списке capabilities);
`T-KEY-014` ключ через MCP создать нельзя (в каталоге инструментов нет таких).

## Условия пересмотра
Появление нескольких людей-операторов или организаций на одном IQD.
