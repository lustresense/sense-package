# MCPSense

Ultra-lightweight native Windows local MCP control console built with **pure Go + Win32 / GDI+ (`CGO_ENABLED=0`)** — zero WebView2, zero Chromium, zero GPU driver DLLs (`igc64.dll` / `d3d11.dll`), zero CGO, and zero open localhost HTTP ports by default.

## Architecture (v0.5.0)

Two decoupled pure-Go binaries (both embedding `assets/mcpsense-white.ico`):

1. **`mcpsense.exe` — Background Tray Daemon (~4.4 MB Task Mgr `PrivWS`, 0% idle CPU)**
   - Runs silently in the Windows System Tray (`Shell_NotifyIconW`, `NIF_INFO` balloon notifications, optional Win32 beep chime).
   - Monitors `FigCraft Gatekeeper` PIN approvals and any enabled loopback wrap proxy PINs.
   - Event-driven Win32 directory watcher (`FindFirstChangeNotificationW`) + 30s fallback calibrate across 5 AI clients (`agy-cli`, `antigravity-ide`, `claude-code`, `cursor`, `omp`) and `watch_folders`.
   - Auto-restart watchdog for owned MCPs opted into `auto_restart` (max 3 retries per 5 min).
   - Auto-spawns `mcpsense-ui.exe` on new pending PIN when `auto_focus_pin = true`.
2. **`mcpsense-ui.exe` — On-Demand Win32 + GDI+ Dashboard (~5.9 MB `PrivWS` open, `0 MB` closed)**
   - Compact `560x810` bottom-right frameless rounded dark-emerald console with ClearType text and anti-aliased GDI+ shapes.
   - Closing (`X` / `Esc`) exits cleanly to `0 MB` while `mcpsense.exe` stays running in the background.

*(Git history preserves earlier milestones: Rust + WebView2 at `f14283e`, Go + Gio D3D11 at `a72d611`.)*

## Measured Footprint (Windows 11, Intel UHD + RTX 3050 laptop)

| Build | UI `PrivWS` | Daemon `PrivWS` | Total (UI open) | GPU Driver DLLs | `mcpsense-ui.exe` |
|---|---:|---:|---:|---:|---:|
| WebView2 (v0.1.0) | `~107.5 MB` | bundled | `~107.5 MB` | loaded | — |
| Gio D3D11 (v0.3.x) | `71.5 MB` | `4.4 MB` | `~75.9 MB` | `96.51 MB` | `12.16 MB` |
| **Win32 + GDI+ (v0.5.0)** | **`5.9 MB`** | **`4.4 MB`** | **`~10.3 MB`** | **`0 MB`** | **`8.53 MB`** |

## Features

- **Unified Approval Queue & Active Sessions:** OAuth 2.1 & tool-call 4-digit PIN cards with live countdown bars, `Allow Chat` / `Once` / `Deny`, `Lock` / `Revoke`, tray balloon + optional chime.
- **Owned Services** (`FigCraft Gatekeeper`, `HARN`, plus custom registered local MCPs):
  - `Start` / `Stop` / `Restart` / `Lock` / `Unlock` + optional crash `auto_restart` (max 3 / 5m).
  - Full 13-key **`gatekeeper.env`** editor (`PUBLIC_URL`, ports, paths, `FIGCRAFT_HEADLESS`, `APPROVAL_MODE`, TTL/idle/timeout, rate limit, `ALLOWED_ORIGINS`) with atomic `.bak` writes & restart.
  - **HARN** config editor (`data_dir`, `agy-cli` `eager` flag, companion `auto_restart`, DB size).
  - **`+ Add` Register Local MCP** modal & 1-click **`Register`** prefill from detected unregistered folders.
- **External MCPs** (auto-discovered, never killed arbitrarily):
  - Drift & broken-binary detection, risk badges (`High Risk`), **Hide / Unhide** recovery filter.
  - **Side-by-side Harness Diff** modal + `Sync All` from any client.
  - **Edit Args / Non-Secret Env** + alias/category/risk note (strictly preserves secret env keys masked & untouched).
  - **Promote to Owned** & safe **Demote / Unregister** (keeps harness JSONs intact).
  - **Uninstall MCP** modal with `.bak` backups, 5-step Undo, and drive-root/watch-folder guards.
  - **Loopback PIN-Gated Wrap Proxy** (`127.0.0.1:<port>`) for HTTP external MCPs — zero listeners opened unless a rule is explicitly enabled.
- **Harness Matrix:** atomic writes across 5 AI clients (`disabled` + `omp`'s `enabled`), `.bak` backups, 5-step Undo.
- **Tunnel & Routing:** `cloudflared` `Start`/`Stop`/`Reload` (`tunnel.paused` flag), safe `~/.cloudflared/config.yml` parser, **`+ Add Rule`** enforcing loopback + path-locked regex (blocks admin/hub ports & wildcards).
- **Settings:** real `Auto-focus popup on PIN`, `Mute PIN chime`, and **`Launch on Windows logon (HKCU Run)`** toggle (no Admin/UAC needed).

## Install & Uninstall (Windows)

```powershell
# Build both pure-Go binaries with embedded white icon, register HKCU Run autostart, start daemon
powershell -ExecutionPolicy Bypass -File .\install.ps1

# Optional: also open the dashboard immediately
powershell -ExecutionPolicy Bypass -File .\install.ps1 -OpenUI

# Uninstall (keeps owned daemons untouched)
powershell -ExecutionPolicy Bypass -File .\uninstall.ps1
```

## Tray Controls

- **Left-click:** Open / focus / close `mcpsense-ui.exe`
- **Right-click:** Show/Hide, Snap Bottom-Right, Calibrate/Rescan, Kill All & Lock, Unlock All, Quit MCPSense

## License

MIT
