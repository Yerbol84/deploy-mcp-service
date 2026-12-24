# Scheduled Task wrapper for IQD on Windows.
# Sets the node environment, rotates logs, writes run\<role>.pid and starts iqd.exe hidden.
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][ValidateSet("serve", "executor")][string]$Role,
    [Parameter(Mandatory = $true)][string]$DataDir,
    [Parameter(Mandatory = $true)][string]$Binary,
    [string]$Addr = ""
)

$ErrorActionPreference = "Stop"
$DataDir = [System.IO.Path]::GetFullPath($DataDir)
$logs = Join-Path $DataDir "logs"
$run = Join-Path $DataDir "run"
foreach ($d in @($logs, $run)) {
    if (-not (Test-Path -LiteralPath $d)) { New-Item -ItemType Directory -Path $d -Force | Out-Null }
}
$log = Join-Path $logs ($Role + ".log")
$outLog = Join-Path $logs ($Role + ".out.log")
$pidFile = Join-Path $run ($Role + ".pid")

# Simple rotation so a long-running node does not grow one file forever.
if (Test-Path -LiteralPath $log) {
    if ((Get-Item -LiteralPath $log).Length -gt 5MB) {
        Move-Item -LiteralPath $log -Destination ($log + ".1") -Force
    }
}

$env:IQD_DATA_DIR = $DataDir
$env:IQD_PEPPER_FILE = Join-Path $DataDir "secrets\pepper"
if (-not $env:IQD_LOG_LEVEL) { $env:IQD_LOG_LEVEL = "info" }

# Paths are quoted explicitly: Start-Process joins the argument list with spaces.
$iqdArgs = @($Role, "--data", ('"' + $DataDir + '"'))
if ($Role -eq "serve" -and $Addr) { $iqdArgs += @("--addr", ('"' + $Addr + '"')) }

try {
    $proc = Start-Process -FilePath $Binary -ArgumentList $iqdArgs -WorkingDirectory $DataDir -WindowStyle Hidden -PassThru -RedirectStandardOutput $outLog -RedirectStandardError $log
} catch {
    Add-Content -LiteralPath $log -Value ("launch error: " + $_.Exception.Message)
    exit 1
}
Set-Content -LiteralPath $pidFile -Value $proc.Id -Encoding ASCII
$proc.WaitForExit()
Remove-Item -LiteralPath $pidFile -Force -ErrorAction SilentlyContinue
exit $proc.ExitCode
