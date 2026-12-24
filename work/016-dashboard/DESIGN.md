# Work 016 — DESIGN: дашборд IQDeployMCP (мониторинг, управление, деплой, документация)

Дата: 24.12.2026. Связано: `ADR-115…117`, `canon/14_DASHBOARD.md`, `IQD-OPS-014`,
`IQD-SEC-005`, `IQD-ARCH-002`. Макет: `mockup.html` (этот же каталог).

## 1. Принципы

1. **За 5 секунд — картина узла.** Обзор отвечает: сколько продуктов, что работает, что
   выключено/деградирует, есть ли операции и внимание.
2. **Одно действие — один клик + подтверждение.** Выключить/включить, отозвать ключ,
   заморозить, откатить — только через диалог с последствиями.
3. **Честные состояния.** Нет данных — «нет данных»; executor недоступен — «недоступно»;
   этап не реализован — «недоступно (этап 2)». Никаких выдуманных цифр.
4. **Без внешних ресурсов.** Только встроенные CSS/JS/SVG; CSP `default-src 'self'`;
   никаких CDN, шрифтов, сборщика, inline-скриптов/стилей.
5. **Светлая и тёмная темы** по `prefers-color-scheme` + ручной переключатель (localStorage).
6. **Русский язык**, понятные подписи, коды ошибок с человеческим объяснением и
   `required_action`.
7. **Один продукт, две платформы:** Linux/Windows различия — только в «Системе».

## 2. Информационная архитектура

```
┌────────────────────────────────────────────────────────────────────────────┐
│  IQDeployMCP  [v0.5.0]   ● узел: ok   ⟳ обновлено 2 с назад   ☾/☀   Выйти │
├──────────────┬─────────────────────────────────────────────────────────────┤
│  Обзор       │                                                             │
│  Продукты    │                     Контент раздела                         │
│  Деплой      │                                                             │
│  Операции    │                                                             │
│  Документация│                                                             │
│  Доступ      │                                                             │
│  Аудит       │                                                             │
│  Система     │                                                             │
└──────────────┴─────────────────────────────────────────────────────────────┘
```

- Сайдбар 232 px (на < 900 px — верхняя панель с меню), контент max-width 1280 px.
- Верхняя панель: версия, индикатор здоровья узла (цветная точка + «ok»/«degraded»/
  «executor недоступен»), время последнего обновления, переключатель темы, «Выйти».
- Роутинг — hash (`#/overview`, `#/products`, `#/products/<id>`, `#/deploy`,
  `#/operations`, `#/operations/<id>`, `#/docs/<slug>`, `#/access`, `#/audit`, `#/system`):
  работает без сервера, сохраняется при перезагрузке, кнопка «назад» работает.
- Автообновление: опрос каждые 5 с на «Обзоре» и «Продуктах», 3 с на странице операции;
  пауза при `document.hidden`; индикатор «обновлено N с назад»; ошибка опроса не стирает
  последние данные, а показывает баннер «данные могли устареть».

## 3. Экраны

### 3.1 Вход

- Карточка по центру: токен владельца (password), кнопка «Войти», ошибка.
- Подсказка: где взять токен — Linux: `secrets/admin.token` в каталоге данных; Windows:
  `%LOCALAPPDATA%\IQDeployMCP\secrets\admin.token`; либо `IQD_ADMIN_TOKEN`.
- Примечание: программные клиенты могут использовать `Authorization: Bearer <токен>`
  на `/api/*` (ADR-114).
- После входа — редирект на `#/overview`.

### 3.2 Обзор (`#/overview`)

```
┌────────────┬────────────┬────────────┬────────────┬────────────┐
│ Продуктов  │ Работают   │ Выключены  │ Требуют    │ Диск       │
│    4       │    3       │     1      │ внимания 0 │  42% / 18G │
└────────────┴────────────┴────────────┴────────────┴────────────┘
Здоровье узла:  Executor ● ok   Docker ● 20.10.17   Edge ● disabled   Платформа Windows 10 (unsupported)
Активные операции: 1  → [op-… deploy demo-api v1.2.0 RUNNING шаг health 12 с]
Продукты
┌──────────────────────────────────────────────────────────────────────┐
│ ● demo-api   v1.2.0  слот b  demo.example.com   app: up 2m  0.4 CPU  │
│   28 MB   [Открыть] [Логи] [Выключить]                                │
├──────────────────────────────────────────────────────────────────────┤
│ ● redis-cache v7.2.0 слот a  127.0.0.1:18012    app: up 1h  ...      │
│ ◌ shop-web  ВЫКЛЮЧЕН ВЛАДЕЛЬЦЕМ (12:40)  shop.example.com  [Включить] │
└──────────────────────────────────────────────────────────────────────┘
Последние события (аудит):  …
```

