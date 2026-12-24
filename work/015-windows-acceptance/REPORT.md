# Work 015 — REPORT: исправления по итогам приёмки Windows 0.3.0

**Дата:** 24.12.2026 · **Версия:** 0.4.0 · **Статус:** реализовано, Go-часть проверена локально;
PowerShell-часть проверяется в CI-job `windows` (PowerShell 5.1) и на хосте владельца.

## 1. Что сделано (R1–R6)

| # | Замечание | Решение | Файлы |
|---|---|---|---|
| R1 | `Test-DockerReady` падал на Docker 20.10 из-за `WARNING` в stderr (PS 5.1, EAP=Stop) | Общий `scripts/windows/lib.ps1`: `Invoke-NativeQuiet` (понижает EAP только на время вызова, решение — по `$LASTEXITCODE`), `Invoke-NativeCapture`, `Test-DockerReady`; все проверки внешних CLI (`docker info`, `whoami /groups`, `wsl --status`, `scope-create`, `docker ps/rm/network/volume`) переведены на helpers | `scripts/windows/lib.ps1` (новый), `run_local.ps1`, `scripts/windows/install.ps1`, `scripts/windows/ci.ps1` |
| R1-регрессия | Нет теста на stderr-шум | `scripts/windows/test-scripts.ps1`: stderr-шум + exit 0 → 0; passthrough кода; отсутствующий бинарник → non-zero; EAP восстанавливается; запрет `2>&1` в поставляемых скриптах; захват stdout; JSON-аргументы; синтаксис всех скриптов. Шаг в CI-job `windows` и в `ci.ps1` | `scripts/windows/test-scripts.ps1` (новый), `.github/workflows/ci.yml` |
| R2 | Тупик preflight на Windows 10 19041–19044 | Двухуровневая поддержка (вариант B): `platform.WindowsSupportTier(build, caption)` (чистая функция), `platform.HostSupportTier()`, `platform.WindowsBuild()` (реестр `CurrentBuildVersion`/`ProductName`/`InstallationType`, без `GetVersionEx`); `get_capabilities.platform.support/windows_build`; `/healthz.platform_support`; PS `Get-WindowsSupportTier`/`Get-WindowsBuildInfo`, `install.ps1` и `run_local.ps1 up`: `unsupported` → предупреждение и продолжение, `rejected` → отказ | `internal/platform/*`, `internal/tools/handlers.go`, `internal/api/server.go`, `scripts/windows/lib.ps1`, `install.ps1`, `run_local.ps1` |
| R3 | Quick tunnel «успешен» без проверки доступности | `edge.VerifyPublicURL(ctx, url, PublicCheck)` (DNS + `GET /healthz` → 200, ретраи, таймаут 45 с / `IQD_EDGE_CHECK_SECONDS`); `QuickResult{URL, Reachable, Reason, CheckedAt}`; `Runner.QuickTunnel` → `QuickResult`; `SetupQuick` → `QuickResult` и сохраняет `edge_reachable`/`edge_checked_at`; `edge status` показывает `reachable`/`checked_at`; CLI `edge quick` при неуспехе печатает причину/подсказку и возвращает ошибку (exit 1); мастер `iqd install` — предупреждение и продолжение | `internal/edge/verify.go` (новый), `runner.go`, `wizard.go`, `internal/cli/cli.go`, `cmd/iqd/install.go` |
| R4 | Cookie `Secure` ломала вход на loopback `http://127.0.0.1` | `newAdminCookie(pepper, secure)`, `requestIsHTTPS(r)` (`r.TLS != nil` или `X-Forwarded-Proto: https`); `HttpOnly`, `SameSite=Strict`, TTL 12 ч сохранены; Bearer `IQD_ADMIN_TOKEN` для `/api/*` задокументирован | `internal/api/server.go`, `admin.go`, `README.md`, `AGENTS.md` |
| R5 | AC6 stateful + bundled PostgreSQL на Windows не принят | Пометка **experimental** в README/AGENTS/DEPLOY_AGENT_PROMPT; чек-лист приёмки ниже (§4) | `README.md`, `AGENTS.md`, `DEPLOY_AGENT_PROMPT.md` |
| R6 | Нет процедуры обновления; `config.json` «замораживает» версию и пути | `config.Load` читает из файла только `Edge` (version/data_dir/socket_dir/address — из бинарника и аргументов); `install.ps1 -Rebuild` + автопересборка устаревшего `bin\iqd.exe` (старше `internal\config\config.go`); раздел «Обновление (Windows)» в README/AGENTS; версия 0.4.0 | `internal/config/config.go`, `scripts/windows/install.ps1`, `README.md`, `AGENTS.md`, `DEPLOY_AGENT_PROMPT.md`, `Makefile`, `Dockerfile`, `compose.yaml`, `run_local.sh` |

