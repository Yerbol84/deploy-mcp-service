# Regression checks for the Windows PowerShell helpers (IQD-WIN-015, IQD-WIN-016).
# Runs on Windows PowerShell 5.1 and PowerShell 7+, does not need Docker or admin rights.
# Usage: powershell -NoProfile -ExecutionPolicy Bypass -File scripts\windows\test-scripts.ps1
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.
[CmdletBinding()]
param()

$ErrorActionPreference = "Stop"
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
. (Join-Path $Here "lib.ps1")

$script:Failed = 0
function Check([string]$Name, [bool]$Condition, [string]$Detail = "") {
    if ($Condition) {
        Write-Host ("[test] PASS " + $Name) -ForegroundColor Green
    } else {
        $script:Failed++
        Write-Host ("[test] FAIL " + $Name + " " + $Detail) -ForegroundColor Red
    }
}

# --- IQD-WIN-015: native readiness checks must survive stderr diagnostics under EAP=Stop ---

# Simulate a CLI that prints a WARNING to stderr and exits 0 (Docker 20.10 behaviour).
$code = Invoke-NativeQuiet "cmd" @("/c", "echo WARNING: noise 1>&2 & exit 0")
Check "native stderr noise, exit 0" ($code -eq 0) ("got exit " + $code)
Check "EAP restored after Invoke-NativeQuiet" ($ErrorActionPreference -eq "Stop") ("EAP=" + $ErrorActionPreference)

# Exit code is passed through unchanged.
$code = Invoke-NativeQuiet "cmd" @("/c", "exit 7")
Check "native exit code passthrough" ($code -eq 7) ("got exit " + $code)

# Missing executable is reported as a failure, not an exception.
$code = Invoke-NativeQuiet "iqd-definitely-missing-binary" @("--version")
Check "missing native command returns non-zero" ($code -ne 0) ("got exit " + $code)
Check "EAP restored after failed call" ($ErrorActionPreference -eq "Stop") ("EAP=" + $ErrorActionPreference)

# Capture helper: stdout lines are captured, stderr is ignored.
$cap = Invoke-NativeCapture "cmd" @("/c", "echo one & echo WARN 1>&2 & echo two")
Check "capture stdout count" ($cap.Output.Count -eq 2) ("got " + $cap.Output.Count + " lines")
Check "capture exit code" ($cap.ExitCode -eq 0) ("got exit " + $cap.ExitCode)

# The old pattern (2>&1 under EAP=Stop) must not be used anywhere in shipped scripts.
$shipped = @((Join-Path (Split-Path -Parent (Split-Path -Parent $Here)) "run_local.ps1")) + @(Get-ChildItem -Path (Join-Path $Here "*.ps1") | ForEach-Object { $_.FullName } | Where-Object { $_ -notmatch "test-scripts\.ps1$" })
$offenders = @()
foreach ($f in $shipped) {
    $hits = @(Select-String -LiteralPath $f -Pattern '2>&1' -ErrorAction SilentlyContinue)
    if ($hits.Count -gt 0) { $offenders += $f }
}
Check "no 2>&1 in shipped scripts" ($offenders.Count -eq 0) ($offenders -join ", ")

# --- IQD-WIN-016 / ADR-112: Windows support tiers ---

$tierCases = @(
    @{ Build = 19041; Caption = "Microsoft Windows 10 Pro"; Want = "unsupported" },
    @{ Build = 19044; Caption = "Microsoft Windows 10 Enterprise"; Want = "unsupported" },
    @{ Build = 19045; Caption = "Microsoft Windows 10 Pro"; Want = "supported" },
    @{ Build = 19045; Caption = "Microsoft Windows 10 Home"; Want = "supported" },
    @{ Build = 22000; Caption = "Microsoft Windows 11 Pro"; Want = "supported" },
    @{ Build = 22621; Caption = "Microsoft Windows 11 Pro"; Want = "supported" },
    @{ Build = 22631; Caption = "Windows 10 Pro"; Want = "supported" },
    @{ Build = 17763; Caption = "Microsoft Windows 10 Enterprise LTSC 2019"; Want = "rejected" },
    @{ Build = 20348; Caption = "Microsoft Windows Server 2022 Datacenter"; Want = "rejected" },
    @{ Build = 19045; Caption = "Microsoft Windows Server 2022"; Want = "rejected" },
    @{ Build = 0; Caption = ""; Want = "rejected" }
)
foreach ($c in $tierCases) {
    $got = Get-WindowsSupportTier $c.Build $c.Caption
    Check ("tier " + $c.Build + " " + $c.Caption) ($got -eq $c.Want) ("got " + $got + ", want " + $c.Want)
}

if ($env:OS -eq "Windows_NT") {
    $info = Get-WindowsBuildInfo
    Check "host build is readable" ($info.Build -ge 10000) ("got " + $info.Build)
    $tier = Get-WindowsSupportTier $info.Build $info.Caption
    Check "host tier is supported or unsupported" ($tier -ne "rejected") ("got " + $tier)
}

# --- JSON arguments for Windows PowerShell 5.1 (existing behaviour, now shared in lib.ps1) ---

$json = ConvertTo-NativeArg '["*"]'
if ($PSVersionTable.PSVersion -ge [version]"7.3") {
    Check "ConvertTo-NativeArg keeps JSON on PS 7.3+" ($json -eq '["*"]') ("got " + $json)
} else {
    Check "ConvertTo-NativeArg escapes quotes on PS < 7.3" ($json -eq '[\"*\"]') ("got " + $json)
}
$many = ConvertTo-NativeArgs @("a", '["*"]')
Check "ConvertTo-NativeArgs preserves count" ($many.Count -eq 2) ("got " + $many.Count)

# --- Syntax: every shipped script parses ---

$badSyntax = 0
foreach ($f in $shipped) {
    $parseErrors = $null
    $null = [System.Management.Automation.Language.Parser]::ParseFile($f, [ref]$null, [ref]$parseErrors)
    if ($parseErrors -and $parseErrors.Count -gt 0) {
        $badSyntax++
        foreach ($e in $parseErrors) { Write-Host ("{0}: {1} (line {2})" -f (Split-Path -Leaf $f), $e.Message, $e.Extent.StartLineNumber) -ForegroundColor Red }
    }
}
Check "all shipped scripts parse" ($badSyntax -eq 0) ("bad=" + $badSyntax)

if ($script:Failed -gt 0) {
    Write-Host ("[test] " + $script:Failed + " check(s) failed") -ForegroundColor Red
    exit 1
}
Write-Host "[test] all checks passed" -ForegroundColor Cyan
exit 0
