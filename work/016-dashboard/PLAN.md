# Work 016 — PLAN

Статус: **016a реализован и проверен** (версия 0.5.0); деплой из образа из реестра (016b)
реализован вместе с 016a; git-деплой — отдельный work 017.
Этапы разбиты так, чтобы каждый давал законченный результат и не ломал Linux/Windows.
Отчёт и чек-лист приёмки: `REPORT.md` (этот каталог).

## 016a — MVP: мониторинг, выключение/включение, заглушка, документация, дизайн — ✅ сделано

1. **Backend-фундамент** (ADR-115/116) — ✅:
   - `internal/docker`: `StartedAt`, `RestartCount`, `Health` в `Container`, one-shot `Stats`
     (CPU% с учётом online CPUs, память без cache), `Info`, кэш статистики 2 с в `Engine`;
   - `internal/ingress`: флаги `flags/<product>.on` в `runtimeFiles` (и в `Ensure`,
     `applyUpdate`, `createAndStart`); `applyUpdate` перед копированием удаляет старые
     `flags/*.on` в контейнере и кладёт актуальные, поэтому снятый флаг не залипает и после
     включения исчезает; сайт выключенного продукта остаётся в Caddyfile; `EnsurePage`
     (владельческая страница → артефакт → файл → встроенная), шаблон `RenderOwnerDisabledPage`
     и санитайзер `SanitizePageHTML` (`page.go`);
   - `internal/runtime`: `Overview`, `Products`, `ProductDetail`, `DisableProduct`,
     `EnableProduct`, `SetFreeze`, `SetMaintenancePage`, `deriveState` с приоритетом
     disabled → frozen → failed → degraded → active; состояние в
     `edge_state(kind='product_state', key='<p>/production')` — схема ledger не менялась;
   - `internal/api`: admin-маршруты дашборда (`dashboard.go`) + прежние `/api/keys`, `/api/scopes`,
     `/api/audit`, добавлен `POST /api/logout`; `wrapAdminMut` (Origin + JSON) на всех мутациях
     дашборда после входа (продукты, секреты, гранты, операции, релизы, деплой, откат, ключи,
     scopes, logout; `/api/login` работает до сессии, с замедлением перебора 250 мс); `serve → executor` проксирование (256 КБ тела запроса,
     `Origin`, `X-Forwarded-Host`/`X-Forwarded-Proto`, до 4 МБ ответа).
2. **Тесты backend** — ✅: runtime (идемпотентность, аудит, `OPERATION_IN_PROGRESS`, enable при
   нездоровом контейнере, заморозка/страница, состояния), ingress (санитайзер, шаблон, флаги,
   приоритет страниц), docker stats/info, API (401/403/415, disable/enable, секреты/гранты,
   документация, система, логи, операции, деплой, logout, прокси по unix-сокету), статика
   web (CSP, отсутствие `innerHTML`/inline, наличие ID), инвариант документов в `tools`.
3. **Дизайн-система и UI** — ✅: новые `app.html`, `app.css`, `app.js` (hash-роутинг, сайдбар,
   светлая/тёмная/авто темы, CSS-токены, focus trap и Esc, тосты `aria-live`, баннеры с «Повторить»,
   `prefers-reduced-motion`, адаптив до 360 px — таблицы-списки превращаются в карточки).
   Экраны: Вход, Обзор, Продукты (список + карточка с 6 вкладками), Деплой, Операции (список и
   детали с разрешением `NEEDS_HUMAN`), Документация, Доступ (5 вкладок), Аудит, Система.
4. **Документация** — ✅: 12 документов в `internal/tools/docs.go` + `DocList()` с группами
   (быстрый старт, продукты, деплой из дашборда, выключение, контракт выкладки, миграции, edge,
   ключи, протокол агента, платформы, обновление, ошибки); `enum` `read_doc` синхронизирован
   (тест `TestDocListMatchesDocs`); раздел «Документация» в UI с поиском и DOM-рендером.
5. **Верификация** — ✅ `make ci` (canon 216, state model 118, schemas), `GOOS=windows go vet`
   и кросс-компиляция тестов; smoke UI в headless Chromium (`ui_smoke.mjs`): все экраны,
   disable/enable с подтверждением, 360 px, темы, ошибки 404. Ручной E2E на живом Docker
   (Caddy 503 по домену, реальный pull деплой) — процедура в `REPORT.md` §5, на хосте владельца.
6. **Отчёт и релиз** — ✅ `REPORT.md` (включая release notes 0.5.0), версия 0.5.0 в
   `DefaultVersion`, `Makefile`, `Dockerfile`, `compose.yaml`, `run_local.sh`, fallback
   `install.ps1`, `AGENTS.md`; раздел дашборда в `README.md`; обновлены даты/статус в `canon/14`.

## 016b — Деплой из образа из дашборда (ADR-117) — ✅ реализовано вместе с 016a

1. `POST /api/images/resolve` (pull+inspect → digest из `RepoDigests`), сборка манифеста из
   формы в UI, `validate` / `register` / `deploy` через admin-API (`/api/releases/validate`,
   `/api/releases/register`, `/api/deploy`, `/api/rollback`).
2. Экран «Деплой»: форма, живой предпросмотр JSON, ошибки валидации с `required_action`,
   переход на страницу операции после старта; прогресс на странице операции (опрос 3 с).
3. Из карточки продукта: «Перевыложить» (переход в Деплой с подставленным продуктом) и
   «Откатить» на вкладке «Релизы» (модалка подтверждения → `POST /api/rollback` → операция).
4. Тесты: `TestResolveImage`, `TestRegisterReleaseFromDashboard`, `TestDashboardDeployPreconditions`,
   `TestDashboardDeployAPI`, `TestDashboardDeploy` в `dashboard_test.go`. E2E деплоя реального
   образа до `SUCCEEDED` и отката — на хосте владельца (чек-лист `REPORT.md` §5).

## 017 — Деплой из git-репозитория (отдельный work, после ADR-117)

1. Модель изолированного билдера (клон pinned commit, docker build без секретов,
   сеть/лимиты, digest) + изменения канона (источник артефакта).
2. API/UI: источник «Git-репозиторий», статус сборки, журнал, ошибки.
3. Приёмка: сборка тестового репозитория, деплой, откат.

Сейчас вкладка «Git-репозиторий» в UI содержит честную плашку «Этап 2 (work 017, недоступно)»,
поля `disabled`, никакой имитации сборки (IQD-DASH-007).

## Риски и зависимости

- Изменение `schema.sql` запрещено (schema-hash guard) — состояние продукта в `edge_state`;
  обновление 0.4.0 → 0.5.0 не требует миграции ledger.
- CSP `default-src 'self'` — только встроенные ресурсы, без сборщика; статически закреплено
  `internal/web/assets_test.go`.
- Заглушка 503 доступна продуктам с доменом через Caddy; для продуктов без домена UI заранее
  показывает предупреждение в модалке выключения и в карточке (клиенты получат отказ соединения).
- Git-сборка не входит в 0.5.0 и не имитируется в UI.
