package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/lustresense/mcpsense/assets"
	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/tray"
	"github.com/lustresense/mcpsense/internal/ui"
	"github.com/lustresense/mcpsense/internal/winutil"
)

func main() {
	// Keep Go heap tight for a compact background tray utility
	debug.SetGCPercent(20)
	debug.SetMemoryLimit(28 << 20)

	hMutex, ok := winutil.AcquireSingleInstance(`Local\MCPSenseConsole`)
	if !ok {
		return
	}
	defer func() { _ = hMutex }()

	dir := config.BaseDir()
	be := backend.New(dir)
	cfg := be.Config()
	winW := cfg.WindowWidth
	winH := cfg.WindowHeight

	go func() {
		var hwnd atomic.Uintptr
		var w app.Window
		w.Option(
			app.Title("MCPSense"),
			app.Decorated(false),
			app.TopMost(true),
			app.Size(unit.Dp(winW), unit.Dp(winH)),
			app.MinSize(unit.Dp(winW), unit.Dp(winH)),
			app.MaxSize(unit.Dp(winW), unit.Dp(winH)),
		)

		var view *ui.App
		var trayIcon *tray.Tray
		refreshNow := make(chan bool, 4)
		triggerRefresh := func() {
			select {
			case refreshNow <- false:
			default:
			}
		}

		view = ui.New(
			be,
			assets.TrayOKPNG,
			func() { winutil.Hide(hwnd.Load()) },
			func() { winutil.StartDrag(hwnd.Load()) },
			func() { winutil.SnapBottomRight(hwnd.Load(), int32(winW), int32(winH)) },
		)

		// Initial synchronous snapshot so first frame shows live data immediately
		view.SetSnapshot(be.Snapshot(false))

		trayIcon = tray.Start(assets.TrayOKPNG, assets.TrayPendingPNG, assets.TrayLockedPNG, func(ev tray.Event) {
			h := hwnd.Load()
			switch ev {
			case tray.EventToggle:
				if winutil.IsVisible(h) {
					winutil.Hide(h)
				} else {
					winutil.Show(h, int32(winW), int32(winH))
					w.Invalidate()
				}
			case tray.EventSnap:
				winutil.Show(h, int32(winW), int32(winH))
				w.Invalidate()
			case tray.EventCalibrate:
				select {
				case refreshNow <- true:
				default:
				}
			case tray.EventKill:
				go func() {
					_ = be.KillAll("tray-menu")
					triggerRefresh()
				}()
			case tray.EventUnlock:
				go func() {
					_ = be.UnlockAll("tray-menu")
					triggerRefresh()
				}()
			case tray.EventQuit:
				trayIcon.Close()
				os.Exit(0)
			}
		})
		defer trayIcon.Close()

		// Background live poller + auto-calibrate watcher
		go func() {
			var lastPending int
			var lastLocked bool
			ticker := time.NewTicker(1500 * time.Millisecond)
			defer ticker.Stop()
			for {
				manualCal := false
				select {
				case <-ticker.C:
				case manualCal = <-refreshNow:
				}
				snap := be.Snapshot(manualCal)
				view.SetSnapshot(snap)
				pending := snap.PendingTotal()
				if pending != lastPending || snap.Locked != lastLocked {
					switch {
					case pending > 0:
						trayIcon.SetState("pending", fmt.Sprintf("MCPSense — %d pending PIN approval", pending))
						if snap.AutoFocusPin && !winutil.IsVisible(hwnd.Load()) {
							winutil.Show(hwnd.Load(), int32(winW), int32(winH))
						}
					case snap.Locked:
						trayIcon.SetState("locked", "MCPSense — LOCKED")
					default:
						trayIcon.SetState("ok", "MCPSense — Healthy")
					}
					lastPending = pending
					lastLocked = snap.Locked
				}
				w.Invalidate()
			}
		}()

		var ops op.Ops
		styledOnce := false
		for {
			switch e := w.Event().(type) {
			case app.Win32ViewEvent:
				if e.HWND != 0 {
					hwnd.Store(e.HWND)
				}
			case app.FrameEvent:
				gtx := app.NewContext(&ops, e)
				view.Layout(gtx, triggerRefresh)
				e.Frame(gtx.Ops)
				if !styledOnce {
					styledOnce = true
					scale := winutil.DPIScale()
					pw := int32(float32(winW) * scale)
					ph := int32(float32(winH) * scale)
					go func() {
						time.Sleep(120 * time.Millisecond)
						h := hwnd.Load()
						if h == 0 {
							h = winutil.FindWindowByTitle("MCPSense")
							hwnd.Store(h)
						}
						if h != 0 {
							winutil.ApplyBottomRightFrameless(h, pw, ph)
						}
						runtime.GC()
						debug.FreeOSMemory()
					}()
				}
			case app.DestroyEvent:
				trayIcon.Close()
				os.Exit(0)
			}
		}
	}()

	app.Main()
}
