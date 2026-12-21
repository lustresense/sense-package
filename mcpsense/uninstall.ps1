param(
    [switch]$RemoveData
)

$ErrorActionPreference = "SilentlyContinue"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path

Write-Host "[1/3] Stopping MCPSense UI & background daemon..." -ForegroundColor Cyan
Get-Process -Name "mcpsense-ui","mcpsense" -ErrorAction SilentlyContinue | Stop-Process -Force

Write-Host "[2/3] Removing Windows logon autostart entry 'MCPSense'..." -ForegroundColor Cyan
Remove-ItemProperty -Path "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run" -Name "MCPSense" -ErrorAction SilentlyContinue
Unregister-ScheduledTask -TaskName "MCPSense" -Confirm:$false -ErrorAction SilentlyContinue
Remove-Item (Join-Path ([Environment]::GetFolderPath("Programs")) "MCPSense.lnk") -Force -ErrorAction SilentlyContinue
Remove-Item "HKCU:\Software\Microsoft\Windows\CurrentVersion\App Paths\mcpsense.exe" -Recurse -Force -ErrorAction SilentlyContinue

if ($RemoveData) {
    Write-Host "[3/3] Removing local runtime cache (logs, tunnel.paused)..." -ForegroundColor Yellow
    Remove-Item (Join-Path $Root "logs") -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item (Join-Path $Root "tunnel.paused") -Force -ErrorAction SilentlyContinue
} else {
    Write-Host "[3/3] Kept mcpsense.toml and logs (pass -RemoveData to delete runtime cache)." -ForegroundColor Gray
}

Write-Host "MCPSense uninstalled. Owned daemons (e.g. FigCraftGatekeeper, cloudflared, HARN) were left untouched." -ForegroundColor Green
