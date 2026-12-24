# IQDeployMCP one-command installer for Windows (native iqd.exe + Docker Desktop/WSL2).
# Usage (from a repository checkout):
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1
# Optional: -DataDir <path> -Port <port> -Binary <path> -Version <x.y.z> -Rebuild
# -Rebuild forces a fresh "go build" even if bin\iqd.exe already exists (upgrade flow, IQD-WIN-017).
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.
[CmdletBinding()]
param(
    [string]$DataDir = "",
    [int]$Port = 18880,
    [string]$Binary = "",
    [string]$Version = "",
    [switch]$Rebuild
)

$ErrorActionPreference = "Stop"
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Split-Path -Parent (Split-Path -Parent $Here)
. (Join-Path $Here "lib.ps1")

function Write-Log([string]$Message) { Write-Host "[iqd] $Message" -ForegroundColor Cyan }
function Fail([string]$Message) { Write-Host "[iqd] $Message" -ForegroundColor Red; exit 1 }

function Test-Preflight {
    $info = Get-WindowsBuildInfo
    $build = [int]$info.Build
    $caption = [string]$info.Caption
    $tier = Get-WindowsSupportTier $build $caption
    if ($tier -eq "rejected") {
        Fail ("Unsupported Windows build {0} ({1}). Supported: Windows 10 22H2 (19045+) or Windows 11 (IQD-WIN-001, ADR-112)." -f $build, $caption)
    }
    if ($tier -eq "unsupported") {
        Write-Log ("WARNING: unsupported Windows build {0} ({1}); runtime proceeds and reports platform.support=unsupported (IQD-WIN-016)." -f $build, $caption)
    }
    Write-Log ("Windows: {0} (build {1}, support {2})" -f $caption, $build, $tier)
    if ($PSVersionTable.PSVersion.Major -lt 5) { Fail "Windows PowerShell 5.1 or newer is required." }
    if (-not (Get-Command "docker" -ErrorAction SilentlyContinue)) {
        Fail "Docker Desktop is not installed (docker.exe not found in PATH). Install Docker Desktop with the WSL2 backend first."
    }
    if (-not (Get-Command "wsl.exe" -ErrorAction SilentlyContinue)) {
        Write-Log "WARNING: wsl.exe not found; Docker Desktop must use the WSL2 backend (IQD-WIN-001)."
    } else {
        $rc = Invoke-NativeQuiet "wsl.exe" @("--status")
        if ($rc -ne 0) {
            Write-Log "WARNING: 'wsl --status' returned $rc; make sure Docker Desktop uses the WSL2 backend."
        }
    }
}

function Get-ProductVersion {
    if ($Version) { return $Version }
    $cfg = Join-Path $RepoRoot "internal\config\config.go"
    if (Test-Path -LiteralPath $cfg) {
        $m = Select-String -LiteralPath $cfg -Pattern 'DefaultVersion\s*=\s*"([^"]+)"' | Select-Object -First 1
        if ($m) { return $m.Matches[0].Groups[1].Value }
    }
    return "0.5.0"
}

function Get-IqdBinary {
    $ver = Get-ProductVersion
    if ($Binary) {
        if (-not (Test-Path -LiteralPath $Binary)) { Fail "iqd.exe not found: $Binary" }
        return (Resolve-Path -LiteralPath $Binary).Path
    }
    $binDir = Join-Path $RepoRoot "bin"
    $out = Join-Path $binDir "iqd.exe"
    $hasGo = (Get-Command "go" -ErrorAction SilentlyContinue) -and (Test-Path -LiteralPath (Join-Path $RepoRoot "cmd\iqd"))
    $hasExisting = Test-Path -LiteralPath $out
    # IQD-WIN-017: a stale bin\iqd.exe must not silently survive an upgrade. Rebuild when
    # -Rebuild is passed or when the binary is older than internal\config\config.go.
    $stale = $false
    if ($hasExisting) {
        $cfgSrc = Join-Path $RepoRoot "internal\config\config.go"
        if (Test-Path -LiteralPath $cfgSrc) {
            $stale = ((Get-Item -LiteralPath $cfgSrc).LastWriteTimeUtc -gt (Get-Item -LiteralPath $out).LastWriteTimeUtc)
        }
    }
    if ($hasExisting -and -not $Rebuild -and -not ($hasGo -and $stale)) {
        Write-Log "using existing build $out (pass -Rebuild to force a rebuild)"
        return $out
    }
    if ($hasGo) {
        Write-Log "building iqd.exe from source (go build, version $ver)"
        if (-not (Test-Path -LiteralPath $binDir)) { New-Item -ItemType Directory -Path $binDir -Force | Out-Null }
        Push-Location $RepoRoot
        try {
            $env:GOOS = "windows"
            $env:GOARCH = "amd64"
            $env:CGO_ENABLED = "0"
            & go build -trimpath -ldflags ("-s -w -X main.buildVersion=" + $ver) -o $out .\cmd\iqd
            if ($LASTEXITCODE -ne 0) { Fail "go build failed (exit $LASTEXITCODE)" }
        } finally {
            Pop-Location
        }
        return $out
    }
    if ($hasExisting) {
        Write-Log "WARNING: rebuild requested but the Go toolchain is not available; using existing build $out"
        return $out
    }
    $url = "https://github.com/Yerbol84/deploy-mcp-service/releases/download/v$ver/iqd-windows-amd64.exe"
    Write-Log "downloading $url"
    if (-not (Test-Path -LiteralPath $binDir)) { New-Item -ItemType Directory -Path $binDir -Force | Out-Null }
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
        Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $out
    } catch {
        Fail ("Could not obtain iqd.exe: no local build, no Go toolchain, and the release download failed ({0}). Install Go 1.26+ or pass -Binary <path>." -f $_.Exception.Message)
    }
    return $out
}

Test-Preflight
$bin = Get-IqdBinary
$verOut = & $bin version
if ($LASTEXITCODE -ne 0) { Fail "iqd.exe version failed (exit $LASTEXITCODE)" }
Write-Log ("iqd.exe version {0}" -f $verOut)

$runLocal = Join-Path $RepoRoot "run_local.ps1"
if (-not (Test-Path -LiteralPath $runLocal)) { Fail "missing $runLocal (run install.ps1 from the repository checkout)" }

$upParams = @{ Binary = $bin; Port = $Port }
if ($DataDir) { $upParams["DataDir"] = $DataDir }
Write-Log "starting IQD (run_local.ps1 up)"
& $runLocal up @upParams
if ($LASTEXITCODE -ne 0) { Fail "run_local.ps1 up failed (exit $LASTEXITCODE)" }
Write-Log "install finished"
