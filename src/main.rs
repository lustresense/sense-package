#![windows_subsystem = "windows"]

mod config;
mod discovery;
mod gatekeeper;
mod logs;
mod processes;

use axum::{
    extract::{Path as AxumPath, Query, Request, State},
    http::{header, HeaderValue, Method, StatusCode},
    middleware::{self, Next},
    response::{Html, IntoResponse, Response},
    routing::{get, post},
    Json, Router,
};
use config::{AppConfig, base_dir, check_autostart_enabled, format_file_size, load_config, now_secs, save_config};
use discovery::{apply_harness_changes, restore_backup, scan_harnesses, uninstall_external_mcp, BackupEntry, HarnessChange, WatchCandidateDto};
use gatekeeper::{fetch_gatekeeper_state, parse_tunnel_rules, post_gatekeeper, read_allowed_env, write_allowed_env};
use logs::{count_file_lines, tail_file_lines_after, LogStore};
use processes::{snapshot_processes, start_cloudflared, start_figcraft_gatekeeper, start_harn_companion, stop_process_by_name};
use rand::RngCore;
use serde::Deserialize;
use serde_json::{json, Value};
use std::collections::{BTreeMap, BTreeSet, VecDeque};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use subtle::ConstantTimeEq;
use tao::{
    dpi::{LogicalPosition, LogicalSize},
    event::{Event, StartCause, WindowEvent},
    event_loop::{ControlFlow, EventLoopBuilder, EventLoopProxy},
    platform::windows::{WindowBuilderExtWindows, WindowExtWindows},
    window::WindowBuilder,
};
use tokio::sync::RwLock;
use tray_icon::{
    menu::{Menu, MenuEvent, MenuItem, PredefinedMenuItem},
    Icon, MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent,
};
use wry::{WebContext, WebViewBuilder};

const INDEX_HTML: &str = include_str!("ui/index.html");

#[derive(Debug, Clone)]
enum UserEvent {
    ToggleWindow,
    HideWindow,
    SnapWindow,
    DragWindow,
    TrayState { kind: String, pending: usize },
    MenuAction(String),
}

#[derive(Default, Clone)]
struct CalibrationSnapshot {
    last_run_secs: u64,
    initialized: bool,
    known_ids: BTreeSet<String>,
    broken_ids: BTreeSet<String>,
    unregistered_folders: Vec<WatchCandidateDto>,
    last_added: Vec<String>,
    last_removed: Vec<String>,
}

struct SharedState {
    base_dir: PathBuf,
    start_time: u64,
    csrf_token: String,
    cfg: RwLock<AppConfig>,
    logs: RwLock<LogStore>,
    backups: RwLock<VecDeque<BackupEntry>>,
    last_scan_secs: RwLock<u64>,
    calibration: RwLock<CalibrationSnapshot>,
    tray_proxy: EventLoopProxy<UserEvent>,
    last_pending: RwLock<usize>,
    last_locked: RwLock<bool>,
}

async fn run_calibration_pass(st: &Arc<SharedState>, source: &str) -> Value {
    let watch_folders = st.cfg.read().await.watch_folders.clone();
    let (disc, candidates) = scan_harnesses(&watch_folders);
    let now = now_secs();
    let cur_ids: BTreeSet<String> = disc.external_mcps.iter().map(|m| m.id.clone()).collect();
    let cur_broken: BTreeSet<String> = disc
        .external_mcps
        .iter()
        .filter(|m| m.health == "unreachable")
        .map(|m| m.id.clone())
        .collect();

    let mut added = Vec::new();
    let mut removed = Vec::new();
    {
        let mut cal = st.calibration.write().await;
        if cal.initialized {
            added = cur_ids.difference(&cal.known_ids).cloned().collect();
            removed = cal.known_ids.difference(&cur_ids).cloned().collect();
        }
        cal.initialized = true;
        cal.last_run_secs = now;
        cal.known_ids = cur_ids;
        cal.broken_ids = cur_broken.clone();
        cal.unregistered_folders = candidates.clone();
        if !added.is_empty() || !removed.is_empty() || source != "auto-watcher" {
            cal.last_added = added.clone();
            cal.last_removed = removed.clone();
        }
    }
    *st.last_scan_secs.write().await = now;

    if !added.is_empty() {
        st.logs.write().await.push_audit(
            "calibrate",
            "CALIBRATE_ADDED",
            source,
            &format!("Detected new MCP(s): {}", added.join(", ")),
        );
    }
    if !removed.is_empty() {
        st.logs.write().await.push_audit(
            "calibrate",
            "CALIBRATE_REMOVED",
            source,
            &format!("Removed/uninstalled MCP(s): {}", removed.join(", ")),
        );
    }
    if source != "auto-watcher" {
        st.logs.write().await.push_audit(
            "calibrate",
            "CALIBRATE_RUN",
            source,
            &format!(
                "Added: {} · Removed: {} · Unreachable: {} · Unregistered folders: {}",
                added.len(),
                removed.len(),
                cur_broken.len(),
                candidates.len()
            ),
        );
    }

    json!({
        "ok": true,
        "added": added,
        "removed": removed,
        "broken_count": cur_broken.len(),
        "unregistered_folders": candidates.len(),
        "last_run_secs": now
    })
}

fn generate_hex_token() -> String {
    let mut bytes = [0u8; 32];
    rand::rng().fill_bytes(&mut bytes);
    let mut out = String::with_capacity(64);
    for b in bytes {
        out.push_str(&format!("{:02x}", b));
    }
    out
}

fn log_fatal(base: &Path, msg: &str) {
    let log_dir = base.join("logs");
    let _ = std::fs::create_dir_all(&log_dir);
    let path = log_dir.join("mcpsense.err.log");
    let line = format!("[{}] {}\n", now_secs(), msg);
    let _ = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)
        .and_then(|mut f| std::io::Write::write_all(&mut f, line.as_bytes()));
}

fn acquire_single_instance_socket(port: u16) -> Option<std::net::TcpListener> {
    std::net::TcpListener::bind(("127.0.0.1", port)).ok()
}

