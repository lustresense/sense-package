# v0.0.24 (2026-12-21)

## Security (Anthropic Security Guidance — Anti-Collision Exclusive Door Lease)
- **Exclusive Per-Door Capability Lease (`door_claim` / `door_release`)**: Claiming an open door issues a 256-bit `crypto/rand` `lease_token` (`dl_...`) verified with `crypto/subtle.ConstantTimeCompare` (timing-attack safe). Once a tab/session claims Door 1, any other tab or session attempting to enter Door 1 without that secret `lease_token` is immediately blocked (`access denied: exclusively locked`).
- **Fail-Closed When No Free Door Exists**: If all open doors are occupied and another session calls `door_claim`, BridgeSense fails closed and blocks entry until the user opens a new door (`+ Buka Pintu`) or unlocks/releases an existing door in the BridgeSense UI.
- **Zero Token Leakage & Per-Door Write Serialization**: `doors_list` reports `status: "available" | "in_use"` without ever exposing active `lease_token` values, and per-door `sync.Mutex` serializes write/command calls inside each door.

# v0.0.23 (2026-12-21)

## Fixes
- **Zero CMD/Console Popups Everywhere (Installer, Daemon & Helpers)**: Added cross-platform `procutil.HideWindow` (`HideWindow: true` + `CREATE_NO_WINDOW`) to every Windows subprocess call (`scanner.go`, `tunnel.go`, `pathroute.go`, `cf_provision.go`, `uninstall.go`, `jail/exec.go`, `install_windows.go`, `worker_windows.go`, `main.go`) so installing, calibrating, running `cmd_run`, checking cloudflared, and restarting tunnels never flash a black CMD window.

## Features
- **Multi-Door ("Pintu") Parallel Workspaces for Single Gemini Account**: Open multiple project folders simultaneously in the BridgeSense Dashboard (`+ Buka Pintu`) with independent per-door `jail.Jail` sandboxes so 2+ Gemini chat tabs sharing 1 OAuth token can work in different folders concurrently without rebinding or killing dev servers.
- **Real-Time Door Lock/Unlock Toggle (`TERBUKA` / `TERKUNCI`)**: Toggle any door open or locked in 1 click directly in the BridgeSense UI (`POST /v1/doors/toggle`); locking a door immediately revokes MCP access to that folder without affecting other open doors.
- **MCP `doors_list` Tool & Optional `door` Parameter**: Added `doors_list` and optional `door` parameter across `project_info`, `fs_list`, `fs_read`, `fs_write`, `fs_patch`, `fs_search`, `cmd_run`, and `dev_start` (100% backward compatible when `door` is omitted).

# v0.0.22 (2026-12-21)

## Features
- **Full Remote Tunnel Deletion on Uninstall**: running **Clean Purge Total** in the Windows uninstaller or `bridgesense uninstall --purge-all` now stops BridgeSense's `cloudflared` process, cleans up active connections (`cloudflared tunnel cleanup`), and deletes BridgeSense's own managed Cloudflare Tunnel (`cloudflared tunnel delete -f <id>`) without ever touching unrelated tunnels (such as `figcraft-mcp`).
- **Standalone Cleanup Script**: bundle `cleanup-bridgesense-tunnel.ps1` inside the release ZIP to inspect and cleanly remove stale local/remote `bridgesense` or `devbridge` tunnels while explicitly preserving other Cloudflare tunnels.

## Fixes
- **Cloudflare DNS Routing (`code: 1003`)**: always pass `--overwrite-dns` for non-apex **Subdomain Baru** provisioning (and retry once with `--overwrite-dns` if Cloudflare returns `code: 1003` / `already exists`), so reinstalling or re-provisioning a subdomain like `bridge.lustresense.me` updates cleanly instead of failing. Apex domain overwrite protection remains intact unless explicitly confirmed.

# v0.0.21 (2026-12-21)

## Features
- **Modern Windows Explorer Folder Picker**: replace legacy `SHBrowseForFolder` tree dialogs with native COM `IFileOpenDialog` (`FOS_PICKFOLDERS`) — the exact same modern Windows 10/11 File Explorer folder picker used by VS Code and Zed (with Quick Access, address bar, search, and dark mode).
- **Pre-Stocked Workspace Folders (Favorites ★ & Recent)**: add a dedicated **Workspace Folders Siap Pakai** card on the Dashboard so you can pre-stock multiple project folders before any Gemini Web session connects, pin favorites (`★`), switch the active folder in 1 click, and remove stale entries.
- **1-Click Session Binding & Multi-Session Controls**: incoming pairing requests now show the active target folder with **Izinkan ke Folder Aktif** (1-click) and **Browse Folder Lain...**. Active sessions support simultaneous independent chats (Chat A → Folder A, Chat B → Folder B) with per-session **Ganti Folder** and **Putus** controls.

