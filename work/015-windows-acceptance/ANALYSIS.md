# Work 015 — ANALYSIS: замечания приёмки 0.3.0 (R1–R6)

Дата: 24.12.2026. Основание: отчёт приёмки native-Windows 0.3.0 (хост владельца:
Windows 10 Pro build 19041.388, PowerShell 5.1, Docker Desktop 4.11.1 / Engine 20.10.17 /
Compose v2.7.0, пользователь в `docker-users`, без elevation).

## 0. Сводка

| # | Суть | Где | Тип | Приоритет |
|---|---|---|---|---|
| R1 | `docker info` со stderr-шумом ложно «не готов» | `run_local.ps1:61-68`, `Cmd-Key`, `Cmd-Uninstall`, `Test-InDockerUsers` | баг PS 5.1 + EAP=Stop | высокий (блокер) |
| R2 | Жёсткий гейт build < 19045 при рабочем рантайме | `install.ps1:25-28`, `IQD-WIN-001` | решение через ADR-112 | средний |
| R3 | Quick tunnel печатает URL без проверки доступности | `edge/runner.go:85-123`, `wizard.go:163`, `cli.go:286-294` | недоработка | средний |
| R4 | Cookie всегда `Secure`, loopback-клиенты теряют сессию | `api/server.go:356-360`, `admin.go:81-92` | поведение/доки | низкий |
| R5 | AC6 stateful + bundled PostgreSQL не принят | общий runtime + Windows probe | статус/приёмка | средний |
| R6 | Нет процедуры обновления; баг версии в `config.json` | `config.go:44-64`, `install.ps1:71-77` | недоработка + баг | высокий |

Дополнительно при анализе найдены скрытые дефекты того же класса (R1b, R6b, R6c) —
см. ниже.

---

## R1. `Test-DockerReady` и stderr в Windows PowerShell 5.1

**Факт.** Engine 20.10.17 пишет в stderr `WARNING: No blkio throttle.read_bps_device support`
при `docker info`. В `run_local.ps1` глобально `$ErrorActionPreference = "Stop"`. В PS 5.1
перенаправленный stderr нативной команды (`2>&1`, `2>$null`) превращается в `ErrorRecord`;
при `Stop` исключение бросается до проверки `$LASTEXITCODE`, функция возвращает `$false`,
`up` падает с «pipe exists but 'docker info' failed» на живом Docker.

**Тот же класс ошибки (latent):**
- R1b `Cmd-Key`: `$null = & $bin @scopeArgs 2>$null` — при повторном `key` scope уже
  существует, `cli` пишет ошибку в stderr → скрипт упадёт вместо перехода к `key-create`;
- `Cmd-Uninstall`: `docker ps/network/volume ... 2>$null` внутри `try/catch` — warning
  прервёт очистку (поймается, но контейнеры/тома останутся);
- `Test-InDockerUsers`: `whoami /groups 2>$null` — то же самое (обычно молчит).

**Решение.** Один helper (в `scripts/windows/lib.ps1`): локально
`$ErrorActionPreference = "Continue"`, перенаправить все потоки (`*> $null`), вернуть
`$LASTEXITCODE`. Готовность Docker — только по коду возврата. Применить во всех вызовах
внешних CLI в `run_local.ps1`, `install.ps1`, `launch.ps1`, `ci.ps1`.
**Тесты.** `scripts/windows/test-scripts.ps1` (запуск в CI-job `windows`): shim
`docker.cmd`, пишущий warning в stderr и возвращающий 0 → `Test-DockerReady == true`;
возвращающий 1 → `false`; тест `Invoke-NativeQuiet` с ненулевым кодом и stderr.
**Канон.** `IQD-WIN-015` (Proposed).

## R2. Гейт версии Windows против фактически работающего рантайма

**Факты.** `install.ps1` жёстко отказывает при build < 19045; `run_local.ps1` ОС не
проверяет вовсе — поведение несогласовано. На 19041.388 рантайм прошёл AC1–AC5+AC7.
`IQD-WIN-001` заявляет только 22H2+/11 — молча расширять поддержку нельзя.