- 5 KPI-карточек: продукты всего, работают, выключены владельцем, требуют внимания
  (frozen + degraded + NEEDS_HUMAN + истекающие ключи), диск (процент + свободно).
- Полоса «Здоровье узла»: executor, Docker (версия), edge (режим/URL/reachable),
  платформа (ОС, build, support-бейдж).
- Блок «Активные операции» (если есть) — карточка с прогрессом и ссылкой на операцию.
- Таблица/карточки продуктов: статус-бейдж, версия, слот, домен, контейнеры (кратко),
  CPU/память, быстрые действия (Открыть, Логи, Выключить/Включить).
- Лента последних событий аудита (10 строк).

### 3.3 Продукты (`#/products`, `#/products/<id>`)

Список: фильтры по состоянию (все/работают/выключены/заморожены/проблемные), поиск.
Карточка продукта:
- **Шапка:** имя, статус-бейдж (`Работает` / `Выключен владельцем` / `Заморожен` /
  `Деградация` / `Ошибка`), версия + слот, ссылка на домен (если есть), кнопки
  «Выключить»/«Включить», «Перевыложить» (→ Деплой), «Откатить» (→ выбор релиза).
- **Метрики:** CPU %, память usage/limit, uptime, restarts, health; для БД — режим,
  движок, версия схемы; последняя операция.
- **Контейнеры:** таблица (имя, роль, статус, health, restarts, uptime, image, CPU/память).
- **Вкладки:** Обзор | Логи | Релизы | Операции | Секреты | Настройки.
  - Логи: хвост 100/200/500 строк активного контейнера, пометка `untrusted`, обновление.
  - Релизы: версия, digest, дата, активный; действие «Откатить» (с подтверждением).
  - Операции: последние операции продукта, статус, шаги.
  - Секреты: список ref/версия (значения не читаются), «Задать/ротировать» (ввод
    значения, запись AEAD), «Отозвать версию».
  - Настройки: заморозка (подтверждение), текст страницы-заглушки (если есть домен),
    сведения о манифесте (profile, policy, порт, домены).

### 3.4 Выключение и включение продукта (главный сценарий)

**Выключить:**
1. Кнопка «Выключить» в карточке/строке продукта (стиль danger-ghost).
2. Диалог подтверждения (модалка, `role=dialog`, `aria-modal`, фокус на «Отмена»):
   - заголовок «Выключить продукт `demo-api`?»;
   - последствия: «Пользователи увидят страницу „Сервис временно выключен владельцем“.
     Контейнеры продукта будут остановлены. Данные, релизы, секреты и ключи сохранятся.
     Включить можно в любой момент.»;
   - если у продукта нет домена: жёлтое предупреждение «У продукта нет домена (Caddy):
     пользователи получат отказ соединения, страница-заглушка недоступна»;
   - если есть активная операция: кнопка заблокирована, текст «Идёт операция …,
     дождитесь завершения»;
   - кнопки: «Отмена» (фокус), «Выключить» (danger).
3. `POST /api/products/{id}/disable` → ответ `{ok:true, state:"disabled", changed_at}`;
   UI: тост «Продукт выключен», бейдж «Выключен владельцем · 12:40», аудит-событие.
4. Идемпотентность: повторный disable → `ok:true` (без ошибки).

**Включить:** симметрично: диалог «Включить продукт?» → `POST …/enable` → ожидание
health (до 60 с, прогресс) → тост «Продукт включён»; при ошибке — «Не удалось запустить:
<причина>», статус «Деградация», повтор возможен.

**Что видит пользователь продукта при выключении (домен через Caddy):**
HTTP `503 Service Unavailable`, `Retry-After: <retry_after>`, `Cache-Control: no-store`,
HTML-страница (встроенный шаблон, редактируемый владельцем):
«Сервис временно выключен владельцем. Мы вернём его в ближайшее время.» + название
продукта. Без скриптов, внешних ресурсов и форм.

### 3.5 Деплой (`#/deploy`)

