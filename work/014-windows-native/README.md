# Work 014 — Windows как полноценная платформа IQDeployMCP

**Статус:** реализовано (ADR-109…111 — Proposed, канон `IQD-WIN-*` — Proposed; принятие владельцем).
**Дата:** 2026-12-24 · **Версия:** 0.3.0.

## Проблема

Документированный путь IQD рассчитан на Linux-хост: POSIX-скрипт `run_local.sh`,
`/var/run/docker.sock` с правами root, uid/gid `10001`, unix-сокет `executor.sock` 0600,
файлы секретов 0400. На Windows + Docker Desktop (WSL2) контейнерная раскладка формально
собирается, но не работает из коробки: `/var/run/docker.sock` внутри WSL2-VM имеет режим
`0755 root:root` и недоступен непривилегированному executor, а обходы (executor от root,
capability-хаки) — не продукт.

## Решение (кратко)

Windows-путь — **нативные процессы `iqd.exe`** (`serve` + `executor`) от обычного
пользователя; продукты, Caddy, cloudflared и PostgreSQL остаются Linux-контейнерами в
Docker Desktop (WSL2 VM):

- Docker Engine API — штатный named pipe `\\.\pipe\docker_engine` (доступ через группу
  `docker-users`, без админа в рантайме, без TCP);
- IPC `serve`↔`executor` — named pipe `\\.\pipe\iqd-executor-<hash>` с DACL
  «текущий пользователь + SYSTEM + Администраторы»;
- секреты — NTFS ACL (эквивалент 0400), каталог данных `%LOCALAPPDATA%\IQDeployMCP`;
- установка/управление — PowerShell (`run_local.ps1`, `scripts/windows/install.ps1`),
  автозапуск — Scheduled Task «At log on» (RunLevel Limited), удаление — `uninstall`;
- Linux-путь (compose, `run_local.sh`, unix-сокеты, 0400, host-network, Caddy/edge)
  не меняется; различия изолированы в `internal/platform` (build tags).

## Документы

- `DESIGN.md` — архитектура, решения по платформам, границы.
- `PLAN.md` — этапы работ и статус.
- `REPORT.md` — что сделано, как проверялось, соответствие AC1–AC8, что вне scope.
- Канон: `canon/13_WINDOWS_PLATFORM.md` (`IQD-WIN-001…014`, статус Proposed).
- ADR: `work/001-analysis-and-plan/adr/ADR-109…111`.
