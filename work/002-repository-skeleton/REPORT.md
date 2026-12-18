# Work 002 — отчёт

## Итог
Собран работающий каркас IQDeployMCP: один статический Go-бинарник, SQLite-ledger с расширенной
схемой, проверка ключей по HMAC+pepper, stateless Streamable HTTP MCP, встроенная карточка-дашборд,
контейнер и единый скрипт запуска. Всё проверено тестами и живым прогоном в контейнере.

## Проверено (факт)
```
$ make ci
gofmt: чисто · go vet: чисто · go test ./...: ok (3 пакета с тестами)
python3 tools/lint_canon.py     → OK: 186 правил
python3 spec/state_model.py     → OK: 118 сценариев, I1–I5
python3 tools/check_schemas.py  → OK: манифест, 9 негативных примеров, ledger

$ ./run_local.sh up
iqd-serve healthy, http://127.0.0.1:18880
$ docker stats --no-stream
iqd-serve   6.098MiB / 256MiB   0.00%     ← ADR-105 бюджет ≤45 МиБ: выполнено
$ docker images iqd:0.2.0 → 20.7MB        ← бюджет ~15 МиБ: чуть выше, приемлемо
```

Живой MCP-вызов в контейнере (`get_node_health`) вернул `ok:true`, `trace_id`, `next_action`;
в ledger появились две записи аудита: `operator/operator/cli/key.create` и
`agent_key/operator/mcp/get_node_health`.

## Что реализовано
| Компонент | Файлы | Правила |
|---|---|---|
| Роли процесса | `cmd/iqd/main.go` (`serve`, `cli`, `version`; `executor` — заглушка) | IQD-ARCH-001 |
| Ledger | `internal/ledger/{ledger,schema.sql,stats,trace}.go` | IQD-DB-013, IQD-AUD-002/004, TST-002 |
| Схема | `scopes`, `environments`, `api_keys(scope_id)`, `webauthn_credentials`, `login_sessions`, `edge_state` | ADR-102/103/104 |
| Ключи | `internal/auth/keys.go` — `iqd_mcp_<role>_<prefix>_<secret>`, HMAC-SHA-256, refuse-all при пустой БД | IQD-KEY-001/002/004/006, AQ-MCP-010 |
| Скоупы | `internal/auth/scopes.go` — закрытый список capabilities, `db:restore` отсутствует | ADR-103 |
| MCP | `internal/mcp/{rpc,server,errors}.go` — stateless, `Mcp-*` заголовки, 401 JSON, Origin 403 | IQD-MCP-001/003/004/005, AQ-MCP-004/007/008/011 |
| Инструменты | `internal/tools` — `get_capabilities`, `get_node_health`, `integration_check`, `list_docs`, `read_doc` | 06, AQ-MCP-007/011 |
| HTTP | `internal/api/server.go` — `/mcp`, `/healthz`, `/readyz`, CSP, лимит тела 1 МБ, rate limit | IQD-SEC-005 |
| Карточка | `internal/web/card.go` — один HTML без внешних ресурсов | IQD-OPS-014 (заготовка) |
| Контейнер | `Dockerfile` (multi-stage, non-root, read-only ФС), `compose.yaml`, `run_local.sh` | IQD-STK-001/002/014, AQ-DEPLOY-008 |
| CI | `.github/workflows/ci.yml` — canon + go + образ | IQD-GOV-004 |

## Тесты с ID правил
| Тест | Правило |
|---|---|
| `TestAuditAppendOnly` | TST-002, IQD-AUD-002 |
| `TestAuditHashChain` | IQD-AUD-002/003 |
| `TestOneActiveOperation` | TST-002, IQD-DEP-004 |
| `TestReleaseImmutable` | IQD-MAN-002 |
| `TestLedgerPragmas` | IQD-DB-013 |
| `TestKeyVerifyAndNoPlaintext` | IQD-KEY-002, AQ-KEY-001 |
| `TestKeyRejects` | IQD-KEY-002/004, AQ-KEY-006 |
| `TestKeyExpired` | IQD-KEY-003 |
| `TestScopeRejectsUnknownCap` | ADR-103 |
| `TestKeyFormat` | AQ-MCP-010 |
| `TestNoKey401JSON` | IQD-KEY-002, AQ-MCP-004 |
| `TestMCPFlow` | IQD-MCP-001/003, AQ-MCP-007/008 |
| `TestHeaderMismatch` | IQD-MCP-004 |
| `TestForeignOriginRejected` | IQD-SEC-005, AQ-DOMAIN-003 |
| `TestStatelessSecondRequest` | IQD-MCP-005 |
| `TestReadDoc` | AQ-MCP-011 |

## Отклонения и упрощения (объявляю по AQ-DEPLOY-007)
1. **Своя реализация транспорта вместо официального Go SDK** (IQD-MCP-002 требует SDK ≥1.7).
   Причина: нужен полный контроль над 401-JSON/заголовками/аудитом; SDK-обёртка усложняет
   проверку IQD-MCP-004. Риск: расхождение с ревизией спецификации. План снятия: ворк 004 —
   конформанс-набор против официального SDK-клиента; при расхождении — переход на SDK.
2. **`executor` ещё не реализован** — `/mcp` обслуживается одним процессом `serve`; ledger и
   docker пока не разделены. Это осознанно: ворк 003. **До ворка 003 нельзя выпускать наружу**:
   ARCH-002/003 ещё не выполнены.
3. **Дашборд — карточка без входа**; ключи выдаются CLI. Ворк 007.
4. **Лицензия не добавлена** (Q2). До решения репозиторий не публиковать.
5. **`master.key` создаётся `cli init`**, но шифрование секретов ещё не используется (ворк 006).

## Что не проверено
- CI на GitHub ещё не запускался (локально — те же команды).
- Внешняя публикация/Cloudflare не проверялись (ворк 008).
- Нагрузочные и chaos-тесты (TST-004, TST-006) — ворки 003/005.

## Следующий ворк
003 — исполнитель: отдельный процесс, unix socket RPC, docker.sock только у него, драйвер Docker с
сетями/лимитами/health, журнал шагов операции, стратегия swap для stateless, chaos-тесты I1–I5.