Два источника (табы):
- **Образ из реестра (доступно):**
  1. Поле «Образ»: `redis:7-alpine` или `repo/image@sha256:…`; кнопка «Проверить образ» →
     `POST /api/images/resolve` (pull + inspect, возвращает digest, размер, архитектуру)
     или понятная ошибка (нет доступа к реестру, нет тега).
  2. Форма манифеста: продукт (существующий/новый), версия, профиль, порт, health
     (тип, путь, интервал, таймаут), домены (если есть грант), env/secret_ref,
     ресурсы, БД (режим/движок/миграции — для stateful), `network.host` — поле
     недоступно на Windows с пояснением `UNSUPPORTED_ON_PLATFORM`.
  3. Справа — живой предпросмотр JSON-манифеста (только чтение) и кнопка «Проверить»
     (`validate_release`): список ошибок с кодами и подсказками.
  4. «Зарегистрировать и выложить» → `register_release` → `deploy_release` →
     карточка операции с шагами (prepare/database/migrate/volumes/image/create/health/
     switch) и статусом до `SUCCEEDED`/`FAILED_SAFE`/`NEEDS_HUMAN`.
- **Git-репозиторий (этап 2, недоступно):** честная плашка «Деплой из git-репозитория
  появится в отдельном этапе (work 017): клон pinned commit → изолированная сборка →
  digest → обычный деплой. Сейчас используйте образ из реестра или MCP». Поля
  неактивны; никакой имитации.

Также из карточки продукта: «Перевыложить» (выбрать релиз) и «Откатить» (выбрать
предыдущий релиз → подтверждение → `rollback_release` → операция).

### 3.6 Операции (`#/operations`, `#/operations/<id>`)

- Список: фильтр (все/активные/успешные/ошибки/NEEDS_HUMAN), продукт, время, длительность.
- Детали: статус, шаг, таймлайн журнала (`operation_journal`), ошибка (`code`, `stage`,
  `reason`, `required_action`, `doc_ref`), ссылка на документацию по коду.
- Для `NEEDS_HUMAN`: кнопка «Разрешить вручную» (подтверждение + заметка) →
  `POST /api/operations/{id}/resolve`.
- Активная операция: автообновление каждые 3 с.

### 3.7 Документация (`#/docs`, `#/docs/<slug>`)

- Слева список документов (группы: «Начало», «Продукты и деплой», «Доступ и
  безопасность», «Платформы», «Ошибки»), поиск по заголовкам/тексту.
- Справа отрендеренный markdown (заголовки, списки, таблицы, код, ссылки, якоря).
  Рендер — построение DOM (`textContent`), без `innerHTML`.
- Документы: существующие 5 (agent-protocol, deploy, keys, migrations, edge) +
  операторские: `quickstart` (установка Linux/Windows, вход, первый ключ),
  `products` (жизненный цикл: создать → секреты → релиз → деплой → откат → выключение),
  `disable` (выключение/включение, заглушка, ограничения),
  `deploy-ui` (образ из реестра, поля манифеста, digest),
  `errors` (коды ошибок и что делать),
  `platforms` (Linux/Windows: пути, сервисы, обновление, experimental stateful),
  `upgrade` (обновление IQD на Linux/Windows, бэкап, совместимость ledger).
- Внизу каждой страницы — «Открыть в MCP-документах» (slug) и дата версии.

### 3.8 Доступ (`#/access`)

Вкладки: Ключи | Scopes | Гранты | Секреты | Заморозка.
- Ключи: таблица (prefix, scope, роль, истекает, статус), создать (scope+TTL, секрет
  показывается один раз с копированием), отозвать — **с подтверждением**.
- Scopes: список, создание (роль, продукты, окружения, capability-чекбоксы), подсветка
  опасных capability.
- Гранты: список (domain/network), добавление.
- Секреты: по продукту, ref/версии, задать/ротировать, отозвать версию; значения не
  показываются никогда.
- Заморозка: переключатель на продукт с подтверждением.

### 3.9 Аудит (`#/audit`)

Таблица с фильтрами (инструмент, актор, результат, период), постранично по 50,
раскрытие строки (trace_id, manifest_hash, release_version). Кнопка «Обновить».

### 3.10 Система (`#/system`)

healthz/readyz (сырой JSON + человеческие поля), версия, платформа (os, arch,
executor_transport, host_network, support, windows_build), каталог данных, размер
ledger, диск (`platform.DiskUsage`), edge (режим, URL, reachable, checked_at),
Docker (версия, контейнеров всего/IQD), подсказка обновления (команды для Linux/Windows).