Принятые решения по открытым вопросам `ANALYSIS.md` §7: **R2 — вариант B**; **R3 — ненулевой
код CLI** (мастер установки продолжает работу с предупреждением).

## 2. Канон, ADR, версия

- `canon/13_WINDOWS_PLATFORM.md` (Proposed): `IQD-WIN-001` уточнён (уровни), добавлены
  `IQD-WIN-015` (stderr/EAP), `IQD-WIN-016` (уровни поддержки), `IQD-WIN-017` (обновление),
  `IQD-WIN-018` (проверка публичной доступности quick tunnel). Всего в каноне 216 правил.
- ADR-112, ADR-113, ADR-114 — Proposed (без изменений статуса, принятие владельцем).
- Версия продукта поднята до **0.4.0** (`internal/config.DefaultVersion`, `Makefile`,
  `Dockerfile`, `compose.yaml`, `run_local.sh`, fallback `install.ps1`).

## 3. Проверка

| Проверка | Результат |
|---|---|
| `make ci` (gofmt, vet, `go test ./...`, canon 216, state model 118, schemas) | зелёный |
| `GOOS=windows go vet ./...`, кросс-компиляция тестов platform/api/edge/tools/config | OK |
| `TestWindowsSupportTier` (19041/19044/19045/22000/22621/22631/17763/20348/Server/0) | PASS |
| `TestCapabilitiesPlatform` (`support`, `windows_build`), `TestHealthzPlatformSupport` | PASS |
| `TestVerifyPublicURL*` (200, 502+ретраи, retry→200, DNS, connection refused, bad URL, cancel), `TestSaveQuickStateAndStatus` | PASS |
| `TestAdminLoginCookieSecureByScheme` (HTTP без Secure, `X-Forwarded-Proto: https` → Secure, TLS → Secure), `TestAdminBearerToken` | PASS |
| `TestLoadIgnoresVersionAndPathsFromFile`, `TestLoadDefaultsAndBadJSON` | PASS |
| PowerShell-регрессия `scripts/windows/test-scripts.ps1` | выполняется в CI-job `windows` (PowerShell 5.1); локально на macOS не запускалась |
| Runtime-приёмка R1–R6 на хосте владельца (Windows 10 19041, Docker 20.10) | **не выполнялась автором** — нет Windows-хоста; процедура ниже |

### Процедура приёмки на хосте владельца

1. `scripts\windows\install.ps1` на Windows 10 19041: ожидается
   `WARNING: unsupported Windows build 19041 ...` и успешная установка (R1, R2);
   `Invoke-RestMethod http://127.0.0.1:18880/healthz` → `platform_support: unsupported`.
2. Вход в дашборд по `http://127.0.0.1:18880` → сессия сохраняется, `/api/session` 200 (R4).
3. `.\run_local.ps1 exec cli edge quick`: при недоступном адресе — причина и ненулевой код,
   `edge status` → `reachable: false` (R3); при доступном — `OK` и `reachable: true`.
4. Обновление 0.3.0 → 0.4.0: бэкап → `down` → `git pull` → `install.ps1 -Rebuild` → `up`:
   `/healthz.version == 0.4.0`, продукты/ключи/релизы на месте (R6).

## 4. R5: stateful + bundled PostgreSQL на Windows — чек-лист (experimental)

Статус **experimental** снимается после прохождения на хосте владельца:

- [ ] `create_product` (profile `stateful_web_api`) + манифест с `database: bundled` (postgres)
      проходит `validate_release`/`register_release`.
- [ ] `deploy_release` → `SUCCEEDED`: init-контейнер `chown`, том `iqd_<product>_<env>_db`,
      `pg_isready`, миграции, healthcheck.
- [ ] Редеплой нового релиза с миграцией: данные сохраняются, `ROLLBACK_INCOMPATIBLE` при
      несовместимой схеме.
- [ ] `rollback_release` на предыдущий релиз: данные не теряются.
- [ ] Перезапуск задач/перезагрузка: продукт поднимается с тем же томом.

## 5. Ограничения и риски

- PowerShell-скрипты не исполнялись на Windows в этом окружении: синтаксис и логика покрыты
  `test-scripts.ps1` в CI, но поведение `cmd`-шума и `Get-CimInstance` подтверждается только
  на windows-latest/хосте владельца.
- `config.Load` больше не читает `address` из `config.json`: поле нигде не использовалось
  (адрес serve задаётся флагом `-addr`/`IQD_ADDR`), но если у кого-то был ручной
  `config.json` с `address`, он перестанет действовать — это осознанное решение по IQD-WIN-017.
- `IQD-WIN-001…018`, ADR-112…114 остаются в статусе Proposed до принятия владельцем.
