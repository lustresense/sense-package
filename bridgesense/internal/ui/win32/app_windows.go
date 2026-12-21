//go:build windows

package win32

import (
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/version"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

type uiJob struct {
	kind string
	arg  string
}

type App struct {
	headerLogoIcon uintptr
	mu           sync.RWMutex
	hwnd         uintptr
	dpi          uint32
	cfg          *config.Config
	client       *ipc.Client
	snap         *ipc.StatusSnapshot
	localCal     *calibrate.Report
	toast        string
	activeTab    int // 0 = Dashboard, 1 = Setup Wizard
	wizUI        wizardUIState
	lastAuthURL  string
	buttons      []hitButton
	jobCh        chan uiJob
	stopCh       chan struct{}
	editPrefix   uintptr
	editDomain   uintptr
	editToken    uintptr
	editPath     uintptr
	brushInputBg uintptr
	fontTitle    uintptr
	fontBody     uintptr
	fontSmall    uintptr
	fontMono     uintptr
}

var activeApp *App

func FocusExisting() bool {
	cls, _ := syscall.UTF16PtrFromString("BridgeSenseUIWindow")
	h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	if h != 0 {
		procShowWindow.Call(h, swRestore)
		procSetForegroundWindow.Call(h)
		return true
	}
	return false
}

func Run(cfg *config.Config) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	_, _, _ = procSetProcessDpiAwareCtx.Call(^uintptr(3)) // Per-Monitor V2 DPI Aware
	initDPI := getSystemDPI()

	app := &App{
		dpi:    initDPI,
		cfg:    cfg,
		client: ipc.NewClient(cfg),
		wizUI:  wizardUIState{tunnelChoice: ""},
		jobCh:  make(chan uiJob, 16),
		stopCh: make(chan struct{}),
	}
	activeApp = app

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("BridgeSenseUIWindow")
	title, _ := syscall.UTF16PtrFromString(fmt.Sprintf("BridgeSense v%s - Laptop Control", version.Version))
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	// Load responsive BridgeSense icons (white on dark theme/taskbar, black on light, color in dark app header)
	icon := loadResponsiveWindowIcon(hInst, 32)
	iconSm := loadResponsiveWindowIcon(hInst, 16)
	trayIcon := loadResponsiveTrayIcon(hInst)
	app.headerLogoIcon = loadHeaderLogoIcon(hInst, 48)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInst,
		hIcon:         icon,
		hIconSm:       iconSm,
		hCursor:       cursor,
		lpszClassName: clsName,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	winW := dp(880, initDPI)
	winH := dp(800, initDPI)

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow|wsVisible|wsClipChildren,
		cwUseDefault, cwUseDefault, uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed")
	}
	app.hwnd = hwnd
	app.dpi = getWindowDPI(hwnd)
	app.rebuildFonts()
	app.brushInputBg, _, _ = procCreateSolidBrush.Call(colInputBg)

	dark := int32(1)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
	corner := int32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)

	app.createWizardControls(hInst)
	app.addTrayIcon(trayIcon)

	procShowWindow.Call(hwnd, swShow)
	procUpdateWindow.Call(hwnd)

	go app.runInitialCalibrate()
	go app.runJobWorker()
	go app.runIPCLoop()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	close(app.stopCh)
	return nil
}

func (a *App) rebuildFonts() {
	for _, f := range []uintptr{a.fontTitle, a.fontBody, a.fontSmall, a.fontMono} {
		if f != 0 {
			procDeleteObject.Call(f)
		}
	}
	a.fontTitle = createFont(-dp(18, a.dpi), 700, "Segoe UI")
	a.fontBody = createFont(-dp(14, a.dpi), 400, "Segoe UI")
	a.fontSmall = createFont(-dp(12, a.dpi), 600, "Segoe UI")
	a.fontMono = createFont(-dp(13, a.dpi), 400, "Consolas")
	a.applyEditFonts()
}

func (a *App) notifyUI() {
	if a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, wmAppUpdate, 0, 0)
	}
}

func (a *App) setToast(t string) {
	a.mu.Lock()
	a.toast = t
	a.mu.Unlock()
	a.notifyUI()
}
