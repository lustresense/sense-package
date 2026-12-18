use crate::config::{atomic_write_with_backup, FigcraftConfig};
use anyhow::{anyhow, bail, Result};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;

const ALLOWED_ENV_KEYS: &[&str] = &[
    "PUBLIC_URL",
    "GATEKEEPER_PORT",
    "ADMIN_PORT",
    "FIGCRAFT_CLI_PATH",
    "FIGCRAFT_ROOT",
    "FIGCRAFT_HEADLESS",
    "APPROVAL_MODE",
    "SESSION_TTL_MINUTES",
    "IDLE_LOCK_MINUTES",
    "APPROVAL_TIMEOUT_SECONDS",
    "RATE_LIMIT_PER_MIN",
    "OAUTH_TOKEN_TTL_SECONDS",
    "ALLOWED_ORIGINS",
];

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TunnelRuleDto {
    pub hostname: String,
    pub path_regex: String,
    pub service: String,
    pub target_ok: bool,
    pub safety: String,
}

fn parse_loopback_host_port(base_url: &str) -> Result<(String, u16)> {
    let rest = base_url
        .strip_prefix("http://")
        .ok_or_else(|| anyhow!("Gatekeeper admin_url must be http:// loopback"))?;
    let host_port = rest.split('/').next().unwrap_or("");
    let (host, port_str) = host_port
        .rsplit_once(':')
        .ok_or_else(|| anyhow!("Missing port in admin_url"))?;
    if host != "127.0.0.1" && host != "localhost" {
        bail!("Refusing non-loopback Gatekeeper target: {}", host);
    }
    let port: u16 = port_str.parse()?;
    Ok((host.to_string(), port))
}

/// Minimal loopback-only HTTP/1.1 client so we don't pull TLS/reqwest just for 127.0.0.1:7790.
async fn loopback_request(
    base_url: &str,
    method: &str,
    path: &str,
    json_body: Option<&Value>,
) -> Result<(u16, String)> {
    let (host, port) = parse_loopback_host_port(base_url)?;
    let addr = format!("{}:{}", host, port);
    let mut stream = tokio::time::timeout(Duration::from_millis(800), TcpStream::connect(&addr))
        .await
        .map_err(|_| anyhow!("connect timeout"))??;

    let body = json_body.map(|v| v.to_string()).unwrap_or_default();
    let req = if body.is_empty() && method == "GET" {
        format!(
            "{} {} HTTP/1.1\r\nHost: {}\r\nConnection: close\r\n\r\n",
            method, path, addr
        )
    } else {
        format!(
            "{} {} HTTP/1.1\r\nHost: {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
            method,
            path,
            addr,
            body.len(),
            body
        )
    };

    tokio::time::timeout(Duration::from_millis(1200), stream.write_all(req.as_bytes())).await??;
    let mut buf = Vec::with_capacity(4096);
    tokio::time::timeout(Duration::from_millis(1500), stream.read_to_end(&mut buf)).await??;

    let text = String::from_utf8_lossy(&buf).into_owned();
    let (head, resp_body) = text
        .split_once("\r\n\r\n")
        .ok_or_else(|| anyhow!("Malformed HTTP response"))?;
    let status = head
        .lines()
        .next()
        .and_then(|l| l.split_whitespace().nth(1))
        .and_then(|c| c.parse::<u16>().ok())
        .unwrap_or(500);

    // Handle simple chunked transfer if returned by axum/hyper
    let body_out = if head.to_ascii_lowercase().contains("transfer-encoding: chunked") {
        decode_chunked(resp_body)
    } else {
        resp_body.to_string()
    };
    Ok((status, body_out))
}

fn decode_chunked(raw: &str) -> String {
    let mut out = String::new();
    let mut rest = raw;
    loop {
        let Some((len_line, after)) = rest.split_once("\r\n") else { break };
        let Ok(len) = usize::from_str_radix(len_line.trim(), 16) else { break };
        if len == 0 || after.len() < len {
            break;
        }
        out.push_str(&after[..len]);
        rest = after[len..].strip_prefix("\r\n").unwrap_or(&after[len..]);
    }
    out
}

pub async fn fetch_gatekeeper_state(admin_url: &str) -> Option<Value> {
    let (status, body) = loopback_request(admin_url, "GET", "/api/state", None).await.ok()?;
    if (200..300).contains(&status) {
        serde_json::from_str(&body).ok()
    } else {
        None
    }
}

pub async fn post_gatekeeper(admin_url: &str, path: &str, payload: &Value) -> Result<Value> {
    let (status, body) = loopback_request(admin_url, "POST", path, Some(payload)).await?;
    if !(200..300).contains(&status) {
        bail!("Gatekeeper {} returned HTTP {}", path, status);
    }
    Ok(serde_json::from_str(&body).unwrap_or_else(|_| serde_json::json!({ "ok": true })))
}

pub fn read_allowed_env(env_path: &str) -> BTreeMap<String, String> {
    let mut map = BTreeMap::new();
    let Ok(raw) = fs::read_to_string(env_path) else { return map };
    for line in raw.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            continue;
        }
        if let Some((k, v)) = trimmed.split_once('=') {
            let key = k.trim();
            if ALLOWED_ENV_KEYS.contains(&key) {
                map.insert(key.to_string(), v.trim().to_string());
            }
        }
    }
    map
}

