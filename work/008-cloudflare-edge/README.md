# Work 008 — Публикация наружу: Cloudflare, quick tunnel, мастер установки

**Статус:** done (см. REPORT.md)
**Цель:** «зашёл на сервер, запустил — получил внешний адрес, ключ, дашборд».
Туннели стабильные, **без interstitial-страниц Cloudflare**, именованный туннель по API-токену,
quick-tunnel без домена, Host-проверка (421).

## Декомпозиция

1. `internal/edge` — клиент Cloudflare API v4: зона → account → tunnel → ingress → CNAME → токен
   туннеля → ssl=strict/always_use_https.
2. `internal/edge/runner.go` — cloudflared в контейнере `iqd-edge`: quick-tunnel (`--url`, URL
   ловится из журнала) и named tunnel (`run --token-file`, токен файлом 0400, не в argv).
3. `internal/edge/wizard.go` — интерактивные вопросы (зонa, поддомен, токен — скрытый ввод через
   `golang.org/x/term`), `SetupCloudflare`, `SetupQuick`, `LoadStatus`.
4. `iqd cli edge <status|quick|cloudflare|off>` и `iqd install` (init + scopes + bootstrap-ключ +
   вопросы публикации + config.json; идемпотентен).
5. `serve`: edge-параметры из ledger (`edge_state` kind=edge) → healthz, `/api/session`, карточка;
   проверка Host (421 на чужой Host, локальные имена и healthz исключены).
6. `ContainerSpec.HostNetwork` для edge-контейнера; авто-pull cloudflared.
