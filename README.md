# IQDeployMCP

**Deploy-assistant MCP-сервис:** один Go-бинарник, который ставится на сервер, публикует
MCP-эндпоинт наружу (`https://<host>/mcp`) и даёт агенту возможность деплоить продукты через
Docker — без SSH, без ручной рутины.

- **Ставится одной командой** (`./run_local.sh up` на Linux или `scripts\windows\install.ps1`
  на Windows), задаёт пару вопросов про публикацию (Cloudflare-домен или временный
  `*.trycloudflare.com`), печатает адрес MCP и ключ.
- **Две платформы хоста:** Linux (compose, unix-сокеты) и Windows (нативные `iqd.exe` +
  Docker Desktop/WSL2, named pipes, NTFS ACL; `IQD-WIN-001…014`). Продукты в обоих случаях —
  Linux-контейнеры.
- **Владелец входит в дашборд**, создаёт scope и ключ с ограничениями (полный доступ / только
  мониторинг / конкретный продукт). Без ключа MCP-**доступ** закрыт: `/mcp` всегда отвечает
  `401 JSON`, никогда HTML и никогда redirect.
- **Деплой через MCP**: `create_product → set_secret → register_release → deploy_release`
  (blue/green слоты, миграции, health, откат). Всё пишется в ledger с haш-цепочкой аудита.
- **Лёгкий**: Go, встроенный дашборд (без внешних ресурсов), SQLite (modernc, без CGO),
  два процесса (`serve` без docker.sock, `executor` с docker.sock) и опциональный `cloudflared`.

## Документация агента

- `AGENTS.md` — регламент оператора (установка, ключи, деплой, ошибки, edge).
- `DEPLOY_AGENT_PROMPT.md` — готовый промт для передачи другому агенту.

## Быстрый старт (локальный полигон)

```sh
# 1) первичная установка: секреты (0400), scopes, bootstrap-ключ, вопросы про публикацию
./run_local.sh up
# 2) дашборд и healthz
open http://127.0.0.1:18880/      # вход: токен из secrets/admin.token (его печатает install) или IQD_ADMIN_TOKEN
docker exec iqd-executor cat /var/lib/iqd/secrets/admin.token
curl http://127.0.0.1:18880/healthz
```

`up` собирает образ, прогоняет `iqd install` (idempotent) и поднимает `iqd-executor` + `iqd-serve`.
Bootstrap-ключ печатается один раз — сохраните его.

## Быстрый старт (Windows, нативно)

Поддерживается Windows 10 22H2 (build 19045+) и Windows 11 с Docker Desktop (WSL2-бэкенд);
права администратора в рантайме не нужны, TCP-эндпоинт Docker не используется (`IQD-WIN-001…003`).
Windows 10 build 19041–19044 работает с явным предупреждением и статусом
`platform.support=unsupported` в `get_capabilities` и `/healthz` (`IQD-WIN-016`, ADR-112);
Windows Server и сборки ниже 19041 отклоняются preflight-проверкой.

```powershell
# 1) одна команда: preflight, получение/сборка iqd.exe, install, Scheduled Tasks, healthz
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1
# 2) healthz и дашборд (вход — токен из secrets\admin.token)
Invoke-RestMethod http://127.0.0.1:18880/healthz
.\run_local.ps1 status
# 3) ключ MCP (показывается один раз)
.\run_local.ps1 key
```

Что происходит: `iqd.exe serve` (HTTP `127.0.0.1:18880`) и `iqd.exe executor` работают
нативными процессами от текущего пользователя; IPC — named pipe
`\\.\pipe\iqd-executor-<hash>` с protected DACL; Docker Engine API — штатный pipe
`\\.\pipe\docker_engine`; данные — `%LOCALAPPDATA%\IQDeployMCP` (переопределяется
`-DataDir` / `IQD_DATA_DIR` / `--data`); секреты — protected DACL (эквивалент `0400`).
Автозапуск — Scheduled Tasks `IQD Executor` и `IQD Serve` (At log on, RunLevel Limited).

```powershell
.\run_local.ps1 up | down | status | logs | key [scope] [role] [products] [caps]
.\run_local.ps1 exec cli edge quick          # edge и остальные команды CLI — в окружении узла
.\run_local.ps1 uninstall [-Force]           # задачи, контейнеры/сети/тома IQD, данные, бинарник
```

- Если Docker Desktop не запущен, `up` стартует его и ждёт до 180 с; `executor` при старте
  ждёт готовности Docker до 120 с (`IQD_WAIT_DOCKER=1`).
