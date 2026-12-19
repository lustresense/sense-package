# MCPSense

Ultra-lightweight native Windows local MCP control console built with **pure Go + [Gio UI](https://gioui.org) (`CGO_ENABLED=0`)** — zero WebView2, zero Chromium, zero CGO, zero open localhost HTTP ports.

## Decoupled Two-Binary Architecture (v0.3)

1. **`mcpsense.exe` — Background Tray Daemon (Always On, ~10–18 MB RAM, Zero GPU)**
   - Runs silently in the Windows System Tray (pure-Go `Shell_NotifyIconW`).
   - Monitors `FigCraft Gatekeeper` PIN approvals and runs Auto-Calibrate across 5 AI clients (`agy-cli`, `antigravity-ide`, `claude-code`, `cursor`, `omp`).
   - Auto-starts on Windows logon (`MCPSense` Scheduled Task).
   - Auto-spawns the UI if a new pending PIN arrives (`auto_focus_pin = true`).
2. **`mcpsense-ui.exe` — On-Demand Gio GPU Dashboard (`0 MB` when closed)**
   - Compact `560x810` bottom-right frameless rounded dark-emerald console.
   - Closing (`X` / `Esc`) **exits the UI process completely**, freeing 100% of its GPU/RAM back to Windows immediately — **zero ghost/frozen hidden windows**, and `mcpsense.exe` stays running in the background.

Both executables embed the pure white MCPSense icon (`assets/mcpsense-white.ico`).

*(Legacy Rust + WebView2 implementation is preserved in git history at commit `f14283e`.)*

## Features

- **Owned Services** (`FigCraft Gatekeeper`, `HARN`): Start / Stop / Lock / Unlock, live PID/RAM/uptime, session lock/revoke, `APPROVAL_MODE` switcher, live logs.
- **External MCPs** (auto-discovered): read-only lifecycle, transport/health checks, risk badges (`High Risk`), drift detection, safe **Uninstall MCP** modal.
- **Auto-Calibrate Watcher:** detects newly added/removed MCPs, broken paths, and unregistered folders inside `watch_folders`.
- **Harness Matrix:** atomic writes across 5 AI clients (handling both `"disabled"` and `omp`'s `"enabled"`), `.bak` backups, 5-step Undo.
- **Tunnel Panel:** parses `~/.cloudflared/config.yml` ingress rules with path-lock checks and `tunnel.paused` flag support.

## Install & Uninstall (Windows)

```powershell
# Build both binaries with embedded white icon, register logon task 'MCPSense', start daemon
powershell -ExecutionPolicy Bypass -File .\install.ps1

# Optional: also open the dashboard immediately
powershell -ExecutionPolicy Bypass -File .\install.ps1 -OpenUI

# Uninstall (keeps owned daemons untouched)
powershell -ExecutionPolicy Bypass -File .\uninstall.ps1
```

## Tray Controls

- **Left-click tray icon:** Open / close `mcpsense-ui.exe`
- **Right-click tray icon:** Open/Close Dashboard, Snap Bottom-Right, Calibrate/Rescan, Kill All & Lock, Unlock All, Quit MCPSense

## License

MIT
