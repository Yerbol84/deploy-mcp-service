# Work 002 — Скелет продукта, канон в CI, «карточка»-сервер

**Статус:** done (см. `REPORT.md`, `CHECKLIST.md`)
**Цель:** получить собираемый и запускаемый каркас IQDeployMCP, на котором ворки 003–010 добавляют
функциональность, и перенести проверки канона в CI. Выходной критерий: `go build ./...`, `go vet`,
`go test ./...` зелёные; бинарник `iqd serve` отвечает на MCP `initialize`, `tools/list`,
`get_capabilities`, `get_node_health`; `/healthz`, `/readyz`; встроенная «карточка» дашборда на
`/`; ledger-миграции создают новые таблицы; `/mcp` без ключа → `401` (даже когда ключей ещё нет).

## Решения, принятые в этом ворке (в рамках ADR-Proposed)
- Префикс MCP-ключей — **`iqd_mcp_<role>_<prefix>_<secret>`** (вариант ADR-108/AQ-MCP-010); runtime — `iqd_sk_` (ворк 006).
- Лицензия репозитория — **AGPL-3.0**; файл `LICENSE` добавляется в ворке 010, чтобы не блокировать код.
- Go 1.26, один бинарник, embed статики дашборда. Транспорт MCP — Streamable HTTP, stateless, `POST /mcp`
  (JSON-RPC 2.0), ответ `application/json` либо `text/event-stream` для потоковых вызовов.
  **Закрепление официального Go SDK (IQD-MCP-002)** и уточнение версии спецификации (2026-07-28) — в
  ворке 004, там же конформанс-тесты. В 002 — своя минимальная, строгая реализация строго по правилам
  IQD-MCP-004 (проверка заголовков `Mcp-Method`/`Mcp-Name` против тела).

## Что сделано (кратко)
1. `go.mod`, `Makefile`, `cmd/iqd` (роли `serve`, `executor` (заглушка), `cli`, `version`).
2. `internal/ledger`: SQLite (WAL, FULL), встроенная в бинарник, миграции с хэшем.
3. `internal/auth`: ключи — refuse-all при пустой БД; HMAC+pepper; эталонный `issue` — CLI.
4. `internal/mcp`: stateless JSON-RPC, allow-list методов, `Mcp-*` заголовки, `Origin` → 403,
   `tools/list` с `ttlMs`/`cacheScope`, `get_capabilities`, `get_node_health`, `health`.
5. `internal/api`: `GET /healthz`, `/readyz`, `POST /mcp`, дашборд на `/` (статическая карточка).
6. Канон перенесён в `canon/`, `spec/`, `tools/` и запускается CI (`ci.yml`) + `make verify`.
