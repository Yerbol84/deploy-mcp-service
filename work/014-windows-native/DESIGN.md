# Work 014 — DESIGN: Windows-native IQD

Дата: 2026-12-24. Связано: ADR-109, ADR-110, ADR-111, `canon/13_WINDOWS_PLATFORM.md`.

## 1. Целевая архитектура

```
MCP-агент ──HTTPS──► cloudflared (контейнер, bridge, http://host.docker.internal:18880)
                           │
                     iqd.exe serve (native, 127.0.0.1:18880)
                           │ \\.\pipe\iqd-executor-<hash(dataDir)>   DACL: user+SYSTEM+Admins
                     iqd.exe executor (native, обычный пользователь)
                           │ \\.\pipe\docker_engine                   штатный pipe Docker Desktop
                     Docker Desktop (WSL2 VM)
                           ├─ iqd-<product>-<env>-a|b   (продукты, bridge-сети iqd_<p>_edge/_int)
                           ├─ iqd-edge (Caddy, 127.0.0.1:18080)
                           ├─ iqd-cloudflared (bridge, host.docker.internal)
                           └─ iqd-<product>-<env>-db (bundled PostgreSQL)
```

Продукты — Linux-контейнеры (OCI, `linux/amd64`/`linux/arm64`), как и на Linux-хосте:
`IQD-SCOPE-008` не меняется. Windows-контейнеры остаются вне области (канон 01).

### Почему так, а не иначе

| Вариант | Вердикт |
|---|---|
| executor в контейнере на Windows + `docker.sock` | В WSL2 VM сокет `0755 root:root` → нужен root/capability-обход; R2 запрещает |
| Docker API по TCP (`tcp://localhost:2375`) | Без TLS/аутентификации — запрещено R2 |
| socket-proxy-контейнер | Сам прокси должен работать от root, чтобы открыть сокет → тот же обход |
| WSL2-дистрибутив с Linux-бинарями | Требует ручного WSL-дистрибутива, сокет-права в VM не решаются |
| **Нативные `iqd.exe` + named pipe Docker Desktop** | **Штатный механизм Docker Desktop; наименьшие привилегии; без root и TCP** |

## 2. Платформенный слой `internal/platform`

Единственное место, где код знает о различиях ОС. Файлы:

- `platform.go` — общие чистые функции (DSN SQLite, имя pipe исполнителя, SDDL, проверка host-network).
- `platform_unix.go` (`//go:build !windows`) — прежнее поведение Linux/macOS без изменений:
  `/var/run/docker.sock`, `dataDir/run/executor.sock` 0600, `0400`/`0700`/`0600`,
  `syscall.Statfs`, `/.dockerenv`, host-network разрешён, edge `host` + `iqd-serve:8080`.
- `platform_windows.go` (`//go:build windows`) — named pipes (`github.com/Microsoft/go-winio`),
  NTFS DACL (`golang.org/x/sys/windows`), `GetDiskFreeSpaceEx`, `%LOCALAPPDATA%\IQDeployMCP`,
  `127.0.0.1:18880`, edge `bridge` + `http://host.docker.internal:18880`, host-network запрещён.

Контракт пакета:

