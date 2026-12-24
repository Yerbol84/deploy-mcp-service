# ADR-111. Edge, health-probe и host-network на Windows

**Статус:** Proposed · **Дата:** 24.12.2026
**Связано:** IQD-WIN-011, IQD-WIN-012, IQD-WIN-013, IQD-NET-006, ADR-100, ADR-101

## Контекст
1. `cloudflared` на Linux запускается в `NetworkMode=host` и ходит на `http://iqd-serve:8080`;
   токен named tunnel монтируется bind-mount'ом с хоста. На Windows serve — нативный процесс
   на `127.0.0.1:18880`, а `host.docker.internal` в host-network контейнере Docker Desktop не
   резолвится (Docker DNS 127.0.0.11 недоступен в host-сети VM).
2. `WaitHealthy` на Linux пробует IP контейнера в bridge-сети, затем published-порт
   `127.0.0.1:<port>`. На Windows-native executor IP контейнера из WSL2 VM недостижим.
3. `network.host` (Work 013) на Docker Desktop означает сеть WSL2 VM; требуется настройка
   Desktop «host networking», а достижимость порта VM с Windows-хоста не гарантирована.

## Решение
1. **Edge (Windows).** `cloudflared` — bridge-контейнер (дефолт сети edge на Windows —
   `bridge`), serve-адрес `http://host.docker.internal:18880` (`platform.EdgeServeAddrDefault`);
   named tunnel передаёт токен через env `TUNNEL_TOKEN`, без bind-mount с Windows-пути.
   Quick tunnel — без изменений (только адрес serve). Linux-драйвер edge (host-сеть,
   `iqd-serve:8080`, bind-mount токена) не меняется.
2. **Health-probe (Windows-native).** Приоритет — published-порт `127.0.0.1:<port>`
   (`probe` по loopback). Если published-порта нет (`expose:false`), используется разовый
   probe-контейнер в edge-сети продукта (`IQD_PROBE_IMAGE`, по умолчанию `caddy:2.8-alpine`:
   busybox `wget`/`nc`) с целью по имени контейнера-кандидата. IP контейнера WSL2 VM не
   используется. Heartbeat — по состоянию Docker health, как раньше. Linux-ветка `WaitHealthy`
   не меняется.
3. **Host-network (Windows).** В 0.3.0 `network.host` на Windows гейтится:
   `validate_release`/`register_release` → `UNSUPPORTED_ON_PLATFORM` (DocRef `IQD-WIN-011`),
   `deploy_release` → `FAILED_SAFE`/`UNSUPPORTED_ON_PLATFORM`, `get_capabilities.platform.host_network=false`.
   AC3/AC6 host-network не требуют. На Linux правило IQD-NET-006 действует без изменений.

## Последствия
- Windows-путь публикации и healthcheck работают без host-network и без IP контейнеров VM.
- Для `expose:false` на Windows требуется образ `caddy:2.8-alpine` (уже используется
  ingress-менеджером) — тянется при необходимости; probe-контейнер эфемерный, с метками IQD.
- Функциональность `network.host` на Windows откладывается до проверки на референсной машине.

## Проверка
Unit-тесты: дефолты edge по платформе, спецификация контейнера `NamedTunnel` (Windows: env
`TUNNEL_TOKEN`, без Binds), выбор способа probe, гейт `CheckPlatform`. Acceptance AC3
(публичный HTTPS), AC6 (bundled PostgreSQL), AC7.

## Условия пересмотра
Подтверждённая на референсной машине работа Docker Desktop host networking и доступность
порта VM с Windows-хоста → снятие гейта `IQD-WIN-011` отдельным ADR.
