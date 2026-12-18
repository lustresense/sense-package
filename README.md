# MCPSense

Ultra-lightweight native Windows local MCP control console (~1.8 MB Rust binary, ~26 MB RAM) styled as a compact bottom-right tray popup (`560x810`, frameless dark frosted glass, zero fullscreen bloat).

Powered by **Rust + Axum (127.0.0.1 only) + WebView2 (`tao` / `wry`) + `tray-icon`** — no Electron, no Node runtime, no external CDN requests.

## Features

- **Two-Tier Mental Model**
  - **Owned Services** (managed daemons such as `FigCraft Gatekeeper` and `HARN`): Start / Stop / Restart / Lock / Unlock, live PID/RAM/uptime, session revoke, config editor with `.bak` backups, and log tailing.
  - **External MCPs** (auto-discovered from AI clients): read-only lifecycle, transport & reachability checks, risk tags (e.g. `desktop-control` / `high-risk`), drift detection, and safe **Uninstall MCP** modal.
- **Auto-Calibrate Watcher**
  - Background watcher runs every 6 seconds plus manual **Calibrate** button / tray action (`R`).
  - Detects newly added MCPs, uninstalled/removed MCPs, unreachable binaries/ports, and unregistered local MCP folders in `watch_folders`.
- **Harness Availability Matrix**
  - Scans and syncs across 5 AI clients (`agy-cli`, `antigravity-ide`, `claude-code`, `cursor`, `omp`), handling both `"disabled"` and `omp`'s `"enabled"` JSON conventions.
  - Staged diff preview, atomic writes, automatic `.bak` backups, and 5-step Undo stack.
- **Unified Approval Queue (4-Digit PIN)**
  - Aggregates OAuth 2.1 login and tool-call unlock requests with redacted argument preview, sound chime, and system tray state icons (`ok` emerald / `pending` amber / `locked` crimson).
- **Cloudflare Named Tunnel Panel**
  - Parses ingress rules (`~/.cloudflared/config.yml`) with path-lock & admin-port leak checks.
  - Uses a `tunnel.paused` flag so stopping `cloudflared` from MCPSense is respected by external watchdogs.
- **Security Baseline**
  - Binds strictly to `127.0.0.1`.
  - Strict `Host` + `Origin` validation and constant-time per-boot CSRF token (`X-MCPSense-Token`) on all mutating `POST` routes.
  - Secret redaction in logs, audit events, and previews; `FIGCRAFT_ROOT` rejects bare drive roots (`C:\`).

## Install & Run (Windows)

Requirements:
- Rust toolchain (`cargo`)
- Microsoft Edge WebView2 Runtime (preinstalled on Windows 11)

```powershell
# Build, create mcpsense.toml from example if missing, and register autostart task
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

Optional flags:
- `.\install.ps1 -NoAutostart` — build and launch without creating a Scheduled Task.
- `.\uninstall.ps1` — stop MCPSense and remove the `MCPSense` autostart task.
- `.\uninstall.ps1 -RemoveData` — also remove local `webview-data/` and `logs/`.

## Shortcuts & Tray

- **Left-click tray icon:** Show / hide bottom-right popup
- **Right-click tray icon:** Show/Hide, Snap Bottom-Right, Calibrate/Rescan, Kill All & Lock, Unlock All, Quit (keeps daemons alive)
- **Drag header / Double-click header:** Reposition / snap back to bottom-right
- **`/`:** Filter MCPs · **`R`:** Calibrate & rescan · **`Esc`:** Close modal or hide to tray

## License

MIT