- Если аккаунт не в группе `docker-users`, скрипт один раз запросит UAC для добавления и
  попросит перелогиниться — это единственное повышение прав (`IQD-WIN-008`).
- `network.host` на Windows в 0.3.0 не поддерживается: `validate_release`/`register_release`
  вернут `UNSUPPORTED_ON_PLATFORM`, `get_capabilities.platform.host_network=false`
  (`IQD-WIN-011`). Bridge-продукты, bundled PostgreSQL, Caddy и cloudflared работают.
- Требование к автозапуску после перезагрузки: в Docker Desktop включено
  «Start Docker Desktop when you sign in»; `up` проверяет настройку и предупреждает.
- Сборка без установки: `make build-windows` → `bin\iqd.exe`; локальный CI:
  `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\ci.ps1`.
- `iqd cli edge quick` (и выбор `[2]` в мастере) проверяет публичную доступность адреса
  (DNS + `GET /healthz` → 200, до 45 с, `IQD_EDGE_CHECK_SECONDS`): CLI при неуспехе
  печатает причину и выходит с ненулевым кодом, мастер установки — предупреждает, а
  `edge status` показывает `reachable` и `checked_at` (`IQD-WIN-018`, ADR-113).
- Stateful-продукты с bundled PostgreSQL на Windows работают, но до отдельной приёмки
  помечаются как **experimental** (ворк 015, R5): blue/green с томом БД не откатывает
  данные, том `iqd_<product>_<env>_db` сохраняется между релизами.
- Диагностические `WARNING` Docker в stderr — не ошибка: скрипты принимают решение
  только по коду возврата (`IQD-WIN-015`).

### Обновление (Windows)

Версия продукта и пути всегда берутся из `iqd.exe` и аргументов запуска, а не из
сохранённого `config.json` (`IQD-WIN-017`); данные, ключи, релизы и продукты сохраняются.

```powershell
# 1) бэкап каталога данных (ledger.sqlite + secrets + releases)
Copy-Item -Recurse "$env:LOCALAPPDATA\IQDeployMCP" "$env:LOCALAPPDATA\IQDeployMCP.backup"
# 2) остановить задачи (данные остаются на диске)
.\run_local.ps1 down
# 3) получить новый код и пересобрать бинарник (или скачать release и передать -Binary)
git pull
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1 -Rebuild
# 4) проверить версию и здоровье
Invoke-RestMethod http://127.0.0.1:18880/healthz
```

`install.ps1` сам пересобирает `bin\iqd.exe`, если он старше `internal\config\config.go`;
`-Rebuild` форсирует сборку. Без Go используется существующий `bin\iqd.exe` (с
предупреждением) или скачивается release-бинарник текущей версии.

### Windows: диагностика

| Симптом | Что проверить |
|---|---|
| `docker info` → access denied | аккаунт не в `docker-users`: `.\run_local.ps1 up` предложит добавить (UAC), затем перелогиньтесь |
| `status`: `healthz unavailable` | `.\run_local.ps1 logs`; задачи `IQD Executor`/`IQD Serve` в Task Scheduler; порт `-Port` |
| `executor` не поднялся после перезагрузки | Docker Desktop не стартует при входе — включите «Start Docker Desktop when you sign in» |
| `UNSUPPORTED_ON_PLATFORM` в `validate_release` | манифест использует `network.host` — на Windows 0.3.0 он не поддержан, нужен bridge-релиз |
| `iqd.exe not found` | `make build-windows` или `scripts\windows\install.ps1`; либо `-Binary <path>` |
| `WARNING: unsupported Windows build 19041` | Windows 10 19041–19044: работа разрешена, статус `platform.support=unsupported`; обновите Windows до 22H2 для полной поддержки (`IQD-WIN-016`) |
| `ПРОВЕРКА СНАРУЖИ НЕ ПРОЙДЕНА` у quick tunnel | адрес `*.trycloudflare.com` ещё не резолвится или исходящий трафик cloudflared блокируется сетью/прокси; повторите `.\run_local.ps1 exec cli edge status` или используйте `edge cloudflare` (`IQD-WIN-018`) |
| `docker info` пишет `WARNING` в stderr | это не ошибка: готовность Docker определяется по коду возврата (`IQD-WIN-015`) |
| после обновления `healthz` показывает старую версию | пересоберите бинарник: `scripts\windows\install.ps1 -Rebuild` (`IQD-WIN-017`) |

Полное удаление: `.\run_local.ps1 uninstall` (с подтверждением) или `-Force`.

### Публикация наружу

