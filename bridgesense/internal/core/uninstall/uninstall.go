package uninstall

import (
	"devbridge/internal/core/procutil"
	"devbridge/internal/core/config"
	"context"
	"devbridge/internal/core/tunnel"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Options struct {
	PurgeData      bool
	ConfigPath     string
	DataDir        string
	SharedCFConfig string
	SkipOSServices bool // used in unit tests
}

type Report struct {
	PurgeData bool     `json:"purge_data"`
	Removed   []string `json:"removed"`
	Kept      []string `json:"kept"`
	Warnings  []string `json:"warnings,omitempty"`
}

// Run performs either a "Keep Data" uninstall (stops daemon & removes startup/Apps registration)
// or a "Clean Purge Total" uninstall (also strips guarded BridgeSense path route from ~/.cloudflared/config.yml
// and deletes all BridgeSense config/token/tunnel data directories).
func Run(opts Options) *Report {
	rep := &Report{
		PurgeData: opts.PurgeData,
		Removed:   make([]string, 0, 8),
		Kept:      make([]string, 0, 4),
		Warnings:  make([]string, 0, 2),
	}

	dataDir := opts.DataDir
	if strings.TrimSpace(dataDir) == "" {
		dataDir = config.DefaultDataDir()
	}
	cfgPath := opts.ConfigPath
	if strings.TrimSpace(cfgPath) == "" {
		cfgPath = filepath.Join(dataDir, "config.json")
	}

	// Read existing config before deleting so we know both shared config.yml and BridgeSense's own managed tunnel ID
	var loadedCfg *config.Config
	if cfg, err := config.Load(cfgPath); err == nil {
		loadedCfg = cfg
	}
	sharedCF := strings.TrimSpace(opts.SharedCFConfig)
	if sharedCF == "" && loadedCfg != nil && loadedCfg.Tunnel.SharedConfigFile != "" {
		sharedCF = loadedCfg.Tunnel.SharedConfigFile
	}
	if sharedCF == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cand := filepath.Join(home, ".cloudflared", "config.yml")
			if _, err := os.Stat(cand); err == nil {
				sharedCF = cand
			}
		}
	}

	// 1. Stop running daemon & remove startup / Windows Apps / Linux systemd registration
	if !opts.SkipOSServices {
		stopOSServices(rep)
	}

	// 2. Always remove IPC token & Unix socket so no stale runtime state lingers
	ipcTok := filepath.Join(dataDir, ".ipc_token")
	if err := os.Remove(ipcTok); err == nil {
		rep.Removed = append(rep.Removed, ipcTok)
	}
	if sock := config.DefaultSocketPath(); sock != "" {
		if err := os.Remove(sock); err == nil {
			rep.Removed = append(rep.Removed, sock)
		}
	}

	if !opts.PurgeData {
		rep.Kept = append(rep.Kept, fmt.Sprintf("Data & config disimpan di %s (siap untuk reinstall)", dataDir))
		if sharedCF != "" {
			rep.Kept = append(rep.Kept, fmt.Sprintf("Config Cloudflare %s tidak disentuh", sharedCF))
		}
		return rep
	}

	// 2b. Clean Purge Total: cleanup & delete BridgeSense's OWN managed Cloudflare Tunnel (never unrelated tunnels!)
	if !opts.SkipOSServices && loadedCfg != nil && strings.TrimSpace(loadedCfg.Tunnel.TunnelID) != "" {
		tunID := strings.TrimSpace(loadedCfg.Tunnel.TunnelID)
		certPath := filepath.Join(dataDir, "tunnels", "cert.pem")
		if _, stErr := os.Stat(certPath); stErr != nil {
			if home, herr := os.UserHomeDir(); herr == nil {
				certPath = filepath.Join(home, ".cloudflared", "cert.pem")
			}
		}
		bin := ""
		if p, err := exec.LookPath("cloudflared"); err == nil {
			bin = p
		} else {
			exeName := "cloudflared"
			if runtime.GOOS == "windows" {
				exeName = "cloudflared.exe"
			}
			for _, cand := range []string{
				filepath.Join(dataDir, "bin", exeName),
				`C:\Program Files\cloudflared\cloudflared.exe`,
				`C:\Program Files (x86)\cloudflared\cloudflared.exe`,
			} {
				if _, stErr := os.Stat(cand); stErr == nil {
					bin = cand
					break
				}
			}
		}
		if bin != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			baseArgs := []string{"tunnel"}
			if _, stErr := os.Stat(certPath); stErr == nil {
				baseArgs = append(baseArgs, "--origincert", certPath)
			}
			cleanupCmd := exec.CommandContext(ctx, bin, append(append([]string{}, baseArgs...), "cleanup", tunID)...)
			procutil.HideWindow(cleanupCmd)
			_ = cleanupCmd.Run()
			delCmd := exec.CommandContext(ctx, bin, append(append([]string{}, baseArgs...), "delete", "-f", tunID)...)
			procutil.HideWindow(delCmd)
			if out, err := delCmd.CombinedOutput(); err == nil {
				rep.Removed = append(rep.Removed, fmt.Sprintf("Tunnel Cloudflare BridgeSense dihapus (%s)", tunID))
			} else {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("gagal hapus tunnel remote %s: %s", tunID, strings.TrimSpace(string(out))))
			}
			cancel()
		}
	}

	// 3. Clean Purge Total: strip ONLY guarded BridgeSense block from shared cloudflared config.yml
	if sharedCF != "" {
		changed, err := tunnel.RemovePathRoute(sharedCF)
		if err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("gagal bersihkan path route di %s: %v", sharedCF, err))
		} else if changed {
			rep.Removed = append(rep.Removed, fmt.Sprintf("Blok BridgeSense path route di %s (rule lama tetap utuh)", sharedCF))
		}
	}

	// 4. Delete BridgeSense data directory completely
	if dataDir != "" && dataDir != "." && dataDir != "/" {
		if _, err := os.Stat(dataDir); err == nil {
			if err := os.RemoveAll(dataDir); err != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("gagal hapus folder data %s: %v", dataDir, err))
			} else {
				rep.Removed = append(rep.Removed, dataDir)
			}
		}
	}

	// On Linux root purge, also clean user's ~/.config/bridgesense if different from /etc/bridgesense
	if runtime.GOOS == "linux" && !opts.SkipOSServices {
		if home, err := os.UserHomeDir(); err == nil {
			userDir := filepath.Join(home, ".config", "bridgesense")
			if userDir != dataDir {
				if _, err := os.Stat(userDir); err == nil {
					if err := os.RemoveAll(userDir); err == nil {
						rep.Removed = append(rep.Removed, userDir)
					}
				}
			}
		}
	}

	return rep
}

