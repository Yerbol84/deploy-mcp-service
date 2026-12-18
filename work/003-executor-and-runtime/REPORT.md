# Ворк 003 — Исполнитель и runtime

## Что собирался делать

1. Разделить `serve` (интернет, без docker.sock) и `executor` (docker.sock + ledger-записи + секреты)
   по unix-socket, с повторной проверкой ключа на каждом вызове (IQD-ARCH-002/003).
2. Написать docker-драйвер (stdlib, Engine API по unix-socket) и runtime-движок:
   сети продукта `edge`/`int`, слоты blue/green `a`/`b`, порты 18000+, health-проба.
3. Манифест: строгий разбор + семантическая валидация (canon 03, IQD-MAN-*).
4. Секреты: AEAD (XChaCha20-Poly1305), мастер-ключ 0400 вне БД, версии, отзыв.
5. Выкладка через MCP: `create_product`, `validate_release`, `register_release`, `deploy_release`,
   `get_operation`, `get_stack_status`, `read_logs`, `rollback_release` + `get_deploy_checklist`.
6. Проверить всё на локальном полигоне: контейнер демо-продукта, секрет в env, второй релиз,
   откат.

## Анализ перед работой

- **Кто что может.** `serve` не имеет docker.sock и не должен писать ledger-мутации: он проксирует
  `/mcp` целиком (заголовки + тело) в `executor` по unix-socket `var/run/executor.sock` (0600).
  `executor` повторно проверяет `Authorization: Bearer` и scope — даже если бы `serve` скомпрометировали,
  без ключа исполнитель ничего не принимает (IQD-ARCH-003).
- **Образ по digest.** Манифест требует `image@sha256:…` (IQD-MAN-003). Локально собранный образ
  не имеет repo-digest (OrbStack/containerd его не считает). Решение для полигона: локальный
  registry `registry:2` на `127.0.0.1:15000`, пуш `127.0.0.1:15000/iqd-demo-api:<ver>`, digest из
  заголовка `Docker-Content-Digest`. Это не компромисс канона, а условие его соблюдения.
- **Двухслойная health-проба.** `executor` живёт вне сети продукта: при http-пробе он сначала пробует
  IP контейнера (если сам внутри docker-сети bridge — так и есть в контейнерной раскладке), затем
  опубликованный порт слота через `host.docker.internal`, затем уважает HEALTHCHECK образа.
- **Миграция состояния** (таблица `operations` + `operation_journal`): намерение пишется до действия;
  если исполнитель умер посреди операции, при старте она становится `NEEDS_HUMAN` — состояние не
  «додумывается» (IQD-DEP-005). `iqd cli op-resolve <id>` закрывает её решением человека.
- **Идемпотентность.** `UNIQUE(actor_id, idempotency_key)` + хэш тела: повтор с тем же телом
  возвращает ту же операцию, с другим телом — `IDEMPOTENCY_CONFLICT`. Активная операция на
  продукт+окружение одна (`one_active_operation`).

## Что сделано

| Файл | Назначение |
|---|---|
| `internal/docker/client.go` | Engine API: ping, version, pull, image inspect, container create/start/stop/remove/inspect/list/logs, network create/connect/remove, demux логов |
| `internal/manifest/manifest.go` | `Parse` (strict, DisallowUnknownFields), `Validate` (digest, секреты, ресурсы, профили, запрещённые опции), `Hash` |
| `internal/secrets/store.go` | `Set/Get/Latest/List/Revoke`, XChaCha20-Poly1305, AAD=`ref|version`, версии, отзыв |
| `internal/runtime/engine.go` | сети продукта, слоты, `EnsureNetworks`, `WaitHealthy`, `BuildEnv`, `Journal`/`Step` |
| `internal/runtime/ops.go` | `CreateOperation` (проверки: продукт/заморозка/активная операция/идемпотентность), `SetOperation`, `GetOperation`, `JournalOf` |
| `internal/runtime/deploy.go` | `Deploy` (регистрация), `Execute` (шаги: image → prepare → migrate → create → start → health → switch → stop_old → observe), `PreviousRelease`, `StackStatus`, `Logs` с маскировкой |
| `internal/runtime/migrate.go` | версия схемы, `migrate` (runner/app), ошибки `MIGRATION_FAILED`/`ROLLBACK_INCOMPATIBLE` |
| `internal/executor/executor.go` | процесс исполнителя: unix-socket 0600, recovery операций, сборка `api.Server` |
| `internal/api/server.go` | `Upstream` (прокси `/mcp`), `ServeListener`, `/healthz` с проверкой исполнителя |
| `internal/tools/runtime_tools.go` | 9 инструментов выкладки + `get_deploy_checklist` |
| `internal/tools/secret_tools.go` | `set_secret`, `list_secrets`, `revoke_secret_version` (значения не возвращаются) |
| `cmd/iqd/main.go` | роль `executor` (docker.sock), `serve` проксирует `/mcp` в исполнитель |
| `internal/cli/cli.go` | `op-resolve`, `product-freeze`, исправлена передача аргументов `cli` |
| тесты | `manifest_test.go` (10), `store_test.go` (5), `client_test.go` (demux), `api/tools_test.go` (4) |