## 4. Дизайн-система

### 4.1 Токены (CSS custom properties)

```css
:root{
  --bg:#f6f7f9; --surface:#ffffff; --surface-2:#f0f2f5; --border:#d8dde4;
  --text:#18202b; --muted:#5b6675; --accent:#2563eb; --accent-weak:#e6efff;
  --ok:#15803d; --ok-weak:#e7f6ec; --warn:#b45309; --warn-weak:#fdf1dc;
  --danger:#b91c1c; --danger-weak:#fde8e8; --info:#1d4ed8; --info-weak:#e6efff;
  --radius:10px; --radius-sm:6px; --shadow:0 1px 2px rgba(16,24,40,.06),0 4px 12px rgba(16,24,40,.06);
  --focus:0 0 0 3px rgba(37,99,235,.45);
  --font:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
}
@media (prefers-color-scheme:dark){ :root:not([data-theme="light"]){ /* тёмные значения */ } }
:root[data-theme="dark"]{ /* те же тёмные значения */ }
```

Тёмная палитра: фон `#0d1117`, поверхность `#161b22`, поверхность-2 `#1c2430`,
граница `#30363d`, текст `#e6edf3`, muted `#9aa7b4`, accent `#58a6ff`, ok `#3fb950`,
warn `#d29922`, danger `#f85149` + соответствующие `*-weak` с прозрачностью.

Требования: контраст текста ≥ 4.5:1 (AA), крупных элементов ≥ 3:1; видимое фокус-кольцо
`--focus` на всех интерактивных элементах; `prefers-reduced-motion` отключает анимации.

### 4.2 Типографика и сетка

- Базовый 15 px / 1.5; заголовки 20/16/14 px; моно для кодов, digest, логов.
- Отступы: шкала 4/8/12/16/24/32; радиусы 6/10; карточки с `--shadow` в светлой теме.
- Сетка: контент `max-width:1280px`, padding 24px (16px на мобильных); KPI-карточки
  `repeat(auto-fit,minmax(180px,1fr))`; таблицы — `overflow-x:auto`, на < 720 px
  строки превращаются в карточки (data-label).

### 4.3 Компоненты

| Компонент | Правила |
|---|---|
| Button | primary / secondary / ghost / danger; состояния hover/active/disabled/loading (спиннер + текст) |
| Badge | статусы: ok, warn, danger, muted, info; точка + текст; всегда не только цветом (текст/иконка) |
| Card | заголовок, действие справа, тело; кликабельная строка продукта |
| Table | sticky-заголовок, zebra по желанию, действия в последней колонке, пустое состояние |
| Modal | подтверждение, `role=dialog`, `aria-modal`, focus trap, Esc = отмена, клик по фону = отмена (кроме destructive — только кнопка) |
| Drawer | карточка продукта на мобильных/планшетах |
| Toast | успех/ошибка, 4 с, `aria-live=polite` |
| Tabs | вкладки продукта/доступа, `role=tablist` |
| Skeleton | на время первой загрузки, не дольше 1 с |
| Empty state | иконка/текст/действие («Продуктов пока нет — задеплойте первый») |
| Banner | «executor недоступен», «данные устарели», «идёт операция» |
| Code block | моно, перенос, кнопка «Копировать» |
| Field | label, hint, error, `aria-invalid`, `aria-describedby` |

Иконки: инлайновый SVG-спрайт в `app.html` (16/20 px, `currentColor`), без внешних
файлов и шрифтов.

### 4.4 Состояния и обратная связь

- Загрузка: skeleton на первом рендере, далее тихая замена без мигания.
- Ошибка сети/API: баннер с текстом и кнопкой «Повторить», последние данные остаются.
- Нет прав/сессия истекла: переход на вход с сообщением.
- Пусто: понятный empty state с действием.
- Долгие действия: блокировка кнопки + прогресс операции, а не «зависший» UI.

### 4.5 Доступность и адаптивность

- Полная клавиатурная навигация, логичный порядок фокуса, `skip-link`.
- ARIA для модалок, вкладок, live-регионов тостов, таблиц (`caption`/`scope`).
- Ширина от 360 px: сайдбар сворачивается в меню, таблицы — в карточки, KPI в 2 колонки.

## 5. API дашборда (admin-API исполнителя, ADR-116)

