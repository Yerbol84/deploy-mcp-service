# ADR-101. Cloudflare: DNS, named tunnel из контейнера, custom hostname, quick tunnel, Access

**Статус:** Proposed · **Дата:** 17.12.2026
**Связано:** IQD-NET-001, IQD-SEC-012, ADR-100

## Контекст
Владелец: «у меня есть домен на Cloudflare, хочу субдомен только для MCP», «он должен это всё
запросить у меня через терминал», «можно без домена, просто прокидовать через HTTP»,
«чтобы не выкидывало на страницы Cloudflare, чтобы туннели были стабильны».

## Решение

### 1. Вопросы установщика (интерактивно, `iqd install`)
```
Публикация:
  [1] Свой домен + сертификат (Caddy ACME)
  [2] Cloudflare (у меня есть зона)
  [3] Временный адрес без домена (*.trycloudflare.com)

Для [2]:
  Cloudflare zone (example.com):            example.com
  Поддомен:                                   deploy-management      → deploy-management.example.com
  Cloudflare API token (Zone:DNS:Edit,      
     Zone:Zone:Read, Account:Tunnel:Edit,
     Account:Access:Edit):                  ****** (ввод скрытый)
  Кто пускается к /mcp:
  [a] Cloudflare Access (service token для агентов) — рекомендовано
  [b] Только Bearer-ключи IQD (Access не включать)
  Привязывать субдомен к туннелю сразу?      [Да]
```
Ввод API-токена — **скрытый** (`x/term`), **не argv**, **не в env-файле Git**. Хранится
AEAD в ledger под мастер-ключом (IQD-SEC-009).

### 2. Создаваемые ресурсы (идемпотентно, с журналом в аудите)
- `POST /accounts/{id}/cfd_tunnel` — туннель `iqd-<hostname>-<rand4>`;
- `PUT /accounts/{id}/cfd_tunnel/{id}/configurations` — ingress:
  `hostname → http://iqd-serve:8080` (serve в edge-сети `iqd_edge`), последний `http_status:404`;
- токен туннеля → `docker run cloudflare/cloudflared:<digest> tunnel run --token-file /run/secrets/tunnel`
  (токен в tmpfs-секрете, не в argv — `Docker` secrets или файл 0600 в volume `iqd-state`).
  Альтернатива — `credentials.json`, если пользователь уже сделал туннель в панели;
- DNS: `PUT zones/{id}/dns_records` — CNAME `<sub>.<zone>` → `<tunnel-uuid>.cfargotunnel.com`, **proxied**;
- Cloudflare Access (если выбран): app `iqd-<hostname>` с self-hosted приложением, path `/mcp`,
  bearer-service-token, и отдельное self-hosted приложение `<host>` path `/*` (дашборд) для
  разрешённого операторского email.
- Настройки зоны: `ssl=strict`, `always_use_https=on`, `min_tls_version=1.2`.

### 3. «Без домена» — quick tunnel
`cloudflared tunnel --url http://iqd-serve:8080 --no-autoupdate` **без аккаунта**. DNS-запись
`*.trycloudflare.com` proxied и без Access. Итоговый URL ловится из stderr (`https://<rand>.trycloudflare.com`),
пишется в ledger, печатается в терминал и в дашборд (`/setup/edge`). Прямое соединение
`<tunnel-id>.cfargotunnel.com` **не используется** — это HTTP 103-окно.

### 4. Cloudflare без interstitial (страница «Checking your browser»)
Требования, которые IQD соблюдает **по построению** (документировано в `get_capabilities`):
- `/mcp` — **stateless, без cookies и redirects**, ответ на `POST` с `Content-Type:
  application/json`, `Accept: application/json, text/event-stream`; никакого `GET /`-лендинга,
  никакого HTML перед MCP (иначе включается «Managed challenge»/JS-детект). Если запрос пришёл
  без `Authorization`, ответ — `401 JSON`, **не** redirect;
- Все ответы содержат `Cache-Control: no-store`.
- Свой домен/туннель включён **proxied**; CNAME на `<id>.cfargotunnel.com` — стандартный путь.
- При выборе Access — **Service token** (`CF-Access-Client-Id/Secret`) для агентов: не интерактивная
  страница, а `401` с `WWW-Authenticate: Cloudflare-Access`. Оператор проходя со страницы Access в браузере — only для дашборда.
- Установщик пишет `iqd doctor`-проверку: `curl -s -o /dev/null -w '%{http_code}' https://<host>/mcp` = `401`
  и заголовок `server: cloudflare`.

### 5. Что делать при смене environment
Туннель **не пересоздаётся** при обновлении IQD. Смена hostname = `iqd edge set cloudflare --host …`:
создаётся новая DNS-запись и ingress, старая удаляется после успешного HTTPS-проверки.

## Последствия
- Привязка к Cloudflare только в этом драйвере; API-токен — least-privileged.
- Quick tunnel **не** утверждается для продакшена: URL меняется на неуспешном рестарте, лимит
  туннелей и отсутствие SLA. Об этом — явно в `get_capabilities` (`edge.stability: "best-effort"`).

## Проверка
`T-CF-001` установка с существующей зоной: DNS CNAME создан, туннель активен, `https://<host>/mcp`
= 401 без ключа; `T-CF-002` с ключом — 200, `server: cloudflare`; **ни одного HTML-ответа** на
`/mcp`; `T-CF-003` quick tunnel: URL получен, `/mcp` отвечает; `T-CF-004` токен не появляется
в `ps`, argv, env и логах; `T-CF-005` Access: без service token — 401 с `WWW-Authenticate`.

## Условия пересмотра
Появление Cloudflare Workers-рантайма для IQD; смена API туннелей.
