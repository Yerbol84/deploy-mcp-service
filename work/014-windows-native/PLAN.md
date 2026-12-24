# Work 014 — PLAN

1. **Анализ** (сделано): точки платформенной зависимости — docker unix-dial
   (`internal/docker/client.go`), IPC serve↔executor (`executor.go`, `api/server.go`, `main.go`),
   права `0400/0700/0600` (`config.go`, `install.go`, `cli.go`), `syscall.Statfs`
   (`tools/handlers.go` — единственная ошибка cross-build `GOOS=windows`), DSN SQLite
   (`ledger.go`), `/.dockerenv` и probe по IP контейнера (`runtime/engine.go`), edge
   (`edge/runner.go`), host-network (`deploy.go`/`engine.go`).
2. **Документы ворка** (сделано): `README.md`, `DESIGN.md`, `PLAN.md`, `REPORT.md`;
   ADR-109…111 (Proposed); канон `canon/13_WINDOWS_PLATFORM.md` (`IQD-WIN-001…014`) +
   `canon/00_INDEX.md`.
3. **`internal/platform`** (сделано): общий контракт, unix- и windows-реализации (npipe через
   `go-winio`, NTFS DACL, `GetDiskFreeSpaceEx`, пути/адреса по умолчанию, DSN).
4. **Интеграция** (сделано): docker client, executor/serve IPC, install/cli/main, config,
   ledger, tools (diskUsage, capabilities, integration_check, platform-гейт), runtime
   (`WaitHealthy`, `CheckPlatform`, probe-контейнер), edge (`NamedTunnel`, дефолты).
5. **Тесты** (сделано): unix-тесты platform (режимы, сокет, DSN), общие тесты DSN/pipe-имени/SDDL,
   windows-тесты (ACL файлов и pipe, disk usage, pipe roundtrip), тесты гейта host-network,
   выбора health-probe, edge-спеки; существующие тесты не менялись.
6. **PowerShell** (сделано): `run_local.ps1` (up/down/status/logs/key/exec/uninstall),
   `scripts/windows/install.ps1`, `scripts/windows/launch.ps1`, `scripts/windows/ci.ps1`.
7. **Сборка/CI** (сделано): `Makefile` (VERSION 0.3.0, `build-windows`),
   `Dockerfile`/`compose.yaml`/`run_local.sh` — версия 0.3.0; job `windows` в
   `.github/workflows/ci.yml` + cross-build.
8. **Документация** (сделано): `README.md` (платформы, Windows quick start, диагностика),
   `AGENTS.md` (Windows-раздел), `DEPLOY_AGENT_PROMPT.md` (Windows-путь).
9. **Проверка** (сделано в пределах окружения): `make ci` зелёный (200 правил канона,
   118 сценариев, все Go-тесты), `GOOS=windows go vet/build`, компиляция windows-тестов;
   приёмка AC1–AC7 на чистой Windows-машине — процедура и чек-лист в `REPORT.md` §4
   (в этом окружении Windows-хоста нет; статус честный).
10. **REPORT.md и release notes** (сделано): `work/014-windows-native/REPORT.md` §5.
