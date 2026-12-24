# Work 015 — DESIGN: исправления R1–R6

Дата: 24.12.2026. Связано: ADR-112…114, `canon/13_WINDOWS_PLATFORM.md` (IQD-WIN-015…018).

**Принятые решения по открытым вопросам (§7 ANALYSIS):** R2 — вариант B (двухуровневая
поддержка, `unsupported` разрешён с предупреждением); R3 — CLI `edge quick` возвращает
ненулевой код при недоступном адресе, мастер `iqd install` — предупреждение и продолжение.

## 1. PowerShell-слой: `scripts/windows/lib.ps1`

Общий файл (ASCII-only), подключается через `. (Join-Path $PSScriptRoot "windows\lib.ps1")`
из `run_local.ps1` и из `scripts/windows/*.ps1` (для install.ps1 путь `Join-Path $PSScriptRoot "lib.ps1"`).

```powershell
function Invoke-NativeQuiet([string]$File, [string[]]$Arguments) {
    $old = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $null = & $File @Arguments *> $null
        return $LASTEXITCODE
    } catch {
        return 1
    } finally {
        $ErrorActionPreference = $old
    }
}
function Test-DockerReady {
    return ((Invoke-NativeQuiet "docker" @("info")) -eq 0)
}
```

Применение:
- `Test-DockerReady` → `Invoke-NativeQuiet docker info`;
- `Test-InDockerUsers` → `Invoke-NativeQuiet whoami /groups` + разбор вывода (или
  `whoami /groups` с EAP=Continue и захватом строк);
- `Cmd-Key`: scope-create через `Invoke-NativeQuiet`, ошибка «уже существует» не роняет
  скрипт; `key-create` — обычный вызов с проверкой `$LASTEXITCODE`;
- `Cmd-Uninstall`: все `docker ps/network/volume/rm` — через helper; при ненулевом коде
  печатается предупреждение, очистка продолжается;
- `install.ps1` preflight: tier-проверка (см. §2), `docker info` не вызывает напрямую.

## 2. Уровни поддержки Windows (R2)

`internal/platform/platform.go` (все ОС):

```go
type SupportTier string
const (
    SupportSupported   SupportTier = "supported"
    SupportUnsupported SupportTier = "unsupported"
    SupportRejected    SupportTier = "rejected"
)
// WindowsSupportTier классифицирует Windows-хост по build и caption.
func WindowsSupportTier(build int, caption string) SupportTier
```

Правила: `build >= 22000` → supported (Win11); `build >= 19045` и caption содержит
`Windows 10` → supported; `build >= 19041` и caption содержит `Windows 10` → unsupported;
иначе rejected.

`internal/platform/platform_windows.go`: чтение
`HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion` (`CurrentBuildNumber`,
`InstallationType`, `ProductName`) через `golang.org/x/sys/windows/registry`;
`HostSupportTier()` → `WindowsSupportTier(...)`, `WindowsBuild() int` (тип `SupportTier` и
функция-аксессор разведены по именам: тип `SupportTier`, функция `HostSupportTier()`).
`platform_unix.go`: `HostSupportTier() = SupportSupported`, `WindowsBuild() = 0`.

`get_capabilities.platform`: `{os, arch, host_network, executor_transport, support,
windows_build}` (аддитивно). `/healthz`: `platform_support` (аддитивно, `omitempty` на
не-Windows? — нет, всегда: `supported` на Linux).

PS-скрипты (lib.ps1): `Get-WindowsSupportTier` — те же пороги; `install.ps1` и
`run_local.ps1 up`:
- `rejected` → `Fail` с инструкцией (нужна Windows 10 22H2+/Windows 11);
- `unsupported` → `Write-Log "WARNING: unsupported Windows build N; runtime proceeds,
  reported as platform.support=unsupported (IQD-WIN-016)"` и продолжение.

## 3. Quick tunnel: проверка доступности (R3)

`internal/edge/verify.go`:

```go
type PublicCheck struct {
    Resolver *net.Resolver
    Client   *http.Client
    Timeout  time.Duration
    Interval time.Duration
}
type QuickResult struct {
    URL       string
    Reachable bool
    Reason    string
    CheckedAt time.Time
}
func VerifyPublicURL(ctx context.Context, url string, c PublicCheck) (bool, string)
```

Порядок: `LookupHost(host)` → ошибка `DNS: <err>`; `GET url + "/healthz"` (таймаут 5 с) →
не 200 `HTTP <code>`; ошибка соединения → текст ошибки. Ретраи до `Timeout` (по умолчанию
45 с, env `IQD_EDGE_CHECK_SECONDS`), интервал 1,5 с.

`Runner.QuickTunnel` возвращает `QuickResult` (URL + проверка). `SetupQuick` сохраняет
состояние `quick-tunnel`, `edge_state` дополняется `edge_reachable`/`edge_checked_at`;
`Runner` принимает инъекцию `CheckResolver`/`CheckClient`/`CheckTimeout`/`CheckInterval`.
CLI `edge quick`: при `!Reachable` — печать URL, причины, подсказки
`iqd cli edge cloudflare`, возврат ошибки (exit 1); мастер `install` — warning, продолжение.
`edge status` — поля `reachable`, `checked_at`.

## 4. Cookie админ-сессии (R4)

`internal/api/server.go`: `newAdminCookie(pepper []byte, secure bool)`; в `apiLogin`:
`secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")`.
Остальные атрибуты без изменений. Документация: AGENTS §2/§9, README, dashboard docs.

## 5. Конфиг и обновление (R6)

`internal/config/config.go` `Load`: после `json.Unmarshal` —
`c.Version = DefaultVersion`, `c.DataDir = dataDir`,
`c.SocketDir = filepath.Join(dataDir, "run")`; из файла — только `Edge`.
`install.ps1`: параметр `-Rebuild`; при наличии Go и исходников `cmd\iqd` сборка
выполняется, если `-Rebuild` или `bin\iqd.exe` отсутствует/старше `internal\config\config.go`.
README/AGENTS: раздел «Обновление (Windows)» (бэкап → down → pull/build → up).

## 6. Документация

- `README.md`: Windows-диагностика (stderr-warning Docker — не ошибка), уровни поддержки,
  обновление, stateful experimental, quick tunnel warning.
- `AGENTS.md`: Bearer admin-токен для API, обновление на Windows, quick tunnel,
  `UNSUPPORTED_ON_PLATFORM`/`support`.
- `DEPLOY_AGENT_PROMPT.md`: ветка WINDOWS — обновление, предупреждения.

## 7. Тест-план

| Что | Где | Тип |
|---|---|---|
| `WindowsSupportTier` (19041/19044/19045/22000/Server/не-Win) | `internal/platform/platform_test.go` | Go, все ОС |
| `get_capabilities.platform.support/windows_build`, `/healthz.platform_support` | `internal/tools/platform_test.go`, `internal/api` | Go |
| `VerifyPublicURL` (ok/NXDOMAIN/502/таймаут/ретраи) | `internal/edge/verify_test.go` | Go |
| `SetupQuick`/CLI предупреждение | `internal/edge`, `internal/cli` | Go |
| cookie Secure по схеме (HTTP/`X-Forwarded-Proto`/TLS), Bearer | `internal/api/admin_test.go` | Go |
| `config.Load` игнорирует version/data_dir из файла | `internal/config/config_test.go` | Go |
| PS-регрессия: stderr-шум Docker, tier, JSON-аргументы | `scripts/windows/test-scripts.ps1` + CI `windows` | PowerShell |
| Регрессия Linux | `make ci` | Go + canon |
