# Work 013 — REPORT: host network для продуктов IQD

Дата: 2026-12-23. Реализовано и задеплоено на сервер (`iqd-serve`/`iqd-executor` работают
на образе `iqd:0.2.1`).

## Что сделано

- **Манифест:** `network.host: true` (`internal/manifest/manifest.go`,
  `schemas/aq-deploy-v1.schema.json`), правила IQD-NET-006: только при `egress: internet`,
  запрещены `network.depends_on` и `network.published_ports`, `internal_port > 0` при `expose`.
- **Runtime:** `HostPortBinding` (20000+детерминированный hash, слот B +500; диапазон
  20000–20999 не пересекается с loopback-портами 18000–19499), host-ветка `deploy`:
  `NetworkMode=host`, без Networks/Aliases/Ports, env `IQD_LISTEN_PORT` и
  `IQD_BIND_ADDR=0.0.0.0`; `WaitHealthy` и `switchTo` используют `<host-gateway>:<порт слота>`
  (`NetworkGateway` bridge, fallback `172.17.0.1`); Caddy получает upstream через host-gateway.
- **Bundled PostgreSQL для host-network:** host-контейнер вне Docker-сети и не резолвит
  `iqd-<product>-<env>-db`; `bundledDBHost()` читает IP контейнера БД в int-сети, и
  `dbURLsForHost()` подставляет его в app/migrator URL. Мигратор в int-сети также ходит по IP.
  Том/данные БД не меняются, контейнер БД не пересоздаётся.
- **Capabilities/доки:** `host_network` убран из `not_supported`; README дополнен секцией.
- Тест: `TestBundledDBHostForHostNetwork` + существующие host-тесты; полный `go test ./...`
  — все пакеты `ok`. Исправлен pre-existing тест `TestSwitchToUpstreamHostMode` (колонки
  `releases`).

## Коммиты (main)

- `9c48ca0` feat(work013): host network manifests and runtime for internet-egress products
- `e014856` chore(version): bump IQD version to 0.2.1 for host network release

## Выкладка (операторская процедура Work 013)

1. Исходники `deploy-mcp-service` → `/home/server/aq-build/iqd-0.2.1`,
   `docker build --network host --platform linux/amd64 --build-arg VERSION=0.2.1 -t iqd:0.2.1 .`.
2. Backup `/opt/iqdeploy` → `/home/server/backups/iqdeploy-bak-20261223T105319Z`.
3. Обновлены `internal/`, `schemas/`, `README.md`, `work/013-host-network` в `/opt/iqdeploy`;
   `compose.yaml` default `IQD_VERSION:-0.2.1`.
4. `cd /opt/iqdeploy && IQD_VERSION=0.2.1 docker compose up -d --no-build --force-recreate iqd-executor iqd-serve`.
5. Проверка: образ контейнеров `iqd:0.2.1`; `get_capabilities` без `host_network` в
   `not_supported`; `get_node_health` `open_operations=0`, `ledger_ok=true`; существующие
   продукты не затронуты (сети/слоты/health прежние). `/healthz` IQD показывает `0.2.0`
   (записанный в томе `config.json`), это не влияет на функциональность.

## Приёмка на AI Router (Work 24)

- Манифест Router `network.host=true` (0.2.3–0.2.7), слоты на портах 20390/20890; Caddy
  upstream `172.17.0.1:<порт слота>`; healthcheck IQD проходит через host-gateway; bundled
  PostgreSQL URL указывает на IP `192.168.96.2:5432`.
- Активный финал: Router 0.2.7, слот `iqd-ai-router-production-a`, `NetworkMode=host`,
  `IQD_LISTEN_PORT=20390`, health healthy, `/healthz` 200 по `https://ai.aqservice.xyz`.
- Прямой egress из host-net контейнера стабилен: 20/20 стримов p50 755 мс / p95 1262 мс,
  20/20 embeddings p50 622 мс / p95 1434 мс. Подробные цифры — в
  `ideas/ex_ai_router/work/24-host-network/REPORT.md` и
  `ideas/deploy/work/deploy-039-platform-rollout/journal/2026-12-23-router-final-fix.md`.
