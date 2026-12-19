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
