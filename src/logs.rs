use crate::config::redact_secrets;
use serde::{Deserialize, Serialize};
use std::collections::{HashMap, VecDeque};
use std::fs;
use std::path::Path;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LogEntry {
    pub ts: String,
    pub lvl: String,
    pub msg: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AuditEntry {
    pub ts: String,
    pub mcp: String,
    pub event: String,
    pub actor: String,
    pub detail: String,
}

pub struct LogStore {
    max_per_mcp: usize,
    pub service_logs: HashMap<String, VecDeque<LogEntry>>,
    pub audit_trail: VecDeque<AuditEntry>,
    pub file_offsets: HashMap<String, (usize, usize)>,
}

impl LogStore {
    pub fn new(max_per_mcp: usize) -> Self {
        Self {
            max_per_mcp: max_per_mcp.clamp(50, 2000),
            service_logs: HashMap::new(),
            audit_trail: VecDeque::with_capacity(200),
            file_offsets: HashMap::new(),
        }
    }

    pub fn push_log(&mut self, mcp: &str, lvl: &str, msg: &str) {
        let entry = LogEntry {
            ts: short_clock(),
            lvl: lvl.to_string(),
            msg: redact_secrets(msg),
        };
        let q = self.service_logs.entry(mcp.to_string()).or_default();
        if q.len() >= self.max_per_mcp {
            q.pop_front();
        }
        q.push_back(entry);
    }

    pub fn push_audit(&mut self, mcp: &str, event: &str, actor: &str, detail: &str) {
        let entry = AuditEntry {
            ts: full_stamp(),
            mcp: mcp.to_string(),
            event: event.to_string(),
            actor: actor.to_string(),
            detail: redact_secrets(detail),
        };
        if self.audit_trail.len() >= 250 {
            self.audit_trail.pop_back();
        }
        self.audit_trail.push_front(entry);
    }

    pub fn clear_mcp(&mut self, mcp: &str) {
        self.service_logs.remove(mcp);
    }

    pub fn set_buffer_limit(&mut self, limit: usize) {
        self.max_per_mcp = limit.clamp(50, 2000);
    }
}

pub fn count_file_lines(path: &str) -> usize {
    let Ok(raw) = fs::read_to_string(Path::new(path)) else { return 0 };
    raw.lines().filter(|l| !l.trim().is_empty()).count()
}

pub fn tail_file_lines_after(path: &str, skip_total: usize, max_lines: usize, default_lvl: &str) -> Vec<LogEntry> {
    let p = Path::new(path);
    let Ok(raw) = fs::read_to_string(p) else { return Vec::new() };
    let lines: Vec<&str> = raw.lines().filter(|l| !l.trim().is_empty()).collect();
    if lines.len() <= skip_total {
        return Vec::new();
    }
    let slice = &lines[skip_total..];
    let start = slice.len().saturating_sub(max_lines);
    slice[start..]
        .iter()
        .map(|line| {
            let upper = line.to_ascii_uppercase();
            let lvl = if upper.contains("ERR") || upper.contains("FATAL") || upper.contains("FAIL") {
                "ERR"
            } else if upper.contains("WARN") {
                "WARN"
            } else {
                default_lvl
            };
            LogEntry {
                ts: "--:--:--".into(),
                lvl: lvl.into(),
                msg: redact_secrets(line),
            }
        })
        .collect()
}

fn short_clock() -> String {
    let secs = crate::config::now_secs() % 86400;
    // Display UTC+7 local time (WIB)
    let wib = (secs + 7 * 3600) % 86400;
    format!("{:02}:{:02}:{:02}", wib / 3600, (wib % 3600) / 60, wib % 60)
}

fn full_stamp() -> String {
    format!("today {}", short_clock())
}
