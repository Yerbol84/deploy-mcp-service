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
- Проверь: Linux, docker + docker compose, git, curl, доступ к /var/run/docker.sock.
- Если чего-то нет: установи docker (официальный репозиторий) и compose-плагин, добавь
  пользователя в группу docker, перезайди. Ничего другого на сервер не ставь.
- Каталог: /opt/iqdeploy.

ШАГ 2. УСТАНОВКА
cd /opt && git clone <URL> iqdeploy && cd iqdeploy
Прочитай README.md и AGENTS.md (там регламент оператора).
Запусти: ./run_local.sh up
На вопросе мастера публикации выбери:
- при ВАРИАНТЕ A: [1], зона <example.com>, поддомен <deploy-management>, затем введи
  Cloudflare API-токен (скрытый ввод; я дам его в терминале).
- при ВАРИАНТЕ B: [2] (quick tunnel).
Дождись "готово: http://127.0.0.1:18880/".
Проверь: curl -fsS http://127.0.0.1:18880/healthz  и  docker ps | grep iqd.

ШАГ 3. ВЫДАЙ МНЕ ЧТО СДЕЛАТЬ В ДАШБОРДЕ
- Открой дашборд (локально http://127.0.0.1:18880/ или внешний адрес из вывода edge).
- Войди токеном из: docker exec iqd-executor cat /var/lib/iqd/secrets/admin.token
  (или IQD_ADMIN_TOKEN).
- Создай scope для меня: role=operator, products=["*"], capability:
  logs:read, deploy:execute, deploy:rollback, release:register, secret:write, db:migrate.
- Создай ключ: срок 30 дней. Скопируй iqd_mcp_operator_... и пришли мне его в терминале,
  НЕ в чат.
Напиши мне точные шаги и жди ключ.

ШАГ 4. ПРОВЕРКА СНАРУЖИ
- Узнай внешний URL: docker exec iqd-executor /usr/local/bin/iqd cli --data /var/lib/iqd edge status
- Проверь без ключа: curl -s -o /dev/null -w '%{http_code} %{content_type}\n' -X POST https://<адрес>/mcp -H 'Content-Type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
  Ожидается: 401 application/json, БЕЗ Location и без HTML.
- С ключом (ключ из шага 3, подставь только в своей команде): POST /mcp с заголовками
  Authorization: Bearer <ключ>, Mcp-Method: tools/call, Mcp-Name: get_capabilities и телом
  {"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_capabilities","arguments":{}}}
  Ожидается 200 и JSON с возможностями узла.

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
| `README.md` | обзор, быстрый старт, публикация, ключи |
| `AGENTS.md` | регламент оператора: установка, ключи, MCP, деплой, ошибки, edge |
| `canon/06_MCP_TOOLS_AND_AGENT_PROTOCOL.md` | протокол MCP и инструменты |
| `canon/07_SECURITY_KEYS_AND_AUDIT.md` | ключи, секреты, аудит |
| `canon/03_APP_TYPES_AND_MANIFEST.md` | поля манифеста релиза |

## Почему так

- **Ключ создаёт владелец, не агент** (IQD-KEY-001): агент не может выдать себе права.
- **Секреты не в чате** (IQD-SEC-009): они вводятся в терминале/дашборде и шифруются AEAD.
- **`/mcp` всегда JSON** (ADR-101 §4): агент не получит HTML-редирект от Cloudflare.
- **Один внешний вход** (IQD-ARCH-002): serve/executor не публикуют портов, наружу смотрит edge.
