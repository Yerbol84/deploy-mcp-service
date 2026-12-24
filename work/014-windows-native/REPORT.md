# Work 014 — REPORT: Windows как полноценная платформа IQDeployMCP

**Дата:** 2026-12-24 · **Версия:** 0.3.0 · **Статус:** реализовано; ADR-109…111 и канон
`IQD-WIN-001…014` — Proposed (принятие владельцем по процессу IQD-GOV-002).

## 1. Что сделано (кратко)

Windows-хост стал first-class платформой для `serve` и `executor` **нативно**, без
«костыльной совместимости» и без ослабления Linux-пути:

- `iqd.exe serve` и `iqd.exe executor` — обычные процессы Windows от текущего пользователя;
  права администратора в рантайме не нужны; TCP-эндпоинт Docker не используется.
- Docker Engine API — штатный named pipe `\\.\pipe\docker_engine` (`github.com/Microsoft/go-winio`).
- IPC `serve`↔`executor` — named pipe `\\.\pipe\iqd-executor-<sha256(dataDir)[:12]>` с
  protected DACL «текущий пользователь + SYSTEM + Администраторы».
- Секреты — NTFS protected DACL (эквивалент `0400`; каталоги — с `OICI`, эквивалент `0700`),
  `config.json` — эквивалент `0600`; на Linux остаются `0400/0700/0600`.
- Данные — `%LOCALAPPDATA%\IQDeployMCP` (`-DataDir` / `IQD_DATA_DIR` / `--data`); SQLite DSN
  на Windows — `file:///C:/...`, на Linux — прежняя строка.
- Установка/управление — PowerShell с теми же глаголами, что у `run_local.sh`
  (`up/down/status/logs/key/exec` + `uninstall`); одна команда установки
  `scripts\windows\install.ps1`; автозапуск — Scheduled Tasks `IQD Executor`/`IQD Serve`
  (At log on, RunLevel Limited, без сохранённого пароля).
- Edge на Windows — `cloudflared` в bridge-сети, serve как `http://host.docker.internal:18880`,
  токен named tunnel через env `TUNNEL_TOKEN` (без bind-mount с Windows-пути).
- Health-probe — published-порт `127.0.0.1:<port>`, иначе разовый probe-контейнер в edge-сети.
- `network.host` на Windows гейтится: `UNSUPPORTED_ON_PLATFORM` в
  `validate_release`/`register_release`/`deploy_release`, `get_capabilities.platform.host_network=false`.
- Linux-путь (compose, `run_local.sh`, unix-сокеты, `0400`, host-network, Caddy/edge) не изменён;
  различия ОС изолированы в `internal/platform` (build tags `!windows` / `windows`).

## 2. Изменённые и новые файлы

### Код
| Файл | Назначение |
|---|---|
| `internal/platform/platform.go` | общие чистые функции: `Name`, `IsWindows`, `executorPipeName`, `sqliteDSN`, `privateSDDL`, `envOr` |
| `internal/platform/platform_unix.go` (`!windows`) | прежнее поведение Linux/macOS: `/var/run/docker.sock`, `executor.sock` 0600, `0400/0600/0700`, `Statfs`, `/.dockerenv`, host-network, edge `host`/`iqd-serve:8080` |
| `internal/platform/platform_windows.go` (`windows`) | named pipes (`go-winio`), NTFS DACL (`x/sys/windows`), `GetDiskFreeSpaceEx`, `%LOCALAPPDATA%\IQDeployMCP`, `127.0.0.1:18880`, edge `bridge`/`host.docker.internal:18880`, host-network запрещён |
| `internal/docker/client.go` | `NewEndpoint(endpoint)` через `platform.DialEndpoint`; `NewUnix` сохранён |
| `internal/executor/executor.go` | `Endpoint(dataDir)`, `platform.ListenEndpoint`; `waitDocker` (Windows — ожидание Docker, `IQD_WAIT_DOCKER`/`IQD_WAIT_DOCKER_SECONDS`, Linux — fail-fast) |
| `internal/api/server.go` | `endpointClient` вместо `unixClient` (тот же пул), dial через `platform` |
| `internal/config/config.go` | `WriteSecretFile`/`WritePrivateFile` → `platform`; версия `0.3.0` |
| `internal/ledger/ledger.go` | `platform.SQLiteDSN(path)` |
| `internal/runtime/platform.go` | `CheckPlatform`, код `UNSUPPORTED_ON_PLATFORM` |
| `internal/runtime/deploy.go` | гейт `CheckPlatform` в `Deploy`/`deploy`/`classify` (`FAILED_SAFE`, шаг `authorize`) |
| `internal/runtime/engine.go` | `IsContainer()`; Windows-ветка `WaitHealthy` (loopback published-порт → probe-контейнер → HEALTHCHECK) |
| `internal/runtime/probe.go` | probe-контейнер (`IQD_PROBE_IMAGE`, по умолчанию `caddy:2.8-alpine`, `wget`/`nc`), лимиты, метки `iqd.role=probe` |
| `internal/edge/runner.go` | дефолты сети/serve из `platform`; `namedTunnelSpec(tokenFile, windows)` — на Windows `TUNNEL_TOKEN` через env |
| `internal/tools/handlers.go` | `platform.DiskUsage`; `get_capabilities.platform{os,arch,host_network,executor_transport}`; `integration_check` с транспортом |
| `internal/tools/runtime_tools.go` | гейт `CheckPlatform` в `validate_release`/`register_release` |
| `internal/tools/docs.go` | раздел про платформы в документах агента |
| `cmd/iqd/main.go`, `cmd/iqd/install.go`, `internal/cli/cli.go` | дефолты путей/адресов/pipe из `platform`; `EnsurePrivateDir`; подсказка запуска на Windows |
| `go.mod`, `go.sum` | `github.com/Microsoft/go-winio v0.6.4`, `golang.org/x/sys v0.51.0` (прямая) |