## Проверено на полигоне (локально, не в отчёте о ворке 009)

| Шаг | Результат |
|---|---|
| `iqd cli init` + `scope-create` + `key-create` | ключ `iqd_mcp_operator_…`, pepper/master.key 0400 |
| `executor` + `serve` | `/healthz` → `status:ok`, `executor:true` |
| `create_product` | продукт + окружение `production` + scope `product:demo-api` |
| `validate_release` (плохой манифест) | все нарушения сразу с кодами и doc_ref |
| `set_secret` | версия 1, шифротекст 65 байт, в ledger/логах значения нет |
| `deploy_release` без секрета | `FAILED_SAFE`, шаг `prepare`, `SECRET_MISSING` |
| `deploy_release` с секретом | контейнер `iqd-demo-api-production-a`, `SUCCEEDED`, `/info` → `version 0.1.0, token_present true` |
| `get_stack_status`, `read_logs` | список контейнеров; логи с `untrusted:true` |
| второй релиз 0.2.0 | слот `b`, переключение `edge_state.published` → порт b, `stop_old` через 304-fix |
| `rollback_release` | возврат на `rel_8ba088e…` (0.1.0), слот `a`, старый слот остановлен |
| убийство исполнителя посреди операции | при старте `NEEDS_HUMAN`, затем `op-resolve` → `RESOLVED`, откат завершён |

## Найденные и исправленные баги (важно!)

1. **Фоновый деплой не запускался молча.** `Deploy` создавал операцию и сразу возвращал `QUEUED`;
   фоновая горутина вызывала `Deploy` вторично, но `UNIQUE(actor,idempotency_key)` возвращал
   существующую запись **без исполнения**. Переработано: `Deploy` — только регистрация (sync),
   `Execute` — шаги; `operation_id` равен `idempotency_key` (deep link).
2. **`stop_old` падал на 304.** `/containers/{id}/stop` возвращает 304, если контейнер уже остановлен;
   `APIError` отдавал это как ошибку. Добавлен `IsNotModified`.
3. **`read_logs` зависал.** `maskSecrets` держал открытый `rows` на `modernc.org/sqlite` (одно
   соединение) и внутри цикла вызывал `S.Get` (второй запрос). Курсор сначала вычитывается в слайс.
4. **`containersOf` падал с `docker недоступен`** — список контейнеров отдаёт `State` строкой
   (не объектом). Список теперь декодируется отдельной структурой.
5. **`StackStatus` перемножал окружения** — добавлено `AND e.environment='production'`.
6. **`iqd cli scope-create --data`** — флаги после подкоманды не разбирались; `cli` получает только
   `fs.Args()` после глобальных флагов.
7. **`initNode` не создавал `secrets/`** — добавлен `MkdirAll 0700`.
8. Валидатор требовал `runner_image` без проверки `migrations_dir` для `lifecycle=app` — исправлено.

## Отклонения / открытые точки

- `get_stack_status` возвращает контейнеры **через docker API исполнителя**, а не из ledger: это
  соответствует IQD-ARCH-002 (ledger — источник истины о намерениях, docker — о факте).
- `observe` по умолчанию 120 с (`IQD_OBSERVE_SECONDS`), на полигоне 3 с.
- Автоматический откат при падении наблюдения не делается: статус `FAILED_SAFE` + запись в журнал;
  «откат = новая выкладка предыдущего релиза» (IQD-DEP-009) — руками агента через `rollback_release`.
- `DumpDatabase` пока заглушка `BACKUP_FAILED` — логический дамп и проверка восстановления в ворке 005.
- Порт слота выводится из хеша продукта (18000+h / 18500+h): коллизии теоретически возможны, в
  009 заменю на аллокацию через `edge_state`.

## Следующий ворк 004

Auth/scope MCP-поверхность: `create_scope`, `create_key` (показ секрета один раз), `list_keys`,
`revoke_key`, `get_audit` — плюс конформанс-тесты ключей (TTL, отзыв, роль monitor без мутаций).
