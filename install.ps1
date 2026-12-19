param(
    [switch]$NoAutostart,
    [switch]$NoLaunch
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root

Write-Host "[1/3] Building MCPSense (pure Go + Gio UI, CGO_ENABLED=0)..." -ForegroundColor Cyan
$env:CGO_ENABLED = "0"
go build -ldflags="-H=windowsgui -s -w" -o (Join-Path $Root "mcpsense-build.exe") ./cmd/mcpsense
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

Get-Process -Name "mcpsense" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 400
Move-Item (Join-Path $Root "mcpsense-build.exe") (Join-Path $Root "mcpsense.exe") -Force

$ConfigFile = Join-Path $Root "mcpsense.toml"
if (-not (Test-Path $ConfigFile)) {
    Copy-Item (Join-Path $Root "mcpsense.example.toml") $ConfigFile
    Write-Host "[INFO] Created mcpsense.toml from mcpsense.example.toml — customize paths if needed." -ForegroundColor Yellow
}

if (-not $NoAutostart) {
    Write-Host "[2/3] Registering Windows logon task 'MCPSense'..." -ForegroundColor Cyan
    $Exe = Join-Path $Root "mcpsense.exe"
    $Action = New-ScheduledTaskAction -Execute $Exe -WorkingDirectory $Root
    $Trigger = New-ScheduledTaskTrigger -AtLogOn
    $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero)
    Register-ScheduledTask -TaskName "MCPSense" -Action $Action -Trigger $Trigger -Settings $Settings -Description "MCPSense bottom-right local MCP console" -Force | Out-Null
} else {
    Write-Host "[2/3] Skipping autostart registration (-NoAutostart)." -ForegroundColor Gray
}

if (-not $NoLaunch) {
    Write-Host "[3/3] Launching MCPSense..." -ForegroundColor Cyan
    Start-Process -FilePath (Join-Path $Root "mcpsense.exe") -WorkingDirectory $Root | Out-Null
}

Write-Host "Done. MCPSense installed at $Root" -ForegroundColor Green
