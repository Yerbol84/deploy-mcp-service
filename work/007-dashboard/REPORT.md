# Ворк 007 — Дашборд: репорт

## Что сделано

| Компонент | Файл |
|---|---|
| Встроенная страница (HTML/CSS/JS, без внешних ресурсов) | `internal/web/assets/app.html`, `app.css`, `app.js` |
| Embed + обработчики `/`, `/assets/app.js`, `/assets/app.css` | `internal/web/assets.go` |
| Вход владельца `POST /api/login` (токен `IQD_ADMIN_TOKEN` → HttpOnly+Secure+SameSite=Strict cookie на 12 ч); неверный токен → 401 JSON с задержкой 250 мс | `internal/api/admin.go` |
| `/api/session` теперь отдаёт `edge_url` для экрана «Подключение» | `internal/api/admin.go` |
| `rootHandler`: дашборд при настроенной админке, иначе прежняя карточка; `/assets/*` только GET | `internal/api/server.go` |
| Тесты: `TestAdminLogin`, `TestDashboardServed` | `internal/api/admin_test.go`, `internal/api/api_test.go` |

## Экраны дашборда

1. **Вход** — форма токена; после входа браузер держит подписанную cookie, токен в JS не хранится.
2. **Подключение** — endpoint, `POST /mcp`, пример заголовка, транспорт; берётся из `/api/session`
   (`edge_url` или origin).
3. **Ключи** — выбор scope + срока → `POST /api/keys`; секрет показывается один раз в жёлтом блоке
   (`show_once`), список — без секретов, кнопка «Отозвать».
4. **Scopes** — имя/роль/продукты + чекбоксы capability (закрытый список с сервера), таблица scopes.
5. **Аудит** — последние 60 записей (кто, что, цель, итог, время).

## Проверено

| Проверка | Результат |
|---|---|
| `GET /` | 200, `text/html`, CSP `default-src 'self'`, `<title>IQDeployMCP</title>` |
| `GET /assets/app.js` / `app.css` | 200, JS/CSS |
| `POST /api/login` неверный токен | 401 JSON |
| `POST /api/login` верный токен | 200 + `Set-Cookie: iqd_admin=…` (HttpOnly, Secure, SameSite=Strict) |
| `GET /api/session` с cookie через serve-прокси | 200 `{"ok":true,"admin":true,…}` |
| `GET /api/keys` без cookie | 401 JSON |
| `/admin`, `/assets/app.html` | 404 JSON |
| Предпросмотр вёрстки (stub API) | рендерится без ошибок консоли; скриншоты сняты |

Ограничение локального polygona: cookie `Secure` браузер на `http://127.0.0.1` не отправляет в
некоторых браузерах (кроме localhost-исключения). В проде за Cloudflare HTTPS работает штатно;
для localhost можно включить `IQD_INSECURE_COOKIES=1` (добавить в ворк 008, когда туннель появится).
