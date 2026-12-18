# Ворк 005 — Stateful-продукты и миграции: репорт

## Что сделано

| Изменение | Файлы |
|---|---|
| `OneShot` у `ContainerSpec`: разовые контейнеры без restart-политики | `internal/docker/client.go` |
| Мигратор переопределяет ENTRYPOINT (`migrate_command`), `migrate_args` → Cmd | `internal/runtime/migrate.go`, `internal/manifest/manifest.go` |
| `BuildEnv`: overrides, не объявленные в манифесте, добавляются в env (иначе `IQD_TARGET_SCHEMA_VERSION` терялся) | `internal/runtime/engine.go` |
| Поля манифеста `user` (UID:GID приложения, по умолчанию 65534:65534) и `AppUser()` | `internal/manifest/manifest.go` |
| `bindsFor`, `volumeNames`; том БД монтируется и приложению, и мигратору | `internal/runtime/deploy.go` |
| Шаг `volumes`: init-контейнер `iqd-initvol-*` (root) → `chown 65534:65534`, `chmod 0775` | `internal/runtime/deploy.go` |
| Шаг `image` в деплое: локально по digest или pull (IQD-MAN-003) | `internal/runtime/deploy.go` |
| `RemoveContainerSoft` → `Stop` (если запущен) + `ForceRemove`; добавлен `Client.ForceRemove` | `internal/runtime/engine.go`, `internal/docker/client.go` |
| `register_release`: идемпотентно по содержимому (тот же digest+hash → `already_registered`, тот же id с другим содержимым → конфликт) | `internal/tools/runtime_tools.go` |
| `op-resolve` CLI: аргумент `--note` до позиционного id | `internal/cli/cli.go` |
| Тесты `deploy_test.go`: `AppUser`, `volumeNames` | `internal/runtime/deploy_test.go` |

## Проверено на полигоне

| Шаг | Результат |
|---|---|
| v0.1.0, schema 1, `migrate_command: ["python","/app/migrate.py"]` | `migrate` → `done`; `/info` → `{"schema":1,"migrations":[1],"notes":null}` |
| Запись заметки в v1 | `POST /notes` → `{"id":1}` |
| v0.2.0, schema 2 | `migrate` → `done` (`[1,2]`); `/info` → `{"version":"0.2.0","schema":2,"migrations":[1,2],"notes":1,"slot":"b"}` |
| Данные пережили смену слота | `notes: 1` (том `iqd_stateful-demo_production_db`) |
| Старый слот после `stop_old` | `Exited (137)` |
| Откат v2 → v1 | `FAILED_SAFE`, `ROLLBACK_INCOMPATIBLE: схема 2 несовместима с релизом 1` |

## Найденные баги и исправления

1. **Мигратор запускал сервер.** `migrate_command` попадал в `Cmd`, но ENTRYPOINT образа (сервер)
   оставался. → Переопределяем `Entrypoint`, передаём `migrate_args` в `Cmd`.
2. **`IQD_TARGET_SCHEMA_VERSION` не доходил.** `BuildEnv` применял overrides только к объявленным
   секретным переменным. → Добавляем необъявленные overrides в env (только не-секретные ключи).
3. **Том под root.** Docker создаёт том с owner root 0755, uid 65534 не мог записать БД.
   → init-контейнер `iqd-initvol-*` от root делает `chown`/`chmod`.
4. **Мигратор рестартовал после успеха** (`restart: unless-stopped`, exit 0 → early return без
   остановки задачи). → `OneShot` → `RestartPolicy: no`.
5. **Старый контейнер `Restarting` не удалялся** `Remove` (не `force`) → `409 Conflict` на create.
   → `RemoveContainerSoft` сначала останавливает, затем `ForceRemove`.
6. **Повторная регистрация релиза** давала `IDEMPOTENCY_CONFLICT` даже для того же содержимого.
   → сравнение `manifest_hash` + `image_digest`: то же → `already_registered: true`.
7. **`op-resolve` не принимал `--note` после id** (Go flag парсит до первого непривязанного
   аргумента). → Исправлено использование позиционного аргумента и запись note в `error_json`.
8. **Старые строки `releases` после смены схемы манифеста** (появилось `migrate_args`) — старый
   `release_id` совпадал по хэшу без поля, но `manifest_hash` считался по новой структуре.
   → Регистрация по содержимому сравнивает хэш фактической структуры; старый релиз удалён из
   тестовой БД (в проде миграция схемы манифеста — отдельная веха, см. ворк 009).

## Отклонения

- `user` в манифесте не входит в согласованный набор полей IQD-MAN-001 (там нет `user`) — добавлено
  как optional-поле для реальных образов, где приложение работает не под nobody. По умолчанию
  поведение совпадает с каноном (65534:65534).
- `migrate_args` — optional; без него `Cmd = ["up", migrations_dir]`.

## Следующее

Ворк 006 — ротация секретов и canary-политики (часть уже есть). Ворк 007 — дашборд. Ворк 008 —
Cloudflare edge. Ворк 009 — E2E-полигон в контейнере и выделение портов через `edge_state`.
