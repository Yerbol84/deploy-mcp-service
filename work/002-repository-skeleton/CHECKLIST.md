# Ворк 002 — чек-лист приёмки

| # | Критерий | Статус | Доказательство |
|---|---|---|---|
| 1 | `go build ./...` | ✅ | `make build` → `bin/iqd` |
| 2 | `go vet`, `gofmt` чисто | ✅ | `make lint vet` |
| 3 | `go test ./...` зелёные | ✅ | ledger, auth, api |
| 4 | Канон: линтер/модель/схема | ✅ | `make verify` — 186 правил, 118 сценариев |
| 5 | `serve` отвечает `/healthz`, `/readyz` | ✅ | `{"status":"ok",...}` |
| 6 | MCP `initialize`, `tools/list`, `tools/call` | ✅ | живой прогон, см. REPORT |
| 7 | `/mcp` без ключа → 401 JSON (не HTML/redirect) | ✅ | `TestNoKey401JSON` + curl |
| 8 | Ключ только из `Authorization`; query → 401 | ✅ | `TestNoKey401JSON` |
| 9 | `Mcp-Method`/`Mcp-Name` сверяются с телом | ✅ | `TestHeaderMismatch` |
| 10 | `tools/list` детерминирован, `ttlMs`/`cacheScope:private` | ✅ | `TestMCPFlow` |
| 11 | Аудит append-only + hash-chain | ✅ | `TestAuditAppendOnly`, `TestAuditHashChain` |
| 12 | Одна активная операция на продукт+env | ✅ | `TestOneActiveOperation` |
| 13 | Релиз неизменяем | ✅ | `TestReleaseImmutable` |
| 14 | Ключи: HMAC, без plaintext, отзыв, TTL | ✅ | `TestKey*` |
| 15 | Capability вне списка (`db:restore`) не выдаётся | ✅ | `TestScopeRejectsUnknownCap` |
| 16 | Контейнер: non-root, read-only, caps drop | ✅ | `Dockerfile`, `compose.yaml` |
| 17 | Запуск только контейнером, один скрипт | ✅ | `./run_local.sh up` |
| 18 | Idle RSS ≤ 45 МиБ | ✅ | 6.1 МиБ |
| 19 | Образ ≤ ~25 МБ | ✅ | 20.7 МБ |
| 20 | CI workflow описывает canon+go+image | ✅ | `.github/workflows/ci.yml` |

## Замечания приёмки
- Пункт 1–17 проверены на macOS с OrbStack, Docker 29.8.2.
- Отклонения 1–5 из REPORT.md §«Отклонения» должны быть сняты до публичного выпуска (ворки 003–006, 010).
