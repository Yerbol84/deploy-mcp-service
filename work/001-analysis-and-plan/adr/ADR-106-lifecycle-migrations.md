# ADR-106. Второй lifecycle миграций: `runner` (Go) | `app` (SQL, flyway-совместимо)

**Статус:** Proposed · **Дата:** 17.12.2026
**Связано:** IQD-DB-001…004/007/008, IQD-AGT-005, IQD-SCOPE-001

## Контекст
Канон (`db.migrate_command`, `status_command`, `migrations_dir`) предполагает, что **приложение само**
владеет миграциями и отдаёт статус `{"current":N,"dirty":false,"checksums_ok":true}`. Это отлично
для наших сервисов (Go/Node/Dart с мигратором) но создаёт барьер:
- небольшим продуктам (Django, Laravel, Rails, Express) нужен свой runner;
- «совместимость» для запуска не декларируется явно, а `backward_compatible` в манифесте пишет сам агент (IQD-AGT-005) — это не проверка.

## Решение — поле `db.lifecycle`
```json
"db": {
  "lifecycle": "app",                     // "runner" (default) | "app"
  "mode": "bundled", "engine": "postgres", "engine_version": "17",
  "files": "migrations",                  // <dir> с NNNN_name.sql и NNNN_name.rollback.sql
  "runner_image": "flyway/flyway:<digest>" // только для "app"
}
```

| lifecycle | Кто применяет | `status_command` | Откат миграции |
|---|---|---|---|
| `runner` (как сейчас) | приложение в ephemeral-контейнере | приложение | приложение/restore |
| `app` | IQD запускает `runner_image` в ephemeral-контейнере (IQD-SEC-008) | IQD читает `flyway_schema_history` через `runner_image info` (JSON) | **`NNNN_*.rollback.sql`** тем же runner_image; при `guarded` обязателен |

Правила `app`:
- Порядок файлов `NNNN_description.sql`. Для `guarded`/`expand`-опасной миграции **обязателен парный
  `NNNN_description.rollback.sql`**; иначе `MIGRATION_NO_ROLLBACK` (этот код добавляется в реестр IQD-ERR-002).
- IQD **не** пишет SQL сам и **не** парсит его для определения безопасности: всё, что в `guarded`,
  подтверждается человеком; в `expand` запрещаются DROP/RENAME/смена типа/NOT NULL на непустой
  таблице (линтер по IQD-DB-007, простой регулярный, находки — `warning` в плане).
- `checksums_ok` флауэр-истории; `dirty` (неуспешная миграция) → `NEEDS_HUMAN` как сейчас.
- `app` работает только с bundled БД или external с `migrator_url_env`; репетиция выполняется на копии
  из свежего бэкапа в изолированной сети (IQD-DB-008).

## Почему это не «сборка на узле» (IQD-SCOPE-001)
Сборка — только образы по digest. `app`-миграции — это **данные** (SQL-файлы), доставляемые в том
же OCI-артефакте внутри образа по пути `files`; `runner_image` монтирует их из read-only
смонтированного образа продукта. На узел не попадает произвольный бинарник или исходники.

## Последствия
- Тесты ворка 005: обе схемы на демо-продукте; `T-DB-020` guarded без rollback-файла → отказ до изменений;
  `T-DB-021` `app` на PostgreSQL: миграция, статус, откат; `T-DB-022` `dirty` → `NEEDS_HUMAN`.
- Схема манифеста v1: поле опционально (`runner` по умолчанию), обратная совместимость соблюдена.

## Условия пересмотра
Появление `sqlite` `app`-режима с WAL (требует `3.51.3+`, IQD-DB-013/014).