#[cfg(windows)]
fn compute_bottom_right_position(width: i32, height: i32) -> (i32, i32) {
    use windows_sys::Win32::Foundation::RECT;
    use windows_sys::Win32::UI::WindowsAndMessaging::{SystemParametersInfoW, SPI_GETWORKAREA};
    let mut rect = RECT { left: 0, top: 0, right: 1920, bottom: 1080 };
    unsafe {
        SystemParametersInfoW(SPI_GETWORKAREA, 0, &mut rect as *mut _ as *mut _, 0);
    }
    let margin_x = 16;
    let margin_y = 18;
    let x = (rect.right - width - margin_x).max(rect.left + 8);
    let y = (rect.bottom - height - margin_y).max(rect.top + 8);
    (x, y)
}

#[cfg(windows)]
fn apply_dark_frameless_chrome(hwnd: isize, width: i32, height: i32) {
    use windows_sys::Win32::Graphics::Dwm::{
        DwmSetWindowAttribute, DWMWA_BORDER_COLOR, DWMWA_CAPTION_COLOR,
        DWMWA_USE_IMMERSIVE_DARK_MODE, DWMWA_WINDOW_CORNER_PREFERENCE, DWMWCP_ROUND,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        SetWindowLongPtrW, SetWindowPos, GWL_EXSTYLE, GWL_STYLE, SWP_FRAMECHANGED,
        SWP_NOACTIVATE, SWP_NOZORDER, WS_CLIPCHILDREN, WS_EX_TOOLWINDOW, WS_EX_TOPMOST,
        WS_POPUP, WS_VISIBLE,
    };
    unsafe {
        // Replace tao's non-client thickframe/caption (causes the 8px white frame on Windows 11)
        // with a pure edge-to-edge WS_POPUP window so WebView2 fills 100% of every pixel.
        let popup_style = (WS_POPUP | WS_VISIBLE | WS_CLIPCHILDREN) as isize;
        let _ = SetWindowLongPtrW(hwnd as _, GWL_STYLE, popup_style);
        let ex_style = (WS_EX_TOPMOST | WS_EX_TOOLWINDOW) as isize;
        let _ = SetWindowLongPtrW(hwnd as _, GWL_EXSTYLE, ex_style);

        let dark_mode: u32 = 1;
        let corner_pref: u32 = DWMWCP_ROUND as u32;
        let border_color: u32 = 0x0024_2B28; // BGR dark emerald matching .shell
        let caption_color: u32 = 0x0012_120D;
        let _ = DwmSetWindowAttribute(hwnd as _, DWMWA_USE_IMMERSIVE_DARK_MODE as u32, &dark_mode as *const _ as *const _, 4);
        let _ = DwmSetWindowAttribute(hwnd as _, DWMWA_WINDOW_CORNER_PREFERENCE as u32, &corner_pref as *const _ as *const _, 4);
        let _ = DwmSetWindowAttribute(hwnd as _, DWMWA_BORDER_COLOR as u32, &border_color as *const _ as *const _, 4);
        let _ = DwmSetWindowAttribute(hwnd as _, DWMWA_CAPTION_COLOR as u32, &caption_color as *const _ as *const _, 4);

        let (x, y) = compute_bottom_right_position(width, height);
        let _ = SetWindowPos(
            hwnd as _,
            std::ptr::null_mut(),
            x,
            y,
            width,
            height,
            SWP_FRAMECHANGED | SWP_NOZORDER | SWP_NOACTIVATE,
        );
    }
}

#[cfg(windows)]
fn snap_window_bottom_right(hwnd: isize, width: i32, height: i32) {
    use windows_sys::Win32::Foundation::RECT;
    use windows_sys::Win32::UI::WindowsAndMessaging::{GetWindowRect, SetWindowPos, SWP_NOACTIVATE, SWP_NOSIZE, SWP_NOZORDER};
    let mut cur = RECT { left: 0, top: 0, right: width, bottom: height };
    unsafe {
        let _ = GetWindowRect(hwnd as _, &mut cur);
    }
    let real_w = (cur.right - cur.left).max(width);
    let real_h = (cur.bottom - cur.top).max(height);
    let (x, y) = compute_bottom_right_position(real_w, real_h);
    unsafe {
        let _ = SetWindowPos(hwnd as _, std::ptr::null_mut(), x, y, 0, 0, SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE);
    }
}

const TRAY_ICON_OK: &[u8] = include_bytes!("../assets/tray-ok.rgba");
const TRAY_ICON_PENDING: &[u8] = include_bytes!("../assets/tray-pending.rgba");
const TRAY_ICON_LOCKED: &[u8] = include_bytes!("../assets/tray-locked.rgba");

fn load_tray_icon(rgba: &[u8]) -> Icon {
    Icon::from_rgba(rgba.to_vec(), 32, 32).expect("tray icon")
}

async fn security_middleware(
    State(st): State<Arc<SharedState>>,
    req: Request,
    next: Next,
) -> Response {
    let port = st.cfg.read().await.port;
    let host_ok = req
        .headers()
        .get(header::HOST)
        .and_then(|v| v.to_str().ok())
        .map(|h| h == format!("127.0.0.1:{}", port) || h == format!("localhost:{}", port))
        .unwrap_or(true);
    if !host_ok {
        return (StatusCode::FORBIDDEN, "Invalid Host header").into_response();
    }

    let origin_ok = match req.headers().get(header::ORIGIN).and_then(|v| v.to_str().ok()) {
        None => true,
        Some(orig) => {
            orig == format!("http://127.0.0.1:{}", port) || orig == format!("http://localhost:{}", port)
        }
    };
    if !origin_ok {
        return (StatusCode::FORBIDDEN, "Cross-origin request blocked").into_response();
    }

    if req.method() == Method::POST {
        let supplied = req
            .headers()
            .get("x-mcpsense-token")
            .and_then(|v| v.to_str().ok())
            .unwrap_or("");
        let valid: bool = supplied.as_bytes().ct_eq(st.csrf_token.as_bytes()).into();
        if !valid {
            return (
                StatusCode::UNAUTHORIZED,
                Json(json!({ "error": "Invalid local session token" })),
            )
                .into_response();
        }
    }

    let mut resp = next.run(req).await;
    let hdrs = resp.headers_mut();
    hdrs.insert(header::X_CONTENT_TYPE_OPTIONS, HeaderValue::from_static("nosniff"));
    hdrs.insert(header::X_FRAME_OPTIONS, HeaderValue::from_static("DENY"));
    hdrs.insert(
        header::CACHE_CONTROL,
        HeaderValue::from_static("no-store, max-age=0"),
    );
    resp
}

