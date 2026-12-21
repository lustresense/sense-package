//go:build windows

package win32

import (
	"context"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/tunnel"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func (a *App) runInitialCalibrate() {
	rep := calibrate.Run(a.cfg, config.DefaultConfigPath())
	a.mu.Lock()
	a.localCal = rep
	a.mu.Unlock()
	a.notifyUI()
}

func (a *App) runIPCLoop() {
	backoff := 300 * time.Millisecond
	for {
		select {
		case <-a.stopCh:
			return
		default:
		}
		snap, err := a.client.Status()
		if err != nil {
			a.mu.Lock()
			a.snap = nil
			a.mu.Unlock()
			a.notifyUI()
			select {
			case <-a.stopCh:
				return
			case <-time.After(backoff):
			}
			if backoff < 2*time.Second {
				backoff *= 2
				if backoff > 2*time.Second {
					backoff = 2 * time.Second
				}
			}
			continue
		}
		backoff = 300 * time.Millisecond
		a.updateSnap(snap)

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-a.stopCh:
				cancel()
			case <-ctx.Done():
			}
		}()
		_ = a.client.Watch(ctx, func(ev ipc.Event) {
			if ev.Event == "wizard.auth_url" {
				if u, ok := ev.Data["auth_url"].(string); ok && u != "" {
					a.mu.Lock()
					already := a.lastAuthURL == u
					a.lastAuthURL = u
					a.mu.Unlock()
					if !already {
						openURL(u)
					}
				}
			}
			if s, err := a.client.Status(); err == nil {
				a.updateSnap(s)
			}
		})
		cancel()
	}
}

func (a *App) updateSnap(snap *ipc.StatusSnapshot) {
	a.mu.Lock()
	a.snap = snap
	if snap != nil && snap.Calibrate != nil {
		a.localCal = snap.Calibrate
	}
	a.mu.Unlock()
	a.notifyUI()
}

func (a *App) dispatchJob(kind, arg string) {
	select {
	case a.jobCh <- uiJob{kind: kind, arg: arg}:
	default:
	}
}

func (a *App) runJobWorker() {
	for {
		select {
		case <-a.stopCh:
			return
		case job := <-a.jobCh:
			a.executeJob(job)
		}
	}
}

