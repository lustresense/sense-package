param(
    [switch]$NoAutostart,
    [switch]$NoLaunch
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root

Write-Host "[1/3] Building MCPSense release binary..." -ForegroundColor Cyan
cargo build --release
if ($LASTEXITCODE -ne 0) { throw "cargo build --release failed" }

Copy-Item (Join-Path $Root "target\release\mcpsense.exe") (Join-Path $Root "mcpsense.exe") -Force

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
    Get-Process -Name "mcpsense" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 400
    Start-Process -FilePath (Join-Path $Root "mcpsense.exe") -WorkingDirectory $Root | Out-Null
}

Write-Host "Done. MCPSense installed at $Root" -ForegroundColor Green
