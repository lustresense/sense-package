# MCPSense

Ultra-lightweight native Windows local MCP control console built with **pure Go + [Gio UI](https://gioui.org) (`CGO_ENABLED=0`)** — zero WebView2, zero Chromium, zero CGO, zero open localhost HTTP ports, ~4–5 second cold builds, and a crisp `560x810` bottom-right tray popup.

*(Previous Rust + WebView2 implementation is preserved in git history at commit `f14283e`.)*

## Features

- **Two-Tier Mental Model**
  - **Owned Services** (managed local daemons like `FigCraft Gatekeeper` and `HARN`): Start / Stop / Lock / Unlock, live PID/RAM/uptime, session lock/revoke, `APPROVAL_MODE` switcher, and live log tailing.
  - **External MCPs** (auto-discovered from AI clients): read-only lifecycle, transport & reachability probes, risk badges (`High Risk` desktop control), drift detection, and safe **Uninstall MCP** modal.
- **Auto-Calibrate Watcher**
  - Scans every cycle + manual **Calibrate / Scan** button and tray action.
  - Detects newly installed MCPs, uninstalled/removed MCPs, unreachable binaries/ports, and unregistered local MCP folders inside `watch_folders`.
- **Harness Availability Matrix**
  - Syncs across 5 AI clients (`agy-cli`, `antigravity-ide`, `claude-code`, `cursor`, `omp`), handling both `"disabled"` and `omp`'s `"enabled"` JSON formats.
  - Atomic writes with automatic `.bak` backups and a 5-step Undo stack.
- **Unified Approval Queue (4-Digit PIN)**
  - Handles OAuth 2.1 login and tool-call unlock requests with redacted previews and native pure-Go `Shell_NotifyIconW` tray icons (`ok` emerald / `pending` amber / `locked` crimson).
- **Cloudflare Named Tunnel Panel**
  - Parses `~/.cloudflared/config.yml` ingress rules with path-lock and admin-port safety checks.
  - Respects a `tunnel.paused` flag when stopping `cloudflared` from MCPSense.

## Build & Install (Windows)

Requirements:
- Go `1.24+` (no C compiler / CGO required on Windows)

```powershell
# Zero-CGO build, create mcpsense.toml if missing, register logon task, launch
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

Optional:
- `.\install.ps1 -NoAutostart` — build and launch without registering a Scheduled Task.
- `.\uninstall.ps1` — stop MCPSense and remove the `MCPSense` task.
- `.\uninstall.ps1 -RemoveData` — also remove local runtime cache (`logs/`, `tunnel.paused`).

## Tray & Shortcuts

- **Left-click tray icon:** Show / hide bottom-right popup
- **Right-click tray icon:** Show/Hide, Snap Bottom-Right, Calibrate/Rescan, Kill All & Lock, Unlock All, Quit (keeps daemons alive)
- **Drag header:** Reposition popup
- **`Esc`:** Close active modal or hide to tray

## License

MIT