**Варианты:**
- A. Жёсткий гейт + явная инструкция обновления до 22H2 (и проверка ОС в `run_local.ps1`).
  Минимум изменений, но тупик на рабочей машине.
- B (рекомендуется). Два уровня: `supported` — Win10 22H2 (19045+)/Win11; `unsupported`,
  но разрешено с предупреждением — Win10 19041–19044. Жёсткий отказ — только вне
  Windows 10/11 (Server, build < 19041). Статус виден в
  `get_capabilities.platform` (`support`, `windows_build`) и `/healthz`
  (`platform_support`), в логах старта — warning.

**Реализация (B):** чистая функция `platform.WindowsSupportTier(build, caption)` +
чтение build из реестра (`HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`,
`CurrentBuildNumber`, `InstallationType`) в `platform_windows.go`; PS-скрипты используют
те же пороги через `lib.ps1`.
**Канон/ADR.** `ADR-112` (Proposed), правка `IQD-WIN-001` + новое `IQD-WIN-016`.

## R3. Quick tunnel: успех без проверки публичной доступности

**Причина.** `Runner.QuickTunnel` возвращает URL по regex из лога (лимит 45 с),
`SetupQuick` сохраняет состояние, `cli.go:286-294` печатает адрес и выходит с 0.
На приёмке имя не резолвилось (NXDOMAIN локально, DoH и у внешнего фетчера), а CLI
заявлял успех. В `internal/edge/wizard.go:207` уже есть неиспользуемый `WaitHTTPS`.

**Решение.** `VerifyPublicURL(ctx, url, opts)`: DNS-резолв (`net.Resolver.LookupHost`) +
`GET <url>/healthz` (ожидание 200) с ретраями (1–2 с, общий лимит 30–60 с,
`IQD_EDGE_CHECK_SECONDS`); резолвер и HTTP-клиент инъектируются. `SetupQuick` возвращает
`URL`, `Reachable`, `Reason`; состояние сохраняется (контейнер работает). CLI при
`Reachable=false`: печатает URL + причину + подсказку «используйте
`iqd cli edge cloudflare`» и завершается ненулевым кодом. Мастер `iqd install` (вариант
`[2]`) — предупреждение и продолжение установки. `edge status` показывает
`reachable`/`checked_at`.
**Тесты.** `httptest` + подменённый резолвер: 200 → ok; NXDOMAIN → ошибка с «DNS»;
502/таймаут → ошибка; ретраи. Тест CLI-вывода.
**Канон/ADR.** `ADR-113` (Proposed); `IQD-WIN-018` в `canon/13_WINDOWS_PLATFORM.md` (Proposed).

## R4. Cookie админ-сессии и loopback-клиенты

**Факты.** `newAdminCookie` всегда `Secure: true`; `apiLogin` ставит cookie;
`isAdmin` уже принимает `Authorization: Bearer <IQD_ADMIN_TOKEN>` (`admin.go:81-92`),
`wrapAdmin` отдаёт `WWW-Authenticate: Bearer realm="iqd-admin"` — но это не
задокументировано. Программный клиент на `http://127.0.0.1:18880` получает 200 на
`/api/login` и 401 на `/api/session` (cookie отбрасывается).

**Решение (оба шага):**
1. Документация: API-клиенты используют `Authorization: Bearer <admin.token>`
   (AGENTS, README, документация дашборда); cookie-сессия — для браузера.
2. Код: `Secure` по схеме запроса — `r.TLS != nil || X-Forwarded-Proto: https`
   (cloudflared выставляет заголовок; прямой loopback HTTP → без `Secure`). `HttpOnly`,
   `SameSite=Strict`, `Path=/`, TTL 12 ч сохраняются. Serve слушает только loopback,
   снаружи — туннель; ослабления нет.
**Тесты.** httptest HTTP → cookie без `Secure`, cookie-jar проходит `/api/session`;
`X-Forwarded-Proto: https` и TLS → `Secure`; Bearer admin-токен на `/api/session`.
**Канон/ADR.** `ADR-114` (Proposed), `IQD-DASH-010`.

