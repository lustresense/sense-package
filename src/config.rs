use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AppConfig {
    #[serde(default = "default_port")]
    pub port: u16,
    #[serde(default)]
    pub sound_muted: bool,
    #[serde(default = "default_true")]
    pub auto_focus_pin: bool,
    #[serde(default = "default_log_buf")]
    pub log_buffer_size: usize,
    #[serde(default = "default_win_w")]
    pub window_width: u32,
    #[serde(default = "default_win_h")]
    pub window_height: u32,
    #[serde(default)]
    pub watch_folders: Vec<String>,
    #[serde(default)]
    pub figcraft: FigcraftConfig,
    #[serde(default)]
    pub harn: HarnConfig,
}

fn default_port() -> u16 { 7780 }
fn default_true() -> bool { true }
fn default_log_buf() -> usize { 500 }
fn default_win_w() -> u32 { 560 }
fn default_win_h() -> u32 { 790 }

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct FigcraftConfig {
    #[serde(default = "default_fc_dir")]
    pub dir: String,
    #[serde(default = "default_fc_env")]
    pub env_file: String,
    #[serde(default = "default_fc_exe")]
    pub exe_path: String,
    #[serde(default = "default_fc_admin_url")]
    pub admin_url: String,
    #[serde(default = "default_fc_local_port")]
    pub local_port: u16,
    #[serde(default = "default_fc_admin_port")]
    pub admin_port: u16,
    #[serde(default = "default_fc_tunnel_name")]
    pub tunnel_name: String,
    #[serde(default = "default_fc_tunnel_cfg")]
    pub tunnel_config: String,
    #[serde(default = "default_fc_log_out")]
    pub log_out: String,
    #[serde(default = "default_fc_log_err")]
    pub log_err: String,
}

fn default_fc_dir() -> String { String::new() }
fn default_fc_env() -> String { String::new() }
fn default_fc_exe() -> String { String::new() }
fn default_fc_admin_url() -> String { "http://127.0.0.1:7790".into() }
fn default_fc_local_port() -> u16 { 7789 }
fn default_fc_admin_port() -> u16 { 7790 }
fn default_fc_tunnel_name() -> String { String::new() }
fn default_fc_tunnel_cfg() -> String {
    let home = std::env::var("USERPROFILE")
        .or_else(|_| std::env::var("HOME"))
        .unwrap_or_else(|_| ".".into());
    format!("{}/.cloudflared/config.yml", home.replace('\\', "/"))
}
fn default_fc_log_out() -> String { String::new() }
fn default_fc_log_err() -> String { String::new() }

impl Default for FigcraftConfig {
    fn default() -> Self {
        Self {
            dir: default_fc_dir(),
            env_file: default_fc_env(),
            exe_path: default_fc_exe(),
            admin_url: default_fc_admin_url(),
            local_port: default_fc_local_port(),
            admin_port: default_fc_admin_port(),
            tunnel_name: default_fc_tunnel_name(),
            tunnel_config: default_fc_tunnel_cfg(),
            log_out: default_fc_log_out(),
            log_err: default_fc_log_err(),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct HarnConfig {
    #[serde(default = "default_harn_exe")]
    pub exe_path: String,
    #[serde(default = "default_harn_companion")]
    pub companion_exe: String,
    #[serde(default = "default_harn_data")]
    pub data_dir: String,
    #[serde(default = "default_harn_db")]
    pub db_path: String,
}

fn default_harn_exe() -> String { "harn.exe".into() }
fn default_harn_companion() -> String { String::new() }
fn default_harn_data() -> String { String::new() }
fn default_harn_db() -> String { String::new() }

impl Default for HarnConfig {
    fn default() -> Self {
        Self {
            exe_path: default_harn_exe(),
            companion_exe: default_harn_companion(),
            data_dir: default_harn_data(),
            db_path: default_harn_db(),
        }
    }
}

impl Default for AppConfig {
    fn default() -> Self {
        Self {
            port: default_port(),
            sound_muted: false,
            auto_focus_pin: true,
            log_buffer_size: default_log_buf(),
            window_width: default_win_w(),
            window_height: default_win_h(),
            watch_folders: Vec::new(),
            figcraft: FigcraftConfig::default(),
            harn: HarnConfig::default(),
        }
    }
}

pub fn base_dir() -> PathBuf {
    if let Ok(exe) = std::env::current_exe() {
        if let Some(parent) = exe.parent() {
            return parent.to_path_buf();
        }
    }
    std::env::current_dir().unwrap_or_else(|_| PathBuf::from("."))
}

pub fn load_config(dir: &Path) -> AppConfig {
    let path = dir.join("mcpsense.toml");
    match fs::read_to_string(&path) {
        Ok(raw) => toml::from_str::<AppConfig>(&raw).unwrap_or_default(),
        Err(_) => AppConfig::default(),
    }
}

pub fn save_config(dir: &Path, cfg: &AppConfig) -> Result<()> {
    let path = dir.join("mcpsense.toml");
    let raw = toml::to_string_pretty(cfg).context("serialize mcpsense.toml")?;
    atomic_write_with_backup(&path, raw.as_bytes())
}

pub fn now_secs() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0)
}

/// Atomically write bytes to `path`, creating `<path>.bak` if the file existed.
pub fn atomic_write_with_backup(path: &Path, contents: &[u8]) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)?;
    }
    if path.exists() {
        let bak = PathBuf::from(format!("{}.bak", path.display()));
        let _ = fs::copy(path, bak);
    }
    let tmp = PathBuf::from(format!("{}.mcpsense.tmp", path.display()));
    fs::write(&tmp, contents).with_context(|| format!("write temp {}", tmp.display()))?;
    if path.exists() {
        // On Windows rename fails over existing file; remove after tmp is safely flushed.
        fs::remove_file(path).with_context(|| format!("replace {}", path.display()))?;
    }
    fs::rename(&tmp, path).with_context(|| format!("rename {} -> {}", tmp.display(), path.display()))?;
    Ok(())
}

