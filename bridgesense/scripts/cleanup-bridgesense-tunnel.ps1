# Cleanup Script: Hapus Tunnel & Sisa Proses BridgeSense / DevBridge (100% Aman untuk Tunnel Lain seperti FigCraft!)
# Jalankan di PowerShell:
#   powershell -ExecutionPolicy Bypass -File .\cleanup-bridgesense-tunnel.ps1

$ErrorActionPreference = "Continue"

Write-Host "==============================================================" -ForegroundColor Cyan
Write-Host "  BridgeSense / DevBridge Tunnel Cleanup Tool by Lustresense" -ForegroundColor Cyan
Write-Host "  (Tunnel Cloudflare lain seperti figcraft-mcp TETAP AMAN!)" -ForegroundColor Green
Write-Host "==============================================================" -ForegroundColor Cyan
Write-Host ""

# 1. Stop hanya proses cloudflared milik BridgeSense / DevBridge
Write-Host "[1/4] Memeriksa proses cloudflared yang memakai config BridgeSense/DevBridge..." -ForegroundColor Yellow
$cfProcs = Get-CimInstance Win32_Process -Filter "Name = 'cloudflared.exe'" -ErrorAction SilentlyContinue
$stoppedAny = $false
foreach ($p in $cfProcs) {
    $cmd = "$($p.CommandLine)"
    if ($cmd -match "(?i)(bridgesense|devbridge)") {
        Write-Host "  -> Menghentikan PID $($p.ProcessId): $cmd" -ForegroundColor Red
        Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
        $stoppedAny = $true
    } else {
        Write-Host "  -> AMAN (dilewati): PID $($p.ProcessId) ($cmd)" -ForegroundColor Green
    }
}
if (-not $stoppedAny) {
    Write-Host "  -> Tidak ada proses cloudflared milik BridgeSense/DevBridge yang sedang berjalan." -ForegroundColor DarkGray
}

# 2. Stop sisa proses app BridgeSense / DevBridge
Write-Host ""
Write-Host "[2/4] Menghentikan sisa proses BridgeSense / DevBridge..." -ForegroundColor Yellow
foreach ($img in @("BridgeSense.exe", "bridgesense.exe", "DevBridge.exe", "devbridge.exe", "devbridge-ui.exe")) {
    taskkill /F /T /IM $img 2>$null | Out-Null
}

# 3. Hapus tunnel Cloudflare yang namanya mengandung 'bridgesense' atau 'devbridge'
Write-Host ""
Write-Host "[3/4] Mencari tunnel Cloudflare dengan nama 'bridgesense' atau 'devbridge'..." -ForegroundColor Yellow
$cfBin = (Get-Command cloudflared -ErrorAction SilentlyContinue).Source
if (-not $cfBin) {
    $fallbacks = @(
        "$env:LOCALAPPDATA\BridgeSense\bin\cloudflared.exe",
        "$env:LOCALAPPDATA\DevBridge\bin\cloudflared.exe",
        "C:\Program Files\cloudflared\cloudflared.exe",
        "C:\Program Files (x86)\cloudflared\cloudflared.exe"
    )
    foreach ($fb in $fallbacks) {
        if (Test-Path $fb) { $cfBin = $fb; break }
    }
}

$certCandidates = @(
    "$env:LOCALAPPDATA\BridgeSense\tunnels\cert.pem",
    "$env:LOCALAPPDATA\DevBridge\tunnels\cert.pem",
    "$env:USERPROFILE\.cloudflared\cert.pem"
)
$certPath = $certCandidates | Where-Object { Test-Path $_ } | Select-Object -First 1

if ($cfBin -and $certPath) {
    Write-Host "  -> Binary : $cfBin" -ForegroundColor DarkGray
    Write-Host "  -> Cert   : $certPath" -ForegroundColor DarkGray

    $rawList = & $cfBin tunnel --origincert $certPath list --output json 2>$null
    if ($rawList) {
        try {
            $tunnels = $rawList | ConvertFrom-Json
            $targets = @($tunnels | Where-Object { $_.name -match "(?i)(bridgesense|devbridge)" })
            if ($targets.Count -eq 0) {
                Write-Host "  -> Tidak ada tunnel Cloudflare bernama BridgeSense/DevBridge ditemukan." -ForegroundColor DarkGray
            } else {
                foreach ($t in $targets) {
                    Write-Host "  -> Ditemukan tunnel target: $($t.name) (ID: $($t.id))" -ForegroundColor Yellow
                    $ans = Read-Host "     Hapus tunnel '$($t.name)' sekarang? [y/N]"
                    if ($ans -match "^[Yy]$") {
                        Write-Host "     Membersihkan koneksi aktif..." -ForegroundColor Yellow
                        & $cfBin tunnel --origincert $certPath cleanup $t.id 2>&1 | Out-Host
                        Write-Host "     Menghapus tunnel..." -ForegroundColor Red
                        & $cfBin tunnel --origincert $certPath delete -f $t.id 2>&1 | Out-Host
                        Write-Host "     [OK] Tunnel '$($t.name)' berhasil dihapus!" -ForegroundColor Green
                    } else {
                        Write-Host "     Dilewati." -ForegroundColor DarkGray
                    }
                }
            }
        } catch {
            Write-Host "  -> Gagal parse daftar tunnel JSON. Cek manual: cloudflared tunnel list" -ForegroundColor Red
        }
    } else {
        Write-Host "  -> Tidak bisa membaca daftar tunnel (pastikan cert.pem masih valid)." -ForegroundColor Red
    }
} else {
    Write-Host "  -> cloudflared atau cert.pem tidak ditemukan; lewati hapus tunnel remote." -ForegroundColor DarkGray
}

# 4. Bersihkan folder lokal config lama BridgeSense & DevBridge (opsional)
Write-Host ""
Write-Host "[4/4] Bersihkan folder data lokal lama?" -ForegroundColor Yellow
foreach ($dir in @("$env:LOCALAPPDATA\DevBridge", "$env:LOCALAPPDATA\BridgeSense")) {
    if (Test-Path $dir) {
        $ans = Read-Host "  -> Hapus folder '$dir'? [y/N]"
        if ($ans -match "^[Yy]$") {
            Remove-Item -Path $dir -Recurse -Force -ErrorAction SilentlyContinue
            Write-Host "     [OK] Terhapus: $dir" -ForegroundColor Green
        } else {
            Write-Host "     Disimpan: $dir" -ForegroundColor DarkGray
        }
    }
}

Write-Host ""
Write-Host "Selesai! Tunnel lain (seperti figcraft-mcp) tidak disentuh." -ForegroundColor Green
Write-Host "Sekarang Anda bisa langsung install BridgeSense-Setup-0.0.22.exe dengan bersih!" -ForegroundColor Cyan
