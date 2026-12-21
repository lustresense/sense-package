# Changelog

All notable changes to **HarnSense** (by Lustresense) are documented in this file.

# v1.2.2 (2026-12-21)

## Security (Anthropic Security Guidance)
- **Command & Shell Injection Hardening (`proc_windows.go`)**: Added strict `validateSafeWindowsPath` validation rejecting relative paths and shell metacharacters (`&|<>^%!"\r\n\x00`), verified `targetPath` is an existing directory before invoking `cmd /C mklink /J`, validated environment variable names in `SetUserEnvVar`, and verified file existence before invoking `explorer.exe /select,`.
- **SQL Identifier Quoting (`adapters/antigravity.go`)**: Added `quoteSQLIdent` (strips NUL bytes, escapes `"` to `""`) on all dynamic SQLite table/column queries when reading Antigravity `conversation_summaries.db`.
- **Path Traversal Prevention (`brain.go`, `lifecycle.go`)**: Enforced strict filename allowlist (`SOUL.md`, `USER.md`, `MEMORY.md`) in `brain.SaveManualFile` and `filepath.Base` + traversal checks on `sessionID` in `lifecycle.quarantineFile`.
- **Least-Privilege Config Permissions (`config.go`)**: Restricted `config.toml` file permissions to `0o600` (owner-only) to protect optional `api_key` values.
- **Outbound HTTP & Secret Redaction (`distiller.go`, `embed.go`, `redact.go`)**: Enforced `http://`/`https://` URL scheme validation, capped response bodies via `io.LimitReader` (2 MB / 4 MB), applied `redact.RedactSecrets` to distilled facts before writing to Hermes Brain, and added Slack (`xox[baprs]-`) + AWS (`AKIA...`) redaction rules (13 total rules).
- **Database Integrity Check (`db.go`, `harnsense doctor`)**: Added `HubDB.IntegrityCheck()` (`PRAGMA quick_check(1)`) exposed directly in `harnsense doctor`.

## Fixes & Full UI-to-Backend Wiring
- **Zero Decorative Controls — System Tab Config Editors**: Added real native Win32 input controls for **Quarantine (hari)**, **9Router URL**, and **Model** pre-loaded from `config.toml` and persisted on **Simpan config.toml**.
- **Per-Harness Target Override — Calibrate Tab**: Added **"Ubah Target"** modern Explorer folder picker per harness row (`MoveAndJunction` / `MoveAndEnvVar`) so users can override target paths directly before preview/apply.
- **Sessions Tab Reset & Live Brain Byte Counter**: Added **"Reset"** search/filter button on Sessions and live `EN_CHANGE` byte-counter updates while typing in Hermes Brain.
- **Fixed Scroll Hitbox Leak & Minimum Window Size**: Added `intersectRect` + `addClippedButton` across scrollable tabs (Calibrate, Sessions, System) so scrolled-out items never intercept clicks on headers/toolbars, plus `WM_GETMINMAXINFO` enforcing an `840x540` minimum window size.

# v1.2.1 (2026-12-21)

## Fixes
- **Eliminated Windows UI "Tidak Merespon" Freeze on Large `hub.db` (160 MB+)**: Moved all SQLite queries (`ListSessions`, `SearchHybrid`, `ReadSessionTranscript`, `SetSessionTopic`), `calibrate.ScanDevice`, `ApplyCalibration`, `AuditCBloat`, and Hermes Brain file/git I/O off the Win32 UI thread onto background goroutines with UI-thread-safe text updates.
- **Fast `db.Open()` Schema Guard**: Checks `meta.schema_version` before running DDL statements so opening large existing databases takes milliseconds instead of stalling on schema checks.
- **Single-Pass Process Detection (`RunningProcessSet`)**: Snapshots running processes in one `tasklist` call instead of spawning 6 separate queries during harness calibration.
- **Zero-Storm Hover Repaint**: Only invalidates the Win32 GDI+ canvas when the hovered button/card actually changes instead of repainting on every pixel of mouse movement.

# v1.2.0 (2026-12-21)

## Features
- **Full Pure Go Rewrite (`CGO_ENABLED=0`)**: Rebuilt HARN (`v1.1.0` Rust/egui) into **HarnSense** (`v1.2.0`) on the exact same ultra-lightweight Pure Go stack as MCPSense and BridgeSense—zero WebView2, zero GPU/OpenGL DLLs, zero CMD/console window popups.
- **Native Win32 + GDI+ Desktop App (`harnsense-app.exe`)**: Rebuilt all 4 desktop tabs (**Calibrate**, **Sessions**, **Hermes Brain**, **System**), Dark/Light theme toggle, VS Code-style modern Windows Explorer folder picker (`IFileOpenDialog`), and native Windows System Tray (`Show`, `Calibrate Harnesses`, `Sweep Sekarang`, `Keluar`).
- **Linux Native CLI + Interactive TUI & `.deb` Package**: Added full `linux/amd64` static binary (`harnsense`) with interactive terminal dashboard (`harnsense tui`), `.deb` package (`harnsense_1.2.0_amd64.deb`), and `install-linux.sh` / `uninstall-linux.sh`.
- **100% Drop-In Data & Feature Parity**: Preserves exact SQLite WAL + FTS5 + 384-dim `event_vectors` (`hub.db`) schema, RRF hybrid search (`k=60`), 11-rule secret redaction, Zstd raw-blob rehydration, 3-stage topic classifier, Hermes Brain (`SOUL.md` manual-only, `USER.md`, `MEMORY.md` + silent local git commit), 6-harness calibration (Junction/Symlink/Env-Var + C: drive bloat audit), and pure stdio JSON-RPC 2.0 MCP server (`memory_search`, `memory_read`, `sessions_list`, `memory_tag`, `memory_remember`).
- **6-Variant Responsive Lustresense Logo Suite**: New HarnSense logo in 6 PNG variants (`color-full`, `white-full`, `black-full`, `color-rounded`, `white-rounded`, `black-rounded`) plus 3 responsive multi-size `.ico` files (`white-full` default for dark Task Manager).
- **NSIS Modern UI2 Windows Installer (`HarnSense-Setup-1.2.0.exe`)**: Publisher `Lustresense`, free directory selection, User PATH integration, silent tray autostart, and clean uninstaller that removes both `HarnSense-Sweep` and legacy `HARN-Sweep` scheduled tasks while preserving `hub.db` and `brain/`.
