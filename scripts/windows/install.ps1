# IQDeployMCP one-command installer for Windows (native iqd.exe + Docker Desktop/WSL2).
# Usage (from a repository checkout):
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\install.ps1
# Optional: -DataDir <path> -Port <port> -Binary <path> -Version <x.y.z>
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.
[CmdletBinding()]
param(
    [string]$DataDir = "",
    [int]$Port = 18880,
    [string]$Binary = "",
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Split-Path -Parent (Split-Path -Parent $Here)

function Write-Log([string]$Message) { Write-Host "[iqd] $Message" -ForegroundColor Cyan }
function Fail([string]$Message) { Write-Host "[iqd] $Message" -ForegroundColor Red; exit 1 }

function Test-Preflight {
    $os = Get-CimInstance -ClassName Win32_OperatingSystem
    $build = [int]$os.BuildNumber
    $caption = [string]$os.Caption
    $supported = ($build -ge 22000) -or ($build -ge 19045 -and $caption -match "Windows 10")
    if (-not $supported) {
        Fail ("Unsupported Windows build {0} ({1}). Supported: Windows 10 22H2 (19045+) or Windows 11 (IQD-WIN-001)." -f $build, $caption)
    }
    Write-Log ("Windows: {0} (build {1})" -f $caption, $build)
    if ($PSVersionTable.PSVersion.Major -lt 5) { Fail "Windows PowerShell 5.1 or newer is required." }
    if (-not (Get-Command "docker" -ErrorAction SilentlyContinue)) {
        Fail "Docker Desktop is not installed (docker.exe not found in PATH). Install Docker Desktop with the WSL2 backend first."
    }
    if (-not (Get-Command "wsl.exe" -ErrorAction SilentlyContinue)) {
        Write-Log "WARNING: wsl.exe not found; Docker Desktop must use the WSL2 backend (IQD-WIN-001)."
    } else {
        try {
            $null = & wsl.exe --status 2>&1
            if ($LASTEXITCODE -ne 0) {
                Write-Log "WARNING: 'wsl --status' returned $LASTEXITCODE; make sure Docker Desktop uses the WSL2 backend."
            }
        } catch { }
    }
}

function Get-ProductVersion {
    if ($Version) { return $Version }
    $cfg = Join-Path $RepoRoot "internal\config\config.go"
    if (Test-Path -LiteralPath $cfg) {
        $m = Select-String -LiteralPath $cfg -Pattern 'DefaultVersion\s*=\s*"([^"]+)"' | Select-Object -First 1
        if ($m) { return $m.Matches[0].Groups[1].Value }
    }
    return "0.3.0"
}

function Get-IqdBinary {
    $ver = Get-ProductVersion
    if ($Binary) {
        if (-not (Test-Path -LiteralPath $Binary)) { Fail "iqd.exe not found: $Binary" }
        return (Resolve-Path -LiteralPath $Binary).Path
    }
    $binDir = Join-Path $RepoRoot "bin"
    $out = Join-Path $binDir "iqd.exe"
    if (Test-Path -LiteralPath $out) {
        Write-Log "using existing build $out"
        return $out
    }
    if ((Get-Command "go" -ErrorAction SilentlyContinue) -and (Test-Path -LiteralPath (Join-Path $RepoRoot "cmd\iqd"))) {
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