/// Lightweight secret redaction for logs, audit details, and argument previews.
pub fn redact_secrets(input: &str) -> String {
    let mut out = input.to_string();
    for marker in ["token", "secret", "password", "api_key", "apikey", "authorization", "cookie"] {
        let lower = out.to_ascii_lowercase();
        let needle = format!("\"{}\"", marker);
        let mut search_from = 0usize;
        while let Some(rel) = lower[search_from..].find(&needle) {
            let key_start = search_from + rel;
            let after_key = key_start + needle.len();
            if let Some(colon_rel) = out[after_key..].find(':') {
                let val_start_ws = after_key + colon_rel + 1;
                let trimmed_offset = out[val_start_ws..].len() - out[val_start_ws..].trim_start().len();
                let val_start = val_start_ws + trimmed_offset;
                if out.as_bytes().get(val_start) == Some(&b'"') {
                    if let Some(end_rel) = out[val_start + 1..].find('"') {
                        let val_end = val_start + 1 + end_rel;
                        out.replace_range(val_start + 1..val_end, "••••••");
                        return redact_secrets_prefixes(&out);
                    }
                }
            }
            search_from = after_key;
            if search_from >= lower.len() {
                break;
            }
        }
    }
    redact_secrets_prefixes(&out)
}

fn redact_secrets_prefixes(input: &str) -> String {
    let prefixes = ["sk-", "ghp_", "gho_", "github_pat_", "xoxb-", "AIza"];
    let mut tokens: Vec<String> = Vec::new();
    for part in input.split_inclusive(|c: char| c.is_whitespace() || c == '"' || c == '\'' || c == ',') {
        let clean = part.trim_end_matches(|c: char| c.is_whitespace() || c == '"' || c == '\'' || c == ',');
        let suffix = &part[clean.len()..];
        if prefixes.iter().any(|p| clean.starts_with(p) && clean.len() > p.len() + 3) {
            tokens.push(format!("••••••{}", suffix));
        } else {
            tokens.push(part.to_string());
        }
    }
    tokens.concat()
}

pub fn format_file_size(path: &Path) -> String {
    match fs::metadata(path) {
        Ok(meta) => {
            let mb = meta.len() as f64 / (1024.0 * 1024.0);
            format!("{} ({:.1} MB)", path.display(), mb)
        }
        Err(_) => format!("{} (not found)", path.display()),
    }
}

pub fn check_autostart_enabled() -> bool {
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        for name in ["MCPSense", "FigCraftMCPGatekeeper"] {
            let out = std::process::Command::new("schtasks")
                .args(["/Query", "/TN", name])
                .creation_flags(CREATE_NO_WINDOW)
                .output();
            if matches!(out, Ok(o) if o.status.success()) {
                return true;
            }
        }
        return false;
    }
    #[cfg(not(windows))]
    {
        false
    }
}
