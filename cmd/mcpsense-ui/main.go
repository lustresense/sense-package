package main

import (
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"gioui.org/unit"
	"golang.org/x/sys/windows"

	"github.com/lustresense/mcpsense/assets"
	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/ui"
	"github.com/lustresense/mcpsense/internal/winutil"
)

func main() {
	// On-demand Gio UI process: exits cleanly to 0 MB when closed while mcpsense.exe daemon stays alive!
	debug.SetGCPercent(20)
	debug.SetMemoryLimit(28 << 20)

	hMutex, ok := winutil.AcquireSingleInstance(`Local\MCPSenseUI`)
	if !ok {
		winutil.FocusExistingUI()
		return
	}
	defer func() { _ = windows.CloseHandle(hMutex) }()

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

		refreshNow := make(chan bool, 4)
		triggerRefresh := func() {
			select {
			case refreshNow <- false:
			default:
			}
		}

		// Closing/hiding UI exits THIS UI process cleanly — mcpsense.exe background daemon stays running!
		cleanExitUI := func() {
			os.Exit(0)
		}

		view := ui.New(
			be,
			assets.TrayOKPNG,
			cleanExitUI,
			func() { winutil.StartDrag(hwnd.Load()) },
			func() { winutil.SnapBottomRight(hwnd.Load(), int32(winW), int32(winH)) },
		)

		initialSnap := be.Snapshot(false)
		view.SetSnapshot(initialSnap)

		// Background live poller only while UI window is open; skip D3D11 redraw if snapshot unchanged.
		go func() {
			prev := initialSnap
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				manualCal := false
				select {
				case <-ticker.C:
				case manualCal = <-refreshNow:
				}
				next := be.Snapshot(manualCal)
				if manualCal || !reflect.DeepEqual(prev, next) {
					prev = next
					view.SetSnapshot(next)
					w.Invalidate()
				}
			}
		}()

		var ops op.Ops
		var styleOnce sync.Once
		applyWindowStyle := func(delay time.Duration) {
			styleOnce.Do(func() {
				scale := winutil.DPIScale()
				pw := int32(float32(winW) * scale)
				ph := int32(float32(winH) * scale)
				go func() {
					time.Sleep(delay)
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
			})
		}

		// Fallback in case an external launcher started us with SW_HIDE and FrameEvent is delayed.
		go func() {
			time.Sleep(600 * time.Millisecond)
			applyWindowStyle(0)
		}()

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
				applyWindowStyle(100 * time.Millisecond)
			case app.DestroyEvent:
				os.Exit(0)
			}
		}
	}()

	app.Main()
}
