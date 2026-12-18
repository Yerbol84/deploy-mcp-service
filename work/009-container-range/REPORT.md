# Ворк 009 — E2E-полигон в контейнере: репорт

## Что сделано

| Изменение | Файл |
|---|---|
| Два сервиса: `iqd-executor` (docker.sock, ledger, секреты) + `iqd-serve` (порт 127.0.0.1:18880, без docker.sock) из одного образа; общий том `./var/iqd`; `group_add: ["0"]` для сокета | `compose.yaml` |
| `run_local.sh`: init через `install`, `key`/`exec` через iqd-executor, дефолтный `IQD_ADMIN_TOKEN` | `run_local.sh` |
| `IQD_OBSERVE_SECONDS` в compose | `compose.yaml` |

## Проверено на полигоне (контейнерный узел)

| Шаг | Результат |
|---|---|
| `./run_local.sh up` | оба контейнера подняты, `iqd-serve` healthy, `/healthz` → `{"status":"ok"}` |
| `install` при первом `up` | секреты (0400), scopes admin+monitor-all, bootstrap-ключ |
| `cli scope-create` + `cli key-create` в контейнере | ключ e2e выдан |
| MCP через `http://127.0.0.1:18880/mcp` с ключом | `create_product` → ok, scope `product:e2e-api` создан автоматически |
| `set_secret` | ok, значение не возвращено |
| `register_release` (secret_ref `e2e-api/demo-token`) | `rel_62c36f263a358b8d` |
| `deploy_release` → `get_operation` | `SUCCEEDED`, шаги prepare/migrate/volumes/image/create/start/health/switch/stop_old/observe |
| контейнер `iqd-e2e-api-production-a` | Up, `127.0.0.1:18341->8080`; `/info` → `token_present: true` |
| секрет в env контейнера | `DEMO_TOKEN=e2e…` внедрён; в логах/ledger — нет |
| дашборд `POST /api/login` (admin token) → cookie → `/api/session`, `/api/keys`, `/api/audit` | 200; ключи без секретов; аудит 17 записей |
| `serve` проксирует `/mcp` и `/api/*` исполнителю по UDS 0600 | работает; executor не слушает TCP |

## Найденные проблемы и исправления

1. **docker.sock 0660 root:root** — uid 10001 executor'а не мог подключиться (`permission denied`).
   → `group_add: ["0"]` только для executor (привилегированный компонент по канону).
2. **Образ без `install` при init** — `run_local.sh` вызывал команду до сборки. → `build` перед init.
3. **Observe 120с по умолчанию** — на полигоне операция висела минуты. → `IQD_OBSERVE_SECONDS=15`.
4. **Осиротевший контейнер `iqd-serve`** от прежней односервисной раскладки. → удалён; в
   `run_local.sh` рекомендуется `--remove-orphans` при смене compose.
5. **bind-mount `./var/iqd` под OrbStack** — каталог, созданный хостом (uid 501), маппится в
   контейнер как root; uid 10001 не может писать (`unable to open database file`, `touch: No such file`),
   даже при `chmod 777`. → данные узла перенесены в **named volume `iqdeploymcp-data`**
   (`/var/lib/iqd`, владелец iqd:iqd копируется из образа); `run_local.sh` проверяет наличие
   `ledger.sqlite` в томе. Тот же приём годится для сервера.

## Отклонения / на будещее

- `sqlite3` на хосте не видит WAL контейнерного ledger (WAL живёт в VM Docker) — читать ledger
  нужно через `docker exec iqd-executor iqd cli …` или дашборд. Это нормально для Docker Desktop.
- Полигон в контейнере использует `docker.sock` хоста; продукты публикуются на 127.0.0.1 хоста.
  Для удалённого сервера — то же самое (`/var/run/docker.sock`).
- `iqd-edge` (cloudflared) в compose-раскладке пока запускается `iqd cli edge …` вручную, не сервисом
  compose (его контейнер создаёт сам executor через docker.sock).

## Проверка канона

`make verify` (линтер канона, state_model, check_schemas) должен оставаться зелёным; `go test ./...`,
`go vet`, `gofmt` — зелёные.