### Скрипты (ASCII-only для Windows PowerShell 5.1)
| Файл | Назначение |
|---|---|
| `run_local.ps1` | `up/down/status/logs/key/exec/uninstall`, параметры `-DataDir -Port -Binary -Force`; проверка/старт Docker Desktop, однократный UAC для `docker-users`, регистрация задач, ожидание `/healthz`, проверка автозапуска Docker Desktop |
| `scripts/windows/install.ps1` | одна команда установки: preflight (Windows 10 22H2+/11, Docker Desktop, WSL2), получение `iqd.exe` (готовая сборка → `go build` → GitHub Release), вызов `run_local.ps1 up` |
| `scripts/windows/launch.ps1` | обёртка Scheduled Task: env узла, ротация лога (>5 МБ), PID-файл, запуск `iqd.exe` со stderr в `logs\<role>.log` |
| `scripts/windows/ci.ps1` | локальный аналог `make ci`: gofmt, vet, `go test ./...` (включая windows-тесты), сборка, синтаксис PowerShell, канон при наличии Python |

### Сборка, CI, документация, канон
| Файл | Что изменено |
|---|---|
| `Makefile` | `VERSION ?= 0.3.0`, цель `build-windows` (`GOOS=windows GOARCH=amd64 CGO_ENABLED=0`) |
| `Dockerfile`, `compose.yaml`, `run_local.sh` | версия образа/дефолт `0.3.0` |
| `.github/workflows/ci.yml` | job `windows` (`windows-latest`: vet, test, build, синтаксис PS 5.1) + cross-build `make build-windows` в Linux-job |
| `README.md` | платформы, Windows quick start, архитектура Windows, диагностика, `build-windows`, безопасность |
| `AGENTS.md` | требования и шаги установки Windows, ключи/дашборд на Windows, `UNSUPPORTED_ON_PLATFORM`, диагностика, версия `0.3.0` |
| `DEPLOY_AGENT_PROMPT.md` | ветка WINDOWS для агента-установщика, проверка `platform` в `get_capabilities`, MCP-only цикл после установки |
| `canon/13_WINDOWS_PLATFORM.md`, `canon/00_INDEX.md` | 14 правил `IQD-WIN-001…014` (Proposed), строка в индексе |
| `work/001-analysis-and-plan/adr/ADR-109…111` | ADR (Proposed): runtime+Docker pipe; IPC/секреты/автозапуск; edge/health/host-network |

### Тесты
- `internal/platform/platform_test.go` — имя pipe (регистронезависимость, префикс, разные каталоги),
  DSN SQLite (unix байт-в-байт, windows `file:///`), SDDL (`D:P`, ACE, `OICI`).
- `internal/platform/platform_unix_test.go` (`!windows`) — `0400/0700/0600`, unix-socket roundtrip
  0600, дефолты Linux без изменений, `DiskUsage`.
- `internal/platform/platform_windows_test.go` (`windows`) — DACL секретов/каталогов/config,
  DACL named pipe (`GetSecurityInfo`), pipe roundtrip, дефолты Windows, `DiskUsage`.
- `internal/runtime/platform_test.go` — гейт `network.host` (`UNSUPPORTED_ON_PLATFORM`,
  `IQD-WIN-011`, `FAILED_SAFE`/`authorize`, bridge не гейтится).
