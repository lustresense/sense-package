param(
    [switch]$NoAutostart,
    [switch]$NoLaunch,
    [switch]$OpenUI
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Root

$env:CGO_ENABLED = "0"
Write-Host "[1/4] Embedding pure white MCPSense icon..." -ForegroundColor Cyan
if (-not (Test-Path (Join-Path $Root "cmd\mcpsense\rsrc_windows_amd64.syso"))) {
    go run github.com/akavel/rsrc@latest -arch amd64 -ico "assets\mcpsense-white.ico" -o "cmd\mcpsense\rsrc_windows_amd64.syso"
}
if (-not (Test-Path (Join-Path $Root "cmd\mcpsense-ui\rsrc_windows_amd64.syso"))) {
    go run github.com/akavel/rsrc@latest -arch amd64 -ico "assets\mcpsense-white.ico" -o "cmd\mcpsense-ui\rsrc_windows_amd64.syso"
}

Write-Host "[2/4] Building split binaries (daemon + on-demand Win32/GDI+ UI)..." -ForegroundColor Cyan
go build -ldflags="-H=windowsgui -s -w" -o (Join-Path $Root "mcpsense-new.exe") ./cmd/mcpsense
if ($LASTEXITCODE -ne 0) { throw "daemon build failed" }
go build -ldflags="-H=windowsgui -s -w" -o (Join-Path $Root "mcpsense-ui-new.exe") ./cmd/mcpsense-ui
if ($LASTEXITCODE -ne 0) { throw "ui build failed" }

Get-Process -Name "mcpsense-ui","mcpsense" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 400
Move-Item (Join-Path $Root "mcpsense-new.exe") (Join-Path $Root "mcpsense.exe") -Force
Move-Item (Join-Path $Root "mcpsense-ui-new.exe") (Join-Path $Root "mcpsense-ui.exe") -Force

$ConfigFile = Join-Path $Root "mcpsense.toml"
if (-not (Test-Path $ConfigFile)) {
    Copy-Item (Join-Path $Root "mcpsense.example.toml") $ConfigFile
    Write-Host "[INFO] Created mcpsense.toml from mcpsense.example.toml — customize paths if needed." -ForegroundColor Yellow
}

$Programs = [Environment]::GetFolderPath("Programs")
$ShortcutPath = Join-Path $Programs "MCPSense.lnk"
$WshShell = New-Object -ComObject WScript.Shell
$Shortcut = $WshShell.CreateShortcut($ShortcutPath)
$Shortcut.TargetPath = Join-Path $Root "mcpsense.exe"
$Shortcut.WorkingDirectory = $Root
$Shortcut.IconLocation = "$(Join-Path $Root 'mcpsense.exe'),0"
$Shortcut.Description = "MCPSense - MCP security gatekeeper"
$Shortcut.Save()

$AppPathKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\App Paths\mcpsense.exe"
New-Item -Path $AppPathKey -Force | Out-Null
Set-ItemProperty -Path $AppPathKey -Name "(default)" -Value (Join-Path $Root "mcpsense.exe")
Set-ItemProperty -Path $AppPathKey -Name "Path" -Value $Root

if (-not $NoAutostart) {
    Write-Host "[3/4] Registering Windows logon autostart (HKCU Run 'MCPSense')..." -ForegroundColor Cyan
    $Exe = Join-Path $Root "mcpsense.exe"
    Set-ItemProperty -Path "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run" -Name "MCPSense" -Value "`"$Exe`""
} else {
    Write-Host "[3/4] Skipping autostart registration (-NoAutostart)." -ForegroundColor Gray
}

if (-not $NoLaunch) {
    Write-Host "[4/4] Starting background daemon mcpsense.exe..." -ForegroundColor Cyan
    Start-Process -FilePath (Join-Path $Root "mcpsense.exe") -WorkingDirectory $Root | Out-Null
    if ($OpenUI) {
        Start-Sleep -Milliseconds 300
        Start-Process -FilePath (Join-Path $Root "mcpsense-ui.exe") -WorkingDirectory $Root | Out-Null
    }
}

Write-Host "Done. Background daemon + on-demand UI installed at $Root" -ForegroundColor Green