| Функция | Linux/macOS | Windows |
|---|---|---|
| `DockerEndpoint()` | `IQD_DOCKER_SOCK` или `/var/run/docker.sock` | `IQD_DOCKER_SOCK` или `\\.\pipe\docker_engine` |
| `ExecutorEndpoint(dataDir)` | `<dataDir>/run/executor.sock` | `\\.\pipe\iqd-executor-<sha256(dataDir)[:12]>` |
| `ListenEndpoint` / `DialEndpoint` | unix-socket, `0600` | named pipe, DACL protected |
| `EndpointAlive` | stat сокета | пробный dial pipe |
| `WriteSecretFile` / `WritePrivateFile` / `EnsurePrivateDir` | `0400` / `0600` / `0700` | protected DACL: user + SYSTEM + Administrators |
| `DiskUsage` | `syscall.Statfs` | `GetDiskFreeSpaceEx` |
| `IsContainer` | `stat("/.dockerenv")` | `false` |
| `ContainerIPReachable` | `true` | `false` (IP контейнера в WSL2 VM с хоста недостижим) |
| `SupportsHostNetwork` | `true` | `false` (гейт `IQD-WIN-011`) |
| `DefaultDataDir` | `./var/lib/iqd` | `%LOCALAPPDATA%\IQDeployMCP` |
| `DefaultServeAddr` | `127.0.0.1:8080` | `127.0.0.1:18880` |
| `EdgeNetworkDefault` / `EdgeServeAddrDefault` | `host` / `http://iqd-serve:8080` | `bridge` / `http://host.docker.internal:18880` |
| `SQLiteDSN(path)` | `file:<path>?_pragma=…` (байт-в-байт как раньше) | `file:///C:/…?_pragma=…` |

Windows-детали:
- DACL файла/каталога: `D:P(A;…;GA;;;<userSID>)(A;…;GA;;;SY)(A;…;GA;;;BA)`; для каталога
  флаги `OICI` (наследование потомками), для файла — без флагов. `D:P` отключает наследование
  от родительского каталога. Эквивалент `0400` по смыслу «только владелец/SYSTEM/Администраторы».
- Pipe исполнителя: `winio.ListenPipe` с SDDL `D:P(A;;GA;;;<userSID>)(A;;GA;;;SY)(A;;GA;;;BA)`.
- SQLite на NTFS: DSN `file:///C:/...`; WAL + `synchronous=FULL`; два процесса (`serve` читает,
  `executor` пишет) — проверяется windows-тестом ledger.

## 3. Изменения в существующем коде (минимальные, Linux-ветки сохраняются)

| Файл | Что меняется |
|---|---|
| `internal/docker/client.go` | новый `NewEndpoint(endpoint)` с `platform.DialEndpoint`; `NewUnix` остаётся |
| `internal/executor/executor.go` | `Endpoint(dataDir)`, `platform.ListenEndpoint`; ожидание Docker при автозапуске (`platform.WaitForDockerOnStart()` или `IQD_WAIT_DOCKER=1`) |
| `internal/api/server.go` | `unixClient` → `endpointClient` (тот же пул/таймауты), dial через `platform` |
| `internal/config/config.go` | `WriteSecretFile` → `platform.WriteSecretFile`; `WritePrivateFile` для `config.json` |
| `internal/ledger/ledger.go` | `dsn := platform.SQLiteDSN(path)` |
| `internal/runtime/engine.go` | `New()`: `platform.IsContainer()`; `WaitHealthy`: Windows-ветка probe по `127.0.0.1:<published>`, иначе probe-контейнер в edge-сети; Linux-ветка без изменений |
| `internal/runtime/platform.go` | `CheckPlatform(m)` — гейт `network.host` на Windows (`UNSUPPORTED_ON_PLATFORM`) |
| `internal/runtime/deploy.go` | вызов `CheckPlatform` в `Deploy`/`Execute` |
| `internal/tools/handlers.go` | `platform.DiskUsage`; `integration_check`: `platform.ExecutorTransport()`; `get_capabilities`: `platform{os, arch, host_network, executor_transport}` |
| `internal/tools/runtime_tools.go` | гейт `CheckPlatform` в `validate_release`/`register_release` |
| `internal/edge/runner.go` | дефолты сети/serve из `platform`; `NamedTunnel` на Windows — токен через env `TUNNEL_TOKEN` (без bind-mount) |
| `cmd/iqd/main.go`, `install.go`, `internal/cli/cli.go` | дефолты путей/адресов/docker-endpoint из `platform`; `EnsurePrivateDir`; edge-дефолты |
| `internal/tools/docs.go` | в документы агента добавлен раздел про платформы |

## 4. Установка, автозапуск, удаление (Windows)

Скрипты (ASCII-only текст для совместимости с Windows PowerShell 5.1):