- `internal/runtime/probe_test.go` — команды probe (`wget`/`nc`, ожидаемый код), образ.
- `internal/edge/runner_test.go` — `namedTunnelSpec` (Windows: без bind, `TUNNEL_TOKEN`, bridge;
  Linux: bind `:ro`, `--token-file`, host-network), дефолты раннера.
- `internal/executor/executor_test.go` — `waitDocker` (retry при `IQD_WAIT_DOCKER=1`; fail-fast
  на Linux; пропуск на Windows).
- `internal/docker/client_endpoint_test.go` — `NewEndpoint` через платформенный транспорт.
- `internal/tools/platform_test.go` — `get_capabilities.platform`, `integration_check` транспорт.

## 3. Как проверялось

В этом окружении (macOS, без Windows-хоста и без `pwsh`):

| Проверка | Результат |
|---|---|
| `make ci` (gofmt, `go vet`, `go test ./...`, `lint_canon`, `state_model`, `check_schemas`) | **OK**: все пакеты `ok`, `OK: 200 правил`, `OK: 118 сценариев`, схема манифеста/ledger OK |
| `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` | OK |
| `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...` | OK (включая typecheck тестов) |
| `go test -c` для windows по изменённым пакетам | OK (компилируются, в т.ч. `platform_windows_test.go`) |
| `make build-windows` | OK, `bin/iqd.exe` 0.3.0 |
| ASCII-only всех `.ps1` | OK (проверено побайтово) |
| Синтаксис PowerShell | статически не исполнялся (`pwsh`/Windows нет); проверяется в CI-job `windows` и `scripts/windows/ci.ps1` парсером Windows PowerShell 5.1 |

**Честно:** runtime-приёмка на реальной Windows-машине (AC1–AC7) в этом окружении не
выполнялась — Windows-хоста нет. Ниже — точный статус и процедура приёмки на чистой машине.

## 4. Соответствие критериям приёмки AC1–AC8

| AC | Требование | Статус | Чем подтверждено / как принять |
|---|---|---|---|
| AC1 | Установка одной командой на чистую Windows-машину | **Реализовано, runtime-приёмка не выполнена** | `scripts\windows\install.ps1`: preflight → `iqd.exe` → `run_local.ps1 up` → задачи → healthz. Приёмка: чистый Win10 22H2/11 + Docker Desktop (WSL2), выполнить одну команду |
| AC2 | `/healthz` → `status: ok`, дашборд открывается по ключу из `secrets\admin.token` | **Реализовано, runtime-приёмка не выполнена** | `run_local.ps1 up` ждёт `status=ok`; дашборд читает `secrets\admin.token` (protected DACL). Приёмка: `Invoke-RestMethod http://127.0.0.1:18880/healthz`; вход в дашборд |
| AC3 | Внешний агент проходит полный MCP-цикл `create_product → set_secret → validate_release → register_release → deploy_release → SUCCEEDED` | **Реализовано, runtime-приёмка не выполнена** | Платформенный код пути деплоя сохранён; Windows-ветки — probe (published-порт/probe-контейнер) и pipe. Приёмка: ключ `.\run_local.ps1 key`, далее MCP-вызовы; проверить `get_capabilities.platform.os=windows` |
| AC4 | Публичный HTTPS через edge; rollback и идемпотентность | **Реализовано, runtime-приёмка не выполнена** | edge: `bridge` + `host.docker.internal:18880`, `TUNNEL_TOKEN`; rollback/idempotency — общий код. Приёмка: `.\run_local.ps1 exec cli edge quick|cloudflare`, `deploy_release` ×2 с одним `idempotency_key`, затем `rollback_release` |
| AC5 | После перезагрузки сервис поднимается сам (автозапуск) | **Реализовано, runtime-приёмка не выполнена** | Scheduled Tasks «At log on» (Limited) + `launch.ps1`; `executor` ждёт Docker до 120 с; `up` предупреждает, если автозапуск Docker Desktop выключен. Приёмка: `Restart-Computer`, вход пользователем, `.\run_local.ps1 status` → `ok` |
| AC6 | Smoke bundled PostgreSQL на Windows | **Реализовано, runtime-приёмка не выполнена** | `stateful_with_bundled_db` — общий код, probe-контейнер/loopback, DSN. Приёмка: деплой stateful-продукта с bundled PostgreSQL по AC3 |
| AC7 | Никаких ручных шагов docker/admin | **Реализовано, runtime-приёмка не выполнена** | Одна команда; единственное повышение прав — однократный UAC для `docker-users` (только если Docker Desktop не добавил сам), затем перелогин; ручных правок настроек Docker Desktop нет |
| AC8 | Linux-путь не сломан, `make ci` зелёный | **Выполнено** | `make ci` в этом окружении: все тесты `ok`, 200 правил канона, 118 сценариев модели, схема OK; Linux-ветки `internal/platform` покрыты тестами; `run_local.sh`/`compose.yaml` изменены только версией |

