# 13. Windows-платформа (host)

**Статус:** Proposed (ADR-109…114; принятие — владельцем по процессу IQD-GOV-002).
Дата: 24.12.2026 · Версия продукта: 0.4.0.

Windows-хост поддерживается как first-class платформа для `serve` и `executor`; продукты
остаются Linux OCI-контейнерами (IQD-SCOPE-008). Windows-контейнеры по-прежнему вне области
(`01_PRODUCT_CHARTER_AND_SCOPE`). Linux-путь не меняется (IQD-WIN-010).

## Правила
| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-WIN-001 | Поддерживаемый Windows-хост: Windows 10 22H2 (build 19045+) или Windows 11 с Docker Desktop (WSL2-бэкенд); Windows 10 19041–19044 — уровень `unsupported` с предупреждением (IQD-WIN-016); Windows Server, сборки ниже 19041 и Windows-контейнеры не поддерживаются | Честные границы платформы | Preflight `install.ps1`; `get_capabilities.platform` |
| IQD-WIN-002 | На Windows `serve` и `executor` — нативные процессы `iqd.exe` от обычного пользователя; права администратора в рантайме не требуются | Наименьшие привилегии; нет root-обходов | Windows CI; acceptance AC7 |
| IQD-WIN-003 | Docker Engine API на Windows доступен только через штатный named pipe `\\.\pipe\docker_engine` (или явно заданный `IQD_DOCKER_SOCK`); TCP-эндпоинт без TLS и root-контейнеры для доступа к сокету запрещены | Штатный механизм Docker Desktop, без новых сетевых поверхностей | Тест `platform.DockerEndpoint`; ревью |
| IQD-WIN-004 | Канал `serve`↔`executor` на Windows — named pipe `\\.\pipe\iqd-executor-<hash>` с protected DACL: текущий пользователь, SYSTEM, Администраторы; на Linux остаётся unix-socket 0600 | Сокет-права Linux в WSL2 VM не переносятся; pipe ACL решает задачу штатно | Windows-тест DACL pipe; Linux-тест 0600 |
| IQD-WIN-005 | Секреты на Windows: эквивалент 0400 — protected DACL (без наследования) только владелец/текущий пользователь, SYSTEM, Администраторы; каталоги секретов — эквивалент 0700 | Секреты не читаются другими пользователями | Windows-тест DACL (`icacls`); Linux-тест 0400 |
| IQD-WIN-006 | Каталог данных на Windows по умолчанию `%LOCALAPPDATA%\IQDeployMCP`, переопределяется `--data`/`IQD_DATA_DIR`/`-DataDir`; ledger открывается по платформо-безопасному DSN | Windows-пути несовместимы с POSIX-путями и SQLite-URI | Тесты путей/DSN; windows `go test ./...` |
| IQD-WIN-007 | Автозапуск на Windows — Scheduled Task «At log on» от имени пользователя (RunLevel Limited), без сохранённого пароля и без прав администратора; `executor` при старте ждёт готовности Docker ограниченное время | Работа после перезагрузки без ручных команд | Acceptance AC5; тест ожидания Docker |
| IQD-WIN-008 | Установка на Windows — одна команда PowerShell; однократное повышение прав допускается только для добавления пользователя в `docker-users`, если Docker Desktop не сделал этого сам; ручные правки настроек Docker Desktop не требуются | Установка «из коробки» | Acceptance AC1, AC7 |
| IQD-WIN-009 | Удаление на Windows — одна команда (`run_local.ps1 uninstall`): задачи, контейнеры/сети/тома IQD, каталог данных, бинарник | Чистое удаление без следов | Acceptance; ревью скрипта |
| IQD-WIN-010 | Linux-путь (compose, `run_local.sh`, unix-сокеты, 0400, host-network, Caddy/edge) не изменяется; различия ОС изолированы в `internal/platform` | Один продукт, две платформы, без регрессии | Linux `make ci` + регрессия README-acceptance |
| IQD-WIN-011 | `network.host` на Windows в 0.3.0 не поддерживается: `validate_release`/`register_release` → `UNSUPPORTED_ON_PLATFORM`, `deploy_release` → `FAILED_SAFE`, `get_capabilities.platform.host_network=false` | В Docker Desktop `host` — сеть WSL2 VM; достижимость порта с Windows-хоста не гарантирована | Тесты гейта; тест `get_capabilities` |
| IQD-WIN-012 | Edge на Windows: `cloudflared` — bridge-контейнер, адрес serve `http://host.docker.internal:<port>`; токен named tunnel передаётся через env контейнера `TUNNEL_TOKEN` (не argv, не bind-mount с Windows-пути); Linux-драйвер edge не меняется | `host.docker.internal` не резолвится в host-network контейнере Docker Desktop; Windows-путь bind-mount ненадёжен | Тесты спецификации контейнера edge |
| IQD-WIN-013 | Health-probe продукта на Windows-native executor: published-порт `127.0.0.1:<port>`, при его отсутствии — разовый probe-контейнер в edge-сети продукта; IP контейнера из WSL2 VM не используется | IP контейнера WSL2 VM недостижим с Windows-хоста | Тесты выбора способа probe; acceptance AC3, AC6 |
| IQD-WIN-014 | Windows-сборка проверяется отдельным CI-job (windows-latest: `go vet`, `go test ./...`, `go build`, синтаксис PowerShell) и cross-build `GOOS=windows` в Linux-job; windows-тесты помечаются `//go:build windows` | Гарантия без проверки не заявляется (IQD-GOV-005) | `.github/workflows/ci.yml` |
| IQD-WIN-015 | Проверки готовности внешних CLI в PowerShell-скриптах не зависят от диагностического вывода в stderr: решение принимается только по коду возврата при локально пониженном `$ErrorActionPreference` | Docker 20.10 пишет WARNING в stderr, а Windows PowerShell 5.1 при EAP=Stop превращает перенаправленный stderr в исключение | PS-регрессия `scripts/windows/test-scripts.ps1` в CI-job `windows` |
| IQD-WIN-016 | Поддержка Windows двухуровневая: supported — Windows 10 22H2 (19045+) и Windows 11; unsupported-but-allowed — Windows 10 19041–19044 с явным предупреждением и отражением в `get_capabilities.platform` (`support`, `windows_build`); жёсткий отказ — только вне Windows 10/11 | Рантайм на 19041 подтверждён приёмкой; честный статус лучше тупика установки (ADR-112) | Тесты tier-функции; preflight `install.ps1`; acceptance |
| IQD-WIN-017 | Обновление на Windows документировано: бэкап каталога данных → `down` → замена/пересборка `iqd.exe` → `up`; версия и пути берутся из бинарника, а не из сохранённого `config.json`; данные, ключи, релизы и продукты сохраняются | Владелец обновляется с каждым релизом; устаревшая версия в конфиге вводит в заблуждение | Тест `config.Load`; README/AGENTS; acceptance N-1 → N |
| IQD-WIN-018 | Quick tunnel после получения URL проверяется на публичную доступность: DNS хоста и `GET /healthz` → 200 с ретраями (таймаут `IQD_EDGE_CHECK_SECONDS`, по умолчанию 45 с); итог `reachable`/`reason`/`checked_at` сохраняется в `edge_state` и виден в `edge status`; CLI `edge quick` при неуспехе возвращает ненулевой код, мастер установки — предупреждение | URL из лога cloudflared не гарантирует доступность снаружи (DNS/сеть/прокси хоста) | Тесты `internal/edge/verify_test.go`; acceptance |