async fn serve_index(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let html = INDEX_HTML.replace("%%MCPSENSE_TOKEN%%", &st.csrf_token);
    Html(html)
}

async fn api_state(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let cfg = st.cfg.read().await.clone();
    let procs = snapshot_processes();
    let (disc, candidates) = scan_harnesses(&cfg.watch_folders);
    let gk_state = fetch_gatekeeper_state(&cfg.figcraft.admin_url).await;
    let gk_alive = gk_state.is_some() || procs.figcraft_gatekeeper.is_some();

    let (locked, approval_mode, idle_lock_minutes, session_ttl_minutes, public_url, fig_child_running, sessions, pending_oauth, pending_calls) =
        if let Some(ref s) = gk_state {
            let locked = s.get("locked").and_then(|v| v.as_bool()).unwrap_or(false);
            let mode = s.get("approval_mode").and_then(|v| v.as_str()).unwrap_or("per_chat").to_string();
            let idle = s.get("idle_lock_minutes").and_then(|v| v.as_u64()).unwrap_or(15);
            let ttl = s.get("session_ttl_minutes").and_then(|v| v.as_u64()).unwrap_or(30);
            let pub_u = s.get("public_url").and_then(|v| v.as_str()).unwrap_or("").to_string();
            let child = s.get("figcraft_running").and_then(|v| v.as_bool()).unwrap_or(false);
            let sess = s.get("sessions").cloned().unwrap_or_else(|| json!([]));
            let oa = s.get("pending_oauth").and_then(|v| v.as_array()).map(|arr| {
                arr.iter().map(|x| {
                    let mut o = x.clone();
                    if let Some(obj) = o.as_object_mut() {
                        obj.insert("source_mcp".into(), json!("figcraft-gatekeeper"));
                    }
                    o
                }).collect::<Vec<_>>()
            }).unwrap_or_default();
            let pc = s.get("pending_calls").and_then(|v| v.as_array()).map(|arr| {
                arr.iter().map(|x| {
                    let mut o = x.clone();
                    if let Some(obj) = o.as_object_mut() {
                        obj.insert("source_mcp".into(), json!("figcraft-gatekeeper"));
                    }
                    o
                }).collect::<Vec<_>>()
            }).unwrap_or_default();
            (locked, mode, idle, ttl, pub_u, child, sess, oa, pc)
        } else {
            (false, "per_chat".into(), 15, 30, String::new(), procs.figcraft_cli.is_some(), json!([]), Vec::new(), Vec::new())
        };

    // Update tray icon whenever pending count OR locked state changes
    let pending_total = pending_oauth.len() + pending_calls.len();
    {
        let mut last_p = st.last_pending.write().await;
        let mut last_l = st.last_locked.write().await;
        if pending_total != *last_p || locked != *last_l {
            if pending_total > 0 {
                let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "pending".into(), pending: pending_total });
            } else if locked {
                let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "locked".into(), pending: 0 });
            } else {
                let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "ok".into(), pending: 0 });
            }
            *last_p = pending_total;
            *last_l = locked;
        }
    }

    let fc_env = read_allowed_env(&cfg.figcraft.env_file);
    let (tunnel_id, rules) = parse_tunnel_rules(&cfg.figcraft, cfg.port, gk_alive);
    let backup_count = st.backups.read().await.len();
    let harn_harnesses = disc.owned_harnesses.get("harn").cloned().unwrap_or_else(discovery::empty_harness_map);

    let owned_mcps = json!([
        {
            "id": "figcraft-gatekeeper",
            "name": "FigCraft Gatekeeper",
            "status": if !gk_alive { "stopped" } else if locked { "locked" } else { "running" },
            "pid": procs.figcraft_gatekeeper.as_ref().map(|p| p.pid),
            "ram_mb": procs.figcraft_gatekeeper.as_ref().map(|p| p.ram_mb),
            "uptime_secs": procs.figcraft_gatekeeper.as_ref().map(|p| p.uptime_secs).unwrap_or(0),
            "public_url": if public_url.is_empty() { String::new() } else { format!("{}/mcp", public_url.trim_end_matches('/')) },
            "local_port": cfg.figcraft.local_port,
            "admin_port": cfg.figcraft.admin_port,
            "approval_mode": approval_mode,
            "idle_lock_minutes": idle_lock_minutes,
            "session_ttl_minutes": session_ttl_minutes,
            "child_running": fig_child_running,
            "locked": locked,
            "auto_start": true,
            "sessions": sessions,
            "env": fc_env
        },
        {
            "id": "harn",
            "name": "HARN Memory MCP",
            "status": if procs.harn_mcp.is_some() || procs.harn_app.is_some() { "running" } else { "stopped" },
            "pid": procs.harn_mcp.as_ref().map(|p| p.pid).or_else(|| procs.harn_app.as_ref().map(|p| p.pid)),
            "ram_mb": procs.harn_mcp.as_ref().map(|p| p.ram_mb).or_else(|| procs.harn_app.as_ref().map(|p| p.ram_mb)),
            "uptime_secs": procs.harn_mcp.as_ref().map(|p| p.uptime_secs).unwrap_or(0),
            "transport": "stdio",
            "command": format!("{} mcp", cfg.harn.exe_path),
            "data_dir": cfg.harn.data_dir,
            "db_path": format_file_size(Path::new(&cfg.harn.db_path)),
            "eager_mode": disc.harn_eager,
            "companion_running": procs.harn_app.is_some(),
            "auto_start": false,
            "locked": false,
            "sessions": [],
            "harnesses": harn_harnesses
        }
    ]);

    let cal_snap = st.calibration.read().await.clone();

    Json(json!({
        "hub": {
            "locked": locked,
            "port": cfg.port,
            "uptime_secs": now_secs().saturating_sub(st.start_time),
            "sound_muted": cfg.sound_muted,
            "autostart": check_autostart_enabled(),
            "auto_focus_pin": cfg.auto_focus_pin,
            "log_buffer_size": cfg.log_buffer_size,
            "watch_folders": cfg.watch_folders,
            "backup_count": backup_count,
            "last_scan_secs": *st.last_scan_secs.read().await
        },
        "calibration": {
            "last_run_secs": cal_snap.last_run_secs,
            "last_added": cal_snap.last_added,
            "last_removed": cal_snap.last_removed,
            "broken_count": cal_snap.broken_ids.len(),
            "unregistered_folders": candidates
        },
        "pending_oauth": pending_oauth,
        "pending_calls": pending_calls,
        "owned_mcps": owned_mcps,
        "external_mcps": disc.external_mcps,
        "tunnel": {
            "running": procs.cloudflared.is_some(),
            "pid": procs.cloudflared.as_ref().map(|p| p.pid),
            "uptime_secs": procs.cloudflared.as_ref().map(|p| p.uptime_secs).unwrap_or(0),
            "tunnel_id": tunnel_id.unwrap_or_default(),
            "config_path": cfg.figcraft.tunnel_config,
            "rules": rules
        }
    }))
}

