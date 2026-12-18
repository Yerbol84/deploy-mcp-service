# ADR-107. Карточка подключения агента (`connection card`)

**Статус:** Proposed · **Дата:** 17.12.2026
**Связано:** IQD-AGT-002, IQD-MCP-003, IQD-KEY-002, AQ-MCP-003, ADR-104

## Контекст
Владелец: «создал ключ, отдал агенту; агент зашёл и работает». Агент сегодня должен
знать: endpoint, транспорт, заголовок авторизации, какие инструменты доступны и чего на сервере
нет. Канон даёт `get_deploy_checklist` (IQD-AGT-002), но не «карточку для человека, который
выдаёт ключ агенту».

## Решение
При создании ключа дашборд показывает **show-once** карточку (ключ виден один раз) и
**постоянную** карточку (без секрета) на странице ключа:

```json
{
  "server": {
    "type": "http",
    "url": "https://deploy-management.example.com/mcp",
    "headers": { "Authorization": "Bearer iqd_mcp_op_AbCd…<секрет>" }
  }
}
```
- Формат — фрагмент `mcpServers` для Claude Desktop/Claude Code, Cursor, opencode; плюс вариант
  `claude mcp add --transport http …` и `opencode.json`.
- Постоянная карточка: endpoint, `scope` (роль, продукты, capabilities), TTL, последние 10 вызовов
  из аудита, «что этот ключ не может» (например, «не может восстановить БД»), ссылка на
  `/docs/mcp.md`.
- `get_capabilities` возвращает ту же информацию машиночитаемо (`auth: {scheme: "bearer", header:
  "Authorization"}`, `transport: "streamable_http"`, `endpoint`).

## Последствия
Владелец копирует блок в конфиг клиента — рутины «where to connect» больше нет.

## Проверка
`T-CARD-001` фрагмент копируется, клиент подключается, `get_deploy_checklist` отвечает;
`T-CARD-002` ключ виден один раз (повторная загрузка страницы — нет); `T-CARD-003` карточка
соответствует `get_capabilities.auth`.

## Условия пересмотра
Появление stdio-прокси (`iqd mcp-stdio`, IQD-MCP-009) — карточка даёт и stdio-вариант.
