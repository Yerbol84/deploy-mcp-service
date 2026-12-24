# IQDeployMCP — каноны 2.0

Дата: 17.12.2026 · статус: **Accepted как проектный канон**. Реализация ещё не начата; требования подтверждаются тестами из 12.

| Документ | Содержание | Префиксы |
|---|---|---|
| 01_PRODUCT_CHARTER_AND_SCOPE | Цель, границы, гарантии | GOV, SCOPE |
| 02_ARCHITECTURE_AND_CONTOURS | Процессы, доверие, сеть, ресурсы | ARCH, NET, RES |
| 03_APP_TYPES_AND_MANIFEST | Профили и контракт приложения | APP, MAN |
| 04_STACK_RULES | Упаковка и цепочка поставки | STK |
| 05_DB_MIGRATIONS_AND_MAINTENANCE | Выкладка, данные, заглушка | DEP, DB, MNT |
| 06_MCP_TOOLS_AND_AGENT_PROTOCOL | Инструменты, ошибки, агент | MCP, ERR, AGT |
| 07_SECURITY_KEYS_AND_AUDIT | Угрозы, доступ, подтверждения, аудит | SEC, KEY, AUD |
| 08_PLATFORM_GATES_AND_REGISTRY | Гейты | GATE |
| 09_ADR_FRAMEWORK | Решения | ADR |
| 10_EXTENSIBILITY | Actions, профили, драйверы | EXT |
| 11_OPERATIONS_AND_DR | Узел, бэкапы, восстановление, инциденты | OPS |
| 12_IMPLEMENTATION_PLAN_AND_TESTS | Этапы и приёмка | TST |
| 13_WINDOWS_PLATFORM | Windows-хост: нативные процессы, named pipe, ACL, автозапуск, edge/probe | WIN |
| 14_DASHBOARD | Дашборд и мониторинг: обзор, продукты, выключение/заглушка, деплой, документация, дизайн | DASH |

Машиночитаемое: `schemas/aq-deploy-v1.schema.json`, `schemas/ledger.sql`, `spec/state_model.py`, `deploy/Caddyfile.example`.

| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-GOV-001 | ID правила уникален и не переиспользуется | На него ссылаются ошибки, тесты, аудит | `tools/lint_canon.py` |
| IQD-GOV-002 | Нормативные изменения только через ADR | Прослеживаемость | Проверка PR |
| IQD-GOV-003 | Приоритет при конфликте: 07, 05, 03, 06, остальные; более строгое трактование выигрывает | Безопасность и данные первичны | Ревью |
| IQD-GOV-004 | Схемы, модель и тесты меняются вместе с текстом | Канон не расходится с проверками | CI |
| IQD-GOV-005 | Гарантия без теста считается невыполненной и не заявляется пользователям | Честность обещаний | Матрица «правило → тест» |
