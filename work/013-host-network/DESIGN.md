# Work 013 — DESIGN: host network для продуктов

## 1. Модель

Манифест:

```json
"network": {
  "internal_port": 8000,
  "expose": true,
  "egress": "internet",
  "host": true,
  "domains": ["ai.aqservice.xyz"]
}
```

`network.host=true` означает: контейнер продукта создаётся с `NetworkMode: host`,
без `NetworkingConfig`, без `ExposedPorts`, без port-mapping. Приложение обязано
слушать порт из env `IQD_LISTEN_PORT` (его задаёт IQD на каждый слот).

## 2. Порты и слоты (blue-green сохраняется)

- `HostPortBinding(product, slot) = 20000 + hash(product)%500`, слот B — `+500`
  (диапазон 20000–20499 не пересекается с loopback-маппингами 18000–19499).
- IQD кладёт в env кандидата `IQD_LISTEN_PORT=<host_port>` и
  `IQD_BIND_ADDR=0.0.0.0`. Приложение слушает `0.0.0.0:<IQD_LISTEN_PORT>` —
  из Caddy контейнер достигает хоста через gateway IP сети Docker.
- Оба слота живут одновременно на разных портах → switchover без даунтайма,
  stop_old как раньше.

## 3. Healthcheck

`WaitHealthy` для host-продуктов: http-проба `http://<host-gateway>:<host_port><path>`
вместо IP контейнера. `host-gateway` — gateway сети `bridge` (Docker API inspect,
fallback `172.17.0.1`). IQD и Caddy — контейнеры/процессы на хосте: шлюз любой
bridge-сети = хост, `0.0.0.0`-биндинг приложения доступен с этого IP.

## 4. Ingress

`switchTo` для host-продукта пишет в `edge_state.upstream`
`<host-gateway-ip>:<host_port>` вместо `iqd-<product>-production-<slot>:<port>`.
`LoadSites`/`GenerateCaddyfile` изменений не требуют — upstream читается как есть.

## 5. Валидация (IQD-NET-006)

`network.host=true` запрещено при:
- `network.depends_on` непустом (host-контейнер не подключается к сетям провайдеров);
- `network.published_ports` непустом (нет port-mapping);
- `egress != "internet"` (смысл режима — прямой интернет-egress);
- `internal_port <= 0` при `expose` (порт нужен для health/ingress).

Профили: разрешён для любых, но фактически предназначен для сервисов с внешним
HTTPS-egress (ai-router). Ограничения для consumers: DNS-имя `ai-router` в edge-сети
для host-продукта не существует; потребители ходят через edge upstream (как AF →
`https://ai.aqservice.xyz`).

## 6. Откат

`network.host` — аддитивное поле; откат релиза/манифеста возвращает bridge-режим.
Rollback IQD использует тот же Deploy/switchTo — работает без изменений.

## 7. Что НЕ входит

- ufw/firewall правила для 20000+ портов (рекомендация владельцу).
- Перевод других продуктов на host network.
- Изменение `not_supported` семантики для агентских ключей: деплой и так operator-only.
