# Work 015 — Windows: исправления по итогам приёмки 0.3.0

**Статус:** реализовано в 0.4.0 (см. `REPORT.md`); открытые вопросы §7 `ANALYSIS.md` решены
по рекомендациям: R2 — вариант B, R3 — ненулевой код CLI.
**Дата:** 24.12.2026 · **Целевая версия:** 0.4.0.

## Проблема

Work 014 сделал Windows нативной платформой, но реальная приёмка 0.3.0 на хосте владельца
(HP OMEN, Windows 10 Pro build 19041.388, Docker Desktop 4.11.1, Engine 20.10.17,
PowerShell 5.1, обычный пользователь в группе `docker-users`) выявила 6 замечаний:
блокер установки на старом Docker (R1), тупик preflight по версии Windows (R2),
quick tunnel без проверки доступности (R3), cookie админ-сессии на loopback (R4),
непринятый AC6 stateful+PostgreSQL (R5), отсутствие процедуры обновления и скрытый
баг версии в `config.json` (R6).

Подтверждено работающим на Windows: MCP-цикл деплоя (Redis по digest), blue/green и
rollback, probe-путь, named pipe IPC, NTFS DACL, healthz+дашборд, автозапуск задач
(симуляция перезагрузки), внешний named tunnel (`/healthz` 200, `/mcp` 401 JSON).

## Документы

- `ANALYSIS.md` — разбор R1–R6 с фактами, причинами, вариантами, рекомендациями,
  тестами и канон-последствиями; открытые вопросы владельцу.
- `DESIGN.md` — технический дизайн исправлений, изменения файлов, тест-план.
- `PLAN.md` — этапы работ (статусы обновлены).
- `REPORT.md` — отчёт о реализации и проверке.
- ADR (Proposed): `ADR-112` (уровни поддержки Windows), `ADR-113` (проверка quick tunnel),
  `ADR-114` (cookie по схеме и Bearer admin-токен).
- Канон (Proposed): `canon/13_WINDOWS_PLATFORM.md` — `IQD-WIN-015…018`.

## Границы

В scope: R1–R6, тесты, документация (README/AGENTS/DEPLOY_AGENT_PROMPT), регрессия Linux.
Вне scope: дашборд-мониторинг и управление продуктами — отдельный work 016
(`work/016-dashboard/`); git-сборка — work 017.
