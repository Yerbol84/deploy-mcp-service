# ADR-109. Windows-native runtime и доступ к Docker API через named pipe

**Статус:** Proposed · **Дата:** 24.12.2026
**Связано:** IQD-WIN-001, IQD-WIN-002, IQD-WIN-003, IQD-WIN-010, IQD-ARCH-002, IQD-SCOPE-008

## Контекст
Документированный путь IQD рассчитан на Linux-хост. На Windows + Docker Desktop (WSL2)
контейнерная раскладка не работает из коробки: `/var/run/docker.sock` внутри WSL2 VM имеет
режим `0755 root:root`, поэтому непривилегированный `executor` (uid 10001) не может
подключиться; `executor.sock` создаётся с 0600 от владельца процесса; POSIX-скрипты и пути
`/var/lib/iqd` нативно не работают. Известные обходы (executor от root, capability-хаки)
противоречат R2.

## Варианты
| Вариант | Оценка |
|---|---|
| executor в контейнере + монтирование `docker.sock` | Нужен root/capability-обход в WSL2 VM — отклонено |
| Docker API по TCP `tcp://localhost:2375` | Нет TLS/аутентификации — отклонено (R2) |
| socket-proxy-контейнер | Прокси всё равно открывает сокет от root — тот же обход |
| Linux-бинари в отдельном WSL2-дистрибутиве | Требует ручного WSL-дистрибутива; права сокета в VM не решаются |
| **Нативные `iqd.exe` (serve+executor) + `\\.\pipe\docker_engine`** | Штатный механизм Docker Desktop; пользователь из `docker-users`; без root и TCP |

## Решение
1. На Windows `serve` и `executor` — нативные процессы `iqd.exe` от обычного пользователя.
2. `executor` подключается к Docker Engine API через штатный named pipe Docker Desktop
   `\\.\pipe\docker_engine` (переопределяется `IQD_DOCKER_SOCK`), dial — `github.com/Microsoft/go-winio`.
3. Продукты, Caddy, cloudflared и bundled PostgreSQL остаются Linux-контейнерами в WSL2 VM
   (IQD-SCOPE-008 не меняется; Windows-контейнеры вне области).
4. Платформенные различия изолируются в `internal/platform` (build tags `!windows` / `windows`);
   Linux-код сохраняет прежнее поведение (IQD-WIN-010).
5. `compose.yaml`, `run_local.sh`, `Dockerfile` для Linux-пути не меняются.

## Последствия
- В рантайме не требуется прав администратора и root-контейнеров; TCP-порт Docker не открывается.
- Появляется зависимость `github.com/Microsoft/go-winio` (только windows-сборка; на Linux не
  используется).
- Требуется членство в группе `docker-users` (Docker Desktop добавляет устанавливающего
  пользователя сам; иначе — однократное повышение прав на установке, IQD-WIN-008).
- IP контейнеров WSL2 VM недостижим с Windows-хоста — см. ADR-111 (probe, edge).

## Проверка
`platform.DockerEndpoint` (windows-тест: `\\.\pipe\docker_engine`), cross-build
`GOOS=windows go build ./...`, windows CI-job; acceptance AC1–AC7 на чистой Windows-машине.

## Условия пересмотра
Появление официального rootless/pipe-механизма Docker Desktop с иной моделью доступа;
поддержка Windows-контейнеров (отдельный ADR и изменение устава).