- `run_local.ps1` — глаголы как у `run_local.sh`: `up`, `down`, `status`, `logs`, `key`,
  `exec`, плюс `uninstall`. Параметры: `-DataDir`, `-Port`, `-Binary`.
- `scripts/windows/install.ps1` — bootstrap для чистой машины (одна команда):
  preflight (Windows 10 22H2+/11, Docker Desktop + WSL2, доступ к `\\.\pipe\docker_engine`),
  получение `iqd.exe` (локальная сборка → GitHub Release → `go build`), вызов
  `run_local.ps1 up`.
- `scripts/windows/launch.ps1` — обёртка для Scheduled Task: запускает роль, пишет PID-файл,
  перенаправляет stderr (JSON-логи) в `dataDir\logs\<role>.log`.
- `scripts/windows/ci.ps1` — локальный эквивалент `make ci` для Windows.

Поток `up`:
1. Проверка Docker Desktop (`docker info`).
2. `iqd.exe install --data <DataDir>` при отсутствии `ledger.sqlite` (идемпотентно; ответ «3»
   мастеру публикации по умолчанию, edge включается позже `iqd.exe cli edge quick|cloudflare`).
3. Регистрация задач `IQD Executor` и `IQD Serve` (AtLogOn, RunLevel Limited, текущий
   пользователь), запуск сейчас.
4. Ожидание `http://127.0.0.1:18880/healthz` → `status: ok`.

Повышение прав: только если текущий пользователь не может открыть `\\.\pipe\docker_engine`
(не в группе `docker-users`) — скрипт предлагает однократно добавить в группу (UAC) и
просит перелогиниться. В рантайме админ не нужен.

Автозапуск: Docker Desktop должен стартовать при входе в систему — это пользовательская
настройка Docker Desktop («Start Docker Desktop when you sign in»); скрипт проверяет её
наличие/значение и предупреждает, если она выключена (ручных правок по умолчанию не требуется).

Удаление: `run_local.ps1 uninstall [-Force]` — остановить и удалить задачи, удалить
контейнеры/сети/тома IQD (`label=iqd.managed=true`, `iqd_*`), удалить каталог данных и
установленный бинарник.

## 5. Edge, health-probe, host-network

- **Edge.** `cloudflared` на Windows — bridge-контейнер; serve доступен как
  `http://host.docker.internal:18880`. `host.docker.internal` в host-network контейнере
  Docker Desktop не резолвится, поэтому дефолтная сеть edge на Windows — `bridge`.
  Named tunnel: токен передаётся в контейнер через env `TUNNEL_TOKEN` (cloudflared
  поддерживает), bind-mount с Windows-пути не используется; на Linux остаётся bind-mount.
- **Health-probe.** На Windows-native executor IP контейнера из WSL2 VM недостижим:
  - есть published-порт → HTTP/TCP-probe на `127.0.0.1:<port>`;
  - нет published-порта (`expose: false`) → разовый probe-контейнер в edge-сети продукта
    (`IQD_PROBE_IMAGE`, по умолчанию `caddy:2.8-alpine`: busybox `wget`/`nc`), цель —
    имя контейнера-кандидата; образ тянется при отсутствии.
- **Host-network (Work 013).** На Windows `network.host` гейтится:
  `validate_release`/`register_release` → `UNSUPPORTED_ON_PLATFORM` (DocRef `IQD-WIN-011`),
  `deploy_release` → `FAILED_SAFE`/`UNSUPPORTED_ON_PLATFORM`, `get_capabilities` →
  `platform.host_network=false`. Причина: в Docker Desktop `host` — это сеть WSL2 VM
  (нужна настройка Desktop «host networking», а достижимость порта VM с Windows-хоста не
  гарантирована). AC3/AC6 host-network не требуют; включение — после проверки на
  референсной машине (условия пересмотра ADR-111).

## 6. Вне scope

Windows-контейнеры, Hyper-V-бэкенд Docker, macOS-специфика, подпись кода/MSI,
изменение модели ключей/scopes/ledger/AEAD, `network.host` на Windows в 0.3.0.
