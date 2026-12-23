# Work 013 — IQD: host network для продуктов (устранение bridge-NAT деградации egress)

**Статус:** реализуется (одобрено владельцем 2026-12-23).
**Причина:** Docker bridge NAT поверх Wi-Fi-аплинка сервера теряет длинные TLS/SSE-потоки
(30–50% `provider_outcome_unknown` на стримах AI Router; замеры work/23 и
`journal/2026-12-23-router-speed-work.md`). Контейнеры в `network_mode: host` на том же
Wi-Fi работают 6/6 — дефект именно в слое veth/bridge/NAT.

## Что делается

Манифест-поле `network.host: true` — продукт работает в сетевом стеке хоста:

- без виртуальных сетей/алиасов/порт-маппингов Docker;
- слушает порт напрямую на хосте (выделенный диапазон 20000+ для host-продуктов);
- Caddy-edge проксирует на хост через шлюз Docker (динамически вычисляемый gateway IP);
- healthcheck IQD опрашивает кандидата через host-gateway, а не IP контейнера.

## Границы и безопасность

- `network.host` разрешён **только операторским манифестом** (деплой и так идёт
  operator-ключом); из списка `not_supported` инструмента он убирается, но остаётся
  операторским решением — агентские манифесты через MCP не создаются.
- Валидация запрещает сочетания `host` + `depends_on` и `host` + `published_ports`
  (host-контейнер не подключается к сетям и не мапит порты через Docker).
- Порт приложения на хосте bindится на `0.0.0.0` (требование доступности из Caddy);
  порты product-уровня защищены ключами продукта (Router: `brk_*`). LAN-доступ к
  20000+ портам — известный трейдофф, рекомендация: правило ufw (вне ворка).
- Диапазон 20000+ выбран отдельно от loopback-диапазона Docker-маппингов 18000–19499,
  чтобы исключить EADDRINUSE между host-bind и docker-proxy других продуктов.

## Затронутое (анализ перед правкой, всё дерево чистое)

| Файл | Изменение |
|---|---|
| `internal/manifest/manifest.go` | `Network.Host`; правила валидации IQD-NET-006 |
| `internal/runtime/deploy.go` | host-ветка создания кандидата (без сетей/портов, `IQD_LISTEN_PORT`), switchTo upstream |
| `internal/runtime/engine.go` | `HostPortBinding`, host-режим `WaitHealthy`, `hostGatewayIP` |
| `internal/tools/handlers.go` | `get_capabilities`: host_network → поддерживается (operator manifest) |
| `schemas/aq-deploy-v1.schema.json` | `network.host` |
| `README.md` | секция host network |
| тесты | манифест-правила, host-спека контейнера, upstream |

Файлы, которые менять **не нужно**: `internal/docker/client.go` (HostNetwork уже
поддержан и используется для edge-туннелей), `internal/ingress/*` (upstream берётся
из `edge_state` генерически).
