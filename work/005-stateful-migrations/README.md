# Work 005 — Stateful-продукты, миграции, тома

**Статус:** done (см. REPORT.md)
**Цель:** продукт с встроенной БД (SQLite) и жизненным циклом миграций `app`: мигратор
отрабатывает до запуска кандидата, данные живут в томе и переживают смену слота; обратная
миграция с несовместимой схемой запрещена.

## Декомпозиция

1. Мигратор: отдельный одноразовый контейнер (`OneShot`, без restart-политики), переопределение
   ENTRYPOINT из `migrate_command` (иначе образ приложения запускает сервер вместо мигратора),
   передача `IQD_TARGET_SCHEMA_VERSION`/`IQD_CURRENT_SCHEMA_VERSION` через overrides `BuildEnv`.
2. Тома: `volumes` + `db` (встроенная БД); владелец — uid приложения (по умолчанию 65534:65534),
   init-контейнер `iqd-initvol-*` от root выставляет `chown` (Docker создаёт том от root).
3. Порядок шагов деплоя: prepare → migrate → volumes → image → create → start → health → switch
   → stop_old → observe.
4. Защита отката: `ROLLBACK_INCOMPATIBLE`, если схема новее `min_compatible_version` релиза.
5. Проверка на полигоне: v1 (schema 1) → v2 (schema 2), данные (notes=1) сохраняются при смене слота.
