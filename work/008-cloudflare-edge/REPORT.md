# Ворк 008 — Cloudflare edge и установка: репорт

## Что сделано

| Компонент | Файл |
|---|---|
| Cloudflare API v4 клиент (зоны, DNS CNAME, named tunnel, ingress, токен, ssl strict) | `internal/edge/cfapi.go` |
| Запуск cloudflared в контейнере `iqd-edge`: quick tunnel с перехватом URL из журнала; named tunnel через `--token-file`; авто-pull образа | `internal/edge/runner.go` |
| Мастер ADR-101: выбор драйвера, зона/поддомен, скрытый ввод токена (`x/term`), `SetupCloudflare`, `SetupQuick`, `LoadStatus`, `WaitHTTPS` | `internal/edge/wizard.go` |
| CLI: `iqd cli edge <status\|quick\|cloudflare\|off>` | `internal/cli/cli.go` |
| `iqd install`: секреты (pepper/master/admin.token, 0400), scopes admin+monitor-all, bootstrap-ключ (один раз), вопросы публикации, `config.json`; идемпотентен | `cmd/iqd/install.go`, `cmd/iqd/main.go` |
| `serve`: edge-состояние из ledger → healthz/session/карточка; Host-проверка 421 (AQ-DOMAIN-005) | `cmd/iqd/main.go`, `internal/api/server.go` |
| `HostNetwork` + авто-pull cloudflared для контейнера edge | `internal/docker/client.go`, `internal/edge/runner.go` |
| Тесты: CF API на httptest, валидация hostname, regex URL, мастер (3 сценария) | `internal/edge/edge_test.go`, `internal/edge/wizard_test.go` |

## Проверено на живом полигоне

| Проверка | Результат |
|---|---|
| quick tunnel вручную (`cloudflared --url`) | URL получен; `/healthz` → 200 через Cloudflare (`server: cloudflare`, `cf-ray`) |
| **нет interstitial**: `POST /mcp` без ключа через туннель | `401`, `content-type: application/json`, без redirect/HTML |
| `POST /mcp` с ключом через туннель | 200, `get_stack_status` вернул продукты |
| `GET /` и `/assets/app.js` через туннель | 200 HTML/JS; `/i-do-not-exist` → 404 JSON |
| `iqd cli edge quick` (containер `iqd-edge`, host network, авто-pull образа) | URL получен, `edge status` показывает quick-tunnel/host/url |
| `/healthz` и `/api/session` после рестарта serve | `edge_mode: quick-tunnel`, `edge_url: https://…trycloudflare.com` |
| Host-проверка: `Host: evil.example.com` | `421`; локальный Host / edge Host → 200; `/healthz` не зависит от Host |
| `iqd cli edge off` | контейнер edge удалён, mode=disabled, host/url очищены |
| `iqd install` (вариант «не публиковать») в чистом каталоге | секунды созданы (0400), 2 scope, 1 ключ; повторный запуск — без новых ключей; `config.json` записан |
| Идемпотентность install | второй прогон: ключей по-прежнему 1 |

## Найденные баги

1. **`--url` quick tunnel и host network.** Docker не даёт подключить host-сеть через
   `NetworkingConfig` → добавлен `ContainerSpec.HostNetwork` (`NetworkMode: host`).
2. **Auto-pull.** Первый запуск `edge quick` падал `No such image` → runner сам тянет образ.
3. **`edge off` оставлял старые host/url** → очищаются вместе с mode.
4. **Интерактивный мастер терял ввод** (новый `bufio.Reader` на каждый вопрос съедал буфер) →
   один общий ридер в `Prompt`.
5. **Scope `["*"]` в capability запрещён** закрытым списком → `install` перечисляет все
   capability явно.

## Ограничения / что осталось

- **Cloudflare Access (service token)** в этом ворке не включается: API-клиент умеет зоны/DNS/tunnel,
  Access-приложения не создаются. Пока защита — Bearer-ключи IQD (выбранный вариант [b]); Access —
  отдельным ворком после того, как вы подтвердите сценарий с service token.
- **`iqd install` для cloudflare** проверен только на уровне unit-тестов API-клиента и мастера;
  живой прогон требует вашей зоны Cloudflare и токена (не запрашиваю без разрешения).
- Проксирование **Caddy `direct`** (свой домен + ACME) не реализовано — ADR-100 режим `direct`
  остаётся описанным, но не выбран в мастере.
- Quick tunnel «best-effort»: URL меняется при рестарте контейнера edge — это честно указано в CLI
  и в `get_capabilities` (после ворка 009).

## Дополнение (проверка на контейнерном полигоне)

- `iqd cli edge quick` из `iqd-executor` поднял `cloudflared` (host network) и выдал
  `https://<random>.trycloudflare.com`.
- Через туннель: `POST /mcp` с ключом → `200 application/json` (`get_stack_status`), без ключа →
  `401 application/json`, `cache-control: no-store`, **без redirect/Location** (не «выкидывает на
  страницы Cloudflare»).
- Нюанс host network: `--url` должен указывать на опубликованный порт serve
  (`IQD_SERVE_URL=http://127.0.0.1:18880` в container-раскладке), иначе `iqd-serve:8080` не резолвится
  из host-сети. Для сервера с прямым `IQD_SERVE_URL` это не требуется.
- `edge off` останавливает `iqd-edge` и очищает состояние; serve перезапускается, чтобы перечитать
  edge из ledger.