async fn api_kill(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let url = st.cfg.read().await.figcraft.admin_url.clone();
    match post_gatekeeper(&url, "/api/kill", &json!({})).await {
        Ok(v) => {
            st.logs.write().await.push_audit("hub", "KILL_SWITCH", "local-user", "Locked FigCraft Gatekeeper & revoked sessions");
            let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "locked".into(), pending: 0 });
            (StatusCode::OK, Json(v))
        }
        Err(e) => (StatusCode::BAD_GATEWAY, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_unlock(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let url = st.cfg.read().await.figcraft.admin_url.clone();
    match post_gatekeeper(&url, "/api/unlock", &json!({})).await {
        Ok(v) => {
            st.logs.write().await.push_audit("hub", "UNLOCK_ALL", "local-user", "Unlocked FigCraft Gatekeeper");
            let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "ok".into(), pending: 0 });
            (StatusCode::OK, Json(v))
        }
        Err(e) => (StatusCode::BAD_GATEWAY, Json(json!({ "error": e.to_string() }))),
    }
}

#[derive(Deserialize)]
struct OAuthDecideReq {
    source_mcp: Option<String>,
    id: String,
    allow: bool,
}

async fn api_oauth_decide(State(st): State<Arc<SharedState>>, Json(req): Json<OAuthDecideReq>) -> impl IntoResponse {
    let url = st.cfg.read().await.figcraft.admin_url.clone();
    match post_gatekeeper(&url, "/api/oauth/decide", &json!({ "id": req.id, "allow": req.allow })).await {
        Ok(v) => {
            st.logs.write().await.push_audit(
                req.source_mcp.as_deref().unwrap_or("figcraft-gatekeeper"),
                if req.allow { "OAUTH_ALLOW" } else { "OAUTH_DENY" },
                "local-user",
                &format!("OAuth request {} -> {}", req.id, req.allow),
            );
            (StatusCode::OK, Json(v))
        }
        Err(e) => (StatusCode::BAD_GATEWAY, Json(json!({ "error": e.to_string() }))),
    }
}

#[derive(Deserialize)]
struct CallDecideReq {
    source_mcp: Option<String>,
    id: String,
    decision: String,
}

async fn api_call_decide(State(st): State<Arc<SharedState>>, Json(req): Json<CallDecideReq>) -> impl IntoResponse {
    if !matches!(req.decision.as_str(), "session" | "once" | "deny") {
        return (StatusCode::BAD_REQUEST, Json(json!({ "error": "Invalid decision" })));
    }
    let url = st.cfg.read().await.figcraft.admin_url.clone();
    match post_gatekeeper(&url, "/api/call/decide", &json!({ "id": req.id, "decision": req.decision })).await {
        Ok(v) => {
            st.logs.write().await.push_audit(
                req.source_mcp.as_deref().unwrap_or("figcraft-gatekeeper"),
                if req.decision == "deny" { "CALL_DENY" } else { "CALL_ALLOW" },
                "local-user",
                &format!("Call {} -> {}", req.id, req.decision),
            );
            (StatusCode::OK, Json(v))
        }
        Err(e) => (StatusCode::BAD_GATEWAY, Json(json!({ "error": e.to_string() }))),
    }
}

#[derive(Deserialize)]
struct SessionReq {
    source_mcp: Option<String>,
    session_id: String,
}