func (a *App) executeJob(job uiJob) {
	switch job.kind {
	case "start_service":
		a.setToast("Menyalakan background service BridgeSense...")
		if err := a.startBackgroundService(); err != nil {
			a.setToast("Gagal menyalakan service: " + err.Error())
			return
		}
		time.Sleep(500 * time.Millisecond)
		if s, err := a.client.Status(); err == nil {
			a.updateSnap(s)
			a.setToast("Service background online.")
		}

	case "calibrate":
		a.setToast("Menjalankan Preflight Calibrate...")
		if rep, err := a.client.Calibrate(); err == nil {
			a.mu.Lock()
			a.localCal = rep
			a.mu.Unlock()
			a.setToast(fmt.Sprintf("Calibrate [%s]: %s", rep.Verdict, rep.Summary))
		} else {
			rep := calibrate.Run(a.cfg, config.DefaultConfigPath())
			a.mu.Lock()
			a.localCal = rep
			a.mu.Unlock()
			a.setToast(fmt.Sprintf("Calibrate [%s]: %s", rep.Verdict, rep.Summary))
		}

	case "toggle_mode":
		a.mu.RLock()
		snap := a.snap
		a.mu.RUnlock()
		if snap == nil {
			return
		}
		next := config.ModeYolo
		if snap.Mode == config.ModeYolo {
			next = config.ModeSafe
		}
		if err := a.client.SetMode(next); err != nil {
			a.setToast("Gagal ubah mode: " + err.Error())
		} else {
			a.setToast("Mode diubah ke " + strings.ToUpper(string(next)))
		}

	case "restart_tunnel":
		a.setToast("Me-restart tunnel Cloudflare...")
		if err := a.client.RestartTunnel(); err != nil {
			a.setToast("Gagal restart tunnel: " + err.Error())
			showMessageBox("Gagal Restart Tunnel", err.Error(), mbOK|0x00000030|mbSetForeground)
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			a.setToast("Tunnel berhasil di-restart dan aktif!")
		}

	case "kill":
		if err := a.client.KillAll(); err != nil {
			a.setToast("Kill Switch error: " + err.Error())
		} else {
			a.setToast("KILL SWITCH AKTIF: semua token dicabut & server lokal dihentikan.")
		}

	case "setup_pick_folder":
		folder := pickFolder(a.hwnd, "Pilih Folder Project Default BridgeSense")
		if folder == "" {
			return
		}
		if err := a.client.UpdateSetup(ipc.SetupConfigRequest{DefaultProject: folder}); err != nil {
			a.cfg.DefaultProject = folder
			a.cfg.AllowedRoots = append([]string{folder}, a.cfg.AllowedRoots...)
			_ = config.Save(config.DefaultConfigPath(), a.cfg)
			a.setToast("Folder project default disimpan: " + folder)
		} else {
			a.setToast("Folder project default diperbarui: " + folder)
		}

	case "ws_add":
		folder := pickFolder(a.hwnd, "Pilih Folder Project (BridgeSense Workspace)")
		if folder == "" {
			return
		}
		if err := a.client.AddWorkspaceFolder(folder, true); err != nil {
			a.setToast("Gagal tambah folder: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			a.setToast("Folder siap pakai ditambahkan & aktif: " + folder)
		}

	case "ws_select":
		if err := a.client.SelectWorkspaceFolder(job.arg); err != nil {
			a.setToast("Gagal pilih folder: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			a.setToast("Folder aktif: " + job.arg)
		}

	case "ws_door_toggle":
		if dc, err := a.client.ToggleDoor(job.arg); err != nil {
			a.setToast("Gagal ubah status pintu: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			if dc.Open {
				a.setToast(fmt.Sprintf("Pintu [%s] DIBUKA — siap dipakai paralel di Gemini!", dc.Name))
			} else {
				a.setToast(fmt.Sprintf("Pintu [%s] DIKUNCI — akses AI ditutup.", dc.Name))
			}
		}

	case "ws_fav":
		if err := a.client.ToggleFavoriteFolder(job.arg); err != nil {
			a.setToast("Gagal ubah favorit: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
		}

	case "ws_del":
		if err := a.client.RemoveWorkspaceFolder(job.arg); err != nil {
			a.setToast("Gagal hapus folder: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
		}

	case "approve_active":
		a.mu.RLock()
		curProj := ""
		if a.snap != nil {
			curProj = a.snap.DefaultProject
		}
		a.mu.RUnlock()
		if _, err := a.client.Approve(job.arg, curProj); err != nil {
			a.setToast("Gagal menyetujui: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			a.setToast("Sesi diizinkan & terhubung ke: " + curProj)
		}

	case "session_rebind":
		folder := pickFolder(a.hwnd, "Pilih Folder Baru untuk Sesi Gemini Ini")
		if folder == "" {
			return
		}
		if err := a.client.RebindSession(job.arg, folder); err != nil {
			a.setToast("Gagal pindah folder sesi: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			a.setToast("Sesi dipindahkan ke: " + folder)
		}

	case "session_revoke":
		if err := a.client.RevokeSession(job.arg); err != nil {
			a.setToast("Gagal memutus sesi: " + err.Error())
		} else {
			if st, serr := a.client.Status(); serr == nil {
				a.updateSnap(st)
			}
			a.setToast("Sesi diputus.")
		}

	case "approve":
		folder := pickFolder(a.hwnd, "Pilih Folder Proyek untuk Sesi MCP")
		if folder == "" {
			return
		}
		if _, err := a.client.Approve(job.arg, folder); err != nil {
			a.setToast("Gagal menyetujui: " + err.Error())
		} else {
			a.setToast("Sesi disetujui untuk folder: " + folder)
		}

	case "deny":
		if err := a.client.Deny(job.arg, "ditolak dari Windows UI"); err != nil {
			a.setToast("Gagal menolak: " + err.Error())
		} else {
			a.setToast("Permintaan koneksi ditolak.")
		}

	case "wiz_start_trial":
		a.setToast("Mengaktifkan Mode Trial (trycloudflare.com)...")
		if err := a.client.WizardStartTrial(); err != nil {
			a.setToast("Gagal aktifkan Trial: " + err.Error())
		} else {
			a.mu.Lock()
			a.wizUI.changingMode = false
			a.mu.Unlock()
			a.setToast("Mode Trial aktif! Tunggu URL trycloudflare.com muncul di Dashboard.")
		}

	case "wiz_provision_path":
		host := a.computedWizardHostname()
		bp := strings.TrimSpace(getEditText(a.editPath))
		if host == "" {
			a.setToast("Isi domain eksisting dulu (mis. app.domainanda.com).")
			return
		}
		a.setToast("Memasang route path " + bp + " di " + host + "...")
		cfgFile := ""
		a.mu.RLock()
		cal := a.localCal
		if cal == nil && a.snap != nil {
			cal = a.snap.Calibrate
		}
		if cal != nil {
			if cf, ok := cal.DomainConfigs[strings.ToLower(host)]; ok {
				cfgFile = cf
			} else if cf, ok := cal.DomainConfigs[host]; ok {
				cfgFile = cf
			} else {
				cfgFile = cal.ExistingConfigPath
			}
		}
		a.mu.RUnlock()
		res, err := a.client.WizardProvisionPath(tunnel.PathRouteRequest{
			Hostname:   host,
			BasePath:   bp,
			ConfigPath: cfgFile,
		})
		if err != nil {
			msg := err.Error()
			a.mu.Lock()
			a.wizUI.pathNote = "Gagal: " + msg
			a.mu.Unlock()
			a.setToast("Gagal pasang path route (cek detail di popup).")
			showMessageBox("Gagal Pasang Path Route", msg, mbOK|0x00000030|mbSetForeground)
			return
		}
		a.mu.Lock()
		a.wizUI.changingMode = false
		a.wizUI.pathNote = "Aktif: " + res.MCPURL
		a.mu.Unlock()
		if st, serr := a.client.Status(); serr == nil {
			a.updateSnap(st)
		}
		a.setToast("Siap! Endpoint MCP: " + res.MCPURL)
		showMessageBox("Route Path Berhasil Dipasang", "Endpoint MCP:\n"+res.MCPURL+"\n\n"+res.Instructions, mbOK|mbIconInformation|mbSetForeground)

	case "wiz_provision":
		host := a.computedWizardHostname()
		if host == "" {
			a.setToast("Isi nama domain / subdomain dulu.")
			return
		}
		a.mu.Lock()
		a.lastAuthURL = ""
		isApex := a.wizUI.tunnelChoice == "apex"
		a.mu.Unlock()
		a.mu.Lock(); a.wizUI.changingMode = false; a.mu.Unlock()
		a.setToast("Memulai auto-provisioning Cloudflare untuk " + host + "...")
		err := a.client.WizardProvisionFixed(tunnel.ProvisionRequest{
			Hostname:  host,
			IsApex:    isApex,
			ForceApex: job.arg == "force",
		})
		if err != nil {
			a.setToast("Wizard error: " + err.Error())
		}

	case "wiz_cancel":
		_ = a.client.WizardCancel()
		a.setToast("Setup tunnel dibatalkan.")

	case "wiz_apply_manual":
		host := a.computedWizardHostname()
		tok := strings.TrimSpace(getEditText(a.editToken))
		if host == "" || tok == "" {
			a.setToast("Isi Hostname dan TUNNEL_TOKEN dulu.")
			return
		}
		if err := a.client.SetTunnel(ipc.TunnelRequest{
			Mode:          config.TunnelFixed,
			FixedHostname: host,
			Token:         tok,
		}); err != nil {
			a.setToast("Gagal simpan token: " + err.Error())
		} else {
			a.setToast("Fixed Tunnel (Token Manual) aktif untuk " + host)
		}

	case "install_cf":
		a.setToast("Mengunduh & memverifikasi SHA-256 cloudflared resmi...")
		if err := a.client.WizardInstallCloudflared(); err != nil {
			a.setToast("Gagal unduh cloudflared: " + err.Error())
		}
	}

	if s, err := a.client.Status(); err == nil {
		a.updateSnap(s)
	}
}

func (a *App) startBackgroundService() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "--daemon")
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd.Start()
}

func (a *App) addTrayIcon(icon uintptr) {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayIcon
	nid.hIcon = icon
	tip, _ := syscall.UTF16FromString("BridgeSense - Remote MCP Control")
	copy(nid.szTip[:], tip)
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (a *App) removeTrayIcon() {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}
