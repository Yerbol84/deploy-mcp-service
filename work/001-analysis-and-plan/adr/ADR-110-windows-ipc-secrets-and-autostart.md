# ADR-110. IPC serve↔executor, секреты, пути и автозапуск на Windows

**Статус:** Proposed · **Дата:** 24.12.2026
**Связано:** IQD-WIN-004, IQD-WIN-005, IQD-WIN-006, IQD-WIN-007, IQD-WIN-008, IQD-WIN-009, IQD-SEC-009, IQD-ARCH-002

## Контекст
`serve` проксирует `/mcp` и `/api/*` исполнителю по unix-сокету `executor.sock` с правами
0600; секреты (pepper, master.key, admin.token, токен туннеля) пишутся файлами 0400;
данные лежат в POSIX-путях; запуск — docker compose с `restart: unless-stopped`. На Windows
unix-сокеты с POSIX-правами, `0400` и POSIX-пути не дают нужных гарантий.

## Решение
1. **IPC.** На Windows — named pipe `\\.\pipe\iqd-executor-<sha256(dataDir)[:12]>` с protected
   DACL: текущий пользователь, SYSTEM, Administrators (`D:P(A;;GA;;;<user>)(A;;GA;;;SY)(A;;GA;;;BA)`).
   `serve` и `executor` используют общий `internal/platform.ListenEndpoint/DialEndpoint`;
   на Linux остаётся unix-socket 0600.
2. **Секреты.** Эквивалент `0400` — protected DACL (наследование отключено) только владелец,
   SYSTEM, Administrators; каталоги секретов — тот же DACL с наследованием `OICI` (эквивалент
   `0700`); `config.json` — 0600-эквивалент. Реализация — `golang.org/x/sys/windows`
   (`SetNamedSecurityInfo` + SDDL). На Linux — прежние `0400`/`0700`/`0600`.
3. **Пути.** Каталог данных по умолчанию `%LOCALAPPDATA%\IQDeployMCP` (не требует админа),
   переопределяется `--data`/`IQD_DATA_DIR`/`-DataDir`. SQLite DSN на Windows —
   `file:///C:/...?_pragma=...`; на Linux строка DSN не меняется.
4. **Автозапуск.** Две Scheduled Task (`IQD Executor`, `IQD Serve`) с триггером «At log on»,
   RunLevel Limited, от имени текущего пользователя (без сохранённого пароля). Обёртка
   `scripts/windows/launch.ps1` пишет PID и перенаправляет stderr в `dataDir\logs\<role>.log`.
   `executor` при старте ждёт готовности Docker ограниченное время (`IQD_WAIT_DOCKER`,
   по умолчанию на Windows включено, 120 с); на Linux поведение fail-fast сохраняется.
5. **Установка/удаление.** Одна команда PowerShell (`scripts/windows/install.ps1` или
   `.\run_local.ps1 up`); единственное допустимое повышение прав — добавление пользователя
   в `docker-users`, если Docker Desktop не сделал этого сам (после — re-login). Удаление —
   `run_local.ps1 uninstall` (задачи, контейнеры/сети/тома IQD, данные, бинарник).

## Последствия
- Секреты и IPC защищены штатными средствами Windows, без ослабления Linux-модели.
- Задачи запускаются только при входе пользователя в систему (соответствует AC5).
- Docker Desktop должен стартовать при входе в систему — пользовательская настройка Desktop;
  скрипт её проверяет и предупреждает, но не требует ручных правок по умолчанию.

## Проверка
Windows-тесты `internal/platform`: DACL файла и pipe (через `icacls`/WinAPI), roundtrip
pipe, DSN; Linux-тесты: 0400/0700/0600, unix-socket, прежний DSN. Acceptance AC5 (перезагрузка),
AC1, AC7; windows CI-job.

## Условия пересмотра
Запуск IQD как службы Windows (LocalService/сервисная учётка) — отдельный ADR.