Аутентификация: cookie админ-сессии (ADR-114) или `Authorization: Bearer <admin.token>`.
Мутации: проверка `Origin`, `Content-Type: application/json`, аудит `via=dashboard`.
Ошибки: `{ "ok": false, "error": "…", "code": "…" }` + HTTP-статус.

| Метод и путь | Ответ (кратко) |
|---|---|
| `GET /api/overview` | `{ok, counts:{total,active,disabled,degraded,frozen,failed}, node:{executor_ok,docker_ok,docker_version,edge:{mode,url,reachable},disk:{percent,free_bytes},platform:{os,arch,support,windows_build},version}, active_operations:[…], recent_audit:[…]}` |
| `GET /api/products` | `{ok, products:[{product_id, state, active_release, version, slot, domain, profile, frozen, containers:{total,running}, cpu_percent, memory_bytes, updated_at}]}` |
| `GET /api/products/{id}` | `{ok, product:{…}, containers:[{name,role,status,health,restarts,started_at,uptime_seconds,image,cpu_percent,memory_bytes,memory_limit}], db:{mode,engine,schema_version}, releases:[…], operations:[…], maintenance:{flag,page,editable}, domains:[…]}` |
| `POST /api/products/{id}/disable` | `{ok, state:"disabled", changed_at}`; 409 `OPERATION_IN_PROGRESS` |
| `POST /api/products/{id}/enable` | `{ok, state:"enabled", healthy:true|false, error?}` |
| `POST /api/products/{id}/freeze` | `{ok, frozen}` (тело `{frozen:true|false}`) |
| `PUT /api/products/{id}/maintenance-page` | `{ok}` (HTML санитизируется) |
| `GET /api/operations?status=&product=&limit=` | `{ok, operations:[…]}` |
| `GET /api/operations/{id}` | `{ok, operation:{…}, journal:[…]}` |
| `POST /api/operations/{id}/resolve` | `{ok}` (тело `{note}`) |
| `GET /api/releases?product=` | `{ok, releases:[…]}` |
| `POST /api/images/resolve` | `{ok, image, digest, size_bytes}` (тело `{ref}`) |
| `POST /api/releases/validate` | `{ok, valid, errors:[{code,stage,reason,required_action,doc_ref}], manifest}` |
| `POST /api/releases/register` | `{ok, release_id, version, manifest_hash}` |
| `POST /api/deploy` | `{ok, operation_id}` (тело `{product_id, release_id, idempotency_key}`) |
| `POST /api/rollback` | `{ok, operation_id}` |
| `GET /api/logs?product=&env=&tail=` | `{ok, untrusted:true, lines:["…"]}` |
| `GET /api/secrets?product=` | `{ok, secrets:[{ref, latest_version, versions:[…]}]}` (без значений) |
| `POST /api/secrets` | `{ok, ref, version}` (тело `{ref, value}`; значение не возвращается) |
| `POST /api/secrets/revoke` | `{ok}` (тело `{ref, version}`) |
| `GET /api/grants`, `POST /api/grants` | список/создание грантов |
| `GET /api/edge` | `{ok, mode, url, host, reachable, checked_at, caddy:{enabled,container}}` |
| `GET /api/system` | `{ok, healthz:{…}, platform:{…}, data_dir, disk:{…}, docker:{…}, version}` |
| `GET /api/docs`, `GET /api/docs/{slug}` | `{ok, docs:[{slug,title,group}], body}` |

## 6. Backend-дизайн

### 6.1 Пакеты

- `internal/docker`: расширить `Container` (StartedAt, RestartCount, Health, Ports),
  добавить `Stats(ctx, id)` (one-shot `/stats?stream=false` → CPU%, память) и
  `Info(ctx)` (версия Engine); при ошибке — `nil`/ошибка, не паника.
- `internal/runtime`: `Overview(ctx)`, `ProductDetail(ctx, id)`, `DisableProduct(ctx, id)`,
  `EnableProduct(ctx, id)`, `SetFreeze`, `SetMaintenancePage`; состояния в
  `edge_state` (`kind='product_state'`, `key='<p>/production'`), аудит через `l.Audit`.
