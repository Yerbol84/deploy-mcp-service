# Ворк 006 — ротация и TTL: репорт

## Что сделано

| Изменение | Файл |
|---|---|
| Таблица `operation_secrets` | `internal/ledger/schema.sql` |
| `pinSecrets`, `secretRotated`, перевыкладка при ротации | `internal/runtime/deploy.go` |
| `BuildEnvPinned` (пин версий) | `internal/runtime/engine.go` |
| `TTLPolicy`/`ClampTTL` (operator 30/90 д, monitor 90/180 д) | `internal/auth/scopes.go` |
| Применение TTL в API и CLI, опции дашборда | `internal/api/admin.go`, `internal/cli/cli.go`, `internal/web/assets/app.html` |
| Тесты | `internal/runtime/deploy_test.go`, `internal/auth/keys_test.go` |

## Проверено (go test)

- `TestBuildEnvPinned` — пин v1 при наличии v2; без пина — v2 (IQD-SEC-010).
- `TestPinSecretsIdempotent` — повторный вызов пин не меняет, одна строка в `operation_secrets`.
- `TestSecretRotated` — без ротации no-op; после `Set` v2 — перевыкладка; после выкладки v2 — снова no-op.
- `TestTTLPolicy` — дефолты и максимумы по ролям (IQD-KEY-003).

## Проверено на контейнерном полигоне (E2E через MCP)

| Шаг | Результат |
|---|---|
| create_product → set_secret v1 → register_release → deploy `e2e-pin-1` | SUCCEEDED; `iqd-e2e-api-production-a` Up, `DEMO_TOKEN` = v1 |
| set_secret v2 → deploy `e2e-pin-2` (тот же релиз, до фикса) | SUCCEEDED `already-active` (no-op) — **найденный пробел** |
| после фикса: deploy `e2e-pin-3` (тот же релиз, секрет ротирован) | SUCCEEDED; слот a→b, порт 18841, `DEMO_TOKEN` = v2 (rotated) |

## Найденные проблемы и исправления

1. **No-op «already-active» блокировал ротацию секрета** — повторный deploy того же релиза не
   менял контейнер. → `secretRotated()`: если последняя действующая версия секрета отличается от
   зафиксированной успешной выкладкой, выполняется полная перевыкладка с новыми пинами.
2. **Пин искался по «последней операции»** — после no-op операций без пинов поиск промахивался.
   → JOIN `operation_secrets` с успешными операциями продукта/окружения по `ref`, ORDER BY updated_at.
3. **TTL не ограничивался каноном** (раньше 365 дней). → `ClampTTL`.
4. **Дашборд предлагал 8760h** — теперь 24h/720h/2160h; сервер всё равно клампит по роли.

## Отклонения / на будущее

- Отзыв версии (`revoke_secret_version`) делает `Get` ошибкой → выкладка/откат с этой версией
  падает `SECRET_MISSING` (FAILED_SAFE, шаг prepare). Отдельный тест отката на отозванную версию
  не написан — поведение следует из `Get` (revoked_at IS NULL) + пина.
- Ротация секрета требует нового `idempotency_key` (иначе вернётся прежняя операция) — это
  ожидаемая идемпотентность, описано в подсказке `set_secret`.
