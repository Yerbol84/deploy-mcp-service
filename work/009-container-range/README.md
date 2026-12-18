# Work 009 — E2E-полигон в контейнере (serve + executor по UDS)

**Статус:** done (см. REPORT.md)
**Цель:** «на локальной машине поднимается контейнер, в нём IQD, через его MCP деплоится продукт».
Сплит канона IQD-ARCH-001/002: `iqd-serve` (без docker.sock) и `iqd-executor` (docker.sock, ledger,
секреты), общий том, связь по unix-socket 0600 внутри тома.

## Декомпозиция

1. `compose.yaml`: два сервиса из одного образа; executor — docker.sock, group_add root (0660 сокет);
   serve — порт 127.0.0.1:18880, healthcheck, depends_on executor.
2. `run_local.sh`: `up` → build → `install` (secrets+scopes+bootstrap) → up; `key` и `exec` через
   iqd-executor; IQD_ADMIN_TOKEN для полигона.
3. Сквозной сценарий через MCP на контейнерном узле: create_product → set_secret → register_release
   → deploy_release → get_operation → get_stack_status; плюс дашборд-API через serve-прокси.
4. `IQD_OBSERVE_SECONDS` в compose (15с на полигоне; по умолчанию 120с).
