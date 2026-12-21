//go:build windows

package main

import (
	"context"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/daemon"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/tunnel"
	"devbridge/internal/core/uninstall"
	"devbridge/internal/ui/win32"
	"devbridge/internal/version"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	// Immediately detach CWD from the executable folder so Windows NEVER locks our install/download directory.
	_ = os.Chdir(os.TempDir())
	cfgPath := os.Getenv("DEVBRIDGE_CONFIG")

	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Printf("%s v%s (windows/amd64)\n", version.AppName, version.Version)
			return

		case "--uninstall", "uninstall":
			// Fallback interactive uninstall if run in portable mode
			win32.RunNativeUninstall()
			return

		case "--stop-children":
			tunnel.KillOwnedCloudflared()
			return

		case "--purge-data-only":
			// Invoked silently by NSIS Uninstall.exe when user chooses Clean Purge Total.
			// Safely removes %LOCALAPPDATA%\BridgeSense & strips ONLY # BEGIN..END DEVBRIDGE PATH ROUTE
			// from ~/.cloudflared/config.yml (with .bak) without touching FigCraft or other tunnels.
			_ = uninstall.Run(uninstall.Options{PurgeData: true})
			return

		case "--daemon", "serve":
			// Silent background daemon process (spawned by BridgeSense.exe or Windows Startup)
			d, err := daemon.New(cfgPath)
			if err != nil {
				os.Exit(1)
			}
			ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			if err := d.Start(ctx); err != nil {
				os.Exit(1)
			}
			<-ctx.Done()
			d.Stop()
			return

		case "calibrate":
			cfg, err := config.Load(cfgPath)
			if err != nil {
				os.Exit(1)
			}
			rep := calibrate.Run(cfg, cfgPath)
			asJSON := len(os.Args) >= 3 && os.Args[2] == "--json"
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				_ = enc.Encode(rep)
			} else {
				fmt.Printf("BridgeSense Calibrate v%s - Verdict: %s\n", version.Version, rep.Verdict)
				fmt.Printf("Cloudflare: %s (%s)\n", rep.CloudflareState, rep.TunnelManagement)
				fmt.Printf("Ringkasan : %s\n", rep.Summary)
			}
			if rep.Verdict == calibrate.VerdictBlocked {
				os.Exit(1)
			}
			if rep.Verdict == calibrate.VerdictWarn {
				os.Exit(2)
			}
			return
		}
	}

	// Default double-click mode:
	// 1. Focus existing window if already open
	if win32.FocusExisting() {
		return
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		os.Exit(1)
	}

	// 2. If running in portable mode (no NSIS Uninstall.exe beside BridgeSense.exe),
	// register in Windows Settings -> Apps. When installed via BridgeSense-Setup.exe,
	// NSIS owns the Uninstall.exe and Autostart preferences — never overwrite them!
	if self, err := os.Executable(); err == nil {
		uninstPath := filepath.Join(filepath.Dir(self), "Uninstall.exe")
		if _, statErr := os.Stat(uninstPath); os.IsNotExist(statErr) {
			win32.RegisterWindowsApp()
		}
	}

	// 3. Auto-launch background daemon (--daemon) if not already online
	if _, err := ipc.NewClient(cfg).Status(); err != nil {
		if self, err := os.Executable(); err == nil {
			cmd := exec.Command(self, "--daemon")
			cmd.Dir = os.TempDir()
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
			_ = cmd.Start()
		}
	}

	// 4. Open native Win32 UI
	if err := win32.Run(cfg); err != nil {
		os.Exit(1)
	}
}