## Модель платформы

| Аспект | Linux | Windows |
|---|---|---|
| Процессы `serve`/`executor` | контейнеры compose | нативные `iqd.exe`, обычный пользователь |
| Docker API | `/var/run/docker.sock` | `\\.\pipe\docker_engine` |
| IPC serve↔executor | unix-socket `<data>/run/executor.sock` 0600 | named pipe `\\.\pipe\iqd-executor-<hash>` + DACL |
| Секреты | файлы `0400`, каталоги `0700` | protected DACL: user + SYSTEM + Administrators |
| Данные | `./var/lib/iqd` (том `iqdeploymcp-data`) | `%LOCALAPPDATA%\IQDeployMCP` (`-DataDir`) |
| HTTP serve | `0.0.0.0:8080` → `127.0.0.1:18880` | `127.0.0.1:18880` |
| Edge serve-адрес | `http://iqd-serve:8080` (сеть `host`) | `http://host.docker.internal:18880` (сеть `bridge`) |
| Автозапуск | `restart: unless-stopped` | Scheduled Task «At log on» (Limited) |
| `network.host` | поддержан (IQD-NET-006) | гейт `UNSUPPORTED_ON_PLATFORM` (IQD-WIN-011) |

## Проверка
- Unit-тесты: `internal/platform` (unix + windows build tags), `internal/runtime`
  (гейт host-network, выбор probe), `internal/edge` (спецификация контейнера).
- CI: `windows-latest` job (включая PS-регрессию `scripts/windows/test-scripts.ps1`) + cross-build;
  Linux `make ci` без изменений.
- Приёмка на чистой Windows-машине: AC1–AC7 из `work/014-windows-native/REPORT.md`;
  исправления приёмки 0.3.0 — `work/015-windows-acceptance/REPORT.md`.

## Условия пересмотра
Включение `network.host` на Windows — после проверки Docker Desktop host networking на
референсной машине (ADR-111). Появление Windows-контейнеров — отдельный ADR и изменение
устава (канон 01).