```sh
# временный адрес без домена (best-effort, URL меняется при рестарте)
docker exec iqd-executor /usr/local/bin/iqd cli --data /var/lib/iqd edge quick

# именованный туннель Cloudflare (нужна зона и API-токен: Zone:DNS:Edit, Zone:Read, Account:Tunnel:Edit)
docker exec -it iqd-executor /usr/local/bin/iqd cli --data /var/lib/iqd edge cloudflare
#   мастер спросит зону, поддомен и токен (скрытый ввод); создаст туннель, ingress,
#   proxied CNAME, ssl=strict, контейнер iqd-cloudflared и сохранит URL

# статус / выключить edge
docker exec iqd-executor /usr/local/bin/iqd cli --data /var/lib/iqd edge status
docker exec iqd-executor /usr/local/bin/iqd cli --data /var/lib/iqd edge off
```

Туннели не вставляют страницы Cloudflare: `/mcp` всегда JSON (`401` без ключа, без `Location`,
`Cache-Control: no-store`), дашборд — отдельный HTML только на `GET /`. Неизвестный `Host` при
настроенном edge → `421`.

`edge quick` после получения URL проверяет его снаружи (DNS + `GET /healthz` → 200, до 45 с,
`IQD_EDGE_CHECK_SECONDS`): при неуспехе CLI печатает причину и выходит с кодом 1, а `edge status`
показывает `reachable` и `checked_at` (`IQD-WIN-018`, ADR-113). Мастер `iqd install` в этом
случае продолжает работу с предупреждением.

Вход в дашборд по локальному `http://127.0.0.1:18880` выдаёт cookie без атрибута `Secure`;
за HTTPS-прокси туннеля (`X-Forwarded-Proto: https`) и по TLS — с `Secure` (ADR-114).
Для автоматизации `/api/*` по-прежнему принимает `Authorization: Bearer <IQD_ADMIN_TOKEN>`.

## Дашборд: мониторинг и управление (0.5.0, work 016)

Дашборд встроен в бинарник (CSP `default-src 'self'`, без CDN и сборки) и работает одинаково
на Linux и Windows; данные и действия идут только через admin-API исполнителя (`serve`
проксирует, docker.sock у `serve` нет).

- **Обзор** — счётчики продуктов по состояниям (`active/disabled/degraded/frozen/failed`),
  здоровье узла (executor, Docker, edge, диск), активные операции, последние события аудита.
- **Продукты** — список с поиском/фильтрами и карточка: состояние, активный релиз/слот/домен,
  контейнеры (статус, health, restarts, uptime), CPU/память (one-shot stats, кэш 2 с),
  БД (режим/схема), логи, релизы, операции, секреты (только запись).
- **Выключить/включить продукт — одна кнопка с подтверждением** (последствия и предупреждение,
  если у продукта нет домена). Выключение идемпотентно, пишется в аудит (`product.disable` /
  `product.enable`, `via=dashboard`), при активной операции возвращает `409 OPERATION_IN_PROGRESS`.
  Контейнеры приложения останавливаются, БД, релизы, ключи и данные сохраняются.
- **Заглушка для пользователя:** выключенный продукт с доменом отвечает `503` со страницей
  «выключен владельцем» (`Retry-After`, `Cache-Control: no-store`), а не ошибкой соединения;
  сайт остаётся в конфигурации Caddy, флаг — `flags/<product>.on` + `edge_state`. Владелец может
  задать свой HTML заглушки (санитайзер: белый список тегов, без скриптов/стилей/iframe).
- **Деплой → «Образ из реестра»** — pull + inspect до регистрации (pin by digest), форма
  манифеста с живым предпросмотром, `validate → register → deploy` и прогресс операции.
  Вкладка «Git-репозиторий» — этап 2 (work 017), честно помечена «недоступно» и не имитируется.
- **Документация** — 12 встроенных документов (быстрый старт, продукты, деплой из дашборда,
  выключение/заглушка, контракт выкладки, миграции, edge, ключи, протокол агента, платформы,
  обновление, коды ошибок), поиск и рендер без `innerHTML`.
- **Доступ** (ключи, scopes, гранты, секреты, заморозка), **Аудит** (фильтры, детали),
  **Система** (healthz, версия, платформа, edge, Docker, диск, подсказки обновления).
- **Темы** — светлая/тёмная по `prefers-color-scheme` и вручную, адаптивность до 360 px,
  состояния loading/empty/error/offline, фокус-кольца и подтверждения для необратимых действий.
- Все мутации требуют admin-сессии (cookie по схеме запроса или Bearer `IQD_ADMIN_TOKEN`),
  проверяют `Origin` и `Content-Type: application/json`; ошибки — `{ok:false, code, error}`.