pub fn write_allowed_env(env_path: &str, updates: &BTreeMap<String, String>, hub_port: u16) -> Result<()> {
    // Safety checks before writing gatekeeper.env
    if let Some(root) = updates.get("FIGCRAFT_ROOT") {
        let norm = root.trim().trim_end_matches(['\\', '/']);
        if norm.len() <= 2 && norm.ends_with(':') {
            bail!("FIGCRAFT_ROOT cannot be a drive root ({})", root);
        }
    }
    let gk_port = updates.get("GATEKEEPER_PORT").and_then(|v| v.parse::<u16>().ok());
    let ad_port = updates.get("ADMIN_PORT").and_then(|v| v.parse::<u16>().ok());
    if let (Some(g), Some(a)) = (gk_port, ad_port) {
        if g == a || g == hub_port || a == hub_port {
            bail!("Ports must be distinct (GATEKEEPER_PORT, ADMIN_PORT, Hub port {})", hub_port);
        }
    }
    if let Some(mode) = updates.get("APPROVAL_MODE") {
        if !matches!(mode.as_str(), "per_chat" | "oauth_once" | "write_guard") {
            bail!("Invalid APPROVAL_MODE: {}", mode);
        }
    }

    let original = fs::read_to_string(env_path).unwrap_or_default();
    let mut seen: Vec<String> = Vec::new();
    let mut out_lines: Vec<String> = Vec::new();

    for line in original.lines() {
        let trimmed = line.trim();
        if !trimmed.is_empty() && !trimmed.starts_with('#') {
            if let Some((k, _)) = trimmed.split_once('=') {
                let key = k.trim();
                if ALLOWED_ENV_KEYS.contains(&key) {
                    if let Some(new_val) = updates.get(key) {
                        let clean = new_val.replace(['\r', '\n'], "");
                        out_lines.push(format!("{}={}", key, clean));
                        seen.push(key.to_string());
                        continue;
                    }
                }
            }
        }
        out_lines.push(line.to_string());
    }

    for (k, v) in updates {
        if ALLOWED_ENV_KEYS.contains(&k.as_str()) && !seen.contains(k) {
            let clean = v.replace(['\r', '\n'], "");
            out_lines.push(format!("{}={}", k, clean));
        }
    }

    let final_text = out_lines.join("\n") + "\n";
    atomic_write_with_backup(Path::new(env_path), final_text.as_bytes())
}

/// Safe line-based parser for cloudflared config.yml ingress rules (no untrusted YAML deserialization).
pub fn parse_tunnel_rules(cfg: &FigcraftConfig, hub_port: u16, gatekeeper_alive: bool) -> (Option<String>, Vec<TunnelRuleDto>) {
    let Ok(raw) = fs::read_to_string(&cfg.tunnel_config) else {
        return (None, Vec::new());
    };

    let mut tunnel_id: Option<String> = None;
    let mut rules = Vec::new();
    let mut in_ingress = false;
    let mut cur_host: Option<String> = None;
    let mut cur_path: Option<String> = None;
    let mut cur_service: Option<String> = None;

    let flush = |host: &mut Option<String>, path: &mut Option<String>, svc: &mut Option<String>, out: &mut Vec<TunnelRuleDto>| {
        if let (Some(h), Some(s)) = (host.take(), svc.take()) {
            let p = path.take().unwrap_or_default();
            let admin_s = format!(":{}", cfg.admin_port);
            let hub_s = format!(":{}", hub_port);
            let safety = if s.ends_with(&admin_s) || s.contains(&format!("{}/", admin_s)) || s.ends_with(&hub_s) || s.contains(&format!("{}/", hub_s)) {
                "blocked_admin"
            } else if !p.is_empty() {
                "path_locked"
            } else {
                "warn_wide"
            };
            let target_ok = if s.contains(&format!(":{}", cfg.local_port)) {
                gatekeeper_alive
            } else {
                false
            };
            out.push(TunnelRuleDto {
                hostname: h,
                path_regex: if p.is_empty() { "(all paths)".into() } else { p },
                service: s,
                target_ok,
                safety: safety.into(),
            });
        } else {
            host.take();
            path.take();
            svc.take();
        }
    };

    for line in raw.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            continue;
        }
        if let Some(val) = trimmed.strip_prefix("tunnel:") {
            tunnel_id = Some(val.trim().to_string());
            continue;
        }
        if trimmed == "ingress:" {
            in_ingress = true;
            continue;
        }
        if !in_ingress {
            continue;
        }
        if let Some(rest) = trimmed.strip_prefix("- ") {
            flush(&mut cur_host, &mut cur_path, &mut cur_service, &mut rules);
            if let Some(h) = rest.strip_prefix("hostname:") {
                cur_host = Some(h.trim().trim_matches('"').to_string());
            } else if let Some(s) = rest.strip_prefix("service:") {
                cur_service = Some(s.trim().trim_matches('"').to_string());
            }
        } else if let Some(h) = trimmed.strip_prefix("hostname:") {
            cur_host = Some(h.trim().trim_matches('"').to_string());
        } else if let Some(p) = trimmed.strip_prefix("path:") {
            cur_path = Some(p.trim().trim_matches('"').to_string());
        } else if let Some(s) = trimmed.strip_prefix("service:") {
            cur_service = Some(s.trim().trim_matches('"').to_string());
        }
    }
    flush(&mut cur_host, &mut cur_path, &mut cur_service, &mut rules);
    (tunnel_id, rules)
}