## R5. AC6: stateful + bundled PostgreSQL на Windows

**Анализ кода.** Весь workload — Linux-контейнеры в WSL2 VM: uid/gid, тома, `chown`
init-контейнером (`User: 0:0`), migrator (`User: AppUser`), миграции, `ROLLBACK_INCOMPATIBLE`
ведут себя как на Linux. Платформенно-зависимые места:
- готовность БД — `docker exec pg_isready` внутри контейнера (не сеть) — от платформы не
  зависит;
- health приложения — Windows-путь `WaitHealthy`: published-порт → probe-контейнер по
  имени контейнера в edge-сети (подтверждён на stateless; `WaitHealthy` вызывается с
  именем кандидата `candName`);
- ledger DSN, пути, ACL, IPC — покрыты тестами platform.

Риски, требующие прогона на Windows: том `iqd_<p>_<env>_db` и его владелец, мигратор,
откат на несовместимой схеме, bundled-PostgreSQL в int-сети при probe-контейнере в
edge-сети (продукт подключён к обеим сетям).

**Решение.** Runtime-приёмку без Windows-хоста выполнить нельзя (в CI `windows-latest`
нет Linux-контейнеров Docker Desktop). До прогона владельцем:
- пометка **«stateful + bundled PostgreSQL на Windows — experimental»** в README/AGENTS;
- acceptance-чек-лист (деплой stateful, миграция 1→2, откат, несовместимая схема →
  `ROLLBACK_INCOMPATIBLE`) в `REPORT.md` work 015/016;
- после успешного прогона — снять пометку и закрыть AC6.

## R6. Обновление на Windows и версия в `config.json`

**Дефекты:**
- процедуры обновления нет в README/AGENTS;
- R6b: `install` пишет в `config.json` поле `"version"` (и `data_dir`, `address`), а
  `config.Load` накладывает файл поверх дефолтов → после замены бинарника `serve`
  показывает **старую** версию в `/healthz` и `get_capabilities`; повторный `install`
  тоже сохраняет старую версию;
- R6c: `install.ps1` при наличии `bin\iqd.exe` переиспользует его («using existing
  build») и не пересобирает после `git pull`.

**Решение:**
- `config.Load`: после `Unmarshal` принудительно `Version = DefaultVersion`,
  `DataDir` и `SocketDir` — из аргумента; из файла читается только `Edge`.
  Тест: файл с `"version":"0.2.0"` → `DefaultVersion`, `Edge` сохраняется.
- `install.ps1`: `-Rebuild` (или авто-пересборка, если есть Go и исходники новее
  бинарника); `run_local.ps1 up` уже перерегистрирует задачи с актуальным путём.
- README + AGENTS: абзац «Обновление (Windows)»: бэкап каталога данных
  (`ledger.sqlite`, `config.json`, `secrets/`) → `.\run_local.ps1 down` → `git pull` +
  пересборка/замена `bin\iqd.exe` → `.\run_local.ps1 up` → `status`/`version`.
  Сохраняются: продукты и их контейнеры (`down` их не трогает), ключи/scopes/секреты/
  история/edge-конфиг. При изменении схемы ledger `migrate` осознанно отказывает
  `schema changed` — откатиться на прежний бинарник; в 0.3.0→0.4.0 схема не меняется.
**Канон/ADR.** `IQD-WIN-017` (Proposed).

## 7. Открытые вопросы владельцу

1. **R2:** принимаем вариант B (два уровня: 19041–19044 с warning и
   `support:"unsupported"`), или оставляем жёсткий гейт с инструкцией обновиться?
2. **R3:** при недоступном quick-tunnel CLI возвращает ненулевой код (рекомендуется)
   или 0 с предупреждением?

## 8. Вне scope work 015

Дашборд-мониторинг, выключение/включение продуктов с заглушкой, деплой из UI,
документация на дашборде, дизайн-система — `work/016-dashboard/` (ADR-115…117,
`canon/14_DASHBOARD.md`); git-сборка — work 017.
