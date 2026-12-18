# Ворк 004 — Доступ, scopes и ключи

## Что собирался делать

1. MCP-поверхность для управления ключами — **нет**: по требованию пользователя «в кабинете создал
   ключ → передал агенту», ключи создаются **только** через дашборд/CLI, а не агентом.
2. Реализовать HTTP API дашборда (`/api/*`), через который браузер владельца создаёт scopes и ключи;
   секрет ключа показывается один раз.
3. Убедиться, что ключи действительно ограничивают доступ: полный, мониторинг, конкретный продукт;
   отзыв действует со следующего вызова.
4. Проверить всё на живом узле полигона.

## Анализ

- **Почему API, а не MCP-инструменты.** `create_key` в MCP означает, что агент с ключом оператора может
  выдать себе (или другому агенту) неограниченный ключ. Canon IQD-KEY-001 это запрещает: грантов
  через MCP нет. Поэтому весь административный контур — `/api/*` с сессией владельца.
- **Как проверяется владелец сейчас.** До ворка 007 (WebAuthn/passkey) — серверный токен
  `IQD_ADMIN_TOKEN`, который **не имеет значения по умолчанию** (нет переменной → админка закрыта,
  401). Плюс подписанная HMAC-cookie `iqd_admin` (`HttpOnly`, `Secure`, `SameSite=Strict`, 12 ч) —
  каркас для сессии ворка 007.
- **Где живёт `/api/*`.** В контейнерной раскладке у `serve` нет прав на запись ledger — он проксирует
  `/api/*` исполнителю точно так же, как `/mcp` (`adminProxy`). Исполнитель проверяет токен сам.
- **Формат ответа.** Всегда JSON, никогда HTML и никогда redirect — требование «не выкидывало на
  страницы Cloudflare» (ADR-101) действует и для админки: туннель, получивший 302 на HTML, превратится
  в «страницу Cloudflare»/интерстишиал.
- **Секрет ключа.** `auth.NewKey` → `iqd_mcp_<role>_<prefix>_<secret>`, в БД только HMAC под pepper.
  Ответ с `secret` и `show_once: true`; в аудит пишется только `key_id`.

## Сделано

| Файл | Назначение |
|---|---|
| `internal/api/admin.go` | `/api/session`, `/api/scopes` (GET/POST), `/api/keys` (GET/POST), `/api/keys/{id}/revoke`, `/api/audit`; `wrapAdmin`, `isAdmin`, `auditAdmin` |
| `internal/api/server.go` | поля `Pepper`, `AdminToken`; `adminProxy` (прокси `/api/*` → executor); подписанная cookie `verifyAdminCookie`/`newAdminCookie`; `rootHandler` (карточка только на `/`, остальное JSON-404); фикс конфликта маршрутов `GET /` vs `/api/` |
| `cmd/iqd/main.go`, `internal/executor/executor.go` | передача pepper и `IQD_ADMIN_TOKEN` |
| `internal/auth/scopes.go` | новая capability `secret:write` в закрытом списке |
| `internal/api/tools_test.go`, `internal/api/admin_test.go` | тесты: capability, scope продукта, NOT_FOUND для чужого продукта, 401 без сессии, отсутствие секрета в списках |

## Проверено на полигоне

| Проверка | Результат |
|---|---|
| `/api/session` без токена | `401 {"ok":false}` (JSON, без redirect) |
| `/api/scopes` с `IQD_ADMIN_TOKEN` | список scopes + закрытый список capability |
| `/api/keys` POST | `key_id`, `secret` (92 символа), `show_once: true` |
| `/api/keys` GET | только `prefix`/`scope`/`revoked`, секретов нет |
| ключ scope `product:demo-api` | `get_stack_status` → только `demo-api`; `deploy_release` чужого продукта → `NOT_FOUND` |
| ключ `monitor-all` (роль monitor, caps `[]`) | состояние читается; `read_logs`/`deploy`/`set_secret` → `FORBIDDEN` |
| `/api/keys/{id}/revoke` → MCP | `401` сразу после отзыва |
| `/api/audit` | 46 записей, действия дашборда `actor_type=operator`; строк `iqd_mcp_` в аудите нет |

## Баг, найденный по ходу

`http.ServeMux` в Go 1.22+ паникует на конфликт `GET /` и `/api/` («matches fewer methods than /api/,
but has a more general path pattern») — `serve` не поднимался вовсе. Заменено на единый `/`
(`rootHandler`), который отдаёт карточку только для точного `GET /`.

## Что осталось на ворк 007

- Реальный вход владельца (setup-токен при первом запуске, пароль/WebAuthn), сессия в ledger
  (`login_sessions` и `webauthn_credentials` уже в схеме), bootstrap-ключ после установки.
- UI: сейчас `/` — карточка-заглушка; панель ключей/scope/аудита будет читать этот же `/api/*`.

## Замечание про MCP

Набор инструментов агента намеренно **не** содержит ключей: `get_capabilities` показывает права
текущего ключа, но выдать новые нельзя (IQD-SCOPE-004: «ни один инструмент не принимает гранты»).
