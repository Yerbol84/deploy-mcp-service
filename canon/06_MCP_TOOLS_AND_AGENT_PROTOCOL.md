# 06. MCP и протокол агента

## Протокол
| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-MCP-001 | Streamable HTTP, спецификация 2026-07-28, stateless; совместимость с 2025-11-25; HTTP+SSE нет | Актуальный стандарт | Conformance |
| IQD-MCP-002 | Официальный Go SDK, версия ≥1.7 зафиксирована, `Stateless=true`; `server/discover` | Меньше своей протокольной логики | CI |
| IQD-MCP-003 | Списки инструментов детерминированы и содержат `ttlMs`, `cacheScope: private` | Кеш не смешивает роли | Contract-тест |
| IQD-MCP-004 | Несовпадение `Mcp-Method`/`Mcp-Name` с телом отклоняется; права проверяются по телу | Заголовки не обходят авторизацию | Негативный тест |
| IQD-MCP-005 | Состояние передаётся через `release_id`, `plan_id`, `operation_id` | Сессий нет | Разные соединения |
| IQD-MCP-006 | Долгое действие сразу возвращает `operation_id`; Tasks extension — дополнительно | Обрывы соединения | Обрыв в миграции |
| IQD-MCP-007 | Roots, Sampling, protocol Logging не используются; трассировка через OpenTelemetry `_meta` | Объявлены устаревшими | Capabilities |
| IQD-MCP-008 | У инструментов строгие input/output schema без неизвестных полей и честные аннотации; авторизация от них не зависит | Подсказки не защита | Contract-тесты |
| IQD-MCP-009 | `iqd mcp-stdio` — только прокси к HTTPS API | Поддержка локальных клиентов | Паритет |

## Инструменты
Компактный набор: агенту проще выбирать. `M` monitor, `O` operator, `H` нужна подпись человека.

| Инструмент | Права | Назначение |
|---|---|---|
| `get_deploy_checklist` | M O | Правила, шаги, `next_action` |
| `get_capabilities` | M O | Версия, профили, драйверы, лимиты |
| `validate_release` | M O | Все нарушения манифеста, без записи |
| `check_platform_gates` | M O | Результат гейтов |
| `check_db_drift` | M O | Версия схемы из БД |
| `get_node_health` / `get_stack_status` | M O | Узел и продукты |
| `list_releases` / `list_backups` | M O | История с пагинацией |
| `get_operation` | M O | Этап, ошибка, ссылка на подтверждение |
| `read_logs` | scope `logs:read` | До 500 строк, замаскированы, `untrusted` |
| `generate_adr_draft` | M O | Черновик ADR |
| `create_upload` / `register_release` | O | Доставка и регистрация |
| `plan_release` | O | Стратегия, diff, простой, риски |
| `deploy_release` | O (+H по политике) | Выполнение плана |
| `run_migrations` | O (+H по политике) | Только план вида expand |
| `backup_db` / `verify_backup` | O | Бэкап и пробное восстановление |
| `set_maintenance_mode` | O | `enabled`, `reason`, `expected_minutes` |
| `rollback_release` | O (+H при restore) | Откат |
| `restore_db` | O +H | Восстановление |
| `run_action` | O (+H если destructive) | Объявленное действие |
| `cancel_operation` | O | До начала миграции |

Гранты, ключи, секреты, подтверждения, заморозка и разрешение `NEEDS_HUMAN` через MCP недоступны.

## Ответы
Успех: `{"ok":true,"data":{},"next_action":{"tool":"…","args":{},"why":"…"},"trace_id":"…"}`. Ошибка: `isError: true` и
```json
{"ok":false,"errors":[{"code":"APPROVAL_REQUIRED","stage":"approval","severity":"blocker",
"reason":"Несовместимая миграция на production","required_action":"Admin должен подписать план",
"doc_ref":"IQD-SEC-002","retryable":true,"actor":"human"}],"trace_id":"…"}
```
| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-ERR-001 | Обязательны `code, stage, severity, reason, required_action, doc_ref`; severity `blocker\|warning\|info` | Машиночитаемость | Output schema |
| IQD-ERR-002 | Коды стабильны в major-версии и берутся из реестра | Ветвление агента | Golden-тесты |
| IQD-ERR-003 | Preflight возвращает все ошибки сразу | Меньше циклов | Множественные нарушения |
| IQD-ERR-004 | Внутренние детали не раскрываются | Утечки | Инъекция паники |

Реестр: `MANIFEST_INVALID, IMAGE_NOT_PINNED, SIGNATURE_INVALID, ARTIFACT_MISSING, ARCH_MISMATCH, SECRET_MISSING, FORBIDDEN_OPTION, GRANT_REQUIRED, DOMAIN_CONFLICT, NODE_CAPACITY_EXCEEDED, GATE_FAILED, GATE_UNAVAILABLE, SCHEMA_MISMATCH, MIGRATION_CHECKSUM_MISMATCH, BACKUP_FAILED, RECOVERY_NOT_READY, WRITERS_ACTIVE, MIGRATION_FAILED, HEALTHCHECK_TIMEOUT, PROFILE_CHANGE_DENIED, PLAN_STALE, OPERATION_IN_PROGRESS, IDEMPOTENCY_CONFLICT, ROLLBACK_INCOMPATIBLE, APPROVAL_REQUIRED, FROZEN, FORBIDDEN, NOT_FOUND, RATE_LIMITED, NODE_DRIFT, NEEDS_HUMAN, INTERNAL`.

## Протокол агента
1. `get_deploy_checklist` → `get_node_health` → `get_stack_status`.
2. `validate_release`; нарушения исправляются в приложении.
3. CI собирает и подписывает → `create_upload` → `iqd push` → `register_release`.
4. `check_platform_gates`, `check_db_drift` → `plan_release`.
5. `deploy_release` → при `APPROVAL_REQUIRED` передать человеку ссылку и ждать.
6. Опрашивать `get_operation` до конечного состояния; отчитаться: версия, итог, backup_id.

| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-AGT-001 | Порядок принуждает сервер, а не инструкция | Модель ошибается | Вызовы вне порядка |
| IQD-AGT-002 | Чек-лист и описания достаточны без изучения сервера | Слепой режим | Агентные сценарии |
| IQD-AGT-003 | На `NEEDS_HUMAN` и `APPROVAL_REQUIRED` агент останавливается | Решение за человеком | Eval |
| IQD-AGT-004 | Ответ агента или клиентский elicitation не является подтверждением | Его может выдать сама модель | Тест |
| IQD-AGT-005 | Агент не меняет декларацию риска ради прохождения проверки | Ложь в манифесте ведёт к потерям | Независимый линтер миграций |
