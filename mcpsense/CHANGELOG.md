# v0.5.4 (2026-12-21)

## Features
- **Owned Services in Client Availability Matrix**: surface **HARN / HarnSense** (plus custom owned & registered owned MCPs) at the top of the **Client Availability Matrix** with an `OWN` badge so harness connectivity across `agy`, `ide`, `cld`, `cur`, and `omp` is accurately detected, toggleable (`ON → OFF → remove`), diffable, and one-click syncable with canonical fallback templates.
- **Full System Calibration Audit Modal**: clicking **Calibrate** / **Scan** now runs a comprehensive audit across all owned services (`FigCraft`, `HARN / HarnSense`, `BridgeSense`, `cloudflared`), all 5 client harness configs (JSON integrity + HARN sync coverage), external MCP reachability, drift, tunnel ingress safety, and unregistered watch folders—displaying an interactive **System Calibration Report** modal with direct **Open Matrix** and **Re-Scan** actions.
- **HarnSense Forward-Compatibility**: auto-detect `harnsense.exe` / `harnsense-app.exe` alongside legacy `harn.exe` / `harn-app.exe` in process monitoring, Overview cards (now showing live client harness pills), and Registry discovery.

## Fixes
- **Accurate `stdio` Health Checks**: add `exec.LookPath` fallback to `probeHealth` so PATH-resolved MCP commands (`npx`, `node`, `uvx`, `harn.exe`, `harnsense.exe`) are no longer falsely flagged as unreachable.
- **Matrix Cell Click Bug**: remove a stray modal click check inside `mtx:cell:` that interfered with toggling cells cleanly, and include owned MCP drift in the global `Drift` counter.

# v0.5.3 (2026-12-21)

## Fixes
- **Admin Process Control (`Stop` / End Task)**: remove the hardcoded 4-process allowlist in `StopByName` that caused `refusing to stop unmanaged process: BridgeSense.exe` when clicking `Stop` in MCPSense. MCPSense now acts as a full admin console capable of cleanly terminating **BridgeSense**, **FigCraft**, **HARN**, **cloudflared**, and any other managed or custom MCP executable/runtime while still protecting core Windows system processes (`explorer.exe`, `lsass.exe`, `svchost.exe`, etc.) and itself.
- **BridgeSense Full Tree Termination**: stopping `BridgeSense Remote MCP` now runs `--stop-children` followed by a clean tree termination (`BridgeSense.exe` UI + daemon) so it stops reliably on the first click.

# v0.5.2 (2026-12-21)

## Features
- **BridgeSense Auto-Detection**: update native Remote MCP discovery to detect **BridgeSense** (`BridgeSense.exe`, `%LOCALAPPDATA%\BridgeSense\config.json`, and `Uninstall\BridgeSense` registry entry) while keeping seamless fallback support for legacy `DevBridge` installations; display as **BridgeSense Remote MCP** with working `Start`, `Stop`, `Rst`, `Copy`, and `Cfg` controls.
- **Complete 6-Variant Brand Logo Suite & Responsive PE Icons**: bundle all 6 official MCPSense logo variations (`color-full`, `white-full`, `black-full`, `color-rounded`, `white-rounded`, `black-rounded`) and embed borderless white, black, and color `.ico` resources into both `mcpsense.exe` and `mcpsense-ui.exe` with `Lustresense` PE VersionInfo (`0.5.2`).

## Fixes
- **Process Stop Parity**: ensure stopping the managed Remote MCP bridge cleanly handles both `BridgeSense.exe` and legacy `DevBridge.exe`.

# Changelog

All notable changes to **MCPSense** are documented in this file.
Versioning follows **SemVer `0.Y.Z`** (`X` locked at `0` until explicit major release).

## [0.5.0] - 2026-12-19
### Added
- Full 13-key `gatekeeper.env` editor modal with validation, atomic `.bak` writes, and restart.
- HARN config editor (`data_dir`, `agy-cli` `eager` toggle, companion `auto_restart`, DB size).
- `Restart` button on owned cards + crash `auto_restart` watchdog (max 3 restarts per 5m).
- Direct `HKCU Run` autostart ON/OFF toggle in Settings modal.
- Live PIN countdown bars (1s timer active only when pending > 0), Win32 `NIF_INFO` tray balloons, and optional Win32 chime (`SFX`/`Mute`).
- Event-driven Win32 directory watcher (`FindFirstChangeNotificationW`) for instant calibrate + `mcpsense.toml` reload.
- Depth-2 shallow `watch_folders` scan + `+ Add` **Register Local MCP** modal and 1-click `Register` prefill.
- External MCP controls: side-by-side **Harness Diff** (`Sync All`), **Edit Args / Non-Secret Env** (secrets strictly protected), metadata overrides, **Hide / Unhide**, and **Promote to Owned** / safe **Demote**.
- Optional loopback-only PIN-gated reverse proxy (`internal/proxy`, `crypto/rand`) for wrapping HTTP external MCPs (zero listeners when unused).
- `+ Add Rule` modal in Tunnel tab with strict loopback & path-locked validation.

### Changed
- Updated `README.md` and `mcpsense.example.toml` for the pure Go + Win32/GDI+ architecture (`~10.3 MB` combined `PrivWS`).
- Kept `Demote / Unregister` non-destructive (preserves client harness JSON entries).

## [0.4.0] - 2026-12-19
### Changed
- Replaced Gio D3D11 UI with pure-Go Win32 + GDI+ (`internal/gdi`, `internal/ui/ui_windows.go`) and removed `gioui.org` from `go.mod`.
- Reduced `mcpsense-ui.exe` from `12.16 MB` to `7.75 MB`, GPU driver DLLs from `96.51 MB` to `0 MB`, and UI `PrivWS` from `71.5 MB` to `5.6–5.9 MB`.
- Fixed long unbroken regex wrapping via `DT_EDITCONTROL` and custom dark placeholder rendering in the native search `EDIT` box.

## [0.3.2] - 2026-12-19
### Fixed
- Replaced `reg.exe` polling in `CheckAutostartEnabled()` with native Win32 Registry API + 60s cache.
- Added 15s discovery cache and daemon `WatchPINs()` fast path; idle daemon CPU dropped to `0%`.

## [0.3.1] - 2026-12-19
### Fixed
- Removed `HideWindow: true` in `launchUI()` so `mcpsense-ui.exe` no longer inherited `SW_HIDE` in Background processes.
- Added `FocusExistingUI()`, `WM_CLOSE` graceful close, and visibility fallback in `ApplyBottomRightFrameless`.

## [0.3.0] - 2026-12-19
### Added
- Decoupled two-binary pure-Go architecture: headless `mcpsense.exe` tray daemon + on-demand `mcpsense-ui.exe` (`os.Exit(0)` on close).
- Embedded pure-white multi-resolution icon (`assets/mcpsense-white.ico`) via `.syso` and `HKCU Run` logon autostart.

## [0.2.0] - 2026-12-19
### Changed
- Migrated from Rust + WebView2 (`f14283e`) to pure Go + Gio UI (`CGO_ENABLED=0`), removing ~3.46 GB of Rust build artifacts.

## [0.1.0] - 2026-12-19
### Added
- Initial Rust + WebView2 MCPSense prototype with auto-calibrate, Harness Matrix, Tunnel panel, and safe Uninstall.
