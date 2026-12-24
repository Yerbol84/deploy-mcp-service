# IQDeployMCP local runner for Windows: native iqd.exe (serve + executor) + Docker Desktop (WSL2).
# Same verbs as run_local.sh: up | down | status | logs | key [scope] [role] [products] [caps] |
# exec <role> [args...] | uninstall [-Force].
# Parameters: -DataDir <path> -Port <port> -Binary <path>.
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.
[CmdletBinding(PositionalBinding = $false)]
param(
    [Parameter(Position = 0)][string]$Verb = "up",
    [Parameter(Position = 1, ValueFromRemainingArguments = $true)][string[]]$Rest,
    [string]$DataDir = "",
    [int]$Port = 18880,
    [string]$Binary = "",
    [switch]$Force
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
. (Join-Path $RepoRoot "scripts\windows\lib.ps1")
$TaskExecutor = "IQD Executor"
$TaskServe = "IQD Serve"
$CurrentUser = "$env:USERDOMAIN\$env:USERNAME"
$HealthUrl = "http://127.0.0.1:$Port/healthz"

function Write-Log([string]$Message) { Write-Host "[iqd] $Message" -ForegroundColor Cyan }
function Fail([string]$Message) { Write-Host "[iqd] $Message" -ForegroundColor Red; exit 1 }

function Resolve-DataDir {
    if ($DataDir) { return [System.IO.Path]::GetFullPath($DataDir) }
    if ($env:IQD_DATA_DIR) { return [System.IO.Path]::GetFullPath($env:IQD_DATA_DIR) }
    $base = $env:LOCALAPPDATA
    if (-not $base) { $base = [Environment]::GetFolderPath("LocalApplicationData") }
    return (Join-Path $base "IQDeployMCP")
}

function Find-Binary {
    if ($Binary) {
        if (Test-Path -LiteralPath $Binary) { return (Resolve-Path -LiteralPath $Binary).Path }
        return ""
    }
    if ($env:IQD_BIN -and (Test-Path -LiteralPath $env:IQD_BIN)) {
        return (Resolve-Path -LiteralPath $env:IQD_BIN).Path
    }
    $local = Join-Path $RepoRoot "bin\iqd.exe"
    if (Test-Path -LiteralPath $local) { return $local }
    $cmd = Get-Command "iqd.exe" -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    return ""
}

function Resolve-Binary {
    $b = Find-Binary
    if (-not $b) {
        Fail "iqd.exe not found. Build it with 'make build-windows' or run scripts\windows\install.ps1, or pass -Binary <path>."
    }
    return $b
}

function Test-DockerPipe {
    return (Test-Path -LiteralPath '\\.\pipe\docker_engine')
}

# Test-DockerReady lives in lib.ps1 (IQD-WIN-015): exit code only, stderr ignored.

function Test-InDockerUsers {
    $res = Invoke-NativeCapture "whoami" @("/groups")
    if ($res.ExitCode -ne 0) { return $false }
    return [bool]($res.Output | Select-String -SimpleMatch "docker-users")
}

# Returns the support tier of the current host (ADR-112, IQD-WIN-016):
# supported | unsupported (allowed with a warning) | rejected (stop).
function Assert-WindowsSupportTier {
    $info = Get-WindowsBuildInfo
    $tier = Get-WindowsSupportTier $info.Build $info.Caption
    if ($tier -eq "rejected") {
        Fail ("Unsupported Windows build {0} ({1}). Required: Windows 10 22H2 (19045+) or Windows 11 (IQD-WIN-001, ADR-112)." -f $info.Build, $info.Caption)
    }
    if ($tier -eq "unsupported") {
        Write-Log ("WARNING: unsupported Windows build {0} ({1}); runtime proceeds and reports platform.support=unsupported (IQD-WIN-016)." -f $info.Build, $info.Caption)
    }
    return $tier
}

function Add-ToDockerUsers {
    $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
    Write-Log "Elevation is needed once to add '$identity' to the local 'docker-users' group."
    $inner = "try { Add-LocalGroupMember -Group 'docker-users' -Member '$identity' -ErrorAction Stop } catch { if (`$_.Exception.Message -notmatch 'already') { throw } }"
    $p = $null
    try {
        $p = Start-Process -FilePath "powershell.exe" -Verb RunAs -Wait -PassThru -ArgumentList @("-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", $inner)
    } catch {
        Fail "Elevation was cancelled or failed. Add your account to 'docker-users' manually and sign in again."
    }
    if (-not $p -or $p.ExitCode -ne 0) {
        $code = if ($p) { $p.ExitCode } else { -1 }
        Fail "Could not add the account to 'docker-users' (exit $code). Add it manually and sign in again."
    }
}

function Ensure-Docker {
    if (-not (Get-Command "docker" -ErrorAction SilentlyContinue)) {
        Fail "Docker Desktop is not installed (docker.exe not found in PATH). Install Docker Desktop with the WSL2 backend first."
    }
    if (Test-DockerReady) { return }
    if (-not (Test-DockerPipe)) {
        $candidates = @(
            (Join-Path $env:ProgramFiles "Docker\Docker\Docker Desktop.exe"),
            (Join-Path $env:LOCALAPPDATA "Docker\Docker Desktop.exe")
        )
        $exe = $candidates | Where-Object { $_ -and (Test-Path -LiteralPath $_) } | Select-Object -First 1
        if (-not $exe) {
            Fail "Docker Desktop is not running and Docker Desktop.exe was not found. Start Docker Desktop and retry."
        }
        Write-Log "Docker Desktop is not running; starting it (up to 180 s)..."
        Start-Process -FilePath $exe | Out-Null
        $deadline = (Get-Date).AddSeconds(180)
        while ((Get-Date) -lt $deadline) {
            Start-Sleep -Seconds 3
            if (Test-DockerPipe) { break }
        }
    }
    if (Test-DockerReady) { return }
    if (-not (Test-InDockerUsers)) {
        Add-ToDockerUsers
        Fail "Account added to 'docker-users'. Sign out and sign in again, then re-run this script."
    }
    Fail "Docker Desktop pipe exists but 'docker info' failed. Make sure Docker Desktop is running with the WSL2 backend."
}

function Stop-IqdTask([string]$Name, [string]$Role, [string]$Dir) {
    $task = Get-ScheduledTask -TaskName $Name -ErrorAction SilentlyContinue
    if ($task) {
        try { Stop-ScheduledTask -TaskName $Name -ErrorAction SilentlyContinue } catch { }
    }
    $pidFile = Join-Path $Dir ("run\" + $Role + ".pid")
    if (Test-Path -LiteralPath $pidFile) {
        $procId = 0
        $raw = Get-Content -LiteralPath $pidFile -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($raw -and [int]::TryParse($raw.Trim(), [ref]$procId)) {
            $p = Get-Process -Id $procId -ErrorAction SilentlyContinue
            if ($p -and $p.ProcessName -eq "iqd") {
                Stop-Process -Id $procId -Force -ErrorAction SilentlyContinue
            }
        }
        Remove-Item -LiteralPath $pidFile -Force -ErrorAction SilentlyContinue
    }
}

function Register-IqdTask([string]$Name, [string]$Role, [string]$Bin, [string]$Dir, [string]$Addr, [string]$Launcher) {
    $arg = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$Launcher`" -Role $Role -DataDir `"$Dir`" -Binary `"$Bin`""
    if ($Addr) { $arg += " -Addr `"$Addr`"" }
    $action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument $arg -WorkingDirectory $Dir
    $trigger = New-ScheduledTaskTrigger -AtLogOn -User $CurrentUser
    $principal = New-ScheduledTaskPrincipal -UserId $CurrentUser -LogonType Interactive -RunLevel Limited
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
    Register-ScheduledTask -TaskName $Name -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Description "IQDeployMCP $Role (native, user session)" -Force | Out-Null
}

function Wait-Healthy([int]$Seconds = 60) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    $last = ""
    while ((Get-Date) -lt $deadline) {
        try {
            $resp = Invoke-WebRequest -UseBasicParsing -Uri $HealthUrl -TimeoutSec 2
            if ($resp.StatusCode -eq 200) {
                $obj = $resp.Content | ConvertFrom-Json
                if ($obj.status -eq "ok") { return $obj }
                $last = $resp.Content
            }
        } catch {
            $last = $_.Exception.Message
        }
        Start-Sleep -Milliseconds 700
    }
    Fail "serve did not become healthy at $HealthUrl (last: $last)"
}

# ConvertTo-NativeArg/ConvertTo-NativeArgs live in lib.ps1 (shared with tests).

function Test-DockerAutostart {
    $paths = @(
        (Join-Path $env:APPDATA "Docker\settings-store.json"),
        (Join-Path $env:APPDATA "Docker\settings.json")
    )
    foreach ($p in $paths) {
        if (Test-Path -LiteralPath $p) {
            try {
                $obj = Get-Content -LiteralPath $p -Raw | ConvertFrom-Json
                $prop = $obj.PSObject.Properties | Where-Object { $_.Name -ieq "AutoStart" } | Select-Object -First 1
                if ($prop -and $prop.Value -eq $false) {
                    Write-Log "WARNING: Docker Desktop autostart is disabled. Enable 'Start Docker Desktop when you sign in' so IQD starts after reboot (IQD-WIN-007)."
                }
                return
            } catch { }
        }
    }
    Write-Log "note: could not verify Docker Desktop autostart; make sure 'Start Docker Desktop when you sign in' is enabled (IQD-WIN-007)."
}

function Cmd-Up {
    $dir = Resolve-DataDir
    $bin = Resolve-Binary
    $null = Assert-WindowsSupportTier
    Ensure-Docker
    foreach ($sub in @("", "logs", "run", "secrets", "bin")) {
        $p = if ($sub) { Join-Path $dir $sub } else { $dir }
        if (-not (Test-Path -LiteralPath $p)) { New-Item -ItemType Directory -Path $p -Force | Out-Null }
    }
    $ledger = Join-Path $dir "ledger.sqlite"
    if (-not (Test-Path -LiteralPath $ledger)) {
        Write-Log "first-time node init in $dir (iqd.exe install; publication: [3] local only)"
        "3" | & $bin install --data $dir
        if ($LASTEXITCODE -ne 0) { Fail "iqd install failed (exit $LASTEXITCODE)" }
        if (-not (Test-Path -LiteralPath $ledger)) { Fail "iqd install did not create $ledger" }
    }
    # Launcher lives next to the data so scheduled tasks do not depend on the repo location.
    $srcLauncher = Join-Path $RepoRoot "scripts\windows\launch.ps1"
    if (-not (Test-Path -LiteralPath $srcLauncher)) { Fail "missing $srcLauncher" }
    $launcher = Join-Path $dir "bin\launch.ps1"
    Copy-Item -LiteralPath $srcLauncher -Destination $launcher -Force

    Stop-IqdTask $TaskServe "serve" $dir
    Stop-IqdTask $TaskExecutor "executor" $dir

    Register-IqdTask $TaskExecutor "executor" $bin $dir "" $launcher
    Register-IqdTask $TaskServe "serve" $bin $dir ("127.0.0.1:" + $Port) $launcher
    Write-Log "starting scheduled tasks '$TaskExecutor' and '$TaskServe'"
    Start-ScheduledTask -TaskName $TaskExecutor
    Start-ScheduledTask -TaskName $TaskServe
    $health = Wait-Healthy 60
    Write-Log ("ready: http://127.0.0.1:{0}/  (healthz ok, version {1}, edge {2})" -f $Port, $health.version, $health.edge_mode)
    Write-Log "dashboard token: $dir\secrets\admin.token"
    Write-Log "new MCP key: .\run_local.ps1 key"
    Test-DockerAutostart
}

function Cmd-Down {
    $dir = Resolve-DataDir
    Stop-IqdTask $TaskServe "serve" $dir
    Stop-IqdTask $TaskExecutor "executor" $dir
    foreach ($n in @($TaskServe, $TaskExecutor)) {
        if (Get-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue) {
            Unregister-ScheduledTask -TaskName $n -Confirm:$false -ErrorAction SilentlyContinue
        }
    }
    Write-Log "stopped (scheduled tasks removed; data kept in $dir)"
}

function Cmd-Status {
    $dir = Resolve-DataDir
    foreach ($n in @($TaskExecutor, $TaskServe)) {
        $t = Get-ScheduledTask -TaskName $n -ErrorAction SilentlyContinue
        if ($t) {
            $info = Get-ScheduledTaskInfo -TaskName $n -ErrorAction SilentlyContinue
            Write-Host ("{0}`t{1}`tlast_result={2}" -f $n, $t.State, $info.LastTaskResult)
        } else {
            Write-Host ("{0}`tnot registered" -f $n)
        }
    }
    try {
        $resp = Invoke-WebRequest -UseBasicParsing -Uri $HealthUrl -TimeoutSec 3
        Write-Host $resp.Content.Trim()
    } catch {
        Write-Host ("healthz unavailable: " + $_.Exception.Message)
        exit 1
    }
}

function Cmd-Logs {
    $dir = Resolve-DataDir
    $files = @((Join-Path $dir "logs\executor.log"), (Join-Path $dir "logs\serve.log"))
    $existing = @($files | Where-Object { Test-Path -LiteralPath $_ })
    if ($existing.Count -eq 0) {
        Fail "no logs in $(Join-Path $dir 'logs') yet; run '.\run_local.ps1 up' first"
    }
    Write-Log ("tailing " + ($existing -join ", ") + " (Ctrl+C to stop)")
    Get-Content -LiteralPath $existing -Tail 100 -Wait
}

function Cmd-Key {
    $dir = Resolve-DataDir
    $bin = Resolve-Binary
    $scope = "op"
    $role = "operator"
    $products = '["*"]'
    $caps = '["logs:read","deploy:execute"]'
    if ($Rest -and $Rest.Count -ge 1 -and $Rest[0]) { $scope = $Rest[0] }
    if ($Rest -and $Rest.Count -ge 2 -and $Rest[1]) { $role = $Rest[1] }
    if ($Rest -and $Rest.Count -ge 3 -and $Rest[2]) { $products = $Rest[2] }
    if ($Rest -and $Rest.Count -ge 4 -and $Rest[3]) { $caps = $Rest[3] }
    $env:IQD_DATA_DIR = $dir
    $env:IQD_PEPPER_FILE = Join-Path $dir "secrets\pepper"
    $scopeArgs = ConvertTo-NativeArgs @("cli", "--data", $dir, "scope-create", "--name", $scope, "--role", $role, "--products", $products, "--caps", $caps)
    # scope-create may fail with "already exists" on a repeated call: that is not an error here.
    $null = Invoke-NativeQuiet $bin $scopeArgs
    Write-Log "key (shown once):"
    $keyArgs = ConvertTo-NativeArgs @("cli", "--data", $dir, "key-create", "--scope", $scope)
    & $bin @keyArgs
    if ($LASTEXITCODE -ne 0) { Fail "key-create failed (exit $LASTEXITCODE)" }
}

function Cmd-Exec {
    if (-not $Rest -or $Rest.Count -eq 0) {
        Fail "usage: .\run_local.ps1 exec <role> [args...]  (for example: exec cli edge status)"
    }
    $dir = Resolve-DataDir
    $bin = Resolve-Binary
    $env:IQD_DATA_DIR = $dir
    $env:IQD_PEPPER_FILE = Join-Path $dir "secrets\pepper"
    $execArgs = ConvertTo-NativeArgs $Rest
    & $bin @execArgs
    exit $LASTEXITCODE
}

function Cmd-Uninstall {
    $dir = Resolve-DataDir
    $bin = Find-Binary
    if (-not $Force) {
        $answer = Read-Host "Remove IQD scheduled tasks, managed containers/networks/volumes, data dir '$dir' and local binary? [y/N]"
        if ($answer -notmatch '^(y|yes)$') {
            Write-Log "cancelled"
            return
        }
    }
    Cmd-Down
    if (Get-Command "docker" -ErrorAction SilentlyContinue) {
        # All docker calls go through lib.ps1 helpers (IQD-WIN-015): exit codes are checked,
        # stderr diagnostics never abort cleanup.
        $ps = Invoke-NativeCapture "docker" @("ps", "-aq", "--filter", "label=iqd.managed=true")
        if ($ps.ExitCode -ne 0) {
            Write-Log "docker cleanup warning: docker ps failed (exit $($ps.ExitCode))"
        } elseif ($ps.Output.Count -gt 0) {
            $rc = Invoke-NativeQuiet "docker" (@("rm", "-f") + $ps.Output)
            if ($rc -ne 0) { Write-Log "docker cleanup warning: docker rm failed (exit $rc)" }
        }
        $nets = Invoke-NativeCapture "docker" @("network", "ls", "-q", "--filter", "label=iqd.managed=true")
        if ($nets.ExitCode -ne 0) {
            Write-Log "docker cleanup warning: docker network ls failed (exit $($nets.ExitCode))"
        } elseif ($nets.Output.Count -gt 0) {
            $rc = Invoke-NativeQuiet "docker" (@("network", "rm") + $nets.Output)
            if ($rc -ne 0) { Write-Log "docker cleanup warning: docker network rm failed (exit $rc)" }
        }
        $vols = Invoke-NativeCapture "docker" @("volume", "ls", "-q")
        if ($vols.ExitCode -ne 0) {
            Write-Log "docker cleanup warning: docker volume ls failed (exit $($vols.ExitCode))"
        } else {
            $iqdVols = @($vols.Output | Where-Object { $_ -match '^iqd_' })
            if ($iqdVols.Count -gt 0) {
                $rc = Invoke-NativeQuiet "docker" (@("volume", "rm") + $iqdVols)
                if ($rc -ne 0) { Write-Log "docker cleanup warning: docker volume rm failed (exit $rc)" }
            }
        }
    }
    # Safety: remove only a real IQD data dir (never a drive root or an arbitrary folder).
    if (Test-Path -LiteralPath $dir) {
        $looksIqd = (Test-Path -LiteralPath (Join-Path $dir "ledger.sqlite")) -or
                    (Test-Path -LiteralPath (Join-Path $dir "config.json")) -or
                    (Test-Path -LiteralPath (Join-Path $dir "secrets"))
        $full = [System.IO.Path]::GetFullPath($dir).TrimEnd('\')
        $root = [System.IO.Path]::GetPathRoot($full).TrimEnd('\')
        if ($looksIqd -and $full -ne $root -and $full.Length -gt ($root.Length + 3)) {
            Remove-Item -LiteralPath $full -Recurse -Force
            Write-Log "removed data dir $full"
        } else {
            Write-Log "WARNING: '$dir' does not look like an IQD data dir; left untouched"
        }
    }
    if ($bin) {
        $fullBin = [System.IO.Path]::GetFullPath($bin)
        $repoBin = [System.IO.Path]::GetFullPath((Join-Path $RepoRoot "bin"))
        if ($fullBin.StartsWith($repoBin + "\", [System.StringComparison]::OrdinalIgnoreCase)) {
            Remove-Item -LiteralPath $fullBin -Force -ErrorAction SilentlyContinue
            Write-Log "removed $fullBin"
        } else {
            Write-Log "kept binary $fullBin (not a local build artifact)"
        }
    }
    Write-Log "uninstall complete"
}

switch ($Verb.ToLowerInvariant()) {
    "up" { Cmd-Up }
    "down" { Cmd-Down }
    "status" { Cmd-Status }
    "logs" { Cmd-Logs }
    "key" { Cmd-Key }
    "exec" { Cmd-Exec }
    "uninstall" { Cmd-Uninstall }
    default {
        Write-Host "usage: .\run_local.ps1 {up|down|status|logs|key [scope] [role] [products] [caps]|exec <role> [args...]|uninstall [-Force]} [-DataDir <path>] [-Port <port>] [-Binary <path>]" -ForegroundColor Red
        exit 2
    }
}