- `internal/ingress`: `Manager.Ensure` читает `FlagsDir/*.on` и кладёт в
  `runtimeFiles` (`srv/iqd/flags/<p>.on`); `LoadSites` не теряет продукт с выключенным
  состоянием (активный релиз/upstream сохраняются); `OwnerDisabledHTML` — шаблон
  заглушки «выключен владельцем» (русский, `{{product}}`), редактируемая страница в
  `dataDir/pages/<p>/maintenance.html`; санитайзер HTML (белый список тегов/атрибутов).
- `internal/api`: admin-обработчики новых маршрутов (исполнитель) + `serve` проксирует
  их через `adminProxy`; общие типы ответов; проверка Origin/лимиты/аудит.
- `internal/web`: новые `app.html`, `app.css`, `app.js` (+ при необходимости
  `docs.js`), без внешних ресурсов; `card.go` — fallback без admin-токена.

### 6.2 Сбор метрик

- Контейнеры продукта: `docker.List` по метке `iqd.product=<id>`; для каждого —
  `Inspect` (health, restarts, started) и `Stats` (CPU/память) с кэшем 2 с в памяти
  исполнителя (map + mutex + TTL); суммарные CPU/память продукта — сумма по контейнерам.
- Диск — `platform.DiskUsage(dataDir)`; размер ledger — `os.Stat` файла.
- Состояние продукта: `disabled` (флаг/edge_state) → `frozen` (products.frozen) →
  `degraded` (активный контейнер не running или health не healthy, либо последняя
  операция FAILED_SAFE/NEEDS_HUMAN) → `active` → `failed` (нет активного релиза/контейнера).
  Приоритет состояний фиксируется тестом.
- Кэш ответа `overview` не нужен (данные из ledger быстрые; Docker-метрики — с кэшем).

### 6.3 Выключение/включение (ADR-115)

- `DisableProduct`: проверить продукт, активную операцию (`OPERATION_IN_PROGRESS`),
  записать `product_state=disabled`, записать `flags/<p>.on` и страницу заглушки,
  остановить контейнеры продукта (кроме БД? — БД остаётся запущенной, чтобы включение
  было быстрым; том и данные сохраняются), `SyncIngress`, аудит. Идемпотентно.
- `EnableProduct`: снять флаг, `product_state=enabled`, запустить контейнеры активного
  слота (если релиз есть), `WaitHealthy` с таймаутом, `SyncIngress`, аудит. Ошибка
  health → `degraded` + ошибка в ответе.
- Заглушка Caddy: `@maintenance file` → `error @maintenance 503` → `handle_errors 503`
  с `Retry-After`, `Cache-Control: no-store`, `pages/<p>/maintenance.html`.
- Деплой при `disabled`: разрешён, флаг остаётся, после включения — новый слот.

## 7. Безопасность

- Все `/api/*` (кроме `/api/login`) требуют admin-сессию или Bearer admin-токен
  (проверка в исполнителе). Мутации — проверка `Origin` (как в `withSecurity`).
- CSP не ослабляется: `default-src 'self'`; никаких inline-обработчиков; весь текст —
  через `textContent`; markdown-рендер строит DOM, а не HTML-строки.
- Секреты: значения не читаются и не логируются; ввод только POST; показ ключа один раз.
- Аудит: все мутации дашборда `via=dashboard`; destructive-действия — с подтверждением
  и понятным описанием последствий.
- Лимиты: тело запросов, частота (существующий token bucket), таймауты Docker-вызовов.

## 8. Верификация

| Что | Как |
|---|---|
| API: overview/products/detail/disable/enable/operations/docs/system | Go-тесты с фейковым Docker/ledger; коды ошибок, идемпотентность, аудит |
| Заглушка: Caddyfile + flags + 503/Retry-After/no-store + страница | Go-тесты ingress; E2E curl по домену до/после выключения |
| Cookie/Bearer/Origin/CSRF | Go-тесты `internal/api` |
| Прокси serve→executor для новых маршрутов | Go-тесты `internal/api` |
| Дизайн: токены, темы, компоненты, адаптивность, клавиатура | Ревью `mockup.html` + ручной чек-лист; статическая проверка CSP (нет inline/внешних URL) |
| Документация: все slug доступны, рендер без innerHTML | Go-тест `/api/docs*`; ревью |
| Windows/Linux | `make ci`; Windows CI-job; acceptance на Windows-хосте |

E2E-чек-лист приёмки — в `REPORT.md` (после реализации): обзор, выключение с
подтверждением, плашка в браузере, включение, деплой образа, документация, темы,
мобильная ширина 360 px, ошибки/пустые состояния.