async fn api_session_lock(State(st): State<Arc<SharedState>>, Json(req): Json<SessionReq>) -> impl IntoResponse {
    let url = st.cfg.read().await.figcraft.admin_url.clone();
    match post_gatekeeper(&url, "/api/session/lock", &json!({ "session_id": req.session_id })).await {
        Ok(v) => {
            st.logs.write().await.push_audit(req.source_mcp.as_deref().unwrap_or("figcraft-gatekeeper"), "SESSION_LOCK", &req.session_id, "Locked session");
            (StatusCode::OK, Json(v))
        }
        Err(e) => (StatusCode::BAD_GATEWAY, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_session_revoke(State(st): State<Arc<SharedState>>, Json(req): Json<SessionReq>) -> impl IntoResponse {
    let url = st.cfg.read().await.figcraft.admin_url.clone();
    match post_gatekeeper(&url, "/api/session/revoke", &json!({ "session_id": req.session_id })).await {
        Ok(v) => {
            st.logs.write().await.push_audit(req.source_mcp.as_deref().unwrap_or("figcraft-gatekeeper"), "SESSION_REVOKE", &req.session_id, "Revoked session");
            (StatusCode::OK, Json(v))
        }
        Err(e) => (StatusCode::BAD_GATEWAY, Json(json!({ "error": e.to_string() }))),
    }
}

#[derive(Deserialize)]
struct ActionReq {
    action: String,
}

async fn api_mcp_action(
    State(st): State<Arc<SharedState>>,
    AxumPath(id): AxumPath<String>,
    Json(req): Json<ActionReq>,
) -> impl IntoResponse {
    let cfg = st.cfg.read().await.clone();
    let res = match (id.as_str(), req.action.as_str()) {
        ("figcraft-gatekeeper", "start") => start_figcraft_gatekeeper(&cfg.figcraft),
        ("figcraft-gatekeeper", "stop") => stop_process_by_name("FigCraftGatekeeper.exe"),
        ("figcraft-gatekeeper", "restart") => {
            let _ = stop_process_by_name("FigCraftGatekeeper.exe");
            tokio::time::sleep(std::time::Duration::from_millis(350)).await;
            start_figcraft_gatekeeper(&cfg.figcraft)
        }
        ("figcraft-gatekeeper", "lock") => post_gatekeeper(&cfg.figcraft.admin_url, "/api/kill", &json!({})).await.map(|_| ()),
        ("figcraft-gatekeeper", "unlock") => post_gatekeeper(&cfg.figcraft.admin_url, "/api/unlock", &json!({})).await.map(|_| ()),
        ("harn", "start") => start_harn_companion(&cfg.harn),
        ("harn", "stop") => stop_process_by_name("harn-app.exe"),
        ("harn", "restart") => {
            let _ = stop_process_by_name("harn-app.exe");
            tokio::time::sleep(std::time::Duration::from_millis(350)).await;
            start_harn_companion(&cfg.harn)
        }
        _ => return (StatusCode::BAD_REQUEST, Json(json!({ "error": "Unsupported MCP or action" }))),
    };
    match res {
        Ok(()) => {
            st.logs.write().await.push_audit(&id, &req.action.to_ascii_uppercase(), "local-user", "Executed lifecycle action");
            st.logs.write().await.push_log(&id, "INFO", &format!("Action '{}' executed", req.action));
            (StatusCode::OK, Json(json!({ "ok": true })))
        }
        Err(e) => (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_mcp_config(
    State(st): State<Arc<SharedState>>,
    AxumPath(id): AxumPath<String>,
    Json(payload): Json<Value>,
) -> impl IntoResponse {
    if id == "figcraft-gatekeeper" {
        let mut updates = BTreeMap::new();
        if let Some(obj) = payload.as_object() {
            for (k, v) in obj {
                if let Some(s) = v.as_str() {
                    updates.insert(k.clone(), s.to_string());
                } else {
                    updates.insert(k.clone(), v.to_string());
                }
            }
        }
        {
            let mut cfg = st.cfg.write().await;
            if let Err(e) = write_allowed_env(&cfg.figcraft.env_file, &updates, cfg.port) {
                return (StatusCode::BAD_REQUEST, Json(json!({ "error": e.to_string() })));
            }
            // Keep mcpsense.toml in sync when GATEKEEPER_PORT or ADMIN_PORT is changed
            let mut cfg_changed = false;
            if let Some(p) = updates.get("GATEKEEPER_PORT").and_then(|v| v.parse::<u16>().ok()) {
                cfg.figcraft.local_port = p;
                cfg_changed = true;
            }
            if let Some(p) = updates.get("ADMIN_PORT").and_then(|v| v.parse::<u16>().ok()) {
                cfg.figcraft.admin_port = p;
                cfg.figcraft.admin_url = format!("http://127.0.0.1:{}", p);
                cfg_changed = true;
            }
            if cfg_changed {
                let _ = save_config(&st.base_dir, &cfg);
            }
        }
        let cfg = st.cfg.read().await.clone();
        let _ = stop_process_by_name("FigCraftGatekeeper.exe");
        tokio::time::sleep(std::time::Duration::from_millis(350)).await;
        let _ = start_figcraft_gatekeeper(&cfg.figcraft);
        st.logs.write().await.push_audit("figcraft-gatekeeper", "CONFIG_EDIT", "local-user", "Updated gatekeeper.env (.bak created), synced ports & restarted");
        return (StatusCode::OK, Json(json!({ "ok": true })));
    }
    if id == "harn" {
        let mut cfg = st.cfg.write().await;
        if let Some(dir) = payload.get("data_dir").and_then(|v| v.as_str()) {
            if !dir.trim().is_empty() {
                cfg.harn.data_dir = dir.trim().to_string();
            }
        }
        if let Err(e) = save_config(&st.base_dir, &cfg) {
            return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({ "error": e.to_string() })));
        }
        st.logs.write().await.push_audit("harn", "CONFIG_EDIT", "local-user", "Updated HARN data_dir in mcpsense.toml");
        return (StatusCode::OK, Json(json!({ "ok": true })));
    }
    (StatusCode::BAD_REQUEST, Json(json!({ "error": "Config editing only supported for owned MCPs" })))
}

#[derive(Deserialize)]
struct HarnessApplyReq {
    changes: Vec<HarnessChange>,
}

async fn api_harness_apply(State(st): State<Arc<SharedState>>, Json(req): Json<HarnessApplyReq>) -> impl IntoResponse {
    match apply_harness_changes(&req.changes) {
        Ok((count, backup)) => {
            let mut backups = st.backups.write().await;
            backups.push_front(backup);
            while backups.len() > 5 {
                backups.pop_back();
            }
            st.logs.write().await.push_audit("hub", "HARNESS_SYNC", "local-user", &format!("Applied {} harness change(s) (.bak created)", count));
            (StatusCode::OK, Json(json!({ "ok": true, "applied": count })))
        }
        Err(e) => (StatusCode::BAD_REQUEST, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_harness_undo(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let maybe_bak = st.backups.write().await.pop_front();
    let Some(bak) = maybe_bak else {
        return (StatusCode::BAD_REQUEST, Json(json!({ "error": "No backup available to undo" })));
    };
    match restore_backup(&bak) {
        Ok(restored) => {
            st.logs.write().await.push_audit("hub", "HARNESS_UNDO", "local-user", &format!("Restored {} harness file(s)", restored));
            (StatusCode::OK, Json(json!({ "ok": true, "restored": restored })))
        }
        Err(e) => (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_rescan(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let summary = run_calibration_pass(&st, "manual-rescan").await;
    (StatusCode::OK, Json(summary))
}

async fn api_calibrate(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let summary = run_calibration_pass(&st, "manual-calibrate").await;
    (StatusCode::OK, Json(summary))
}

#[derive(Deserialize)]
struct UninstallReq {
    #[serde(default)]
    delete_folder: bool,
}

async fn api_mcp_uninstall(
    State(st): State<Arc<SharedState>>,
    AxumPath(id): AxumPath<String>,
    Json(req): Json<UninstallReq>,
) -> impl IntoResponse {
    let watch_folders = st.cfg.read().await.watch_folders.clone();
    match uninstall_external_mcp(&id, req.delete_folder, &watch_folders) {
        Ok((removed, deleted_dir, backup)) => {
            let mut backups = st.backups.write().await;
            backups.push_front(backup);
            while backups.len() > 5 {
                backups.pop_back();
            }
            let detail = match &deleted_dir {
                Some(d) => format!("Removed from {} harness(es) & deleted folder {}", removed, d),
                None => format!("Removed from {} harness(es) (.bak created)", removed),
            };
            st.logs.write().await.push_audit(&id, "MCP_UNINSTALL", "local-user", &detail);
            let _ = run_calibration_pass(&st, "post-uninstall").await;
            (StatusCode::OK, Json(json!({ "ok": true, "removed": removed, "deleted_dir": deleted_dir })))
        }
        Err(e) => (StatusCode::BAD_REQUEST, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_tunnel_action(State(st): State<Arc<SharedState>>, Json(req): Json<ActionReq>) -> impl IntoResponse {
    let cfg = st.cfg.read().await.clone();
    let pause_flag = st.base_dir.join("tunnel.paused");
    let res = match req.action.as_str() {
        "start" => {
            let _ = std::fs::remove_file(&pause_flag);
            start_cloudflared(&cfg.figcraft)
        }
        "stop" => {
            let _ = std::fs::write(&pause_flag, "paused by user\n");
            stop_process_by_name("cloudflared.exe")
        }
        "reload" => {
            let _ = std::fs::remove_file(&pause_flag);
            let _ = stop_process_by_name("cloudflared.exe");
            tokio::time::sleep(std::time::Duration::from_millis(350)).await;
            start_cloudflared(&cfg.figcraft)
        }
        _ => return (StatusCode::BAD_REQUEST, Json(json!({ "error": "Unknown tunnel action" }))),
    };
    match res {
        Ok(()) => {
            st.logs.write().await.push_audit("tunnel", &req.action.to_ascii_uppercase(), "local-user", "cloudflared action executed");
            (StatusCode::OK, Json(json!({ "ok": true })))
        }
        Err(e) => (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({ "error": e.to_string() }))),
    }
}

async fn api_hub_settings(State(st): State<Arc<SharedState>>, Json(payload): Json<Value>) -> impl IntoResponse {
    let mut cfg = st.cfg.write().await;
    if let Some(p) = payload.get("port").and_then(|v| v.as_u64()) {
        if (1024..=65535).contains(&p) {
            cfg.port = p as u16;
        }
    }
    if let Some(b) = payload.get("log_buffer_size").and_then(|v| v.as_u64()) {
        cfg.log_buffer_size = (b as usize).clamp(50, 2000);
        st.logs.write().await.set_buffer_limit(cfg.log_buffer_size);
    }
    if let Some(m) = payload.get("sound_muted").and_then(|v| v.as_bool()) {
        cfg.sound_muted = m;
    }
    if let Some(f) = payload.get("auto_focus_pin").and_then(|v| v.as_bool()) {
        cfg.auto_focus_pin = f;
    }
    if let Err(e) = save_config(&st.base_dir, &cfg) {
        return (StatusCode::INTERNAL_SERVER_ERROR, Json(json!({ "error": e.to_string() })));
    }
    (StatusCode::OK, Json(json!({ "ok": true })))
}

#[derive(Deserialize)]
struct LogsQuery {
    mcp: Option<String>,
}

async fn api_logs(State(st): State<Arc<SharedState>>, Query(q): Query<LogsQuery>) -> impl IntoResponse {
    let mcp = q.mcp.unwrap_or_else(|| "figcraft-gatekeeper".into());
    let mut entries: Vec<logs::LogEntry> = Vec::new();
    if mcp == "figcraft-gatekeeper" {
        let cfg = st.cfg.read().await.clone();
        let (skip_out, skip_err) = st.logs.read().await.file_offsets.get(&mcp).copied().unwrap_or((0, 0));
        entries.extend(tail_file_lines_after(&cfg.figcraft.log_out, skip_out, 80, "INFO"));
        entries.extend(tail_file_lines_after(&cfg.figcraft.log_err, skip_err, 40, "WARN"));
    }
    if let Some(mem) = st.logs.read().await.service_logs.get(&mcp) {
        entries.extend(mem.iter().cloned());
    }
    Json(json!({ "entries": entries }))
}

#[derive(Deserialize)]
struct ClearLogsReq {
    mcp: String,
}

async fn api_logs_clear(State(st): State<Arc<SharedState>>, Json(req): Json<ClearLogsReq>) -> impl IntoResponse {
    let cfg = st.cfg.read().await.clone();
    let mut store = st.logs.write().await;
    store.clear_mcp(&req.mcp);
    if req.mcp == "figcraft-gatekeeper" {
        let out_n = count_file_lines(&cfg.figcraft.log_out);
        let err_n = count_file_lines(&cfg.figcraft.log_err);
        store.file_offsets.insert(req.mcp.clone(), (out_n, err_n));
    }
    (StatusCode::OK, Json(json!({ "ok": true })))
}

async fn api_audit(State(st): State<Arc<SharedState>>) -> impl IntoResponse {
    let entries: Vec<logs::AuditEntry> = st.logs.read().await.audit_trail.iter().cloned().collect();
    Json(json!({ "entries": entries }))
}

fn main() {
    let dir = base_dir();
    let _ = std::fs::create_dir_all(dir.join("logs"));
    let panic_dir = dir.clone();
    std::panic::set_hook(Box::new(move |info| {
        log_fatal(&panic_dir, &format!("PANIC: {}", info));
    }));

    let cfg = load_config(&dir);
    let port = cfg.port;
    let Some(std_listener) = acquire_single_instance_socket(port) else {
        return;
    };
    let _ = std_listener.set_nonblocking(true);
    let win_w = cfg.window_width.clamp(460, 720);
    let win_h = cfg.window_height.clamp(560, 860);
    let csrf_token = generate_hex_token();

    let mut initial_logs = LogStore::new(cfg.log_buffer_size);
    initial_logs.push_log("figcraft-gatekeeper", "INFO", "MCPSense attached to Gatekeeper monitor");
    initial_logs.push_log("harn", "INFO", "HARN Memory MCP registered in Owned tier");
    initial_logs.push_audit("hub", "START", "mcpsense", &format!("Console listening on 127.0.0.1:{}", port));

    let event_loop = EventLoopBuilder::<UserEvent>::with_user_event().build();
    let proxy = event_loop.create_proxy();

    let shared = Arc::new(SharedState {
        base_dir: dir.clone(),
        start_time: now_secs(),
        csrf_token,
        cfg: RwLock::new(cfg),
        logs: RwLock::new(initial_logs),
        backups: RwLock::new(VecDeque::new()),
        last_scan_secs: RwLock::new(now_secs()),
        calibration: RwLock::new(CalibrationSnapshot::default()),
        tray_proxy: proxy.clone(),
        last_pending: RwLock::new(0),
        last_locked: RwLock::new(false),
    });

    // Spawn local HTTP server on background tokio runtime bound STRICTLY to 127.0.0.1
    let server_state = shared.clone();
    let server_dir = dir.clone();
    std::thread::spawn(move || {
        let rt = tokio::runtime::Runtime::new().expect("tokio runtime");
        rt.block_on(async move {
            let cal_state = server_state.clone();
            let app = Router::new()
                .route("/", get(serve_index))
                .route("/api/state", get(api_state))
                .route("/api/kill", post(api_kill))
                .route("/api/unlock", post(api_unlock))
                .route("/api/oauth/decide", post(api_oauth_decide))
                .route("/api/call/decide", post(api_call_decide))
                .route("/api/session/lock", post(api_session_lock))
                .route("/api/session/revoke", post(api_session_revoke))
                .route("/api/mcp/{id}/action", post(api_mcp_action))
                .route("/api/mcp/{id}/config", post(api_mcp_config))
                .route("/api/mcp/{id}/uninstall", post(api_mcp_uninstall))
                .route("/api/harness/apply", post(api_harness_apply))
                .route("/api/harness/undo", post(api_harness_undo))
                .route("/api/rescan", post(api_rescan))
                .route("/api/calibrate", post(api_calibrate))
                .route("/api/tunnel/action", post(api_tunnel_action))
                .route("/api/hub/settings", post(api_hub_settings))
                .route("/api/logs", get(api_logs))
                .route("/api/logs/clear", post(api_logs_clear))
                .route("/api/audit", get(api_audit))
                .layer(middleware::from_fn_with_state(server_state.clone(), security_middleware))
                .with_state(server_state);

            // Background auto-calibration watcher (detects newly installed / removed MCPs every 6s)
            tokio::spawn(async move {
                let _ = run_calibration_pass(&cal_state, "auto-watcher").await;
                let mut interval = tokio::time::interval(std::time::Duration::from_secs(6));
                interval.tick().await;
                loop {
                    interval.tick().await;
                    let _ = run_calibration_pass(&cal_state, "auto-watcher").await;
                }
            });

            match tokio::net::TcpListener::from_std(std_listener) {
                Ok(listener) => {
                    if let Err(e) = axum::serve(listener, app).await {
                        log_fatal(&server_dir, &format!("axum serve error: {}", e));
                    }
                }
                Err(e) => {
                    log_fatal(&server_dir, &format!("listener convert 127.0.0.1:{} failed: {}", port, e));
                }
            }
        });
    });

    // Build System Tray
    let tray_menu = Menu::new();
    let item_toggle = MenuItem::with_id("toggle", "Show / Hide MCPSense", true, None);
    let item_snap = MenuItem::with_id("snap", "Snap Bottom-Right", true, None);
    let item_rescan = MenuItem::with_id("rescan", "Calibrate / Rescan MCPs", true, None);
    let item_kill = MenuItem::with_id("kill", "Kill All & Lock", true, None);
    let item_unlock = MenuItem::with_id("unlock", "Unlock All", true, None);
    let item_quit = MenuItem::with_id("quit", "Quit MCPSense (Keep Daemons)", true, None);
    let _ = tray_menu.append_items(&[
        &item_toggle,
        &item_snap,
        &item_rescan,
        &PredefinedMenuItem::separator(),
        &item_kill,
        &item_unlock,
        &PredefinedMenuItem::separator(),
        &item_quit,
    ]);

    let icon_ok = load_tray_icon(TRAY_ICON_OK);
    let icon_pending = load_tray_icon(TRAY_ICON_PENDING);
    let icon_locked = load_tray_icon(TRAY_ICON_LOCKED);

    let tray_icon = TrayIconBuilder::new()
        .with_menu(Box::new(tray_menu))
        .with_menu_on_left_click(false)
        .with_tooltip("MCPSense — Local MCP Console")
        .with_icon(icon_ok.clone())
        .build()
        .expect("tray icon build");

    let proxy_tray = proxy.clone();
    TrayIconEvent::set_event_handler(Some(move |ev: TrayIconEvent| {
        if let TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, .. } = ev {
            let _ = proxy_tray.send_event(UserEvent::ToggleWindow);
        }
    }));

    let proxy_menu = proxy.clone();
    MenuEvent::set_event_handler(Some(move |ev: MenuEvent| {
        let _ = proxy_menu.send_event(UserEvent::MenuAction(ev.id.0.clone()));
    }));

    // Compact bottom-right borderless popup window (NO maximize, NO fullscreen, NO resize)
    #[cfg(windows)]
    let (init_x, init_y) = compute_bottom_right_position(win_w as i32, win_h as i32);
    #[cfg(not(windows))]
    let (init_x, init_y) = (1200, 300);

    let window = WindowBuilder::new()
        .with_title("MCPSense")
        .with_decorations(false)
        .with_undecorated_shadow(false)
        .with_resizable(false)
        .with_maximizable(false)
        .with_minimizable(false)
        .with_always_on_top(true)
        .with_skip_taskbar(true)
        .with_inner_size(LogicalSize::new(win_w as f64, win_h as f64))
        .with_position(LogicalPosition::new(init_x as f64, init_y as f64))
        .with_visible(true)
        .build(&event_loop)
        .expect("build MCPSense window");

    #[cfg(windows)]
    apply_dark_frameless_chrome(window.hwnd(), win_w as i32, win_h as i32);

    // Keep WebView2 user data on E:\ so C:\ stays clean
    let webview_dir = dir.join("webview-data");
    let _ = std::fs::create_dir_all(&webview_dir);
    let mut web_context = WebContext::new(Some(webview_dir));

    let ipc_proxy = proxy.clone();
    let web_url = format!("http://127.0.0.1:{}", port);
    let _webview = WebViewBuilder::with_web_context(&mut web_context)
        .with_url(&web_url)
        .with_background_color((9, 14, 13, 255))
        .with_ipc_handler(move |req| {
            let msg = req.body().trim();
            if msg == "drag" {
                let _ = ipc_proxy.send_event(UserEvent::DragWindow);
            } else if msg == "hide" {
                let _ = ipc_proxy.send_event(UserEvent::HideWindow);
            } else if msg == "snap" {
                let _ = ipc_proxy.send_event(UserEvent::SnapWindow);
            } else if let Some(rest) = msg.strip_prefix("tray_pending:") {
                let n = rest.parse::<usize>().unwrap_or(1);
                let _ = ipc_proxy.send_event(UserEvent::TrayState { kind: "pending".into(), pending: n });
            } else if msg == "tray_locked" {
                let _ = ipc_proxy.send_event(UserEvent::TrayState { kind: "locked".into(), pending: 0 });
            } else if msg == "tray_ok" {
                let _ = ipc_proxy.send_event(UserEvent::TrayState { kind: "ok".into(), pending: 0 });
            }
        })
        .build(&window)
        .expect("build WebView2");

    let shared_ev = shared.clone();
    let mut visible = true;

    event_loop.run(move |event, _, control_flow| {
        *control_flow = ControlFlow::Wait;
        match event {
            Event::NewEvents(StartCause::Init) => {
                window.set_focus();
            }
            Event::WindowEvent { event: WindowEvent::CloseRequested, .. } => {
                visible = false;
                window.set_visible(false);
            }
            Event::UserEvent(ue) => match ue {
                UserEvent::ToggleWindow => {
                    visible = !visible;
                    if visible {
                        #[cfg(windows)]
                        snap_window_bottom_right(window.hwnd(), win_w as i32, win_h as i32);
                        window.set_visible(true);
                        window.set_focus();
                    } else {
                        window.set_visible(false);
                    }
                }
                UserEvent::HideWindow => {
                    visible = false;
                    window.set_visible(false);
                }
                UserEvent::SnapWindow => {
                    #[cfg(windows)]
                    snap_window_bottom_right(window.hwnd(), win_w as i32, win_h as i32);
                }
                UserEvent::DragWindow => {
                    let _ = window.drag_window();
                }
                UserEvent::TrayState { kind, pending } => {
                    match kind.as_str() {
                        "pending" => {
                            let _ = tray_icon.set_icon(Some(icon_pending.clone()));
                            let _ = tray_icon.set_tooltip(Some(format!("MCPSense — {} pending PIN approval", pending)));
                            if let Ok(cfg) = shared_ev.cfg.try_read() {
                                if cfg.auto_focus_pin && !visible {
                                    visible = true;
                                    #[cfg(windows)]
                                    snap_window_bottom_right(window.hwnd(), win_w as i32, win_h as i32);
                                    window.set_visible(true);
                                    window.set_focus();
                                }
                            }
                        }
                        "locked" => {
                            let _ = tray_icon.set_icon(Some(icon_locked.clone()));
                            let _ = tray_icon.set_tooltip(Some("MCPSense — LOCKED"));
                        }
                        _ => {
                            let _ = tray_icon.set_icon(Some(icon_ok.clone()));
                            let _ = tray_icon.set_tooltip(Some("MCPSense — Healthy"));
                        }
                    }
                }
                UserEvent::MenuAction(id) => match id.as_str() {
                    "toggle" => {
                        let _ = proxy.send_event(UserEvent::ToggleWindow);
                    }
                    "snap" => {
                        #[cfg(windows)]
                        snap_window_bottom_right(window.hwnd(), win_w as i32, win_h as i32);
                        visible = true;
                        window.set_visible(true);
                        window.set_focus();
                    }
                    "rescan" => {
                        let st = shared_ev.clone();
                        std::thread::spawn(move || {
                            let rt = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
                            rt.block_on(async move {
                                let _ = run_calibration_pass(&st, "tray-menu").await;
                            });
                        });
                    }
                    "kill" => {
                        let st = shared_ev.clone();
                        std::thread::spawn(move || {
                            let rt = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
                            rt.block_on(async move {
                                let url = st.cfg.read().await.figcraft.admin_url.clone();
                                match post_gatekeeper(&url, "/api/kill", &json!({})).await {
                                    Ok(_) => {
                                        st.logs.write().await.push_audit("hub", "KILL_SWITCH", "tray-menu", "Locked FigCraft Gatekeeper & revoked sessions");
                                        *st.last_locked.write().await = true;
                                        let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "locked".into(), pending: 0 });
                                    }
                                    Err(e) => {
                                        st.logs.write().await.push_log("figcraft-gatekeeper", "ERR", &format!("Tray kill failed: {}", e));
                                    }
                                }
                            });
                        });
                    }
                    "unlock" => {
                        let st = shared_ev.clone();
                        std::thread::spawn(move || {
                            let rt = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
                            rt.block_on(async move {
                                let url = st.cfg.read().await.figcraft.admin_url.clone();
                                match post_gatekeeper(&url, "/api/unlock", &json!({})).await {
                                    Ok(_) => {
                                        st.logs.write().await.push_audit("hub", "UNLOCK_ALL", "tray-menu", "Unlocked FigCraft Gatekeeper");
                                        *st.last_locked.write().await = false;
                                        let _ = st.tray_proxy.send_event(UserEvent::TrayState { kind: "ok".into(), pending: 0 });
                                    }
                                    Err(e) => {
                                        st.logs.write().await.push_log("figcraft-gatekeeper", "ERR", &format!("Tray unlock failed: {}", e));
                                    }
                                }
                            });
                        });
                    }
                    "quit" => {
                        *control_flow = ControlFlow::Exit;
                    }
                    _ => {}
                },
            },
            _ => {}
        }
    });
}
