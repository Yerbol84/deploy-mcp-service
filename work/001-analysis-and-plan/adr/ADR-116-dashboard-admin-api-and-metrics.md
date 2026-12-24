# ADR-116. Admin-API мониторинга и управления для дашборда

**Статус:** Proposed · **Дата:** 24.12.2026
**Связано:** IQD-DASH-002, IQD-DASH-003, IQD-DASH-011, IQD-ARCH-002, IQD-ARCH-003

## Контекст
Дашборд сейчас показывает только подключение, ключи, scopes и аудит. Данных о продуктах,
операциях, релизах, метриках и здоровье узла нет: `/api/products` упомянут в комментарии,
но не реализован. `serve` по канону не имеет docker.sock и не пишет мутации — все
продуктовые данные и действия должны идти через исполнителя.

## Решение
1. **Точка входа.** Admin-API живёт в исполнителе под `/api/*`; `serve` проксирует
   неизвестные ему `/api/*` исполнителю (существующий `adminProxy`), сохраняя `Cookie`,
   `Authorization`, `Origin`. Аутентификация admin-сессии проверяется исполнителем
   (`wrapAdmin`), мутации дополнительно проверяют `Origin`.
2. **Эндпоинты (v1):**
   - `GET /api/overview` — счётчики продуктов по состояниям, здоровье узла
     (executor/Docker/edge/диск/платформа), активные операции, последние события аудита;
   - `GET /api/products`, `GET /api/products/{id}` — карточка: состояние, активный
     релиз/версия/слот, домен, контейнеры (статус, health, restarts, uptime, image),
     CPU/память, БД (режим/движок/версия схемы), последняя операция, флаг заглушки;
   - `POST /api/products/{id}/disable`, `POST /api/products/{id}/enable` — ADR-115;
   - `POST /api/products/{id}/freeze` — заморозка/разморозка;
   - `GET /api/operations?status=&limit=`, `GET /api/operations/{id}` (журнал шагов),
     `POST /api/operations/{id}/resolve` — разрешение `NEEDS_HUMAN`;
   - `GET /api/releases?product=`, `POST /api/releases/validate|register`, `POST /api/deploy`
     — деплой из дашборда (ADR-117);
   - `GET /api/logs?product=&tail=` — логи активного контейнера (маскированные, untrusted);
   - `GET /api/edge`, `GET /api/system`, `GET /api/docs`, `GET /api/docs/{slug}`.
3. **Метрики.** CPU/память — one-shot `GET /containers/{id}/stats?stream=false` Docker API
   (расчёт CPU% и памяти), uptime/restarts/health — `Inspect`; кэш в исполнителе 2 с,
   чтобы опрос дашборда не бил по Docker; при недоступности Docker поля `null` +
   `available:false` (честное «недоступно», не ошибка страницы).
4. **Безопасность.** Только admin-сессия/Bearer admin-токен; все мутации — аудит
   `via=dashboard`; ответы без секретов (значения секретов не читаются); лимиты тела и
   частоты; ошибки в едином JSON `{ok:false,error,code}`.
5. **Совместимость.** Эндпоинты аддитивны; MCP-контракт и `/mcp` не меняются. Схема
   ledger не меняется (используются существующие таблицы и `edge_state`).

## Последствия
- Дашборд получает полный мониторинг и управление без нарушения контура
  `serve` (без docker.sock) / `executor` (docker + ledger).
- Появляется единый admin-API, пригодный и для CLI/автоматизации.

## Проверка
Go-тесты обработчиков с фейковым Docker/ledger; тесты прокси `serve→executor`;
security-тесты (без сессии → 401, чужой Origin → 403, мутация пишет аудит).

## Условия пересмотра
Выделение отдельного дашборд-origin (IQD-SEC-005) — отдельный ADR при выносе UI.