Канон: `canon/14_DASHBOARD.md` (`IQD-DASH-001…012`), ADR-115…117. Анализ, дизайн, план и
отчёт: `work/016-dashboard/`. Ключевые маршруты admin-API: `GET /api/overview`,
`GET /api/products`, `GET /api/products/{id}`, `POST /api/products/{id}/{disable,enable,freeze}`,
`PUT /api/products/{id}/maintenance-page`, `GET /api/operations`, `POST /api/operations/{id}/resolve`,
`POST /api/images/resolve`, `POST /api/releases/{validate,register}`, `POST /api/deploy`,
`POST /api/rollback`, `GET /api/docs`, `GET /api/docs/{slug}`, `GET /api/secrets|grants|edge|system|logs`,
`POST /api/logout`.

## Ключи и ограничения доступа

Ключи **создаются только владельцем** в дашборде (`POST /api/keys` через сессию) или CLI; агент
не может выдать себе ключ. Ключ: `iqd_mcp_<role>_<prefix>_<secret>`, в ledger только HMAC
(pepper вне БД), показывается один раз, живёт по TTL, отзывается мгновенно.

| Scope | Что может |
|---|---|
| роль `monitor`, caps `[]` | читать состояние (`get_stack_status`, `/api/session` нет), без деплоя |
| `products: ["demo-api"]` | только этот продукт (чужие → `NOT_FOUND`), deploy/rollback/секреты в его именах |
| caps `secret:write`, `deploy:execute`, ... | закрытый список; `db:restore` отсутствует вовсе |

Доступные MCP-инструменты: `get_capabilities`, `get_node_health`, `integration_check`,
`list_docs`, `read_doc`, `get_deploy_checklist`, `create_product`, `validate_release`,
`register_release`, `deploy_release`, `rollback_release`, `get_operation`, `get_stack_status`,
`read_logs`, `set_secret`, `list_secrets`, `revoke_secret_version`.

## Подключение агента

```http
POST https://<ваш-адрес>/mcp
Authorization: Bearer iqd_mcp_operator_<prefix>_<secret>
Content-Type: application/json
Mcp-Method: tools/call
Mcp-Name: get_stack_status
```

Транспорт — Streamable HTTP, stateless JSON-RPC 2.0. Ключ — только в заголовке (`?key=` не
принимается). Ответы несут `structuredContent` и текстовую копию, списки инструментов —
`ttlMs`/`cacheScope: private`.

## Архитектура

```
MCP-клиент (агент) ──HTTPS──► cloudflared (iqd-cloudflared) ──► iqd-serve (без docker.sock)
                                                                       │ unix-socket 0600
                                                                       ▼
                                                                 iqd-executor (docker.sock, ledger, секреты)
                                                                       │
                                                                       ├─ Docker: iqd_<p>_edge / iqd_<p>_int, слоты a|b
                                                                       ├─ Caddy iqd-edge (127.0.0.1:18080): домены → слоты
                                                                       ├─ PostgreSQL iqd-<p>-<env>-db (внутренняя сеть)
                                                                       └─ ledger.sqlite (WAL, hash-chain аудит)
```

- `internal/api` — HTTP: `/healthz`, `/mcp`, `/api/*` дашборда, карточка `/`, встроенный UI.
- `internal/mcp` — JSON-RPC 2.0 + `tools/list`/`tools/call` (проверка `Mcp-Method`/`Mcp-Name`).
- `internal/tools` — инструменты агента: capability-gate, scope-фильтр, `NOT_FOUND` для чужих.
- `internal/runtime` — движок: сети, тома, blue/green, health, миграции, откат, журнал шагов.
- `internal/manifest` — валидация манифеста релиза (закрытые поля, pin by digest, профили).
- `internal/secrets` — XChaCha20-Poly1305, AAD `ref|version`, мастер-ключ в файле 0400.
- `internal/auth` — scopes, ключи (HMAC+pepper), закрытый список capability.
- `internal/edge` — драйверы публикации: quick tunnel и named tunnel Cloudflare (API v4).
- `internal/platform` — единственное место различий ОС: unix-сокеты/`0400`/`Statfs` на Linux,
  named pipes/NTFS DACL/`GetDiskFreeSpaceEx`/`file:///` DSN на Windows (build tags).
- `internal/web` — встроенный дашборд (HTML/CSS/JS, CSP `default-src 'self'`).
- `cmd/iqd` — роли `serve`, `executor`, `cli`, `install`.

### Windows-вариант архитектуры