func stopOSServices(rep *Report) {
	if tunnel.KillOwnedCloudflared() {
		rep.Removed = append(rep.Removed, "Proses cloudflared milik BridgeSense dihentikan (tunnel lain tetap aman)")
	}
	if runtime.GOOS == "windows" {
		// Kill other BridgeSense.exe instances without killing our own uninstaller PID
		selfPID := strconv.Itoa(os.Getpid())
		tk1 := exec.Command("taskkill", "/F", "/FI", "IMAGENAME eq BridgeSense.exe", "/FI", "PID ne "+selfPID)
		procutil.HideWindow(tk1)
		_ = tk1.Run()
		tk2 := exec.Command("taskkill", "/F", "/IM", "devbridge-ui.exe")
		procutil.HideWindow(tk2)
		_ = tk2.Run()
		tk3 := exec.Command("taskkill", "/F", "/IM", "DevBridge.exe")
		procutil.HideWindow(tk3)
		_ = tk3.Run()
		tk4 := exec.Command("taskkill", "/F", "/IM", "devbridge.exe")
		procutil.HideWindow(tk4)
		_ = tk4.Run()
		rep.Removed = append(rep.Removed, "Proses background BridgeSense dihentikan")

		rd1 := exec.Command("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "BridgeSense", "/f")
		procutil.HideWindow(rd1)
		if err := rd1.Run(); err == nil {
			rep.Removed = append(rep.Removed, `Startup Windows (HKCU\...\Run\BridgeSense)`)
		}
		rd2 := exec.Command("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\BridgeSense`, "/f")
		procutil.HideWindow(rd2)
		if err := rd2.Run(); err == nil {
			rep.Removed = append(rep.Removed, `Entri Windows Settings > Apps (BridgeSense)`)
		}
		return
	}

	if runtime.GOOS == "linux" {
		_ = exec.Command("systemctl", "--user", "disable", "--now", "bridgesense").Run()
		if home, err := os.UserHomeDir(); err == nil {
			userUnit := filepath.Join(home, ".config", "systemd", "user", "devbridge.service")
			if err := os.Remove(userUnit); err == nil {
				rep.Removed = append(rep.Removed, userUnit)
				_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
			}
		}
		_ = exec.Command("systemctl", "disable", "--now", "bridgesense").Run()
		unitPath := "/etc/systemd/system/bridgesense.service"
		if err := os.Remove(unitPath); err == nil {
			rep.Removed = append(rep.Removed, unitPath)
			_ = exec.Command("systemctl", "daemon-reload").Run()
		}
	}
}
