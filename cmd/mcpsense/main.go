package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/lustresense/mcpsense/assets"
	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/tray"
	"github.com/lustresense/mcpsense/internal/winutil"
)

func uiExePath(baseDir string) string {
	return filepath.Join(baseDir, "mcpsense-ui.exe")
}

func findUIProcessIDs() []uint32 {
	var ids []uint32
	hSnap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ids
	}
	defer windows.CloseHandle(hSnap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(hSnap, &pe); err != nil {
		return ids
	}
	for {
		name := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if name == "mcpsense-ui.exe" {
			ids = append(ids, pe.ProcessID)
		}
		if windows.Process32Next(hSnap, &pe) != nil {
			break
		}
	}
	return ids
}

func launchUI(baseDir string) {
	if len(findUIProcessIDs()) > 0 {
		winutil.FocusExistingUI()
		return
	}
	exe := uiExePath(baseDir)
	if _, err := os.Stat(exe); err != nil {
		return
	}
	// Do NOT set HideWindow: true here — it sets STARTUPINFO.wShowWindow = SW_HIDE,
	// which causes Windows to override Gio's first ShowWindow(SW_SHOWNORMAL) and hide the UI!
	cmd := exec.Command(exe)
	cmd.Dir = baseDir
	_ = cmd.Start()
}

func closeUI() {
	if h := winutil.FindWindowByTitle("MCPSense"); h != 0 {
		winutil.RequestClose(h)
		for i := 0; i < 8; i++ {
			time.Sleep(50 * time.Millisecond)
			if len(findUIProcessIDs()) == 0 {
				return
			}
		}
	}
	for _, pid := range findUIProcessIDs() {
		if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); err == nil {
			_ = windows.TerminateProcess(h, 0)
			_ = windows.CloseHandle(h)
		}
	}
}

func toggleUI(baseDir string) {
	if len(findUIProcessIDs()) > 0 {
		if h := winutil.FindWindowByTitle("MCPSense"); h != 0 && !winutil.IsVisible(h) {
			winutil.FocusExistingUI()
			return
		}
		closeUI()
	} else {
		launchUI(baseDir)
	}
}

func main() {
	// Background-only daemon: zero GPU, zero Gio/D3D11, tiny RAM (~10-15 MB).
	debug.SetGCPercent(25)
	debug.SetMemoryLimit(16 << 20)

	hMutex, ok := winutil.AcquireSingleInstance(`Local\MCPSenseDaemon`)
	if !ok {
		// Second launch simply opens/focuses the on-demand UI if user double-clicked mcpsense.exe
		launchUI(config.BaseDir())
		return
	}
	defer func() { _ = windows.CloseHandle(hMutex) }()

	dir := config.BaseDir()
	be := backend.New(dir)

	done := make(chan struct{})
	refreshNow := make(chan bool, 4)

	var trayIcon *tray.Tray
	trayIcon = tray.Start(assets.TrayOKPNG, assets.TrayPendingPNG, assets.TrayLockedPNG, func(ev tray.Event) {
		switch ev {
		case tray.EventToggle:
			toggleUI(dir)
		case tray.EventSnap:
			closeUI()
			time.Sleep(120 * time.Millisecond)
			launchUI(dir)
		case tray.EventCalibrate:
			select {
			case refreshNow <- true:
			default:
			}
		case tray.EventKill:
			go func() {
				_ = be.KillAll("tray-menu")
				select {
				case refreshNow <- false:
				default:
				}
			}()
		case tray.EventUnlock:
			go func() {
				_ = be.UnlockAll("tray-menu")
				select {
				case refreshNow <- false:
				default:
				}
			}()
		case tray.EventQuit:
			closeUI()
			trayIcon.Close()
			close(done)
		}
	})
	defer trayIcon.Close()

	// Lightweight background watcher: monitors Gatekeeper PINs every 2s (zero disk/subprocess),
	// and runs full harness auto-calibrate once every 30s or when manually requested.
	lastPending := 0
	lastLocked := false
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	calTicker := time.NewTicker(30 * time.Second)
	defer calTicker.Stop()

	updateTray := func(pending int, locked bool, autoFocus bool) {
		if pending != lastPending || locked != lastLocked {
			switch {
			case pending > 0:
				trayIcon.SetState("pending", fmt.Sprintf("MCPSense — %d pending PIN approval", pending))
				if pending > lastPending && autoFocus {
					launchUI(dir)
				}
			case locked:
				trayIcon.SetState("locked", "MCPSense — LOCKED")
			default:
				trayIcon.SetState("ok", "MCPSense — Running in background")
			}
			lastPending = pending
			lastLocked = locked
		}
	}

	// Initial pass
	snap := be.Snapshot(false)
	updateTray(snap.PendingTotal(), snap.Locked, snap.AutoFocusPin)
	debug.FreeOSMemory()

	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			p, l, af := be.WatchPINs()
			updateTray(p, l, af)
		case <-calTicker.C:
			s := be.Snapshot(false)
			updateTray(s.PendingTotal(), s.Locked, s.AutoFocusPin)
		case manual := <-refreshNow:
			s := be.Snapshot(manual)
			updateTray(s.PendingTotal(), s.Locked, s.AutoFocusPin)
		}
	}
}
