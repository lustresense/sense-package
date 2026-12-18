use crate::config::{now_secs, FigcraftConfig, HarnConfig};
use anyhow::{bail, Result};
use std::path::Path;
use std::process::Command;
use sysinfo::{ProcessesToUpdate, System};

#[cfg(windows)]
use std::os::windows::process::CommandExt;
#[cfg(windows)]
const CREATE_NO_WINDOW: u32 = 0x0800_0000;

#[derive(Debug, Clone, Default)]
pub struct ProcInfo {
    pub pid: u32,
    pub ram_mb: f64,
    pub uptime_secs: u64,
}

#[derive(Debug, Clone, Default)]
pub struct ProcessSnapshot {
    pub figcraft_gatekeeper: Option<ProcInfo>,
    pub figcraft_cli: Option<ProcInfo>,
    pub cloudflared: Option<ProcInfo>,
    pub harn_mcp: Option<ProcInfo>,
    pub harn_app: Option<ProcInfo>,
}

pub fn snapshot_processes() -> ProcessSnapshot {
    let mut sys = System::new();
    sys.refresh_processes(ProcessesToUpdate::All, true);
    let now = now_secs();
    let mut snap = ProcessSnapshot::default();

    for (pid, proc_) in sys.processes() {
        let name = proc_.name().to_string_lossy().to_ascii_lowercase();
        let info = ProcInfo {
            pid: pid.as_u32(),
            ram_mb: (proc_.memory() as f64 / (1024.0 * 1024.0) * 10.0).round() / 10.0,
            uptime_secs: now.saturating_sub(proc_.start_time()),
        };
        match name.as_str() {
            "figcraftgatekeeper.exe" => snap.figcraft_gatekeeper = Some(info),
            "figcraft-cli.exe" => snap.figcraft_cli = Some(info),
            "cloudflared.exe" => snap.cloudflared = Some(info),
            "harn.exe" => snap.harn_mcp = Some(info),
            "harn-app.exe" => snap.harn_app = Some(info),
            _ => {}
        }
    }
    snap
}

pub fn start_figcraft_gatekeeper(cfg: &FigcraftConfig) -> Result<()> {
    let exe = Path::new(&cfg.exe_path);
    if !exe.exists() {
        bail!("FigCraftGatekeeper.exe not found at {}", cfg.exe_path);
    }
    let mut cmd = Command::new(exe);
    cmd.current_dir(&cfg.dir);
    #[cfg(windows)]
    cmd.creation_flags(CREATE_NO_WINDOW);
    cmd.spawn()?;
    Ok(())
}

pub fn stop_process_by_name(image_name: &str) -> Result<()> {
    if !matches!(
        image_name,
        "FigCraftGatekeeper.exe" | "cloudflared.exe" | "harn.exe" | "harn-app.exe"
    ) {
        bail!("Refusing to stop unmanaged process: {}", image_name);
    }
    let mut sys = System::new();
    sys.refresh_processes(ProcessesToUpdate::All, true);
    let target = image_name.to_ascii_lowercase();
    for proc_ in sys.processes().values() {
        if proc_.name().to_string_lossy().to_ascii_lowercase() == target {
            let _ = proc_.kill();
        }
    }
    Ok(())
}

pub fn find_cloudflared() -> Option<String> {
    for candidate in [
        r"C:\Program Files (x86)\cloudflared\cloudflared.exe",
        r"C:\Program Files\cloudflared\cloudflared.exe",
    ] {
        if Path::new(candidate).exists() {
            return Some(candidate.to_string());
        }
    }
    None
}

pub fn start_cloudflared(cfg: &FigcraftConfig) -> Result<()> {
    // Prevent duplicate cloudflared instances
    if snapshot_processes().cloudflared.is_some() {
        return Ok(());
    }
    let Some(exe) = find_cloudflared() else {
        bail!("cloudflared.exe not found");
    };
    let mut cmd = Command::new(exe);
    cmd.args(["tunnel", "run", &cfg.tunnel_name]);
    #[cfg(windows)]
    cmd.creation_flags(CREATE_NO_WINDOW);
    cmd.spawn()?;
    Ok(())
}

pub fn start_harn_companion(cfg: &HarnConfig) -> Result<()> {
    let exe = Path::new(&cfg.companion_exe);
    if !exe.exists() {
        bail!("harn-app.exe not found at {}", cfg.companion_exe);
    }
    let mut cmd = Command::new(exe);
    cmd.arg("--minimized");
    #[cfg(windows)]
    cmd.creation_flags(CREATE_NO_WINDOW);
    cmd.spawn()?;
    Ok(())
}