### Процедура приёмки на чистой Windows-машине
1. Win10 22H2 (19045+) или Win11, обычный пользователь (не администратор), Docker Desktop
   с WSL2-бэкендом, включено «Start Docker Desktop when you sign in».
2. `git clone <repo> C:\iqdeploy; cd C:\iqdeploy` → одна команда
   `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1`.
3. Если запрошен UAC для `docker-users` — разрешить, перелогиниться, повторить команду.
4. `.\run_local.ps1 status` → обе задачи `Running`, `/healthz` → `"status":"ok"`.
5. Дашборд `http://127.0.0.1:18880/` с токеном `%LOCALAPPDATA%\IQDeployMCP\secrets\admin.token`.
6. `.\run_local.ps1 key` → ключ; с внешнего агента — `get_capabilities` (проверить
   `platform.os="windows"`, `host_network=false`), затем цикл AC3; `network.host`-манифест
   должен вернуть `UNSUPPORTED_ON_PLATFORM`.
7. `.\run_local.ps1 exec cli edge quick` → HTTPS-URL; проверить `401 JSON` без ключа и
   успешный вызов с ключом; деплой, повтор с тем же `idempotency_key` (`already-active`),
   `rollback_release`.
8. Stateful-продукт с bundled PostgreSQL → `SUCCEEDED` (AC6).
9. Перезагрузка, вход тем же пользователем → `.\run_local.ps1 status` → `ok` (AC5).
10. `.\run_local.ps1 uninstall` → задачи, контейнеры/сети/тома IQD, данные и локальный
    бинарник удалены.

## 5. Release notes — IQDeployMCP 0.3.0 (Windows-native)

**Что нового**
- Windows 10 22H2+/11 (Docker Desktop, WSL2) — поддерживаемая платформа хоста: нативные
  `iqd.exe serve`/`executor`, без администратора в рантайме и без TCP-доступа к Docker.
- Установка одной командой: `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1`.
- Управление: `run_local.ps1 up|down|status|logs|key|exec|uninstall` (те же глаголы, что у
  `run_local.sh`), данные в `%LOCALAPPDATA%\IQDeployMCP`.
- Автозапуск после входа в систему (Scheduled Tasks), ожидание готовности Docker при старте.
- Edge на Windows: quick/named tunnel через bridge-сеть и `TUNNEL_TOKEN`; health-probe через
  published-порт или probe-контейнер.
- `get_capabilities` сообщает `platform{os, arch, host_network, executor_transport}`.
- `network.host` на Windows не поддержан в 0.3.0: `UNSUPPORTED_ON_PLATFORM` (bridge-релизы
  работают как обычно).
- CI: отдельный job `windows` (`windows-latest`) + cross-build `GOOS=windows`; `make build-windows`.

**Кому обновляться**
- Windows-пользователям — перейти на 0.3.0 (первая версия с нативной поддержкой Windows).
- Linux-пользователям — обновление безопасно: путь Linux не изменён (compose, `run_local.sh`,
  unix-сокеты, `0400`, host-network, Caddy/edge); изменения аддитивны, версия образа — `0.3.0`.

**Как установить на Windows**
```powershell
git clone <URL> C:\iqdeploy; cd C:\iqdeploy
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1
.\run_local.ps1 status
.\run_local.ps1 key
```

**Известные ограничения 0.3.0**
- `network.host` на Windows — гейт `UNSUPPORTED_ON_PLATFORM` (пересмотр после проверки
  Docker Desktop host networking на референсной машине, ADR-111).
- Windows-контейнеры, Hyper-V-бэкенд, MSI/подпись кода — вне scope.
- Runtime-приёмка AC1–AC7 на Windows-машине не входит в это окружение — процедура в §4.
- Канон `IQD-WIN-*` и ADR-109…111 имеют статус Proposed до утверждения владельцем.

## 6. Вне scope (не делалось)
Windows-контейнеры; macOS-специфика; Hyper-V-бэкенд Docker; подпись кода/MSI; изменение
модели ключей/scopes/ledger/AEAD; переписывание канона безопасности; `network.host` на Windows.
