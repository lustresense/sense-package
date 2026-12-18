use crate::config::atomic_write_with_backup;
use anyhow::{anyhow, bail, Result};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::fs;
use std::net::{SocketAddr, TcpStream};
use std::path::{Path, PathBuf};
use std::time::Duration;

#[derive(Debug, Clone, Copy)]
pub struct HarnessDef {
    pub id: &'static str,
    pub rel_path: &'static str,
    /// `omp` uses `"enabled": bool`, the others use `"disabled": bool` (absent = enabled).
    pub uses_enabled_flag: bool,
}

pub const HARNESS_DEFS: &[HarnessDef] = &[
    HarnessDef {
        id: "agy-cli",
        rel_path: r".gemini\config\mcp_config.json",
        uses_enabled_flag: false,
    },
    HarnessDef {
        id: "antigravity-ide",
        rel_path: r".gemini\antigravity\mcp_config.json",
        uses_enabled_flag: false,
    },
    HarnessDef {
        id: "claude-code",
        rel_path: r".claude.json",
        uses_enabled_flag: false,
    },
    HarnessDef {
        id: "cursor",
        rel_path: r".cursor\mcp.json",
        uses_enabled_flag: false,
    },
    HarnessDef {
        id: "omp",
        rel_path: r".omp\agent\mcp.json",
        uses_enabled_flag: true,
    },
];

pub fn user_home() -> PathBuf {
    std::env::var_os("USERPROFILE")
        .or_else(|| std::env::var_os("HOME"))
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from("."))
}

