# Shared helpers for IQDeployMCP Windows scripts.
# Dot-source from run_local.ps1: . (Join-Path $RepoRoot "scripts\windows\lib.ps1")
# Dot-source from scripts\windows\*.ps1: . (Join-Path $Here "lib.ps1")
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.

# Invoke-NativeQuiet runs a native command and returns its exit code. The caller's
# $ErrorActionPreference is restored afterwards; inside the call it is lowered to
# "Continue" so that diagnostic output on stderr (for example Docker 20.10 WARNING
# lines) never becomes a terminating error under EAP=Stop (IQD-WIN-015).
function Invoke-NativeQuiet([string]$File, [string[]]$Arguments = @()) {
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

# Invoke-NativeCapture returns @{ ExitCode = <int>; Output = <string[]> }: stdout lines are
# captured, stderr is discarded, EAP is lowered for the call (same reason as above).
function Invoke-NativeCapture([string]$File, [string[]]$Arguments = @()) {
    $old = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $out = @(& $File @Arguments 2>$null)
        return @{ ExitCode = $LASTEXITCODE; Output = $out }
    } catch {
        return @{ ExitCode = 1; Output = @() }
    } finally {
        $ErrorActionPreference = $old
    }
}

# Test-DockerReady: readiness is decided only by the exit code of "docker info".
function Test-DockerReady {
    return ((Invoke-NativeQuiet "docker" @("info")) -eq 0)
}

# Get-WindowsBuildInfo returns @{ Build = <int>; Caption = <string> } for the current host.
function Get-WindowsBuildInfo {
    try {
        $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
        return @{ Build = [int]$os.BuildNumber; Caption = [string]$os.Caption }
    } catch {
        return @{ Build = 0; Caption = "" }
    }
}

# Get-WindowsSupportTier mirrors platform.WindowsSupportTier (ADR-112, IQD-WIN-016):
#   supported   - Windows 11 (build >= 22000) or Windows 10 22H2+ (build >= 19045)
#   unsupported - Windows 10 build 19041..19044 (allowed with a warning)
#   rejected    - everything else (Windows Server, build < 19041, non-Windows 10/11)
function Get-WindowsSupportTier([int]$Build, [string]$Caption) {
    $isWin10 = ([string]$Caption -match "Windows 10")
    if ($Build -ge 22000) { return "supported" }
    if ($Build -ge 19045 -and $isWin10) { return "supported" }
    if ($Build -ge 19041 -and $isWin10) { return "unsupported" }
    return "rejected"
}

# Windows PowerShell 5.1 does not escape embedded double quotes when passing arguments
# to native executables; JSON values such as ["*"] would lose their quotes.
function ConvertTo-NativeArg([string]$Value) {
    if ($PSVersionTable.PSVersion -ge [version]"7.3") { return $Value }
    return $Value.Replace('"', '\"')
}

function ConvertTo-NativeArgs([string[]]$Values) {
    $out = @()
    foreach ($v in $Values) { $out += (ConvertTo-NativeArg $v) }
    return $out
}
