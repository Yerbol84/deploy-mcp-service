# ADR-114. Cookie админ-сессии по схеме запроса и Bearer-токен для API-клиентов

**Статус:** Proposed · **Дата:** 24.12.2026
**Связано:** IQD-SEC-005, IQD-DASH-010, IQD-OPS-014

## Контекст
`newAdminCookie` всегда выставляет `Secure: true`. Через HTTPS-туннель это правильно, но
программный клиент на `http://127.0.0.1:18880` получает `POST /api/login` 200 и следом
`GET /api/session` 401: клиент не отправляет Secure-cookie по HTTP. При этом `isAdmin`
уже принимает `Authorization: Bearer <IQD_ADMIN_TOKEN>` (и `wrapAdmin` отдаёт
`WWW-Authenticate: Bearer realm="iqd-admin"`), но это нигде не задокументировано.

## Решение
1. `Secure` cookie выставляется осознанно по схеме запроса:
   `r.TLS != nil || X-Forwarded-Proto: https`. `HttpOnly`, `SameSite=Strict`, `Path=/`,
   TTL 12 ч сохраняются. Serve слушает только loopback; снаружи — cloudflared, который
   выставляет `X-Forwarded-Proto: https`; подделка заголовка возможна только с loopback,
   где секрет уже доступен.
2. Для программных клиентов документируется Bearer admin-токен:
   `Authorization: Bearer <содержимое secrets/admin.token>` на всех `/api/*` (AGENTS,
   README, раздел «Документация» дашборда). Cookie-сессия — для браузера.
3. В дашборд добавляется кнопка «Выйти» (очистка cookie) — в рамках work 016.

## Последствия
- Loopback-клиенты (curl, скрипты, тесты) работают и с cookie, и с Bearer.
- За туннелем cookie остаётся Secure; на прямом HTTP без TLS (loopback) — без Secure,
  что соответствует фактической схеме.
- Канон безопасности не ослабляется; правило фиксируется в `IQD-DASH-010`.

## Проверка
Тесты `internal/api`: login по HTTP → `Set-Cookie` без `Secure`, cookie-jar проходит
`/api/session`; с `X-Forwarded-Proto: https` и на TLS-сервере → `Secure`; Bearer
admin-токен работает на `/api/session`.

## Условия пересмотра
Появление WebAuthn-входа (IQD-SEC-001) — отдельный ADR; правило Secure-by-scheme
сохраняется.