## Fixes
- **Zero `project path is outside allowed_roots` Errors**: approving a pairing request or selecting any folder on any drive (`C:\`, `D:\`, etc.) from the UI now automatically registers the canonical directory in `allowed_roots` and `recent_folders` while keeping each Gemini session strictly jailed inside its assigned folder.

# v0.0.20 (2026-12-21)

## Features
- **Rebrand to BridgeSense**: rename **DevBridge** to **BridgeSense** (Publisher: `Lustresense`) across Windows (`BridgeSense.exe`, `BridgeSense-Setup-0.0.20.exe`) and Linux (`bridgesense`, `.deb`, `.sh`) to align with the `MCPSense` family while preserving semantic versioning and automatic migration from legacy `%LOCALAPPDATA%\DevBridge` / `~/.config/devbridge` configs.
- **Responsive Logo & Icon Suite (6 Variations)**: introduce the new **BridgeSense** arch-bridge + 4-point Lustresense stars brand mark in 6 variations (`color-full`, `white-full`, `black-full`, `color-rounded`, `white-rounded`, `black-rounded`). Embed borderless white, black, and color `.ico` resources directly in `BridgeSense.exe` so Task Manager uses crisp borderless white on dark backgrounds, the System Tray and titlebar adapt dynamically to Windows light/dark theme (`SystemUsesLightTheme` / `AppsUseLightTheme`), and the dark app header renders the color brand logo cleanly.
- **Upgrade Cleanup**: running `BridgeSense-Setup-0.0.20.exe` automatically removes legacy `DevBridge` startup, shortcut, and Installed Apps registry entries while preserving existing tunnel credentials and unrelated Cloudflare tunnels.

## Fixes
- **Cloudflare Auto-Provisioning (`cert.pem terisolasi`)**: fix `Subdomain Baru` and `Domain Mentah` auto-provisioning failing with `Sertifikat login Cloudflare (cert.pem terisolasi) tidak ditemukan setelah login` on Windows when `~/.cloudflared/cert.pem` already exists or when `cloudflared tunnel login` ignores `TUNNEL_ORIGIN_CERT`. BridgeSense now safely copies an existing `~/.cloudflared/cert.pem` into its isolated tunnel directory (never modifying the original), runs fresh logins in a truly isolated `HOME`/`USERPROFILE`/`HOMEDRIVE`/`HOMEPATH` environment when needed, and automatically falls back to a fresh login if a copied cert belongs to a different Cloudflare zone.

# v0.0.19 (2026-12-20)

## Features
- **Locked Active Tunnel View & Mode Switching**: when a tunnel is already configured and active, lock the Setup Tunnel card to a clean active summary with **Salin URL MCP**, **Restart Tunnel**, and **Ganti Mode Tunnel** (+ **Batal Ganti**). Switching away from shared `/path` mode automatically removes the old managed path route from `config.yml` without touching unrelated ingress rules.
- **Built-In Tunnel Restart**: add `POST /v1/tunnel/restart`, Win32 **Restart Tunnel** buttons on both the Dashboard and Setup tab, and `bridgesense tunnel restart` on Linux — automatically handling both Windows/systemd services and background `cloudflared` processes.

## Fixes
- **Calibrate Proxied Domain Status**: stop flagging active Cloudflare-proxied domains as yellow `CALIBRATE: PERHATIAN` when the domain is already configured in the local tunnel; report green `CALIBRATE: AMAN`.

# v0.0.18 (2026-12-20)

## Fixes
- **Admin IPC Self-Detection**: add `/v1/ping` (`X-DevBridge-Admin: 1`) so Calibrate recognizes its own running admin IPC listener instead of reporting a false-positive `BENTROK PORT`.
- **RFC 9728 / 8414 Well-Known Routes**: support trailing-slash OAuth metadata discovery routes alongside standard well-known endpoints.
- **Error Visibility**: surface clean IPC error messages in the UI instead of raw JSON payloads.

# v0.0.17 (2026-12-20)

## Fixes
- **Cloudflared CLI Flag Order**: fix `cloudflared tunnel --config <tmp> ingress validate` and `ingress rule <url>` flag ordering and add Windows CRLF / reversed YAML key / inline comment handling with regression tests.
- **Publisher Metadata**: standardize Publisher as `Lustresense` across Windows NSIS, PE VersionInfo, Debian `.deb` control metadata, and Linux `.sh` installer.
