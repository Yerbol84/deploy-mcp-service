# Windows equivalent of 'make ci': gofmt, go vet, go test, windows build, PowerShell syntax,
# and canon checks when a Python 3 interpreter is available.
# ASCII-only on purpose: Windows PowerShell 5.1 reads BOM-less scripts in the ANSI codepage.
[CmdletBinding()]
param([switch]$SkipCanon)

$ErrorActionPreference = "Stop"
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Split-Path -Parent (Split-Path -Parent $Here)
Set-Location $RepoRoot

function Step([string]$Message) { Write-Host "[ci] $Message" -ForegroundColor Cyan }
function Fail([string]$Message) { Write-Host "[ci] $Message" -ForegroundColor Red; exit 1 }

Step "gofmt"
$unformatted = @(& gofmt -l cmd internal)
if ($LASTEXITCODE -ne 0) { Fail "gofmt failed" }
if ($unformatted.Count -gt 0) {
    $unformatted | ForEach-Object { Write-Host $_ }
    Fail "gofmt: files need formatting"
}

Step "go vet"
& go vet ./...
if ($LASTEXITCODE -ne 0) { Fail "go vet failed" }

Step "go test"
& go test ./...
if ($LASTEXITCODE -ne 0) { Fail "go test failed" }

Step "go build (windows/amd64)"
$binDir = Join-Path $RepoRoot "bin"
if (-not (Test-Path -LiteralPath $binDir)) { New-Item -ItemType Directory -Path $binDir -Force | Out-Null }
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
& go build -trimpath -o (Join-Path $binDir "iqd.exe") ./cmd/iqd
if ($LASTEXITCODE -ne 0) { Fail "go build failed" }

Step "PowerShell syntax"
$scriptPaths = @((Join-Path $RepoRoot "run_local.ps1"), (Join-Path $RepoRoot "scripts\windows\*.ps1"))
$scripts = @(Get-ChildItem -Path $scriptPaths -ErrorAction SilentlyContinue)
$bad = 0
foreach ($s in $scripts) {
    $parseErrors = $null
    $null = [System.Management.Automation.Language.Parser]::ParseFile($s.FullName, [ref]$null, [ref]$parseErrors)
    if ($parseErrors -and $parseErrors.Count -gt 0) {
        $bad++
        foreach ($e in $parseErrors) {
            Write-Host ("{0}: {1} (line {2})" -f $s.Name, $e.Message, $e.Extent.StartLineNumber) -ForegroundColor Red
        }
    }
}
if ($bad -gt 0) { Fail "PowerShell syntax errors" }
Write-Host ("[ci] checked {0} PowerShell script(s)" -f $scripts.Count)

Step "PowerShell regression (IQD-WIN-015/016)"
& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $Here "test-scripts.ps1")
if ($LASTEXITCODE -ne 0) { Fail "PowerShell regression failed (exit $LASTEXITCODE)" }

if (-not $SkipCanon) {
    Step "canon (python)"
    $pyExe = $null
    $pyPrefix = @()
    if (Get-Command "python" -ErrorAction SilentlyContinue) { $pyExe = "python" }
    elseif (Get-Command "python3" -ErrorAction SilentlyContinue) { $pyExe = "python3" }
    elseif (Get-Command "py" -ErrorAction SilentlyContinue) { $pyExe = "py"; $pyPrefix = @("-3") }
    if (-not $pyExe) {
        Write-Host "[ci] WARNING: python not found; canon checks skipped (make verify runs in CI on ubuntu)" -ForegroundColor Yellow
    } else {
        foreach ($script in @("tools/lint_canon.py", "spec/state_model.py", "tools/check_schemas.py")) {
            & $pyExe @pyPrefix $script
            if ($LASTEXITCODE -ne 0) { Fail "canon check failed: $script" }
        }
    }
}

Step "OK"
