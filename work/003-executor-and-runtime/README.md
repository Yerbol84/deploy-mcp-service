# Work 003 — Исполнитель, Docker-драйвер, первый деплой

**Статус:** done (см. REPORT.md)
**Цель:** разделить `serve` (интернет-процесс, без привилегий) и `executor` (docker.sock + ledger,
только unix socket), реализовать драйвер Docker с лимитами и сетями, конвейер выкладки stateless-swap
и журнал операции. Выходной критерий: через MCP создаётся продукт, регистрируется релиз, выполняется
деплой демо-образа; операция доходит до `SUCCEEDED`; логи и статус читаются через MCP; при остановке
`serve` контейнер продукта продолжает работать.

## Ключевое архитектурное решение ворка
`serve` не проверяет ключи и не ходит в ledger: он проксирует `/mcp` и `/api/*` на unix-сокет
исполнителя. Это выполняет IQD-ARCH-002/003 буквально — исполнитель заново аутентифицирует каждый
запрос, потому что именно он его обслуживает. `serve` остаётся тонким: статика, `/healthz`, прокси,
лимиты.

```
браузер/агент → serve (TCP 8080/443) → unix socket → executor (ledger + docker.sock)
```

## Состав
| Файл | Назначение |
|---|---|
| `internal/docker/client.go` | Docker Engine API по unix socket: ping, образы, контейнеры, сети, логи |
| `internal/docker/spec.go` | типы ContainerSpec/NetworkSpec с лимитами (RES-001) |
| `internal/runtime/engine.go` | сети продукта, слоты a/b, создание/старт/стоп, health |
| `internal/runtime/deploy.go` | swap-выкладка, журнал шагов, идемпотентность |
| `internal/manifest/manifest.go` | типы и семантическая проверка манифеста (минимум для деплоя) |
| `internal/executor/executor.go` | UDS-слушатель, права 0660, self-check |
| `internal/edge/proxy.go` | прокси serve → executor |
| `internal/secrets/store.go` | AEAD-хранилище (нужно для env деплоя) |
| MCP-инструменты | `create_product`, `register_release`, `deploy_release`, `get_operation`, `get_stack_status`, `read_logs` |
