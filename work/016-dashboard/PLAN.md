# Work 016 — PLAN

Статус: анализ и дизайн готовы (Proposed); реализация — после утверждения владельцем.
Этапы разбиты так, чтобы каждый давал законченный результат и не ломал Linux/Windows.

## 016a — MVP: мониторинг, выключение/включение, заглушка, документация, дизайн

1. **Backend-фундамент** (ADR-115/116):
   - `internal/docker`: health/restarts/uptime/ports в `Container`, `Stats` (one-shot),
     `Info`;
   - `internal/ingress`: чтение `flags/*.on` в `runtimeFiles`, сохранение сайта при
     выключенном продукте, шаблон и санитайзер страницы «выключен владельцем»;
   - `internal/runtime`: `Overview`, `ProductDetail`, `DisableProduct`, `EnableProduct`,
     `SetFreeze`, `SetMaintenancePage`, состояния в `edge_state`, аудит;
   - `internal/api`: admin-маршруты `/api/overview`, `/api/products*`, `/api/operations*`,
     `/api/releases` (чтение), `/api/logs`, `/api/edge`, `/api/system`, `/api/docs*`,
     `/api/secrets*`, `/api/grants*`; проксирование `serve → executor`.
2. **Тесты backend:** Go-тесты обработчиков, runtime (идемпотентность, аудит,
   `OPERATION_IN_PROGRESS`), ingress (Caddyfile/флаги/заглушка), прокси, security
   (401/403/Origin).
3. **Дизайн-система и UI:** новые `app.html`, `app.css`, `app.js` (роутинг hash,
   сайдбар, темы, компоненты, состояния); экраны: Вход, Обзор, Продукты (список +
   карточка + вкладки), Операции, Документация, Доступ (ключи/scopes/гранты/секреты/
   заморозка), Аудит, Система; модалка выключения/включения с последствиями.
4. **Документация:** операторские документы в `internal/tools/docs.go` (quickstart,
   products, disable, errors, platforms, upgrade) + раздел «Документация» в UI.
5. **Верификация:** `make ci`, Windows CI, E2E-чек-лист (обзор, выключение, плашка 503,
   включение, темы, 360 px, пустые/ошибочные состояния), ревью макета.
6. **REPORT.md** 016a + release notes 0.5.0.

## 016b — Деплой из образа из дашборда (ADR-117)

1. `POST /api/images/resolve` (pull+inspect → digest), сборка манифеста из формы,
   `validate_release → register_release → deploy_release` через admin-API.
2. Экран «Деплой»: форма, предпросмотр манифеста, ошибки валидации, прогресс операции.
3. Действия «Перевыложить»/«Откатить» из карточки продукта (с подтверждением).
4. Тесты: resolve digest (тег/дайджест/ошибки), сборка манифеста, вызовы runtime;
   E2E деплой `redis` по digest до `SUCCEEDED`, откат.

## 017 — Деплой из git-репозитория (отдельный work, после ADR-117)

1. Модель изолированного билдера (клон pinned commit, docker build без секретов,
   сеть/лимиты, digest) + изменения канона (источник артефакта).
2. API/UI: источник «Git-репозиторий», статус сборки, журнал, ошибки.
3. Приёмка: сборка тестового репозитория, деплой, откат.

## Риски и зависимости

- Изменение `schema.sql` запрещено (schema-hash guard) — состояние продукта в `edge_state`.
- CSP `default-src 'self'` — только встроенные ресурсы, без сборщика.
- Заглушка доступна только продуктам с доменом через Caddy; для остальных — честное
  предупреждение в UI.
- Git-сборка не входит в 0.5.0 и не имитируется в UI.