pub fn harness_path(def: &HarnessDef) -> PathBuf {
    user_home().join(def.rel_path)
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExternalMcpDto {
    pub id: String,
    pub name: String,
    pub transport: String,
    pub target: String,
    pub health: String,
    pub risk_tags: Vec<String>,
    pub drift: bool,
    pub has_secret_env: bool,
    pub removable_dir: Option<String>,
    pub harnesses: BTreeMap<String, Option<bool>>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchCandidateDto {
    pub name: String,
    pub path: String,
    pub kind: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HarnessChange {
    pub mcp_id: String,
    pub harness: String,
    pub enabled: Option<bool>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct BackupEntry {
    pub id: String,
    pub label: String,
    pub files: Vec<(String, String)>,
}

pub struct DiscoveryResult {
    pub external_mcps: Vec<ExternalMcpDto>,
    pub owned_harnesses: HashMap<String, BTreeMap<String, Option<bool>>>,
    pub harn_eager: bool,
}

fn display_path(p: &Path) -> String {
    let s = p.to_string_lossy().to_string();
    s.strip_prefix(r"\\?\").unwrap_or(&s).to_string()
}

fn is_owned_server(id: &str) -> bool {
    matches!(id, "harn" | "figcraft-gatekeeper" | "figcraft")
}

/// Resolve an isolated MCP installation folder strictly inside one of `watch_folders`.
/// Never returns system directories, drive roots, or MCPSense/owned folders.
fn resolve_safe_uninstall_dir(entry: &Value, watch_folders: &[String]) -> Option<PathBuf> {
    if watch_folders.is_empty() {
        return None;
    }
    let mut candidate_paths: Vec<PathBuf> = Vec::new();
    if let Some(cwd) = entry.get("cwd").and_then(|v| v.as_str()) {
        candidate_paths.push(PathBuf::from(cwd));
    }
    if let Some(cmd) = entry.get("command").and_then(|v| v.as_str()) {
        candidate_paths.push(PathBuf::from(cmd));
    }
    if let Some(arr) = entry.get("args").and_then(|v| v.as_array()) {
        if let Some(first) = arr.first().and_then(|v| v.as_str()) {
            candidate_paths.push(PathBuf::from(first));
        }
    }

    for wf in watch_folders {
        let Ok(wf_canon) = fs::canonicalize(wf) else { continue };
        for raw_p in &candidate_paths {
            let Ok(p_canon) = fs::canonicalize(raw_p) else { continue };
            if let Ok(rel) = p_canon.strip_prefix(&wf_canon) {
                let Some(first_comp) = rel.components().next() else { continue };
                let folder = wf_canon.join(first_comp.as_os_str());
                let name_lower = first_comp.as_os_str().to_string_lossy().to_ascii_lowercase();
                if matches!(name_lower.as_str(), "mcpsense" | "figcraft-mcp-gatekeeper" | "node_modules") {
                    continue;
                }
                if folder.is_dir() && folder != wf_canon {
                    return Some(folder);
                }
            }
        }
    }
    None
}

/// Shallow depth-1 scan of `watch_folders` for unregistered local MCP projects.
pub fn scan_watch_candidates(watch_folders: &[String], registered_dirs: &BTreeSet<String>) -> Vec<WatchCandidateDto> {
    let mut out = Vec::new();
    for wf in watch_folders {
        let Ok(entries) = fs::read_dir(wf) else { continue };
        for ent in entries.flatten() {
            let path = ent.path();
            if !path.is_dir() {
                continue;
            }
            let name = ent.file_name().to_string_lossy().to_string();
            let lower = name.to_ascii_lowercase();
            // Skip self, owned daemon, and pure skill docs
            if matches!(lower.as_str(), "mcpsense" | "figcraft-mcp-gatekeeper" | "mcp-builder") {
                continue;
            }
            if path.join("SKILL.md").exists() && !path.join("server.json").exists() && !path.join("Cargo.toml").exists() {
                continue;
            }
            let has_server_json = path.join("server.json").exists();
            let has_mcp_json = path.join("mcp.json").exists();
            let is_mcp_named = lower.contains("mcp");
            let has_runtime = path.join("package.json").exists()
                || path.join("pyproject.toml").exists()
                || path.join("Cargo.toml").exists()
                || fs::read_dir(&path)
                    .map(|it| it.flatten().any(|f| f.path().extension().and_then(|e| e.to_str()) == Some("exe")))
                    .unwrap_or(false);
            if !(has_server_json || has_mcp_json || (is_mcp_named && has_runtime)) {
                continue;
            }
            let canon = fs::canonicalize(&path)
                .unwrap_or_else(|_| path.clone())
                .to_string_lossy()
                .to_ascii_lowercase();
            if registered_dirs.contains(&canon) {
                continue;
            }
            let kind = if has_server_json {
                "server.json"
            } else if has_mcp_json {
                "mcp.json"
            } else {
                "folder"
            };
            out.push(WatchCandidateDto {
                name,
                path: path.to_string_lossy().to_string(),
                kind: kind.into(),
            });
        }
    }
    out
}

fn display_name(id: &str) -> String {
    match id {
        "framer" => "Framer".into(),
        "github" => "GitHub".into(),
        "9remote" => "9Remote".into(),
        "realhands" => "RealHands".into(),
        "harn" => "HARN Memory MCP".into(),
        "figcraft-gatekeeper" => "FigCraft Gatekeeper".into(),
        other => other.to_string(),
    }
}

fn classify_risk(id: &str, transport: &str, target: &str) -> Vec<String> {
    let mut tags = Vec::new();
    let lower_id = id.to_ascii_lowercase();
    let lower_target = target.to_ascii_lowercase();
    if lower_id.contains("realhands") || lower_target.contains("computer-use") {
        tags.push("desktop-control".into());
        tags.push("high-risk".into());
    } else if lower_id.contains("framer") || lower_target.contains("mcp-remote") {
        tags.push("remote-oauth".into());
    } else if lower_id.contains("github") {
        tags.push("repo-access".into());
    } else if transport == "http" && (lower_target.contains("127.0.0.1") || lower_target.contains("localhost")) {
        tags.push("local-http".into());
    }
    tags
}

fn detect_transport_and_target(entry: &Value) -> (String, String) {
    if let Some(url) = entry.get("url").and_then(|v| v.as_str()) {
        return ("http".into(), url.to_string());
    }
    let cmd = entry.get("command").and_then(|v| v.as_str()).unwrap_or("");
    let args_str = entry
        .get("args")
        .and_then(|v| v.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|x| x.as_str())
                .collect::<Vec<_>>()
                .join(" ")
        })
        .unwrap_or_default();
    if args_str.contains("mcp-remote") {
        let remote_url = entry
            .get("args")
            .and_then(|v| v.as_array())
            .and_then(|arr| arr.iter().filter_map(|x| x.as_str()).find(|s| s.starts_with("https://")))
            .unwrap_or(cmd);
        return ("http-proxy".into(), remote_url.to_string());
    }
    ("stdio".into(), cmd.to_string())
}

fn entry_enabled(def: &HarnessDef, entry: &Value) -> bool {
    if def.uses_enabled_flag {
        entry.get("enabled").and_then(|v| v.as_bool()).unwrap_or(true)
    } else {
        !entry.get("disabled").and_then(|v| v.as_bool()).unwrap_or(false)
    }
}

fn has_secret_fields(entry: &Value) -> bool {
    let check_obj = |obj: &Map<String, Value>| {
        obj.keys().any(|k| {
            let l = k.to_ascii_lowercase();
            l.contains("token") || l.contains("secret") || l.contains("key") || l.contains("auth") || l.contains("pass")
        })
    };
    entry.get("env").and_then(|v| v.as_object()).is_some_and(check_obj)
        || entry.get("headers").and_then(|v| v.as_object()).is_some_and(check_obj)
}

fn probe_health(transport: &str, target: &str) -> String {
    if target.is_empty() {
        return "unknown".into();
    }
    if transport == "stdio" {
        return if Path::new(target).exists() { "ok" } else { "unreachable" }.into();
    }
    if transport == "http" {
        if let Some(rest) = target.strip_prefix("http://") {
            let host_port = rest.split('/').next().unwrap_or("");
            if let Ok(addr) = host_port.parse::<SocketAddr>() {
                if addr.ip().is_loopback() {
                    return if TcpStream::connect_timeout(&addr, Duration::from_millis(180)).is_ok() {
                        "ok"
                    } else {
                        "unreachable"
                    }
                    .into();
                }
            }
        }
    }
    // Remote HTTPS endpoints are not actively pinged to avoid unnecessary outbound traffic.
    "ok".into()
}

pub fn scan_harnesses(watch_folders: &[String]) -> (DiscoveryResult, Vec<WatchCandidateDto>) {
    let mut external_map: BTreeMap<String, ExternalMcpDto> = BTreeMap::new();
    let mut owned_harnesses: HashMap<String, BTreeMap<String, Option<bool>>> = HashMap::new();
    let mut registered_dirs: BTreeSet<String> = BTreeSet::new();
    let mut harn_eager = false;

    for def in HARNESS_DEFS {
        let path = harness_path(def);
        let Ok(raw) = fs::read_to_string(&path) else { continue };
        let Ok(doc) = serde_json::from_str::<Value>(&raw) else { continue };
        let Some(servers) = doc.get("mcpServers").and_then(|v| v.as_object()) else { continue };

        for (name, entry) in servers {
            let enabled = entry_enabled(def, entry);
            let safe_dir = resolve_safe_uninstall_dir(entry, watch_folders);
            if let Some(ref d) = safe_dir {
                registered_dirs.insert(d.to_string_lossy().to_ascii_lowercase());
            }
            if name == "harn" && def.id == "agy-cli" {
                harn_eager = entry.get("eager").and_then(|v| v.as_bool()).unwrap_or(false);
            }
            if is_owned_server(name) {
                let row = owned_harnesses.entry(name.clone()).or_insert_with(empty_harness_map);
                row.insert(def.id.to_string(), Some(enabled));
                continue;
            }
            let (transport, target) = detect_transport_and_target(entry);
            let rec = external_map.entry(name.clone()).or_insert_with(|| ExternalMcpDto {
                id: name.clone(),
                name: display_name(name),
                risk_tags: classify_risk(name, &transport, &target),
                health: probe_health(&transport, &target),
                transport: transport.clone(),
                target: target.clone(),
                drift: false,
                has_secret_env: false,
                removable_dir: safe_dir.as_ref().map(|d| display_path(d)),
                harnesses: empty_harness_map(),
            });
            if rec.removable_dir.is_none() {
                rec.removable_dir = safe_dir.map(|d| display_path(&d));
            }
            if has_secret_fields(entry) {
                rec.has_secret_env = true;
            }
            rec.harnesses.insert(def.id.to_string(), Some(enabled));
        }
    }

    for rec in external_map.values_mut() {
        let states: Vec<bool> = rec.harnesses.values().filter_map(|v| *v).collect();
        rec.drift = states.iter().any(|&s| s) && states.iter().any(|&s| !s);
    }

    let candidates = scan_watch_candidates(watch_folders, &registered_dirs);
    (
        DiscoveryResult {
            external_mcps: external_map.into_values().collect(),
            owned_harnesses,
            harn_eager,
        },
        candidates,
    )
}

/// Safely uninstall an external MCP from all harness configs (with `.bak` undo snapshot).
/// Optionally deletes its isolated folder ONLY if verified strictly inside `watch_folders`.
pub fn uninstall_external_mcp(
    mcp_id: &str,
    delete_folder: bool,
    watch_folders: &[String],
) -> Result<(usize, Option<String>, BackupEntry)> {
    if is_owned_server(mcp_id) {
        bail!("Refusing to uninstall owned MCP '{}'", mcp_id);
    }

    let mut backup_files: Vec<(String, String)> = Vec::new();
    let mut removed_count = 0usize;
    let mut folder_to_delete: Option<PathBuf> = None;

    for def in HARNESS_DEFS {
        let path = harness_path(def);
        let Ok(original_raw) = fs::read_to_string(&path) else { continue };
        let Ok(mut doc) = serde_json::from_str::<Value>(&original_raw) else { continue };
        let Some(servers) = doc.as_object_mut().and_then(|o| o.get_mut("mcpServers")).and_then(|v| v.as_object_mut()) else {
            continue;
        };
        if let Some(removed_entry) = servers.remove(mcp_id) {
            if folder_to_delete.is_none() {
                folder_to_delete = resolve_safe_uninstall_dir(&removed_entry, watch_folders);
            }
            backup_files.push((path.to_string_lossy().to_string(), original_raw));
            let formatted = serde_json::to_string_pretty(&doc)?;
            atomic_write_with_backup(&path, formatted.as_bytes())?;
            removed_count += 1;
        }
    }

    if removed_count == 0 {
        bail!("MCP '{}' was not found in any harness config", mcp_id);
    }

    let mut deleted_dir: Option<String> = None;
    if delete_folder {
        if let Some(folder) = folder_to_delete {
            fs::remove_dir_all(&folder)?;
            deleted_dir = Some(display_path(&folder));
        }
    }

    let backup = BackupEntry {
        id: format!("bak_{}", crate::config::now_secs()),
        label: format!("uninstall {}", mcp_id),
        files: backup_files,
    };
    Ok((removed_count, deleted_dir, backup))
}

pub fn empty_harness_map() -> BTreeMap<String, Option<bool>> {
    let mut m = BTreeMap::new();
    for def in HARNESS_DEFS {
        m.insert(def.id.to_string(), None);
    }
    m
}

pub fn apply_harness_changes(changes: &[HarnessChange]) -> Result<(usize, BackupEntry)> {
    let mut by_harness: HashMap<String, Vec<&HarnessChange>> = HashMap::new();
    for ch in changes {
        by_harness.entry(ch.harness.clone()).or_default().push(ch);
    }

    // Collect template entries from any harness that currently defines each MCP so we can add missing entries safely.
    let mut templates: HashMap<String, Value> = HashMap::new();
    for def in HARNESS_DEFS {
        let path = harness_path(def);
        if let Ok(raw) = fs::read_to_string(&path) {
            if let Ok(doc) = serde_json::from_str::<Value>(&raw) {
                if let Some(servers) = doc.get("mcpServers").and_then(|v| v.as_object()) {
                    for (k, v) in servers {
                        templates.entry(k.clone()).or_insert_with(|| v.clone());
                    }
                }
            }
        }
    }

    let mut backup_files: Vec<(String, String)> = Vec::new();
    let mut applied = 0usize;

    for (h_id, h_changes) in by_harness {
        let Some(def) = HARNESS_DEFS.iter().find(|d| d.id == h_id) else {
            return Err(anyhow!("Unknown harness id: {}", h_id));
        };
        let path = harness_path(def);
        let original_raw = fs::read_to_string(&path)?;
        let mut doc: Value = serde_json::from_str(&original_raw)?;
        let servers = doc
            .as_object_mut()
            .and_then(|o| o.get_mut("mcpServers"))
            .and_then(|v| v.as_object_mut())
            .ok_or_else(|| anyhow!("mcpServers missing in {}", path.display()))?;

        let mut modified = false;
        for ch in h_changes {
            match ch.enabled {
                None => {
                    if servers.remove(&ch.mcp_id).is_some() {
                        modified = true;
                        applied += 1;
                    }
                }
                Some(en) => {
                    if let Some(entry) = servers.get_mut(&ch.mcp_id).and_then(|v| v.as_object_mut()) {
                        if def.uses_enabled_flag {
                            entry.insert("enabled".into(), Value::Bool(en));
                            entry.remove("disabled");
                        } else {
                            entry.insert("disabled".into(), Value::Bool(!en));
                            entry.remove("enabled");
                        }
                        modified = true;
                        applied += 1;
                    } else if let Some(mut tpl) = templates.get(&ch.mcp_id).cloned() {
                        if let Some(obj) = tpl.as_object_mut() {
                            if def.uses_enabled_flag {
                                obj.insert("enabled".into(), Value::Bool(en));
                                obj.remove("disabled");
                            } else {
                                obj.insert("disabled".into(), Value::Bool(!en));
                                obj.remove("enabled");
                            }
                        }
                        servers.insert(ch.mcp_id.clone(), tpl);
                        modified = true;
                        applied += 1;
                    }
                }
            }
        }

        if modified {
            backup_files.push((path.to_string_lossy().to_string(), original_raw));
            let formatted = serde_json::to_string_pretty(&doc)?;
            atomic_write_with_backup(&path, formatted.as_bytes())?;
        }
    }

    let backup = BackupEntry {
        id: format!("bak_{}", crate::config::now_secs()),
        label: format!("{} change(s)", applied),
        files: backup_files,
    };
    Ok((applied, backup))
}

pub fn restore_backup(entry: &BackupEntry) -> Result<usize> {
    let mut restored = 0usize;
    for (path_str, raw) in &entry.files {
        atomic_write_with_backup(Path::new(path_str), raw.as_bytes())?;
        restored += 1;
    }
    Ok(restored)
}