```
MCP-агент ──HTTPS──► cloudflared (bridge, http://host.docker.internal:18880)
                          │
                    iqd.exe serve (native, 127.0.0.1:18880)
                          │ \\.\pipe\iqd-executor-<hash>  DACL: user+SYSTEM+Admins
                    iqd.exe executor (native, обычный пользователь)
                          │ \\.\pipe\docker_engine
                    Docker Desktop (WSL2 VM): продукты, Caddy, cloudflared, PostgreSQL
```

На Windows health-probe продукта идёт на published-порт `127.0.0.1:<port>`, а при его
отсутствии — через разовый probe-контейнер в edge-сети (`IQD-WIN-013`); edge-дефолты —
сеть `bridge`, serve `http://host.docker.internal:18880`, токен named tunnel передаётся
через env `TUNNEL_TOKEN` (`IQD-WIN-012`).

## Host network (Work 013, IQD-NET-006)

Операторский манифест может объявить `"network": {"host": true, "egress": "internet", ...}` —
продукт запускается с `NetworkMode=host` (без сетей/алиасов/port-mapping Docker) и получает
`IQD_LISTEN_PORT` из выделенного диапазона 20000+ (слот B — +500) и `IQD_BIND_ADDR=0.0.0.0`.
Приложение обязано слушать этот порт. Валидация запрещает `host` вместе с `depends_on` и
`published_ports`; `egress` обязан быть `internet`. Caddy upstream и healthcheck IQD ходят
на `<host-gateway>:<порт слота>`; для bundled PostgreSQL URL приложения получает IP контейнера
БД в int-сети (host-контейнер не резолвит Docker DNS). Откат — обычный `rollback_release`
на bridge-релиз; `network.host` аддитивен.

## Команды CLI

```
iqd install                       # мастер: секреты, scopes, bootstrap-ключ, публикация, config.json
iqd serve --addr 0.0.0.0:8080     # интернет-процесс (без docker.sock)
iqd executor                      # привилегированный процесс (docker.sock, ledger)
iqd cli init                      # только секреты узла
iqd cli scope-create --name … --role monitor|operator --products '["*"]' --caps '[…]'
iqd cli key-create --scope <name>
iqd cli op-resolve <operation_id> --note "…"
iqd cli product-freeze <product_id> [--on=false]
iqd cli grant-add --kind domain|network --value … [--product <id>]
iqd cli grant-list [--product <id>] [--kind domain|network]
iqd cli edge status|quick|cloudflare|off
iqd cli edge caddy on|off|status
```

## Разработка

```sh
make ci            # gofmt + vet + go test ./... + канон-проверки
make verify        # линтер канона, state_model, check_schemas (python3)
make test          # go test ./...
make build-windows # кросс-сборка bin/iqd.exe (GOOS=windows, CGO_ENABLED=0)
make image         # docker build
```

На Windows локальный эквивалент: `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\ci.ps1`
(gofmt, vet, `go test ./...` включая windows-тесты, сборка, синтаксис PowerShell, канон при наличии Python).
В CI добавлен отдельный job `windows` (`windows-latest`) и cross-build `GOOS=windows` в Linux-job
(`IQD-WIN-014`).

Канон продукта (правила IQD-…, схема ledger, модель состояний) лежит в `canon/`, `schemas/`,
`spec/` и не изменяется кодом. История решений — `work/001-analysis-and-plan/adr/`,
отчёты по воркам — `work/00N-…/REPORT.md`.

## Безопасность

- Секреты (pepper, master.key, admin.token, токен туннеля) — файлы `0400` в `secrets/`
  на Linux и protected DACL (текущий пользователь, SYSTEM, Администраторы) на Windows;
  не в Git, не в логах, не в argv.
- Межпроцессный канал `serve`↔`executor` — unix-socket `0600` на Linux и named pipe с
  protected DACL на Windows; Docker API — только локальный unix-socket / named pipe
  `\\.\pipe\docker_engine`, без неаутентифицированного TCP (`IQD-WIN-003/004`).
- Значения секретов продукта — только AEAD в ledger; в env контейнера — на старте; в логах
  маскируются; в аудит попадают только `ref` и версия.
- Аудит append-only (триггеры ledger) с hash-chain; ни один инструмент не принимает гранты
  прав и не создаёт ключи.
- Контейнеры продуктов: `CapDrop: ALL`, `no-new-privileges`, лимиты CPU/памяти/pids,
  `read_only` rootfs для служебных.

## Лицензия

Не выбрана (открытый вопрос Q2 в `work/001-analysis-and-plan/README.md`): предложены AGPL-3.0
или BSL; до решения файл `LICENSE` не добавляется.
