param(
    [switch]$RemoveData
)

$ErrorActionPreference = "SilentlyContinue"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path

Write-Host "[1/3] Stopping MCPSense process..." -ForegroundColor Cyan
Get-Process -Name "mcpsense" -ErrorAction SilentlyContinue | Stop-Process -Force

Write-Host "[2/3] Removing scheduled task 'MCPSense' (if present)..." -ForegroundColor Cyan
Unregister-ScheduledTask -TaskName "MCPSense" -Confirm:$false -ErrorAction SilentlyContinue

if ($RemoveData) {
    Write-Host "[3/3] Removing local runtime cache (webview-data, logs, tunnel.paused)..." -ForegroundColor Yellow
    Remove-Item (Join-Path $Root "webview-data") -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item (Join-Path $Root "logs") -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item (Join-Path $Root "tunnel.paused") -Force -ErrorAction SilentlyContinue
} else {
    Write-Host "[3/3] Kept mcpsense.toml, webview-data, and logs (pass -RemoveData to delete runtime cache)." -ForegroundColor Gray
}

Write-Host "MCPSense uninstalled. Owned daemons (e.g. FigCraftGatekeeper, cloudflared, HARN) were left untouched." -ForegroundColor Green
