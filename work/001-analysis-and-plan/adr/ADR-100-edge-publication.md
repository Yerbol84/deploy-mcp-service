# ADR-100. Публикация IQD наружу: три edge-драйвера

**Статус:** Proposed · **Дата:** 17.12.2026 · **Владелец решения:** владелец продукта
**Связано:** IQD-ARCH-002, IQD-NET-001, IQD-NET-003, IQD-SEC-005, IQD-OPS-001, AQ-DOMAIN-004

## Контекст
Канон 2.0 описывает только внутреннюю схему «Caddy → `iqd serve` по unix socket» и не говорит,
как получить внешний HTTPS-эндпоинт на чужом сервере, где нет ни домена, ни DNS-зоны.
Владелец просит: «извне подключиться к сервису», «по этому адресу заходите», «всю рутину зашить».

## Варианты
1. Только свой домен + Caddy ACME. Просто, но не работает без домена и DNS.
2. Только Cloudflare. Просто для автора, но привязывает продукт к одному вендору.
3. **Плагинные edge-драйверы:** `direct`, `cloudflare`, `quick-tunnel`, выбираются при установке
   и хранятся в конфиге IQD; генерируемый `Caddyfile` и compose-фрагмент edge порождает IQD.
4. Внешний reverse proxy (nginx/traefik). Не требуется каноном; вводит второго владельца конфига.

## Решение
Вариант 3.

| Драйвер | Что генерируется | Требует |
|---|---|---|
| `direct` | Caddy с ACME (HTTP-01/TLS-ALPN), сайт `<dashboard-host>`, путь `/mcp` в том же origin | домен указывает на IP узла, 80/443 открыты |
| `cloudflare` | `cloudflared` named tunnel в контейнере `iqd-edge`, `credentials.json` (0600) + `config.yml`; Caddy Admin API остаётся внутренним | Cloudflare-аккаунт с зоной |
| `quick-tunnel` | `cloudflared tunnel --url http://caddy:8080` (без аккаунта), URL ловится из журнала процесса | интернет |

**Инварианты во всех драйверах:**
- **Один вход снаружи** — edge; `serve`/executor не публикуют портов (IQD-ARCH-002, IQD-NET-001).
- Caddy Admin API — только на unix socket внутри тома `iqd-run` (IQD-NET-003).
- `Host` проверяется по точному значению из `edge.json`; неизвестный Host → 421 (AQ-DOMAIN-005).
- `/mcp` и дашборд — один origin `https://<host>/` (для self-hosted один hostname; **отступление от IQD-SEC-005** — объяснено ниже).
- Драйвер **декларативен**: текущий драйвер и параметры видны в `get_capabilities` и в
  `/healthz` дашборда, переход между драйверами — команда `iqd edge set` с рестартом edge.

**Отступление IQD-SEC-005 («дашборд отдельным origin от /mcp»).** Причина: у пользователя one
hostname (`deploy-management.example.com`), как в запросе. Mitigations: строгий CSP
`default-src 'self'`, `script-src 'self'`, `frame-ancestors 'none'`, cookies `HttpOnly; Secure;
__Host-`; `/mcp` принимает только Bearer из заголовка и **отклоняет запросы с `Origin`**
(браузерный вызов MCP невозможен), поэтому XSS дашборда не даёт MCP без кражи ключа из
`localStorage`; ключи в дашборде **не отображаются** полностью, только prefix. Пересмотр: при
появлении нескольких хостов — разделить origin.

## Последствия
- Генерируемая edge-конфигурация — файл `state/edge/` в `/var/lib/iqd/edge`, всегда перегенерируется из ledger.
- Быстрый режим без домена — `quick-tunnel` (ADR-101), со стабильностью ограничениями (см. ADR-101).
- Валидация `caddy validate` при каждом изменении конфига (IQD-DEP-006).

## Проверка
`T-DRIV-001` установка `direct` на VPS без домена → `iqd doctor` говорит «нет DNS»;
`T-DRIV-002` каждый драйвер → снаружи `curl https://<host>/mcp -d '{}'` = `401`, дашборд = 200;
`T-DRIV-003` запрос к edge с чужим Host → 421; `T-DRIV-004` `docker ps` не содержит
публикаций порта serve/executor; `T-DRIV-005` `cloudflared` в контейнере `iqd-edge`.

## Условия пересмотра
Появление второго хоста (разделяю `/mcp` и дашборд), или требование AQ-DOMAIN-001 с фиксированным
allowlist для нашего экземпляра.
