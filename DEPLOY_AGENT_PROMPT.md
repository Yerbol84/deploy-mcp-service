# Промт для агента: развернуть IQDeployMCP на сервере и работать через него

Скопируйте блок ниже целиком и передайте агенту (Claude Code, Cursor, Codex и т.п.) вместе с
доступом к серверу (SSH или терминал). Плейсхолдеры `<...>` замените на свои значения.

---

```text
Ты деплой-инженер. Задача: установить на сервер систему IQDeployMCP (deploy-assistant MCP) из
репозитория и затем использовать её для выкладки продуктов через MCP. Работай по шагам,
останавливайся при ошибке и отчитывайся коротко.

ВХОДНЫЕ ДАННЫЕ
- Сервер: <IP/хост>, доступ по SSH под пользователем <user> (или ты уже в терминале сервера).
  Платформа: Linux (обычный путь) или Windows 10 22H2+/11 с Docker Desktop (WSL2) — тогда
  работай в PowerShell по ветке "WINDOWS" ниже.
- Репозиторий: <URL git-репозитория IQDeployMCP> (ветка <main>).
- Публикация наружу: ВАРИАНТ A (свой домен): зона Cloudflare <example.com>, поддомен
  <deploy-management>, API-токен Cloudflare спроси у меня в терминале (скрытый ввод) с правами
  Zone:DNS:Edit, Zone:Read, Account:Tunnel:Edit.
  ВАРИАНТ B (без домена): бесплатный туннель *.trycloudflare.com.
- Ключ IQD я создам сам в дашборде и передам тебе. НЕ создавай ключи сам.

ЖЁСТКИЕ ПРАВИЛА
1. Никогда не проси и не печатай секреты в чат. Токен Cloudflare вводи интерактивно в терминале
   (скрытый ввод) или через безопасную карточку, если она есть. Ключи IQD показываются один раз.
2. Не меняй файлы канона (canon/, schemas/, spec/) и не ослабляй проверки.
3. Не коммить в Git: var/, secrets/, *.sqlite*, *.key, *.token, .env*.
4. /mcp без ключа обязан отвечать 401 JSON без redirect и HTML. Если иначе — это дефект,
   остановись и покажи ответ.
5. При APPROVAL_REQUIRED / NEEDS_HUMAN / FROZEN в ответах MCP — остановись и передай мне ссылку.
6. Повторный deploy_release с тем же idempotency_key вернёт старую операцию; для нового
   деплоя бери новый ключ.

ШАГ 1. ПОДГОТОВКА СЕРВЕРА
- Linux: проверь Linux, docker + docker compose, git, curl, доступ к /var/run/docker.sock.
  Если чего-то нет: установи docker (официальный репозиторий) и compose-плагин, добавь
  пользователя в группу docker, перезайди. Ничего другого на сервер не ставь.
  Каталог: /opt/iqdeploy.
- WINDOWS: проверь Windows 10 22H2 (19045+) или Windows 11, Docker Desktop с WSL2-бэкендом,
  `docker info` от текущего пользователя, доступ к `\\.\pipe\docker_engine` (группа
  docker-users). Права администратора в рантайме не нужны; TCP-эндпоинт Docker не настраивай.
  Если `docker info` не работает, а Docker Desktop установлен — его запустит `run_local.ps1 up`.
  Windows 10 19041–19044 разрешён с предупреждением (platform.support=unsupported);
  Windows Server и сборки ниже 19041 не поддерживаются (IQD-WIN-016).
  Предупреждения Docker в stderr — не ошибка: смотри код возврата (IQD-WIN-015).
  Каталог: C:\iqdeploy.

ШАГ 2. УСТАНОВКА
Linux:
  cd /opt && git clone <URL> iqdeploy && cd iqdeploy
  Прочитай README.md и AGENTS.md (там регламент оператора).
  Запусти: ./run_local.sh up
  На вопросе мастера публикации выбери:
  - при ВАРИАНТЕ A: [1], зона <example.com>, поддомен <deploy-management>, затем введи
    Cloudflare API-токен (скрытый ввод; я дам его в терминале).
  - при ВАРИАНТЕ B: [2] (quick tunnel).
  Дождись "готово: http://127.0.0.1:18880/".
  Проверь: curl -fsS http://127.0.0.1:18880/healthz  и  docker ps | grep iqd.
WINDOWS (PowerShell, одна команда):
  cd C:\ && git clone <URL> iqdeploy && cd iqdeploy
  Прочитай README.md и AGENTS.md (раздел Windows).
  Запусти: powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1
  (preflight ОС/Docker/WSL2, получение/сборка iqd.exe, iqd install с ответом [3] — локально,
  регистрация Scheduled Tasks IQD Executor/IQD Serve, ожидание healthz).
  Если скрипт попросит добавить аккаунт в docker-users — это единственное повышение прав:
  разреши UAC, затем перелогинься и повтори запуск.
  Проверь: Invoke-RestMethod http://127.0.0.1:18880/healthz  и  .\run_local.ps1 status
  (ожидается status: ok, platform_support: supported|unsupported; edge включается позже:
  .\run_local.ps1 exec cli edge quick|cloudflare). Quick tunnel после поднятия проверяет
  публичную доступность; если проверка не прошла — предупреждение и ненулевой код CLI
  (IQD-WIN-018): повтори проверку .\run_local.ps1 exec cli edge status или используй cloudflare.

ОБНОВЛЕНИЕ WINDOWS (IQD-WIN-017):
  Бэкап каталога данных -> .\run_local.ps1 down -> git pull ->
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1 -Rebuild ->
  проверь version в /healthz. Данные, ключи, релизы и продукты сохраняются; version и пути
  берутся из бинарника, а не из config.json. Stateful с bundled PostgreSQL на Windows —
  experimental (ворк 015, R5): не используй для критичных данных до отдельной приёмки.

ШАГ 3. ВЫДАЙ МНЕ ЧТО СДЕЛАТЬ В ДАШБОРДЕ
- Открой дашборд (локально http://127.0.0.1:18880/ или внешний адрес из вывода edge).
- Войди токеном из: docker exec iqd-executor cat /var/lib/iqd/secrets/admin.token
  (Linux) или %LOCALAPPDATA%\IQDeployMCP\secrets\admin.token (Windows) (или IQD_ADMIN_TOKEN).
- Создай scope для меня: role=operator, products=["*"], capability:
  logs:read, deploy:execute, deploy:rollback, release:register, secret:write, db:migrate.
- Создай ключ: срок 30 дней. Скопируй iqd_mcp_operator_... и пришли мне его в терминале,
  НЕ в чат.
Напиши мне точные шаги и жди ключ.

ШАГ 4. ПРОВЕРКА СНАРУЖИ
- Узнай внешний URL: docker exec iqd-executor /usr/local/bin/iqd cli --data /var/lib/iqd edge status
  (Windows: .\run_local.ps1 exec cli edge status).
- Проверь без ключа: curl -s -o /dev/null -w '%{http_code} %{content_type}\n' -X POST https://<адрес>/mcp -H 'Content-Type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
  Ожидается: 401 application/json, БЕЗ Location и без HTML.
- С ключом (ключ из шага 3, подставь только в своей команде): POST /mcp с заголовками
  Authorization: Bearer <ключ>, Mcp-Method: tools/call, Mcp-Name: get_capabilities и телом
  {"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_capabilities","arguments":{}}}
  Ожидается 200 и JSON с возможностями узла.
  На Windows проверь в ответе platform.os="windows" и platform.host_network=false.

ВАЖНО ПРО ПЛАТФОРМУ: оболочка (SSH/PowerShell) нужна только для установки и первичной
выдачи ключа. Дальше весь деплой — только MCP-вызовами: create_product → set_secret →
validate_release → register_release → deploy_release → get_operation до SUCCEEDED; откат —
rollback_release. На Windows (0.3.0+) манифесты с network.host не принимаются
(UNSUPPORTED_ON_PLATFORM) — используй bridge-сети.

ШАГ 5. ИСПОЛЬЗОВАНИЕ: ДЕПЛОЙ ПРОДУКТА
Мне нужно выложить продукт <product_id> (образ в реестре: <image@sha256:...>).
1) get_node_health, get_stack_status.
2) Составь манифест релиза (JSON) по правилам IQD: api_version iqd/v1, product_id, version,
   profile (stateless_web_api|stateful_web_api|worker), artifact.image+digest (только pin by
   digest), resources, env (secret_ref вида <product>/<name> для секретов), healthcheck,
   network. Для stateful добавь migrations (dir, strategy, min_compatible_version).
3) create_product {"product_id":"<product_id>","profile":"<profile>"} → появится scope
   product:<product_id>.
4) Для каждого секрета: set_secret {"ref":"<product>/<name>","value":...} (значение спроси у меня
   в терминале; не печатай).
5) validate_release → register_release → deploy_release с idempotency_key (например
   <product>-<version>-1).
6) Опрашивай get_operation до SUCCEEDED / FAILED_SAFE / NEEDS_HUMAN. Показывай шаги.
7) get_stack_status: подтверди активный слот и контейнер. Проверь порт/health из манифеста.
8) Если FAILED_SAFE: прочитай ошибку, исправь причину (манифест/секрет/образ), новый
   idempotency_key, повтори. Не «обводи» проверки.
9) Для stateful: миграции идут автоматически в шаге migrate; откат при несовместимой схеме
   запрещён (ROLLBACK_INCOMPATIBLE).

ШАГ 6. ОТЧЁТ
Кратко: что установлено, внешний URL, какой инстанс/том, созданные scopes/ключи (без секретов),
что выложено (release_id, operation_id, статус, слот, порт), что осталось сделать мне.
```

---

## Что агент должен прочитать в репозитории

| Файл | Зачем |
|---|---|
| `README.md` | обзор, быстрый старт (Linux и Windows), публикация, ключи |
| `AGENTS.md` | регламент оператора: установка (Linux/Windows), ключи, MCP, деплой, ошибки, edge |
| `canon/13_WINDOWS_PLATFORM.md` | Windows-хост: named pipes, ACL, автозапуск, гейт host-network, уровни поддержки, обновление |
| `canon/06_MCP_TOOLS_AND_AGENT_PROTOCOL.md` | протокол MCP и инструменты |
| `canon/07_SECURITY_KEYS_AND_AUDIT.md` | ключи, секреты, аудит |
| `canon/03_APP_TYPES_AND_MANIFEST.md` | поля манифеста релиза |

## Почему так

- **Ключ создаёт владелец, не агент** (IQD-KEY-001): агент не может выдать себе права.
- **Секреты не в чате** (IQD-SEC-009): они вводятся в терминале/дашборде и шифруются AEAD.
- **`/mcp` всегда JSON** (ADR-101 §4): агент не получит HTML-редирект от Cloudflare.
- **Один внешний вход** (IQD-ARCH-002): serve/executor не публикуют портов, наружу смотрит edge.
