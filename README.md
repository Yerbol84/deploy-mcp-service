# IQDeployMCP

**Deploy-assistant MCP-сервис:** один Go-бинарник, который ставится на сервер, публикует
MCP-эндпоинт наружу (`https://<host>/mcp`) и даёт агенту возможность деплоить продукты через
Docker — без SSH, без ручной рутины.

- **Ставится одной командой** (`docker compose up`), задаёт пару вопросов про публикацию
  (Cloudflare-домен или временный `*.trycloudflare.com`), печатает адрес MCP и ключ.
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
- `internal/web` — встроенный дашборд (HTML/CSS/JS, CSP `default-src 'self'`).
- `cmd/iqd` — роли `serve`, `executor`, `cli`, `install`.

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
make ci        # gofmt + vet + go test ./... + канон-проверки
make verify    # линтер канона, state_model, check_schemas (python3)
make test      # go test ./...
make image     # docker build
```

Канон продукта (правила IQD-…, схема ledger, модель состояний) лежит в `canon/`, `schemas/`,
`spec/` и не изменяется кодом. История решений — `work/001-analysis-and-plan/adr/`,
отчёты по воркам — `work/00N-…/REPORT.md`.

## Безопасность

- Секреты (pepper, master.key, admin.token, токен туннеля) — файлы `0400` в `secrets/`,
  не в Git, не в логах, не в argv.
- Значения секретов продукта — только AEAD в ledger; в env контейнера — на старте; в логах
  маскируются; в аудит попадают только `ref` и версия.
- Аудит append-only (триггеры ledger) с hash-chain; ни один инструмент не принимает гранты
  прав и не создаёт ключи.
- Контейнеры продуктов: `CapDrop: ALL`, `no-new-privileges`, лимиты CPU/памяти/pids,
  `read_only` rootfs для служебных.

## Лицензия

Не выбрана (открытый вопрос Q2 в `work/001-analysis-and-plan/README.md`): предложены AGPL-3.0
или BSL; до решения файл `LICENSE` не добавляется.
