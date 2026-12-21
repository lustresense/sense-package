//go:build windows

package ui

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/discovery"
	"github.com/lustresense/mcpsense/internal/gdi"
	"github.com/lustresense/mcpsense/internal/winutil"
)

const (
	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsClipChildren = 0x02000000
	wsChild        = 0x40000000
	esLeft         = 0x0000
	esMultiLine    = 0x0004
	esAutoVScroll  = 0x0040
	esAutoHScroll  = 0x0080
	esWantReturn   = 0x1000

	wsExAppWindow = 0x00040000
	wsExTopmost   = 0x00000008

	wmDestroy      = 0x0002
	wmSize         = 0x0005
	wmPaint        = 0x000F
	wmClose        = 0x0010
	wmEraseBkgnd   = 0x0014
	wmSetCursor    = 0x0020
	wmKeyDown      = 0x0100
	wmChar         = 0x0102
	wmCommand      = 0x0111
	wmTimer        = 0x0113
	wmCtlColorEdit = 0x0133
	wmMouseMove    = 0x0200
	wmLButtonDown  = 0x0201
	wmLButtonUp    = 0x0202
	wmMouseWheel   = 0x020A
	wmMouseLeave   = 0x02A3
	wmSetFont      = 0x0030
	wmSetIcon      = 0x0080
	wmAppRefresh   = 0x8001

	emSetCueBanner = 0x1501
	enChange       = 0x0300

	vkEscape = 0x1B
	iconSmall = 0
	iconBig   = 1

	idcArrow = 32512
	idcHand  = 32649

	tmeLeave   = 0x00000002
	timerToast = 1
	timerPIN   = 2

	swHide = 0
	swShow = 5

	fontSans = "Segoe UI"
	fontMono = "Consolas"
	fwNorm   = 400
	fwMed    = 500
	fwSemi   = 600
	fwBold   = 700
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")

	procGetModuleHandleW      = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW      = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW       = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow         = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW        = modUser32.NewProc("DefWindowProcW")
	procGetMessageW           = modUser32.NewProc("GetMessageW")
	procTranslateMessage      = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW      = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage       = modUser32.NewProc("PostQuitMessage")
	procPostMessageW          = modUser32.NewProc("PostMessageW")
	procSendMessageW          = modUser32.NewProc("SendMessageW")
	procInvalidateRect        = modUser32.NewProc("InvalidateRect")
	procBeginPaint            = modUser32.NewProc("BeginPaint")
	procEndPaint              = modUser32.NewProc("EndPaint")
	procGetClientRect         = modUser32.NewProc("GetClientRect")
	procShowWindow            = modUser32.NewProc("ShowWindow")
	procMoveWindow            = modUser32.NewProc("MoveWindow")
	procSetFocus              = modUser32.NewProc("SetFocus")
	procLoadCursorW           = modUser32.NewProc("LoadCursorW")
	procSetCursor             = modUser32.NewProc("SetCursor")
	procTrackMouseEvent       = modUser32.NewProc("TrackMouseEvent")
	procSetTimer              = modUser32.NewProc("SetTimer")
	procKillTimer             = modUser32.NewProc("KillTimer")
	procGetWindowTextLengthW  = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW        = modUser32.NewProc("GetWindowTextW")
	procGetFocus              = modUser32.NewProc("GetFocus")
	procGetDC                 = modUser32.NewProc("GetDC")
	procReleaseDC             = modUser32.NewProc("ReleaseDC")
	procDrawTextW             = modUser32.NewProc("DrawTextW")
	procCreateIconFromResEx   = modUser32.NewProc("CreateIconFromResourceEx")
	procSelectObject          = modGdi32.NewProc("SelectObject")
	procSetTextColor          = modGdi32.NewProc("SetTextColor")
	procSetBkColor            = modGdi32.NewProc("SetBkColor")
	procSetBkMode             = modGdi32.NewProc("SetBkMode")
	procSetWindowLongPtrW     = modUser32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtrW     = modUser32.NewProc("GetWindowLongPtrW")
	procCallWindowProcW       = modUser32.NewProc("CallWindowProcW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     gdi.WinRect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

type trackMouseEv struct {
	cbSize      uint32
	dwFlags     uint32
	hwndTrack   uintptr
	dwHoverTime uint32
}

// Palette matching the dark-emerald MCPSense design tokens.
var (
	colShell     = gdi.RGB(0x0D1212)
	colHeader    = gdi.RGB(0x121817)
	colNav       = gdi.RGB(0x0F1515)
	colFooter    = gdi.RGB(0x0A0E0E)
	colCard      = gdi.RGB(0x161D1C)
	colCardElev  = gdi.RGB(0x1D2624)
	colHero1     = gdi.RGB(0x1E3D31)
	colHero2     = gdi.RGB(0x121E1A)
	colHeroWarn1 = gdi.RGB(0x3D2D13)
	colHeroWarn2 = gdi.RGB(0x1C1812)
	colHeroLock1 = gdi.RGB(0x3D191E)
	colHeroLock2 = gdi.RGB(0x1D1214)
	colInset     = gdi.RGB(0x090E0D)
	colBorder    = gdi.RGB(0x2A3532)
	colBorderStr = gdi.RGB(0x364440)
	colTextPri   = gdi.RGB(0xF3F5F4)
	colTextSec   = gdi.RGB(0xA4B0AA)
	colTextMuted = gdi.RGB(0x707C76)
	colOK        = gdi.RGB(0x4ADE80)
	colOKBg      = gdi.RGB(0x142A1E)
	colOKBdr     = gdi.RGB(0x28563A)
	colWarn      = gdi.RGB(0xFBBF24)
	colWarnBg    = gdi.RGB(0x2C2311)
	colWarnBdr   = gdi.RGB(0x634A19)
	colDanger    = gdi.RGB(0xF87171)
	colDangerBg  = gdi.RGB(0x2D1619)
	colDangerBdr = gdi.RGB(0x65292E)
	colAccent    = gdi.RGB(0x7DD3FC)
	colOverlayBg = gdi.RGBA(0, 0, 0, 185)
	colScroll    = gdi.RGBA(255, 255, 255, 48)
	colNone      = gdi.Color{}
)

type viewID string

const (
	viewOverview viewID = "overview"
	viewMatrix   viewID = "matrix"
	viewTunnel   viewID = "tunnel"
	viewLogs     viewID = "logs"
)

type modalKind string

const (
	modalNone       modalKind = ""
	modalInspect    modalKind = "inspect"
	modalUninstall  modalKind = "uninstall"
	modalConfig     modalKind = "config"
	modalHub        modalKind = "hub"
	modalRegister   modalKind = "register"
	modalExtEdit    modalKind = "extedit"
	modalDiff       modalKind = "diff"
	modalWrap       modalKind = "wrap"
	modalTunnelRule modalKind = "tunrule"
	modalCalibrate  modalKind = "calibrate"
)

type hitbox struct {
	id string
	rc gdi.WinRect
}

type App struct {
	be      *backend.Backend
	logoPNG []byte
	logoImg uintptr
	winW    int32
	winH    int32
	scale   float32

	hwnd        uintptr
	searchHWND  uintptr
	searchBrush uintptr
	origEditWP  uintptr
	searchRect  gdi.WinRect
	searchShown bool
	surf        *gdi.Surface

	curArrow uintptr
	curHand  uintptr

	mu         sync.Mutex
	snap       backend.LiveSnapshot
	toastMsg   string
	toastTone  gdi.Color
	toastUntil time.Time

	view      viewID
	extFilter string
	logsTab   string
	logMCP    string
	logLevel  string
	searchTxt string

	modalKind       modalKind
	modalMCPID      string
	delFolder       bool
	modalFields     []*modalField
	origModalEditWP uintptr
	modalEditCB     uintptr
	modalScrollY    int32
	modalMaxScroll  int32
	modalBodyTop    int32
	modalBodyBottom int32

	cfgMode        string
	cfgHeadless    bool
	cfgAutoRestart bool
	cfgHarnEager   bool

	regHarnesses   map[string]bool
	regAutoStart   bool
	regAutoRestart bool
	regPrefillID   string
	regPrefillName string
	regPrefillCmd  string
	regPrefillArgs []string
	regPrefillCwd  string

	diffRows   []discovery.HarnessDiffRow
	showHidden bool
	pinTimerOn bool

	staged map[string]*bool

	scrollY      int32
	maxScrollY   int32
	bodyTop      int32
	bodyBottom   int32
	hoverID      string
	downID       string
	trackingMove bool
	hits         []hitbox
	titleDragRc  gdi.WinRect

	refreshFn func()
}

var globalApp *App

func Run(be *backend.Backend, logoPNG []byte, winWDp, winHDp int) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := gdi.Init(); err != nil {
		return err
	}
	defer gdi.Shutdown()

	scale := winutil.DPIScale()
	if scale <= 0 {
		scale = 1
	}

	a := &App{
		be:        be,
		logoPNG:   logoPNG,
		scale:     scale,
		winW:      int32(float32(winWDp)*scale + 0.5),
		winH:      int32(float32(winHDp)*scale + 0.5),
		surf:      gdi.NewSurface(),
		view:      viewOverview,
		extFilter: "all",
		logsTab:   "logs",
		logMCP:    "figcraft-gatekeeper",
		logLevel:  "ALL",
		staged:    map[string]*bool{},
	}
	defer a.surf.Close()

	a.logoImg = gdi.LoadPNG(logoPNG)
	if a.logoImg != 0 {
		defer gdi.FreeImage(a.logoImg)
	}
	a.searchBrush = gdi.CreateSolidBrushWin32(colInset)
	defer gdi.DeleteObject(a.searchBrush)

	a.curArrow, _, _ = procLoadCursorW.Call(0, idcArrow)
	a.curHand, _, _ = procLoadCursorW.Call(0, idcHand)
	globalApp = a

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("MCPSenseGDIWindow")
	title, _ := syscall.UTF16PtrFromString("MCPSense")

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     hInst,
		hCursor:       a.curArrow,
		lpszClassName: clsName,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	x, y := winutil.BottomRightPos(a.winW, a.winH)
	hwnd, _, err := procCreateWindowExW.Call(
		wsExAppWindow|wsExTopmost,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(title)),
		wsPopup|wsVisible|wsClipChildren,
		uintptr(x), uintptr(y),
		uintptr(a.winW), uintptr(a.winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %v", err)
	}
	a.hwnd = hwnd

	if len(logoPNG) > 0 {
		if hIcon, _, _ := procCreateIconFromResEx.Call(uintptr(unsafe.Pointer(&logoPNG[0])), uintptr(len(logoPNG)), 1, 0x00030000, 32, 32, 0); hIcon != 0 {
			_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hIcon)
			_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hIcon)
		}
	}

	// Native Win32 EDIT control for crisp typing / selection / copy-paste inside Overview search box.
	editCls, _ := syscall.UTF16PtrFromString("EDIT")
	editHwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(editCls)),
		0,
		wsChild|esLeft|esAutoHScroll,
		0, 0, 10, 10,
		hwnd, 101, hInst, 0,
	)
	if editHwnd != 0 {
		a.searchHWND = editHwnd
		const gwlpWndProc = ^uintptr(3) // -4
		origWP, _, _ := procGetWindowLongPtrW.Call(editHwnd, gwlpWndProc)
		if origWP != 0 {
			a.origEditWP = origWP
			_, _, _ = procSetWindowLongPtrW.Call(editHwnd, gwlpWndProc, syscall.NewCallback(editSubclassProc))
		}
	}

	a.refreshFn = func() {
		if a.hwnd != 0 {
			_, _, _ = procPostMessageW.Call(a.hwnd, wmAppRefresh, 0, 0)
		}
	}

	initial := be.Snapshot(false)
	a.SetSnapshot(initial)

	// Background poller: only redraws when snapshot changes (keeps idle CPU ~0%).
	stopPoll := make(chan struct{})
	defer close(stopPoll)
	go func() {
		prev := initial
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopPoll:
				return
			case <-ticker.C:
				next := be.Snapshot(false)
				if snapshotChanged(prev, next) {
					prev = next
					a.SetSnapshot(next)
					a.refreshFn()
				}
			}
		}
	}()

	winutil.ApplyBottomRightFrameless(hwnd, a.winW, a.winH)
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func (a *App) SetSnapshot(s backend.LiveSnapshot) {
	a.mu.Lock()
	a.snap = s
	a.mu.Unlock()
}

func (a *App) Snapshot() backend.LiveSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snap
}

func (a *App) Toast(msg string, col gdi.Color) {
	a.mu.Lock()
	a.toastMsg = msg
	a.toastTone = col
	a.toastUntil = time.Now().Add(2600 * time.Millisecond)
	a.mu.Unlock()
	if a.hwnd != 0 {
		_, _, _ = procSetTimer.Call(a.hwnd, timerToast, 2700, 0)
		_, _, _ = procPostMessageW.Call(a.hwnd, wmAppRefresh, 0, 0)
	}
}

func (a *App) dp(v float32) int32 {
	r := int32(v*a.scale + 0.5)
	if v > 0 && r == 0 {
		return 1
	}
	return r
}

func (a *App) sp(v float32) int32 {
	r := int32(v*a.scale*1.12 + 0.5)
	if r < 9 {
		return 9
	}
	return r
}

func (a *App) invalidate() {
	if a.hwnd != 0 {
		_, _, _ = procInvalidateRect.Call(a.hwnd, 0, 0)
	}
}

func (a *App) runAsync(fn func() (string, gdi.Color), refresh func()) {
	go func() {
		msg, col := fn()
		if msg != "" {
			a.Toast(msg, col)
		}
		if refresh != nil {
			refresh()
		}
	}()
}

func editSubclassProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	const (
		wmSetFocus  = 0x0007
		wmKillFocus = 0x0008
	)
	a := globalApp
	if a != nil && message == wmKeyDown && wParam == vkEscape {
		if a.modalKind != modalNone {
			a.modalKind = modalNone
			a.invalidate()
		} else {
			_, _, _ = procSetFocus.Call(a.hwnd)
		}
		return 0
	}
	var ret uintptr
	if a != nil && a.origEditWP != 0 {
		ret, _, _ = procCallWindowProcW.Call(a.origEditWP, hwnd, uintptr(message), wParam, lParam)
	} else {
		ret, _, _ = procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	}
	if a != nil && (message == wmSetFocus || message == wmKillFocus) {
		_, _, _ = procInvalidateRect.Call(hwnd, 0, 1)
	}
	// Draw muted placeholder directly without relying on ComCtl6 EM_SETCUEBANNER.
	if a != nil && message == wmPaint {
		n, _, _ := procGetWindowTextLengthW.Call(hwnd)
		foc, _, _ := procGetFocus.Call()
		if n == 0 && foc != hwnd {
			hdc, _, _ := procGetDC.Call(hwnd)
			if hdc != 0 {
				var cr gdi.WinRect
				_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
				f := a.surf.Font(fontSans, a.sp(11.2), fwNorm)
				oldF, _, _ := procSelectObject.Call(hdc, f)
				_, _, _ = procSetTextColor.Call(hdc, colTextMuted.ColorRef())
				_, _, _ = procSetBkMode.Call(hdc, 1) // TRANSPARENT
				ph, _ := syscall.UTF16FromString("Filter owned or external MCPs...")
				_, _, _ = procDrawTextW.Call(
					hdc,
					uintptr(unsafe.Pointer(&ph[0])),
					uintptr(len(ph)-1),
					uintptr(unsafe.Pointer(&cr)),
					uintptr(gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTNoPrefix),
				)
				_, _, _ = procSelectObject.Call(hdc, oldF)
				_, _, _ = procReleaseDC.Call(hwnd, hdc)
			}
		}
	}
	return ret
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := globalApp
	if a == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	switch message {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			var cr gdi.WinRect
			_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
			w := cr.Right - cr.Left
			h := cr.Bottom - cr.Top
			if w > 0 && h > 0 {
				a.surf.EnsureSize(hdc, w, h)
				a.paint(w, h)
				a.surf.Blit(hdc)
			}
			_, _, _ = procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0
	case wmAppRefresh:
		a.invalidate()
		return 0
	case wmTimer:
		if wParam == timerToast {
			_, _, _ = procKillTimer.Call(hwnd, timerToast)
			a.invalidate()
		} else if wParam == timerPIN {
			snap := a.Snapshot()
			if snap.PendingTotal() == 0 {
				_, _, _ = procKillTimer.Call(hwnd, timerPIN)
				a.pinTimerOn = false
			} else {
				a.mu.Lock()
				for i := range a.snap.PendingOAuth {
					if a.snap.PendingOAuth[i].ExpiresInSecs > 0 {
						a.snap.PendingOAuth[i].ExpiresInSecs--
					}
				}
				for i := range a.snap.PendingCalls {
					if a.snap.PendingCalls[i].ExpiresInSecs > 0 {
						a.snap.PendingCalls[i].ExpiresInSecs--
					}
				}
				a.mu.Unlock()
				a.invalidate()
			}
		}
		return 0
	case wmCtlColorEdit:
		if lParam == a.searchHWND || a.isModalEditHWND(lParam) {
			_, _, _ = procSetTextColor.Call(wParam, colTextPri.ColorRef())
			_, _, _ = procSetBkColor.Call(wParam, colInset.ColorRef())
			return a.searchBrush
		}
	case wmCommand:
		id := wParam & 0xFFFF
		code := (wParam >> 16) & 0xFFFF
		if id == 101 && code == enChange {
			a.readSearchText()
			a.scrollY = 0
			a.invalidate()
			return 0
		}
	case wmMouseMove:
		if !a.trackingMove {
			tme := trackMouseEv{cbSize: uint32(unsafe.Sizeof(trackMouseEv{})), dwFlags: tmeLeave, hwndTrack: hwnd}
			_, _, _ = procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			a.trackingMove = true
		}
		mx := int32(int16(lParam & 0xFFFF))
		my := int32(int16((lParam >> 16) & 0xFFFF))
		hit := a.hitTest(mx, my)
		if hit != a.hoverID {
			a.hoverID = hit
			a.invalidate()
		}
		return 0
	case wmMouseLeave:
		a.trackingMove = false
		if a.hoverID != "" {
			a.hoverID = ""
			a.invalidate()
		}
		return 0
	case wmSetCursor:
		if a.hoverID != "" {
			_, _, _ = procSetCursor.Call(a.curHand)
			return 1
		}
		_, _, _ = procSetCursor.Call(a.curArrow)
		return 1
	case wmLButtonDown:
		mx := int32(int16(lParam & 0xFFFF))
		my := int32(int16((lParam >> 16) & 0xFFFF))
		hit := a.hitTest(mx, my)
		a.downID = hit
		if hit == "" && a.modalKind == modalNone && a.titleDragRc.Contains(mx, my) {
			winutil.StartDrag(hwnd)
		} else if hit == "" && a.searchHWND != 0 {
			_, _, _ = procSetFocus.Call(hwnd)
		}
		return 0
	case wmLButtonUp:
		mx := int32(int16(lParam & 0xFFFF))
		my := int32(int16((lParam >> 16) & 0xFFFF))
		hit := a.hitTest(mx, my)
		down := a.downID
		a.downID = ""
		if hit != "" && hit == down {
			a.handleClick(hit)
			a.invalidate()
		}
		return 0
	case wmMouseWheel:
		delta := int16((wParam >> 16) & 0xFFFF)
		step := -int32(delta) * a.dp(42) / 120
		if a.modalKind != modalNone {
			next := a.modalScrollY + step
			if next < 0 {
				next = 0
			}
			if next > a.modalMaxScroll {
				next = a.modalMaxScroll
			}
			if next != a.modalScrollY {
				a.modalScrollY = next
				a.invalidate()
			}
			return 0
		}
		next := a.scrollY + step
		if next < 0 {
			next = 0
		}
		if next > a.maxScrollY {
			next = a.maxScrollY
		}
		if next != a.scrollY {
			a.scrollY = next
			a.invalidate()
		}
		return 0
	case wmKeyDown:
		if wParam == vkEscape {
			if a.modalKind != modalNone {
				a.closeModal()
				a.invalidate()
			} else {
				_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
			return 0
		}
	case wmChar:
		if wParam == '/' && a.modalKind == modalNone && a.view == viewOverview && a.searchHWND != 0 && a.searchShown {
			_, _, _ = procSetFocus.Call(a.searchHWND)
			return 0
		}
	case wmSize:
		a.invalidate()
		return 0
	case wmClose, wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (a *App) readSearchText() {
	if a.searchHWND == 0 {
		return
	}
	n, _, _ := procGetWindowTextLengthW.Call(a.searchHWND)
	if n == 0 {
		a.searchTxt = ""
		return
	}
	buf := make([]uint16, n+1)
	_, _, _ = procGetWindowTextW.Call(a.searchHWND, uintptr(unsafe.Pointer(&buf[0])), n+1)
	a.searchTxt = syscall.UTF16ToString(buf)
}

func (a *App) hitTest(x, y int32) string {
	for i := len(a.hits) - 1; i >= 0; i-- {
		if a.hits[i].rc.Contains(x, y) {
			return a.hits[i].id
		}
	}
	return ""
}

func (a *App) addHit(id string, rc gdi.WinRect, clipToBody bool) {
	if id == "" {
		return
	}
	if a.modalKind != modalNone {
		allowed := strings.HasPrefix(id, "modal:") || strings.HasPrefix(id, "hub:") ||
			strings.HasPrefix(id, "cfg:") || strings.HasPrefix(id, "reg:") ||
			strings.HasPrefix(id, "extedit:") || strings.HasPrefix(id, "diff:") ||
			strings.HasPrefix(id, "wrap:") || strings.HasPrefix(id, "tunrule:") || strings.HasPrefix(id, "cal:")
		if !allowed {
			return
		}
	}
	if clipToBody {
		if rc.Top < a.bodyTop {
			rc.Top = a.bodyTop
		}
		if rc.Bottom > a.bodyBottom {
			rc.Bottom = a.bodyBottom
		}
		if rc.Bottom <= rc.Top {
			return
		}
	}
	a.hits = append(a.hits, hitbox{id: id, rc: rc})
}

func (a *App) handleClick(id string) {
	refresh := func() {
		go func() {
			s := a.be.Snapshot(false)
			a.SetSnapshot(s)
			if a.refreshFn != nil {
				a.refreshFn()
			}
		}()
	}
	if a.handleModalClick(id, refresh) {
		return
	}
	switch {
	case id == "nav:overview":
		a.view = viewOverview
		a.scrollY = 0
	case id == "nav:matrix":
		a.view = viewMatrix
		a.scrollY = 0
	case id == "nav:tunnel":
		a.view = viewTunnel
		a.scrollY = 0
	case id == "nav:logs":
		a.view = viewLogs
		a.scrollY = 0
	case id == "search:focus":
		if a.searchHWND != 0 && a.searchShown {
			_, _, _ = procSetFocus.Call(a.searchHWND)
		}
	case id == "hdr:hide":
		_, _, _ = procPostMessageW.Call(a.hwnd, wmClose, 0, 0)
	case id == "hdr:mute" || id == "hub:toggle_mute":
		muted := a.be.ToggleSoundMuted()
		if muted {
			a.Toast("Sound muted", colWarn)
		} else {
			a.Toast("Sound ON", colOK)
		}
		refresh()
	case id == "hub:toggle_focus":
		a.be.ToggleAutoFocusPin()
		refresh()
	case id == "hdr:calibrate" || id == "ov:calibrate":
		a.runAsync(func() (string, gdi.Color) {
			s, rep := a.be.RunCalibration()
			a.SetSnapshot(s)
			a.openModal(modalCalibrate, "")
			if a.refreshFn != nil {
				a.refreshFn()
			}
			col := colOK
			if rep.ErrCount > 0 {
				col = colDanger
			} else if rep.WarnCount > 0 {
				col = colWarn
			}
			return fmt.Sprintf("Calibrated: %d OK · %d warn · %d err", rep.OKCount, rep.WarnCount, rep.ErrCount), col
		}, nil)
	case id == "hdr:settings":
		a.openModal(modalHub, "")
	case id == "ov:add_mcp":
		a.openModal(modalRegister, "")
	case id == "tunnel:add_rule":
		a.openModal(modalTunnelRule, "")
	case id == "filter:toggle_hidden":
		a.showHidden = !a.showHidden
	case strings.HasPrefix(id, "wrap:disable:"):
		wid := strings.TrimPrefix(id, "wrap:disable:")
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.DisableWrapRule(wid); err != nil {
				return err.Error(), colDanger
			}
			return "Disabled wrap proxy for " + wid, colWarn
		}, refresh)
	case id == "hdr:kill":
		locked := a.Snapshot().Locked
		a.runAsync(func() (string, gdi.Color) {
			if locked {
				if err := a.be.UnlockAll("local-user"); err != nil {
					return err.Error(), colDanger
				}
				return "Unlocked all", colOK
			}
			if err := a.be.KillAll("local-user"); err != nil {
				return err.Error(), colDanger
			}
			return "All locked", colDanger
		}, refresh)
	case id == "banner:review":
		a.view = viewOverview
		a.scrollY = 0
	case id == "filter:all":
		a.extFilter = "all"
	case id == "filter:attention":
		a.extFilter = "attention"
	case id == "filter:healthy":
		a.extFilter = "healthy"
	case id == "tunnel:hero":
		a.view = viewTunnel
		a.scrollY = 0
	case id == "logs:tab:logs":
		a.logsTab = "logs"
		a.scrollY = 0
	case id == "logs:tab:audit":
		a.logsTab = "audit"
		a.scrollY = 0
	case id == "logs:mcp:fc":
		a.logMCP = "figcraft-gatekeeper"
		a.scrollY = 0
	case id == "logs:mcp:harn":
		a.logMCP = "harn"
		a.scrollY = 0
	case strings.HasPrefix(id, "logs:lvl:"):
		a.logLevel = strings.TrimPrefix(id, "logs:lvl:")
		a.scrollY = 0
	case id == "logs:clear":
		a.be.ClearLogs(a.logMCP)
		a.Toast("Logs cleared", colOK)
		refresh()
	case id == "logs:refresh":
		refresh()
	case id == "tunnel:start":
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.TunnelAction("start"); err != nil {
				return err.Error(), colDanger
			}
			return "cloudflared started", colOK
		}, refresh)
	case id == "tunnel:stop":
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.TunnelAction("stop"); err != nil {
				return err.Error(), colDanger
			}
			return "cloudflared stopped (paused)", colWarn
		}, refresh)
	case id == "tunnel:reload":
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.TunnelAction("reload"); err != nil {
				return err.Error(), colDanger
			}
			return "cloudflared reloaded", colOK
		}, refresh)
	case id == "matrix:discard":
		a.staged = map[string]*bool{}
	case id == "matrix:undo":
		a.runAsync(func() (string, gdi.Color) {
			n, err := a.be.UndoMatrix()
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Reverted %d file(s)", n), colWarn
		}, refresh)
	case id == "matrix:apply":
		var changes []discovery.HarnessChange
		for k, v := range a.staged {
			parts := strings.SplitN(k, "::", 2)
			if len(parts) == 2 {
				changes = append(changes, discovery.HarnessChange{McpID: parts[0], Harness: parts[1], Enabled: v})
			}
		}
		a.staged = map[string]*bool{}
		a.runAsync(func() (string, gdi.Color) {
			n, err := a.be.ApplyMatrix(changes)
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Applied %d change(s)", n), colOK
		}, refresh)
	case id == "modal:close":
		a.modalKind = modalNone
	case id == "modal:open_matrix":
		a.modalKind = modalNone
		a.view = viewMatrix
		a.scrollY = 0
	case id == "modal:open_uninstall":
		a.delFolder = false
		a.modalKind = modalUninstall
	case id == "modal:toggle_del":
		a.delFolder = !a.delFolder
	case id == "modal:confirm_uninstall":
		mid := a.modalMCPID
		del := a.delFolder
		a.modalKind = modalNone
		a.runAsync(func() (string, gdi.Color) {
			n, _, err := a.be.UninstallMCP(mid, del)
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Uninstalled %s (%d client)", mid, n), colWarn
		}, refresh)
	case strings.HasPrefix(id, "cfg:mode:"):
		m := strings.TrimPrefix(id, "cfg:mode:")
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.SetApprovalMode(m); err != nil {
				return err.Error(), colDanger
			}
			return "Mode -> " + m + " (restarted)", colOK
		}, refresh)
	case strings.HasPrefix(id, "oa:allow:"):
		oid := strings.TrimPrefix(id, "oa:allow:")
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.DecideOAuth(oid, true); err != nil {
				return err.Error(), colDanger
			}
			return "OAuth approved", colOK
		}, refresh)
	case strings.HasPrefix(id, "oa:deny:"):
		oid := strings.TrimPrefix(id, "oa:deny:")
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.DecideOAuth(oid, false); err != nil {
				return err.Error(), colDanger
			}
			return "OAuth denied", colWarn
		}, refresh)
	case strings.HasPrefix(id, "pc:"):
		parts := strings.SplitN(id, ":", 3)
		if len(parts) == 3 {
			dec, cid := parts[1], parts[2]
			a.runAsync(func() (string, gdi.Color) {
				if err := a.be.DecideCall(cid, dec); err != nil {
					return err.Error(), colDanger
				}
				return "Call " + dec, colOK
			}, refresh)
		}
	case id == "own:cfg:devbridge":
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.MCPAction("devbridge", "open-ui"); err != nil {
				return err.Error(), colDanger
			}
			return "Opened BridgeSense Control", colOK
		}, nil)
	case strings.HasPrefix(id, "own:cfg:"):
		a.openModal(modalConfig, strings.TrimPrefix(id, "own:cfg:"))
	case strings.HasPrefix(id, "own:logs:"):
		a.logMCP = strings.TrimPrefix(id, "own:logs:")
		a.logsTab = "logs"
		a.view = viewLogs
		a.scrollY = 0
	case strings.HasPrefix(id, "own:copy:"):
		mid := strings.TrimPrefix(id, "own:copy:")
		for _, m := range a.Snapshot().Owned {
			if m.ID == mid {
				winutil.CopyToClipboard(m.Endpoint)
				a.Toast("Copied endpoint", colOK)
				break
			}
		}
	case strings.HasPrefix(id, "own:"):
		parts := strings.SplitN(id, ":", 3)
		if len(parts) == 3 {
			act, mid := parts[1], parts[2]
			a.runAsync(func() (string, gdi.Color) {
				if err := a.be.MCPAction(mid, act); err != nil {
					return err.Error(), colDanger
				}
				return mid + ": " + act, colOK
			}, refresh)
		}
	case strings.HasPrefix(id, "sess:lock:"):
		sid := strings.TrimPrefix(id, "sess:lock:")
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.LockSession(sid); err != nil {
				return err.Error(), colDanger
			}
			return "Session locked", colWarn
		}, refresh)
	case strings.HasPrefix(id, "sess:revoke:"):
		sid := strings.TrimPrefix(id, "sess:revoke:")
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.RevokeSession(sid); err != nil {
				return err.Error(), colDanger
			}
			return "Session revoked", colDanger
		}, refresh)
	case strings.HasPrefix(id, "ext:info:"):
		a.openModal(modalInspect, strings.TrimPrefix(id, "ext:info:"))
	case strings.HasPrefix(id, "ext:sync:"):
		a.view = viewMatrix
		a.scrollY = 0
	case strings.HasPrefix(id, "mtx:diff:"):
		a.openModal(modalDiff, strings.TrimPrefix(id, "mtx:diff:"))
	case strings.HasPrefix(id, "logs:mcp:custom:"):
		a.logMCP = strings.TrimPrefix(id, "logs:mcp:custom:")
		a.scrollY = 0
	case strings.HasPrefix(id, "mtx:sync:"):
		eid := strings.TrimPrefix(id, "mtx:sync:")
		snap := a.Snapshot()
		installed := map[string]bool{}
		for _, ha := range snap.Calibration.HarnessAudits {
			if ha.Exists && ha.Valid {
				installed[ha.HarnessID] = true
			}
		}
		matchedOwned := false
		for _, m := range snap.Owned {
			mKey := m.MatrixID
			if mKey == "" {
				mKey = m.ID
			}
			if mKey == eid {
				matchedOwned = true
				for _, h := range discovery.HarnessDefs {
					v := m.Harnesses[h.ID]
					if (v != nil && !*v) || (v == nil && (len(installed) == 0 || installed[h.ID])) {
						t := true
						a.staged[eid+"::"+h.ID] = &t
					}
				}
				break
			}
		}
		if !matchedOwned {
			for _, e := range snap.External {
				if e.ID == eid {
					for _, h := range discovery.HarnessDefs {
						if v := e.Harnesses[h.ID]; v != nil && !*v {
							t := true
							a.staged[eid+"::"+h.ID] = &t
						}
					}
				}
			}
		}
	case strings.HasPrefix(id, "mtx:cell:"):
		key := strings.TrimPrefix(id, "mtx:cell:")
		parts := strings.SplitN(key, "::", 2)
		if len(parts) == 2 {
			eid, hid := parts[0], parts[1]
			var base *bool
			found := false
			snap := a.Snapshot()
			for _, m := range snap.Owned {
				mKey := m.MatrixID
				if mKey == "" {
					mKey = m.ID
				}
				if mKey == eid {
					base = m.Harnesses[hid]
					found = true
					break
				}
			}
			if !found {
				for _, e := range snap.External {
					if e.ID == eid {
						base = e.Harnesses[hid]
						break
					}
				}
			}
			cur := a.cellValue(eid, hid, base)
			switch {
			case cur == nil:
				t := true
				a.staged[key] = &t
			case *cur:
				f := false
				a.staged[key] = &f
			default:
				a.staged[key] = nil
			}
		}
	case strings.HasPrefix(id, "unreg:reg:"):
		path := strings.TrimPrefix(id, "unreg:reg:")
		for _, u := range a.Snapshot().Calibration.UnregisteredFolders {
			if u.Path == path {
				rid, rname, rcmd, rargs, rcwd := discovery.SuggestCandidateSpec(u)
				a.regPrefillID, a.regPrefillName, a.regPrefillCmd, a.regPrefillArgs, a.regPrefillCwd = rid, rname, rcmd, rargs, rcwd
				a.openModal(modalRegister, "")
				break
			}
		}
	case strings.HasPrefix(id, "unreg:copy:"):
		winutil.CopyToClipboard(strings.TrimPrefix(id, "unreg:copy:"))
		a.Toast("Copied folder path", colOK)
	}
}

func (a *App) cellValue(mcpID, hID string, base *bool) *bool {
	if v, ok := a.staged[mcpID+"::"+hID]; ok {
		return v
	}
	return base
}

// ---------------- Rendering ----------------

func (a *App) paint(w, h int32) {
	a.hits = a.hits[:0]
	s := a.surf
	snap := a.Snapshot()

	// Base fill
	s.FillRect(0, 0, w, h, colShell)

	// Top titlebar + nav strip + optional pending banner
	y := a.drawTitlebar(w, snap)
	y = a.drawNavStrip(y, w, snap)
	y = a.drawPendingBanner(y, w, snap)

	footerH := a.dp(26)
	a.bodyTop = y
	a.bodyBottom = h - footerH

	// Scrollable clipped body
	showSearchNow := false
	newSearchRc := gdi.WinRect{}
	s.SetClip(gdi.WinRect{Left: 0, Top: a.bodyTop, Right: w, Bottom: a.bodyBottom})

	padX := a.dp(12)
	innerW := w - padX*2
	contentY := a.bodyTop + a.dp(8) - a.scrollY

	switch a.view {
	case viewOverview:
		contentY, showSearchNow, newSearchRc = a.drawOverview(padX, contentY, innerW, snap)
	case viewMatrix:
		contentY = a.drawMatrix(padX, contentY, innerW, snap)
	case viewTunnel:
		contentY = a.drawTunnel(padX, contentY, innerW, snap)
	case viewLogs:
		contentY = a.drawLogs(padX, contentY, innerW, snap)
	}

	totalH := (contentY + a.scrollY) - (a.bodyTop + a.dp(8)) + a.dp(8)
	viewH := a.bodyBottom - a.bodyTop
	if totalH > viewH && viewH > 0 {
		a.maxScrollY = totalH - viewH
		if a.scrollY > a.maxScrollY {
			a.scrollY = a.maxScrollY
		}
		// Slim overlay scrollbar
		sbH := viewH * viewH / totalH
		if sbH < a.dp(28) {
			sbH = a.dp(28)
		}
		sbY := a.bodyTop + (viewH-sbH)*a.scrollY/a.maxScrollY
		s.FillRoundRect(w-a.dp(6), sbY+a.dp(3), a.dp(3), sbH-a.dp(6), a.dp(2), colScroll)
	} else {
		a.maxScrollY = 0
		a.scrollY = 0
	}
	s.ResetClip()

	// Sync native search EDIT control visibility & placement
	if a.searchHWND != 0 {
		want := showSearchNow && a.modalKind == modalNone &&
			newSearchRc.Top >= a.bodyTop && newSearchRc.Bottom <= a.bodyBottom
		if want {
			if newSearchRc != a.searchRect {
				a.searchRect = newSearchRc
				_, _, _ = procSendMessageW.Call(a.searchHWND, wmSetFont, s.Font(fontSans, a.sp(11.2), fwNorm), 1)
				_, _, _ = procMoveWindow.Call(a.searchHWND,
					uintptr(newSearchRc.Left), uintptr(newSearchRc.Top),
					uintptr(newSearchRc.Right-newSearchRc.Left), uintptr(newSearchRc.Bottom-newSearchRc.Top), 1)
			}
			if !a.searchShown {
				_, _, _ = procShowWindow.Call(a.searchHWND, swShow)
				a.searchShown = true
			}
		} else if a.searchShown {
			_, _, _ = procShowWindow.Call(a.searchHWND, swHide)
			a.searchShown = false
		}
	}

	// Footer
	a.drawFooter(h-footerH, w, footerH)

	// Modal overlay (renders on top of body)
	if a.modalKind != modalNone {
		a.drawModal(w, h, snap)
	}

	// Toast notification (bottom-right)
	a.drawToast(w, h)
}

func (a *App) drawTitlebar(w int32, snap backend.LiveSnapshot) int32 {
	h := a.dp(44)
	s := a.surf
	s.FillRect(0, 0, w, h, colHeader)
	s.FillRect(0, h-1, w, 1, colBorder)
	a.titleDragRc = gdi.WinRect{Left: 0, Top: 0, Right: w, Bottom: h}

	padX := a.dp(12)
	badgeSz := a.dp(26)
	by := (h - badgeSz) / 2
	s.FillBorderedRoundRect(padX, by, badgeSz, badgeSz, a.dp(7), gdi.RGB(0x0B1513), colOKBdr)
	if a.logoImg != 0 {
		ls := a.dp(19)
		s.DrawImage(a.logoImg, padX+(badgeSz-ls)/2, by+(badgeSz-ls)/2, ls, ls)
	} else {
		s.DrawText("M", gdi.WinRect{Left: padX, Top: by, Right: padX + badgeSz, Bottom: by + badgeSz}, fontSans, a.sp(12), fwBold, colOK, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	}

	tx := padX + badgeSz + a.dp(9)
	tw, _ := s.MeasureText("MCPSense", fontSans, a.sp(13.5), fwSemi, a.dp(140), gdi.DTSingleLine)
	s.DrawText("MCPSense", gdi.WinRect{Left: tx, Top: 0, Right: tx + tw + a.dp(4), Bottom: h}, fontSans, a.sp(13.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	a.drawPillDot(tx+tw+a.dp(10), h/2, "Win32 GDI+", colOK, colOKBg, colOKBdr)

	// Right buttons (right-to-left)
	rx := w - a.dp(10)
	muteTxt, muteCol := "SFX", colTextSec
	if snap.SoundMuted {
		muteTxt, muteCol = "Mute", colTextMuted
	}
	rx = a.drawBtnRight(rx, h/2, "hdr:hide", "X", colTextPri, colNone, colNone, false)
	rx -= a.dp(3)
	rx = a.drawBtnRight(rx, h/2, "hdr:settings", "Set", colTextSec, colNone, colNone, false)
	rx -= a.dp(3)
	rx = a.drawBtnRight(rx, h/2, "hdr:calibrate", "Scan", colTextSec, colNone, colNone, false)
	rx -= a.dp(3)
	a.drawBtnRight(rx, h/2, "hdr:mute", muteTxt, muteCol, colNone, colNone, false)
	return h
}

func (a *App) drawNavStrip(y, w int32, snap backend.LiveSnapshot) int32 {
	h := a.dp(44)
	s := a.surf
	s.FillRect(0, y, w, h, colNav)
	s.FillRect(0, y+h-1, w, 1, colBorder)

	pending := snap.PendingTotal()
	drift := snap.DriftCount()
	ovLbl := "Overview"
	if pending > 0 {
		ovLbl = fmt.Sprintf("Overview (%d)", pending)
	}
	mxLbl := "Matrix"
	if drift > 0 {
		mxLbl = fmt.Sprintf("Matrix (%d)", drift)
	}

	// Segmented tabs box
	items := []struct {
		id, lbl string
		act     bool
	}{
		{"nav:overview", ovLbl, a.view == viewOverview},
		{"nav:matrix", mxLbl, a.view == viewMatrix},
		{"nav:tunnel", "Tunnel", a.view == viewTunnel},
		{"nav:logs", "Logs", a.view == viewLogs},
	}
	padIn := a.dp(3)
	tabH := a.dp(24)
	boxH := tabH + padIn*2
	boxY := y + (h-boxH)/2
	boxX := a.dp(12)
	totalW := padIn * 2
	widths := make([]int32, len(items))
	for i, it := range items {
		tw, _ := s.MeasureText(it.lbl, fontSans, a.sp(11), fwMed, a.dp(120), gdi.DTSingleLine)
		widths[i] = tw + a.dp(16)
		totalW += widths[i]
		if i > 0 {
			totalW += a.dp(2)
		}
	}
	s.FillBorderedRoundRect(boxX, boxY, totalW, boxH, a.dp(9), colInset, colBorder)
	cx := boxX + padIn
	for i, it := range items {
		fg, bg, bdr := colTextSec, colNone, colNone
		if it.act {
			fg, bg, bdr = colTextPri, colCardElev, colBorderStr
		}
		a.drawBtnRect(it.id, cx, boxY+padIn, widths[i], tabH, it.lbl, fg, bg, bdr, false)
		cx += widths[i] + a.dp(2)
	}

	killLbl, killCol, killBg, killBdr := "Kill & Lock", colDanger, colDangerBg, colDangerBdr
	if snap.Locked {
		killLbl, killCol, killBg, killBdr = "Unlock All", colOK, colOKBg, colOKBdr
	}
	a.drawBtnRight(w-a.dp(12), y+h/2, "hdr:kill", killLbl, killCol, killBg, killBdr, false)
	return y + h
}

func (a *App) drawPendingBanner(y, w int32, snap backend.LiveSnapshot) int32 {
	p := snap.PendingTotal()
	if p == 0 || a.view == viewOverview {
		return y
	}
	h := a.dp(34)
	a.surf.FillRect(0, y, w, h, colWarnBg)
	a.surf.FillRect(0, y+h-1, w, 1, colWarnBdr)
	a.surf.DrawText(fmt.Sprintf("%d request(s) waiting for PIN", p),
		gdi.WinRect{Left: a.dp(12), Top: y, Right: w - a.dp(88), Bottom: y + h},
		fontSans, a.sp(11.5), fwMed, colWarn, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	a.drawBtnRight(w-a.dp(12), y+h/2, "banner:review", "Review", colWarn, colWarnBg, colWarnBdr, true)
	return y + h
}

func (a *App) drawFooter(y, w, h int32) {
	s := a.surf
	s.FillRect(0, y, w, h, colFooter)
	s.FillRect(0, y, w, 1, colBorder)
	s.DrawText("Win32 + GDI+ · closing keeps tray alive",
		gdi.WinRect{Left: a.dp(12), Top: y, Right: w - a.dp(90), Bottom: y + h},
		fontSans, a.sp(10), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	s.DrawText("Esc close UI",
		gdi.WinRect{Left: w - a.dp(96), Top: y, Right: w - a.dp(12), Bottom: y + h},
		fontSans, a.sp(10), fwNorm, colTextMuted, gdi.DTRight|gdi.DTVCenter|gdi.DTSingleLine)
}

func (a *App) drawOverview(x, y, w int32, snap backend.LiveSnapshot) (int32, bool, gdi.WinRect) {
	s := a.surf
	y = a.drawHero(x, y, w, snap)
	y += a.dp(8)

	for _, o := range snap.PendingOAuth {
		y = a.drawOAuthCard(x, y, w, o)
		y += a.dp(7)
	}
	for _, c := range snap.PendingCalls {
		y = a.drawCallCard(x, y, w, c)
		y += a.dp(7)
	}

	// Search input frame + native EDIT slot (entire rounded box focuses search)
	sh := a.dp(32)
	s.FillBorderedRoundRect(x, y, w, sh, a.dp(10), colInset, colBorder)
	a.addHit("search:focus", gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + sh}, true)
	kSz := a.dp(20)
	kx, ky := x+w-a.dp(8)-kSz, y+(sh-kSz)/2
	s.FillBorderedRoundRect(kx, ky, kSz, kSz, a.dp(5), colCard, colBorder)
	s.DrawText("/", gdi.WinRect{Left: kx, Top: ky, Right: kx + kSz, Bottom: ky + kSz}, fontMono, a.sp(10), fwNorm, colTextMuted, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	searchRc := gdi.WinRect{
		Left:   x + a.dp(12),
		Top:    y + a.dp(7),
		Right:  kx - a.dp(6),
		Bottom: y + sh - a.dp(6),
	}
	y += sh + a.dp(10)

	q := strings.ToLower(strings.TrimSpace(a.searchTxt))

	// Owned section header
	hh := a.dp(24)
	s.DrawText("Owned Services", gdi.WinRect{Left: x, Top: y, Right: x + w/2, Bottom: y + hh}, fontSans, a.sp(12), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	orx := a.drawBtnRight(x+w, y+hh/2, "ov:calibrate", "Calibrate", colTextSec, colNone, colNone, true)
	a.drawBtnRight(orx-a.dp(4), y+hh/2, "ov:add_mcp", "+ Add", colOK, colOKBg, colOKBdr, true)
	y += hh + a.dp(6)

	for _, m := range snap.Owned {
		if q != "" && !strings.Contains(strings.ToLower(m.Name), q) && !strings.Contains(strings.ToLower(m.ID), q) {
			continue
		}
		y = a.drawOwnedCard(x, y, w, m)
		y += a.dp(8)
	}

	if len(snap.Calibration.UnregisteredFolders) > 0 {
		uh := a.dp(22)
		s.DrawText("Detected Unregistered Folders", gdi.WinRect{Left: x, Top: y, Right: x + w - a.dp(80), Bottom: y + uh}, fontSans, a.sp(12), fwSemi, colWarn, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
		a.drawPillRight(x+w, y+uh/2, fmt.Sprintf("%d found", len(snap.Calibration.UnregisteredFolders)), colWarn, colWarnBg, colWarnBdr)
		y += uh + a.dp(5)
		for _, u := range snap.Calibration.UnregisteredFolders {
			ch := a.dp(46)
			s.FillBorderedRoundRect(x, y, w, ch, a.dp(10), colCard, colWarnBdr)
			s.DrawText(u.Name+" ("+u.Kind+")", gdi.WinRect{Left: x + a.dp(10), Top: y + a.dp(7), Right: x + w - a.dp(128), Bottom: y + a.dp(24)}, fontSans, a.sp(11.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			s.DrawText(u.Path, gdi.WinRect{Left: x + a.dp(10), Top: y + a.dp(24), Right: x + w - a.dp(128), Bottom: y + a.dp(40)}, fontMono, a.sp(9.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			urx := a.drawBtnRight(x+w-a.dp(10), y+ch/2, "unreg:copy:"+u.Path, "Copy", colTextSec, colNone, colNone, true)
			a.drawBtnRight(urx-a.dp(4), y+ch/2, "unreg:reg:"+u.Path, "Register", colOK, colOKBg, colOKBdr, true)
			y += ch + a.dp(6)
		}
	}

	// External filter header
	var extAll, extFiltered []discovery.ExternalMcp
	alertCount := 0
	for _, e := range snap.External {
		if e.Hidden && !a.showHidden {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) && !strings.Contains(strings.ToLower(e.ID), q) {
			continue
		}
		extAll = append(extAll, e)
		isAlert := e.Drift || e.Health == "unreachable" || hasTag(e.RiskTags, "high-risk")
		if isAlert {
			alertCount++
		}
		if a.extFilter == "attention" && !isAlert {
			continue
		}
		if a.extFilter == "healthy" && isAlert {
			continue
		}
		extFiltered = append(extFiltered, e)
	}
	okCount := len(extAll) - alertCount

	eh := a.dp(26)
	s.DrawText("External MCPs", gdi.WinRect{Left: x, Top: y, Right: x + a.dp(135), Bottom: y + eh}, fontSans, a.sp(12), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	rx := x + w
	if snap.HiddenCount > 0 {
		hLbl := fmt.Sprintf("Hidden (%d)", snap.HiddenCount)
		rx = a.drawFilterBtnRight(rx, y+eh/2, "filter:toggle_hidden", hLbl, a.showHidden) - a.dp(3)
	}
	rx = a.drawFilterBtnRight(rx, y+eh/2, "filter:healthy", fmt.Sprintf("OK (%d)", okCount), a.extFilter == "healthy")
	rx -= a.dp(3)
	rx = a.drawFilterBtnRight(rx, y+eh/2, "filter:attention", fmt.Sprintf("Alert (%d)", alertCount), a.extFilter == "attention")
	rx -= a.dp(3)
	a.drawFilterBtnRight(rx, y+eh/2, "filter:all", fmt.Sprintf("All (%d)", len(extAll)), a.extFilter == "all")
	y += eh + a.dp(6)

	for _, e := range extFiltered {
		y = a.drawExternalRow(x, y, w, e)
		y += a.dp(7)
	}
	if len(extFiltered) == 0 {
		ch := a.dp(40)
		s.FillBorderedRoundRect(x, y, w, ch, a.dp(10), colCard, colBorder)
		s.DrawText("No external MCPs in this filter.", gdi.WinRect{Left: x + a.dp(12), Top: y, Right: x + w - a.dp(12), Bottom: y + ch}, fontSans, a.sp(11.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
		y += ch + a.dp(6)
	}
	return y, true, searchRc
}

func (a *App) drawHero(x, y, w int32, snap backend.LiveSnapshot) int32 {
	s := a.surf
	h := a.dp(104)
	c1, c2, bdr, dotCol := colHero1, colHero2, colOKBdr, colOK
	badge, title := "All Systems Healthy", "Local Console Ready"
	runningOwned := 0
	for _, m := range snap.Owned {
		if m.Status == "running" && !m.Locked {
			runningOwned++
		}
	}
	desc := fmt.Sprintf("%d/%d owned active · %d client drift", runningOwned, len(snap.Owned), snap.DriftCount())
	if snap.Locked {
		c1, c2, bdr, dotCol = colHeroLock1, colHeroLock2, colDangerBdr, colDanger
		badge, title = "Locked", "Console Locked"
		desc = "Gatekeeper sessions locked. Click Unlock All when ready."
	} else if p := snap.PendingTotal(); p > 0 {
		c1, c2, bdr, dotCol = colHeroWarn1, colHeroWarn2, colWarnBdr, colWarn
		badge, title = "Action Required", fmt.Sprintf("%d Approval(s) Waiting", p)
		desc = "Verify the 4-digit PIN below before allowing access."
	}
	s.FillGradientBorderedRoundRect(x, y, w, h, a.dp(12), c1, c2, bdr)

	pad := a.dp(12)
	a.drawPillDot(x+pad, y+pad+a.dp(10), badge, dotCol, gdi.RGB(0x13221D), bdr)

	tunTxt, tunCol := "Tunnel OFF", colDanger
	if snap.Tunnel.Running {
		tunTxt, tunCol = "Tunnel ON", colOK
	}
	a.drawBtnDotRight(x+w-pad, y+pad+a.dp(10), "tunnel:hero", tunTxt, tunCol, gdi.RGB(0x101817), colBorder, true)

	// Stat chips on right
	chipW, chipH, gap := a.dp(60), a.dp(42), a.dp(5)
	cx := x + w - pad - chipW
	cy := y + h - pad - chipH
	driftCol := colOK
	if snap.DriftCount() > 0 {
		driftCol = colWarn
	}
	a.drawStatChip(cx, cy, chipW, chipH, "Drift", fmt.Sprintf("%d", snap.DriftCount()), driftCol)
	cx -= chipW + gap
	a.drawStatChip(cx, cy, chipW, chipH, "External", fmt.Sprintf("%d", len(snap.External)), colTextPri)
	cx -= chipW + gap
	a.drawStatChip(cx, cy, chipW, chipH, "Owned", fmt.Sprintf("%d/%d", runningOwned, len(snap.Owned)), colTextPri)

	textR := cx - a.dp(10)
	s.DrawText(title, gdi.WinRect{Left: x + pad, Top: y + a.dp(48), Right: textR, Bottom: y + a.dp(74)}, fontSans, a.sp(16), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
	s.DrawText(desc, gdi.WinRect{Left: x + pad, Top: y + a.dp(74), Right: textR, Bottom: y + a.dp(94)}, fontSans, a.sp(10.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
	return y + h
}

func (a *App) drawOAuthCard(x, y, w int32, o backend.PendingOAuth) int32 {
	if !a.pinTimerOn && a.hwnd != 0 {
		a.pinTimerOn = true
		_, _, _ = procSetTimer.Call(a.hwnd, timerPIN, 1000, 0)
	}
	s := a.surf
	h := a.dp(90)
	pad := a.dp(11)
	s.FillBorderedRoundRect(x, y, w, h, a.dp(10), colWarnBg, colWarnBdr)
	s.DrawText("OAuth Login Request", gdi.WinRect{Left: x + pad, Top: y + a.dp(10), Right: x + w - a.dp(96), Bottom: y + a.dp(28)}, fontSans, a.sp(12.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText(o.ClientID, gdi.WinRect{Left: x + pad, Top: y + a.dp(28), Right: x + w - a.dp(96), Bottom: y + a.dp(44)}, fontSans, a.sp(10.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
	a.drawPillRight(x+w-pad, y+a.dp(24), o.Pin, colWarn, colInset, colWarnBdr)

	// Countdown track
	maxS := o.MaxSecs
	if maxS <= 0 {
		maxS = 60
	}
	pct := o.ExpiresInSecs * 100 / maxS
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	barW := w - pad*2
	s.FillRoundRect(x+pad, y+a.dp(49), barW, a.dp(3), a.dp(2), colInset)
	fillW := barW * int32(pct) / 100
	if fillW > 0 {
		s.FillRoundRect(x+pad, y+a.dp(49), fillW, a.dp(3), a.dp(2), colWarn)
	}

	bx := a.drawBtnLeft(x+pad, y+h-a.dp(20), "oa:allow:"+o.ID, "Approve PIN "+o.Pin, colOK, colOKBg, colOKBdr, true)
	a.drawBtnLeft(bx+a.dp(6), y+h-a.dp(20), "oa:deny:"+o.ID, "Deny", colTextSec, colNone, colNone, true)
	s.DrawText(fmt.Sprintf("%ds left", o.ExpiresInSecs), gdi.WinRect{Left: x + w - a.dp(74), Top: y + h - a.dp(28), Right: x + w - pad, Bottom: y + h - a.dp(10)}, fontMono, a.sp(10), fwNorm, colWarn, gdi.DTRight|gdi.DTVCenter|gdi.DTSingleLine)
	return y + h
}

func (a *App) drawCallCard(x, y, w int32, c backend.PendingCall) int32 {
	if !a.pinTimerOn && a.hwnd != 0 {
		a.pinTimerOn = true
		_, _, _ = procSetTimer.Call(a.hwnd, timerPIN, 1000, 0)
	}
	s := a.surf
	pad := a.dp(11)
	preview := config.RedactSecrets(c.ArgsPreview)
	_, ph := s.MeasureText(preview, fontMono, a.sp(10), fwNorm, w-pad*2-a.dp(14), gdi.DTWordBreak|gdi.DTEditControl)
	if ph > a.dp(72) {
		ph = a.dp(72)
	}
	boxH := ph + a.dp(12)
	h := a.dp(56) + boxH + a.dp(36)
	s.FillBorderedRoundRect(x, y, w, h, a.dp(10), colWarnBg, colWarnBdr)
	s.DrawText(c.ToolName, gdi.WinRect{Left: x + pad, Top: y + a.dp(10), Right: x + w - a.dp(96), Bottom: y + a.dp(28)}, fontSans, a.sp(12.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
	s.DrawText(c.SessionID, gdi.WinRect{Left: x + pad, Top: y + a.dp(28), Right: x + w - a.dp(96), Bottom: y + a.dp(44)}, fontMono, a.sp(10), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
	a.drawPillRight(x+w-pad, y+a.dp(24), c.Pin, colWarn, colInset, colWarnBdr)

	by := y + a.dp(48)
	s.FillBorderedRoundRect(x+pad, by, w-pad*2, boxH, a.dp(8), colInset, colBorder)
	s.DrawText(preview, gdi.WinRect{Left: x + pad + a.dp(7), Top: by + a.dp(6), Right: x + w - pad - a.dp(7), Bottom: by + boxH - a.dp(6)}, fontMono, a.sp(10), fwNorm, colTextSec, gdi.DTLeft|gdi.DTWordBreak|gdi.DTEditControl)

	maxS := c.MaxSecs
	if maxS <= 0 {
		maxS = 60
	}
	pct := c.ExpiresInSecs * 100 / maxS
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	barY := by + boxH + a.dp(5)
	barW := w - pad*2
	s.FillRoundRect(x+pad, barY, barW, a.dp(3), a.dp(2), colInset)
	fillW := barW * int32(pct) / 100
	if fillW > 0 {
		s.FillRoundRect(x+pad, barY, fillW, a.dp(3), a.dp(2), colWarn)
	}

	bx := a.drawBtnLeft(x+pad, y+h-a.dp(19), "pc:session:"+c.ID, "Allow Chat", colOK, colOKBg, colOKBdr, true)
	bx = a.drawBtnLeft(bx+a.dp(5), y+h-a.dp(19), "pc:once:"+c.ID, "Once", colTextPri, colCardElev, colBorder, true)
	a.drawBtnLeft(bx+a.dp(5), y+h-a.dp(19), "pc:deny:"+c.ID, "Deny", colTextSec, colNone, colNone, true)
	s.DrawText(fmt.Sprintf("%ds left", c.ExpiresInSecs), gdi.WinRect{Left: x + w - a.dp(74), Top: y + h - a.dp(28), Right: x + w - pad, Bottom: y + h - a.dp(10)}, fontMono, a.sp(10), fwNorm, colWarn, gdi.DTRight|gdi.DTVCenter|gdi.DTSingleLine)
	return y + h
}

func (a *App) drawOwnedCard(x, y, w int32, m backend.OwnedMCP) int32 {
	s := a.surf
	pad := a.dp(11)
	stCol, stBg, stBdr, stLbl := colOK, colOKBg, colOKBdr, "Running"
	bdr := colBorder
	if m.Status == "locked" || m.Locked {
		stCol, stBg, stBdr, stLbl = colDanger, colDangerBg, colDangerBdr, "Locked"
		bdr = colDangerBdr
	} else if m.Status == "stopped" {
		stCol, stBg, stBdr, stLbl = colTextSec, colCardElev, colBorder, "Stopped"
	}

	sessH := int32(len(m.Sessions)) * a.dp(26)
	h := a.dp(92) + sessH
	s.FillBorderedRoundRect(x, y, w, h, a.dp(10), colCard, bdr)

	// Row 1: name + status pill | action buttons
	r1Y := y + a.dp(19)
	nw, _ := s.MeasureText(m.Name, fontSans, a.sp(12.5), fwSemi, a.dp(220), gdi.DTSingleLine)
	s.DrawText(m.Name, gdi.WinRect{Left: x + pad, Top: y + a.dp(7), Right: x + pad + nw + a.dp(4), Bottom: y + a.dp(31)}, fontSans, a.sp(12.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	a.drawPillDot(x+pad+nw+a.dp(9), r1Y, stLbl, stCol, stBg, stBdr)

	rx := x + w - pad
	if m.ID == "figcraft-gatekeeper" {
		if m.Locked {
			rx = a.drawBtnRight(rx, r1Y, "own:unlock:"+m.ID, "Unlock", colOK, colOKBg, colOKBdr, true)
		} else {
			rx = a.drawBtnRight(rx, r1Y, "own:lock:"+m.ID, "Lock", colDanger, colNone, colNone, true)
		}
		rx -= a.dp(3)
	}
	act, actLbl := "stop", "Stop"
	if m.Status == "stopped" {
		act, actLbl = "start", "Start"
	}
	rx = a.drawBtnRight(rx, r1Y, "own:"+act+":"+m.ID, actLbl, colTextSec, colNone, colNone, true)
	rx -= a.dp(2)
	rx = a.drawBtnRight(rx, r1Y, "own:restart:"+m.ID, "Rst", colTextSec, colNone, colNone, true)
	rx -= a.dp(2)
	rx = a.drawBtnRight(rx, r1Y, "own:logs:"+m.ID, "Logs", colTextSec, colNone, colNone, true)
	rx -= a.dp(2)
	a.drawBtnRight(rx, r1Y, "own:cfg:"+m.ID, "Cfg", colTextPri, colCardElev, colBorder, true)

	// Row 2: PID / RAM / Uptime + mode/companion/auto/custom pills
	meta := fmt.Sprintf("PID %d  ·  %.1f MB  ·  Up %s", m.PID, m.RAMMB, config.FormatDuration(m.UptimeSecs))
	mw, _ := s.MeasureText(meta, fontSans, a.sp(10.5), fwNorm, a.dp(260), gdi.DTSingleLine)
	r2Y := y + a.dp(39)
	s.DrawText(meta, gdi.WinRect{Left: x + pad, Top: y + a.dp(30), Right: x + pad + mw + a.dp(4), Bottom: y + a.dp(48)}, fontSans, a.sp(10.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	px := x + pad + mw + a.dp(10)
	if m.ApprovalMode != "" {
		px += a.drawPill(px, r2Y, m.ApprovalMode, colTextSec, colCardElev, colBorder) + a.dp(5)
	}
	if m.HasCompanion {
		cTxt, cCol, cBg, cBdr := "app OFF", colWarn, colWarnBg, colWarnBdr
		if m.CompanionRunning {
			cTxt, cCol, cBg, cBdr = "app ON", colOK, colOKBg, colOKBdr
		}
		px += a.drawPill(px, r2Y, cTxt, cCol, cBg, cBdr) + a.dp(5)
	}
	if m.IsCustom {
		px += a.drawPill(px, r2Y, "custom", colAccent, colCardElev, colBorder) + a.dp(5)
	}
	if m.AutoRestart {
		px += a.drawPill(px, r2Y, "auto-rst", colOK, colOKBg, colOKBdr) + a.dp(5)
	}
	for _, hd := range discovery.HarnessDefs {
		val := m.Harnesses[hd.ID]
		if val == nil {
			continue
		}
		pc, pb, pbd := colWarn, colWarnBg, colWarnBdr
		if *val {
			pc, pb, pbd = colOK, colOKBg, colOKBdr
		}
		if px+a.dp(34) < x+w-pad {
			px += a.drawPill(px, r2Y, hd.Short, pc, pb, pbd) + a.dp(3)
		}
	}

	// Row 3: Endpoint box + Copy
	ey := y + a.dp(53)
	eh := a.dp(28)
	s.FillBorderedRoundRect(x+pad, ey, w-pad*2, eh, a.dp(8), colInset, colBorder)
	s.DrawText(m.Endpoint, gdi.WinRect{Left: x + pad + a.dp(9), Top: ey, Right: x + w - pad - a.dp(54), Bottom: ey + eh}, fontMono, a.sp(10.5), fwNorm, colAccent, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
	a.drawBtnRight(x+w-pad-a.dp(4), ey+eh/2, "own:copy:"+m.ID, "Copy", colTextSec, colNone, colNone, true)

	// Sessions
	sy := ey + eh + a.dp(5)
	for _, sess := range m.Sessions {
		srY := sy + a.dp(12)
		txt := fmt.Sprintf("%s  ·  %d calls · %s", sess.Label, sess.ToolCalls, config.FormatDuration(sess.TTLRemainingSecs))
		s.DrawText(txt, gdi.WinRect{Left: x + pad, Top: sy, Right: x + w - pad - a.dp(116), Bottom: sy + a.dp(24)}, fontSans, a.sp(10.2), fwNorm, colTextSec, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
		srx := x + w - pad
		srx = a.drawBtnRight(srx, srY, "sess:revoke:"+sess.SessionID, "Revoke", colDanger, colNone, colNone, true)
		srx -= a.dp(4)
		if sess.Unlocked {
			a.drawBtnRight(srx, srY, "sess:lock:"+sess.SessionID, "Lock", colWarn, colNone, colNone, true)
		} else {
			a.drawPillRight(srx, srY, "Locked", colDanger, colDangerBg, colDangerBdr)
		}
		sy += a.dp(26)
	}
	return y + h
}

func (a *App) drawExternalRow(x, y, w int32, e discovery.ExternalMcp) int32 {
	s := a.surf
	h := a.dp(54)
	pad := a.dp(10)
	bg, bdr := colCard, colBorder
	tileBg, tileCol := colCardElev, colTextPri
	if hasTag(e.RiskTags, "high-risk") {
		tileBg, tileCol = colDangerBg, colDanger
	} else if e.Drift {
		bg, bdr = gdi.RGB(0x1E1B12), colWarnBdr
		tileBg, tileCol = colWarnBg, colWarn
	}
	s.FillBorderedRoundRect(x, y, w, h, a.dp(10), bg, bdr)

	// 2-letter icon tile
	tsz := a.dp(30)
	tx := x + pad
	ty := y + (h-tsz)/2
	s.FillBorderedRoundRect(tx, ty, tsz, tsz, a.dp(8), tileBg, bdr)
	abbr := strings.ToUpper(e.Name)
	if len(abbr) > 2 {
		abbr = abbr[:2]
	}
	s.DrawText(abbr, gdi.WinRect{Left: tx, Top: ty, Right: tx + tsz, Bottom: ty + tsz}, fontSans, a.sp(10.5), fwBold, tileCol, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)

	// Name + health dot + risk/drift pills
	cx := tx + tsz + a.dp(10)
	nw, _ := s.MeasureText(e.Name, fontSans, a.sp(12), fwSemi, a.dp(190), gdi.DTSingleLine)
	s.DrawText(e.Name, gdi.WinRect{Left: cx, Top: y + a.dp(8), Right: cx + nw + a.dp(4), Bottom: y + a.dp(27)}, fontSans, a.sp(12), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	px := cx + nw + a.dp(8)
	hDot := colTextMuted
	switch e.Health {
	case "ok":
		hDot = colOK
	case "unreachable":
		hDot = colDanger
	}
	ds := a.dp(6)
	s.FillDot(px, y+a.dp(14)+a.dp(1), ds, hDot)
	px += ds + a.dp(6)
	if hasTag(e.RiskTags, "high-risk") {
		pw := a.drawPill(px, y+a.dp(17), "High Risk", colDanger, colDangerBg, colDangerBdr)
		px += pw + a.dp(5)
	}
	if e.Drift {
		a.drawPill(px, y+a.dp(17), "Drift", colWarn, colWarnBg, colWarnBdr)
	}

	// Transport + harness pills
	tw, _ := s.MeasureText(e.Transport, fontMono, a.sp(9.5), fwNorm, a.dp(90), gdi.DTSingleLine)
	s.DrawText(e.Transport, gdi.WinRect{Left: cx, Top: y + a.dp(29), Right: cx + tw + a.dp(2), Bottom: y + a.dp(46)}, fontMono, a.sp(9.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	hx := cx + tw + a.dp(7)
	for _, hd := range discovery.HarnessDefs {
		val := e.Harnesses[hd.ID]
		if val == nil {
			continue
		}
		pc, pb, pbd := colWarn, colWarnBg, colWarnBdr
		if *val {
			pc, pb, pbd = colOK, colOKBg, colOKBdr
		}
		pw := a.drawPill(hx, y+a.dp(37), hd.Short, pc, pb, pbd)
		hx += pw + a.dp(4)
	}

	// Right buttons
	rx := x + w - pad
	rx = a.drawBtnRight(rx, y+h/2, "ext:info:"+e.ID, "Info", colTextSec, colNone, colNone, true)
	if e.Drift {
		rx -= a.dp(5)
		a.drawBtnRight(rx, y+h/2, "ext:sync:"+e.ID, "Sync", colWarn, colWarnBg, colWarnBdr, true)
	}
	return y + h
}

type matrixRow struct {
	id        string
	name      string
	drift     bool
	owned     bool
	harnesses map[string]*bool
}

func (a *App) drawMatrix(x, y, w int32, snap backend.LiveSnapshot) int32 {
	s := a.surf
	hh := a.dp(38)
	s.DrawText("Client Availability Matrix", gdi.WinRect{Left: x, Top: y, Right: x + w - a.dp(100), Bottom: y + a.dp(20)}, fontSans, a.sp(13), fwSemi, colTextPri, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText("Click cells: ON → OFF → remove (.bak saved)", gdi.WinRect{Left: x, Top: y + a.dp(20), Right: x + w - a.dp(100), Bottom: y + hh}, fontSans, a.sp(10), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTSingleLine)
	a.drawBtnRight(x+w, y+hh/2, "matrix:undo", fmt.Sprintf("Undo (%d)", snap.BackupCount), colTextPri, colCardElev, colBorder, true)
	y += hh + a.dp(6)

	var rows []matrixRow
	// Include HARN/HarnSense always, plus any other Owned MCPs that have harness entries or are custom owned
	for _, m := range snap.Owned {
		hasAny := false
		for _, v := range m.Harnesses {
			if v != nil {
				hasAny = true
				break
			}
		}
		if m.ID == "harn" || m.IsCustom || hasAny {
			mKey := m.MatrixID
			if mKey == "" {
				mKey = m.ID
			}
			shortName := m.Name
			shortName = strings.TrimSuffix(shortName, " Memory MCP")
			shortName = strings.TrimSuffix(shortName, " Remote MCP")
			rows = append(rows, matrixRow{
				id:        mKey,
				name:      shortName,
				drift:     m.Drift,
				owned:     true,
				harnesses: m.Harnesses,
			})
		}
	}
	ownedCount := len(rows)
	for _, e := range snap.External {
		if e.Hidden && !a.showHidden {
			continue
		}
		rows = append(rows, matrixRow{
			id:        e.ID,
			name:      e.Name,
			drift:     e.Drift,
			owned:     false,
			harnesses: e.Harnesses,
		})
	}

	rowH := a.dp(34)
	sepH := int32(0)
	if ownedCount > 0 && len(rows) > ownedCount {
		sepH = a.dp(9)
	}
	cardH := a.dp(30) + int32(len(rows))*rowH + sepH + a.dp(12)
	s.FillBorderedRoundRect(x, y, w, cardH, a.dp(10), colCard, colBorder)

	pad := a.dp(10)
	colW := a.dp(50)
	syncW := a.dp(46)
	rightStart := x + w - pad - syncW - colW*int32(len(discovery.HarnessDefs))
	s.DrawText("MCP", gdi.WinRect{Left: x + pad, Top: y + a.dp(8), Right: rightStart, Bottom: y + a.dp(28)}, fontSans, a.sp(10), fwSemi, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	for i, hd := range discovery.HarnessDefs {
		cx := rightStart + int32(i)*colW
		s.DrawText(hd.Short, gdi.WinRect{Left: cx, Top: y + a.dp(8), Right: cx + colW, Bottom: y + a.dp(28)}, fontSans, a.sp(10), fwSemi, colTextMuted, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	}

	ry := y + a.dp(32)
	for idx, r := range rows {
		if ownedCount > 0 && idx == ownedCount {
			s.FillRect(x+pad, ry+a.dp(4), w-pad*2, 1, colBorder)
			ry += sepH
		}
		lbl, lc := r.name, colTextPri
		if r.owned {
			lc = colAccent
		}
		if r.drift {
			lbl += " •"
			lc = colWarn
		}
		nameRight := rightStart - a.dp(4)
		if r.owned {
			badgeW := a.dp(34)
			nameRight -= badgeW + a.dp(4)
			a.drawPill(rightStart-badgeW-a.dp(4), ry+rowH/2, "OWN", colOK, colOKBg, colOKBdr)
		}
		s.DrawText(lbl, gdi.WinRect{Left: x + pad, Top: ry, Right: nameRight, Bottom: ry + rowH}, fontSans, a.sp(11.5), fwSemi, lc, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
		for i, hd := range discovery.HarnessDefs {
			var base *bool
			if r.harnesses != nil {
				base = r.harnesses[hd.ID]
			}
			val := a.cellValue(r.id, hd.ID, base)
			_, staged := a.staged[r.id+"::"+hd.ID]
			ct, fg, bg, bdr := "—", colTextMuted, colInset, colBorder
			if val != nil && *val {
				ct, fg, bg, bdr = "ON", colOK, colOKBg, colOKBdr
			} else if val != nil {
				ct, fg, bg, bdr = "OFF", colTextSec, colCardElev, colBorderStr
			}
			if staged {
				bdr = colOK
			}
			cx := rightStart + int32(i)*colW
			a.drawBtnRect("mtx:cell:"+r.id+"::"+hd.ID, cx+a.dp(3), ry+a.dp(5), colW-a.dp(6), rowH-a.dp(10), ct, fg, bg, bdr, true)
		}
		a.drawBtnRect("mtx:sync:"+r.id, x+w-pad-syncW+a.dp(2), ry+a.dp(5), syncW-a.dp(2), rowH-a.dp(10), "Sync", colTextSec, colNone, colNone, true)
		a.addHit("mtx:diff:"+r.id, gdi.WinRect{Left: x + pad, Top: ry, Right: rightStart - a.dp(4), Bottom: ry + rowH}, true)
		ry += rowH
	}
	y += cardH + a.dp(8)

	if len(a.staged) > 0 {
		bh := a.dp(44)
		s.FillGradientBorderedRoundRect(x, y, w, bh, a.dp(10), colHero1, colHero2, colOKBdr)
		s.DrawText(fmt.Sprintf("%d staged change(s)", len(a.staged)), gdi.WinRect{Left: x + a.dp(12), Top: y, Right: x + w - a.dp(140), Bottom: y + bh}, fontSans, a.sp(12), fwSemi, colOK, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
		rx := a.drawBtnRight(x+w-a.dp(10), y+bh/2, "matrix:apply", "Apply", colOK, colOKBg, colOKBdr, true)
		a.drawBtnRight(rx-a.dp(6), y+bh/2, "matrix:discard", "Discard", colTextSec, colNone, colNone, true)
		y += bh + a.dp(6)
	}
	return y
}

func (a *App) drawTunnel(x, y, w int32, snap backend.LiveSnapshot) int32 {
	s := a.surf
	t := snap.Tunnel
	pad := a.dp(12)
	stLbl, stCol, stBg, stBdr := "Stopped", colDanger, colDangerBg, colDangerBdr
	if t.Running {
		stLbl, stCol, stBg, stBdr = "Connected", colOK, colOKBg, colOKBdr
	}
	ch := a.dp(74)
	s.FillBorderedRoundRect(x, y, w, ch, a.dp(10), colCard, colBorder)
	tw, _ := s.MeasureText("cloudflared Daemon", fontSans, a.sp(13), fwSemi, a.dp(220), gdi.DTSingleLine)
	s.DrawText("cloudflared Daemon", gdi.WinRect{Left: x + pad, Top: y + a.dp(10), Right: x + pad + tw + a.dp(4), Bottom: y + a.dp(29)}, fontSans, a.sp(13), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	a.drawPillDot(x+pad+tw+a.dp(8), y+a.dp(19), stLbl, stCol, stBg, stBdr)
	s.DrawText(fmt.Sprintf("PID %d  ·  Up %s", t.PID, config.FormatDuration(t.UptimeSecs)), gdi.WinRect{Left: x + pad, Top: y + a.dp(32), Right: x + w - a.dp(135), Bottom: y + a.dp(49)}, fontSans, a.sp(10.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText(t.TunnelID, gdi.WinRect{Left: x + pad, Top: y + a.dp(50), Right: x + w - a.dp(135), Bottom: y + a.dp(66)}, fontMono, a.sp(9.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
	if t.Running {
		rx := a.drawBtnRight(x+w-pad, y+ch/2, "tunnel:stop", "Stop", colWarn, colWarnBg, colWarnBdr, true)
		a.drawBtnRight(rx-a.dp(5), y+ch/2, "tunnel:reload", "Reload", colTextPri, colCardElev, colBorder, true)
	} else {
		a.drawBtnRight(x+w-pad, y+ch/2, "tunnel:start", "Start", colOK, colOKBg, colOKBdr, true)
	}
	y += ch + a.dp(10)

	s.DrawText("Ingress Rules", gdi.WinRect{Left: x, Top: y, Right: x + w - a.dp(100), Bottom: y + a.dp(22)}, fontSans, a.sp(12), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	a.drawBtnRight(x+w, y+a.dp(11), "tunnel:add_rule", "+ Add Rule", colOK, colOKBg, colOKBdr, true)
	y += a.dp(28)

	for _, r := range t.Rules {
		sLbl, sCol, sBg, sBdr := "Path-Locked", colOK, colOKBg, colOKBdr
		if r.Safety == "blocked_admin" {
			sLbl, sCol, sBg, sBdr = "Blocked Admin", colDanger, colDangerBg, colDangerBdr
		} else if r.Safety == "warn_wide" {
			sLbl, sCol, sBg, sBdr = "Wide Path", colWarn, colWarnBg, colWarnBdr
		}
		_, rh := s.MeasureText(r.PathRegex, fontMono, a.sp(9.5), fwNorm, w-pad*2-a.dp(14), gdi.DTWordBreak|gdi.DTEditControl)
		boxH := rh + a.dp(12)
		rcH := a.dp(56) + boxH + a.dp(10)
		s.FillBorderedRoundRect(x, y, w, rcH, a.dp(10), colCard, colBorder)
		s.DrawText(r.Hostname, gdi.WinRect{Left: x + pad, Top: y + a.dp(10), Right: x + w - a.dp(120), Bottom: y + a.dp(29)}, fontSans, a.sp(12.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
		a.drawPillRight(x+w-pad, y+a.dp(19), sLbl, sCol, sBg, sBdr)
		s.DrawText("→ "+r.Service, gdi.WinRect{Left: x + pad, Top: y + a.dp(32), Right: x + w - pad, Bottom: y + a.dp(50)}, fontMono, a.sp(10.5), fwNorm, colAccent, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
		by := y + a.dp(54)
		s.FillBorderedRoundRect(x+pad, by, w-pad*2, boxH, a.dp(8), colInset, colBorder)
		s.DrawText(r.PathRegex, gdi.WinRect{Left: x + pad + a.dp(7), Top: by + a.dp(6), Right: x + w - pad - a.dp(7), Bottom: by + boxH - a.dp(6)}, fontMono, a.sp(9.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTWordBreak|gdi.DTEditControl)
		y += rcH + a.dp(8)
	}

	// Active Wrap Proxies (only shows listener banner truthfully based on enabled rules)
	activeWrap := 0
	for _, wr := range snap.WrapRules {
		if wr.Enabled {
			activeWrap++
		}
	}
	if activeWrap > 0 {
		s.DrawText("Wrapped HTTP Proxies (PIN-Gated)", gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + a.dp(20)}, fontSans, a.sp(12), fwSemi, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
		y += a.dp(24)
		for _, wr := range snap.WrapRules {
			if !wr.Enabled {
				continue
			}
			wh := a.dp(46)
			s.FillBorderedRoundRect(x, y, w, wh, a.dp(10), colCard, colOKBdr)
			s.DrawText(fmt.Sprintf("%s · 127.0.0.1:%d", wr.ID, wr.ListenPort), gdi.WinRect{Left: x + pad, Top: y + a.dp(7), Right: x + w - a.dp(82), Bottom: y + a.dp(24)}, fontSans, a.sp(11.5), fwSemi, colOK, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			s.DrawText("→ "+wr.UpstreamURL, gdi.WinRect{Left: x + pad, Top: y + a.dp(24), Right: x + w - a.dp(82), Bottom: y + a.dp(40)}, fontMono, a.sp(9.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			a.drawBtnRight(x+w-pad, y+wh/2, "wrap:disable:"+wr.ID, "Disable", colDanger, colDangerBg, colDangerBdr, true)
			y += wh + a.dp(6)
		}
	}

	secMsg := "Security verified: Zero localhost admin ports exposed. MCPSense runs without any HTTP listener."
	if activeWrap > 0 {
		secMsg = fmt.Sprintf("Security active: %d loopback-only PIN proxy listener(s) on 127.0.0.1; zero admin ports exposed.", activeWrap)
	}
	_, sh := s.MeasureText(secMsg, fontSans, a.sp(10.5), fwNorm, w-pad*2, gdi.DTWordBreak)
	bh := sh + a.dp(16)
	s.FillBorderedRoundRect(x, y, w, bh, a.dp(10), colOKBg, colOKBdr)
	s.DrawText(secMsg, gdi.WinRect{Left: x + pad, Top: y + a.dp(8), Right: x + w - pad, Bottom: y + bh - a.dp(8)}, fontSans, a.sp(10.5), fwNorm, colOK, gdi.DTLeft|gdi.DTWordBreak)
	return y + bh
}

func (a *App) drawLogs(x, y, w int32, snap backend.LiveSnapshot) int32 {
	s := a.surf
	th := a.dp(28)
	bx := a.drawFilterBtnLeft(x, y+th/2, "logs:tab:logs", "Service Logs", a.logsTab == "logs")
	a.drawFilterBtnLeft(bx+a.dp(4), y+th/2, "logs:tab:audit", "Audit Trail", a.logsTab == "audit")
	rx := a.drawBtnRight(x+w, y+th/2, "logs:refresh", "Refresh", colTextSec, colNone, colNone, true)
	a.drawBtnRight(rx-a.dp(4), y+th/2, "logs:clear", "Clear", colTextSec, colNone, colNone, true)
	y += th + a.dp(8)

	if a.logsTab == "audit" {
		if len(snap.Audit) == 0 {
			ch := a.dp(38)
			s.FillBorderedRoundRect(x, y, w, ch, a.dp(10), colCard, colBorder)
			s.DrawText("No audit events yet.", gdi.WinRect{Left: x + a.dp(12), Top: y, Right: x + w - a.dp(12), Bottom: y + ch}, fontSans, a.sp(11), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
			return y + ch
		}
		pad := a.dp(10)
		for _, ev := range snap.Audit {
			_, dh := s.MeasureText(ev.Detail, fontSans, a.sp(10), fwNorm, w-pad*2, gdi.DTWordBreak)
			ch := a.dp(48) + dh
			s.FillBorderedRoundRect(x, y, w, ch, a.dp(10), colCard, colBorder)
			a.drawPill(x+pad, y+a.dp(16), ev.Event, colTextSec, colCardElev, colBorder)
			s.DrawText(ev.TS, gdi.WinRect{Left: x + w - a.dp(140), Top: y + a.dp(8), Right: x + w - pad, Bottom: y + a.dp(24)}, fontMono, a.sp(9.5), fwNorm, colTextMuted, gdi.DTRight|gdi.DTSingleLine)
			s.DrawText(ev.MCP+" · "+ev.Actor, gdi.WinRect{Left: x + pad, Top: y + a.dp(28), Right: x + w - pad, Bottom: y + a.dp(44)}, fontSans, a.sp(10.5), fwSemi, colTextPri, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			s.DrawText(ev.Detail, gdi.WinRect{Left: x + pad, Top: y + a.dp(44), Right: x + w - pad, Bottom: y + ch - a.dp(4)}, fontSans, a.sp(10), fwNorm, colTextSec, gdi.DTLeft|gdi.DTWordBreak)
			y += ch + a.dp(6)
		}
		return y
	}

	fh := a.dp(26)
	lx := a.drawFilterBtnLeft(x, y+fh/2, "logs:mcp:fc", "FigCraft", a.logMCP == "figcraft-gatekeeper")
	lx = a.drawFilterBtnLeft(lx+a.dp(3), y+fh/2, "logs:mcp:harn", "HARN", a.logMCP == "harn")
	for _, m := range snap.Owned {
		if m.IsCustom {
			lx = a.drawFilterBtnLeft(lx+a.dp(3), y+fh/2, "logs:mcp:custom:"+m.ID, m.ID, a.logMCP == m.ID)
		}
	}
	rr := x + w
	for _, lvl := range []string{"ERR", "WARN", "INFO", "ALL"} {
		rr = a.drawFilterBtnRight(rr, y+fh/2, "logs:lvl:"+lvl, lvl, a.logLevel == lvl) - a.dp(3)
	}
	y += fh + a.dp(8)

	entries := snap.FigcraftLogs
	if a.logMCP == "harn" {
		entries = snap.HarnLogs
	} else if cl, ok := snap.CustomLogs[a.logMCP]; ok {
		entries = cl
	}
	type logRow struct {
		ts, lvl, msg string
		col          gdi.Color
		h            int32
	}
	pad := a.dp(10)
	tsW, lvlW := a.dp(56), a.dp(36)
	msgW := w - pad*2 - tsW - lvlW
	var rows []logRow
	totalH := pad * 2
	for _, l := range entries {
		if a.logLevel != "ALL" && l.Level != a.logLevel {
			continue
		}
		lc := colAccent
		if l.Level == "WARN" {
			lc = colWarn
		} else if l.Level == "ERR" {
			lc = colDanger
		}
		_, mh := s.MeasureText(l.Msg, fontMono, a.sp(9.5), fwNorm, msgW, gdi.DTWordBreak)
		rh := mh + a.dp(4)
		rows = append(rows, logRow{l.TS, l.Level, l.Msg, lc, rh})
		totalH += rh
	}
	if len(rows) == 0 {
		ch := a.dp(38)
		s.FillBorderedRoundRect(x, y, w, ch, a.dp(10), colInset, colBorder)
		s.DrawText("No log lines.", gdi.WinRect{Left: x + pad, Top: y, Right: x + w - pad, Bottom: y + ch}, fontMono, a.sp(10.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
		return y + ch
	}
	s.FillBorderedRoundRect(x, y, w, totalH, a.dp(10), colInset, colBorder)
	ly := y + pad
	for _, r := range rows {
		s.DrawText(r.ts, gdi.WinRect{Left: x + pad, Top: ly, Right: x + pad + tsW, Bottom: ly + r.h}, fontMono, a.sp(9.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTSingleLine)
		s.DrawText(r.lvl, gdi.WinRect{Left: x + pad + tsW, Top: ly, Right: x + pad + tsW + lvlW, Bottom: ly + r.h}, fontMono, a.sp(9.5), fwBold, r.col, gdi.DTLeft|gdi.DTSingleLine)
		s.DrawText(r.msg, gdi.WinRect{Left: x + pad + tsW + lvlW, Top: ly, Right: x + w - pad, Bottom: ly + r.h}, fontMono, a.sp(9.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTWordBreak)
		ly += r.h
	}
	return y + totalH
}

func (a *App) drawToast(w, h int32) {
	a.mu.Lock()
	msg, col, until := a.toastMsg, a.toastTone, a.toastUntil
	a.mu.Unlock()
	if msg == "" || time.Now().After(until) {
		return
	}
	tw, _ := a.surf.MeasureText(msg, fontSans, a.sp(11), fwMed, w-a.dp(60), gdi.DTSingleLine)
	pw := tw + a.dp(34)
	ph := a.dp(30)
	px := w - pw - a.dp(12)
	py := h - a.dp(34) - ph
	a.surf.FillBorderedRoundRect(px, py, pw, ph, a.dp(9), colCardElev, colBorderStr)
	ds := a.dp(6)
	a.surf.FillDot(px+a.dp(10), py+(ph-ds)/2, ds, col)
	a.surf.DrawText(msg, gdi.WinRect{Left: px + a.dp(22), Top: py, Right: px + pw - a.dp(10), Bottom: py + ph}, fontSans, a.sp(11), fwMed, col, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
}

// ---------------- Widget helpers ----------------

func (a *App) drawStatChip(x, y, w, h int32, k, v string, vc gdi.Color) {
	s := a.surf
	s.FillBorderedRoundRect(x, y, w, h, a.dp(9), gdi.RGB(0x0B1311), colBorder)
	s.DrawText(k, gdi.WinRect{Left: x, Top: y + a.dp(5), Right: x + w, Bottom: y + a.dp(19)}, fontSans, a.sp(9.5), fwNorm, colTextSec, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	s.DrawText(v, gdi.WinRect{Left: x, Top: y + a.dp(19), Right: x + w, Bottom: y + h - a.dp(4)}, fontSans, a.sp(12.5), fwSemi, vc, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
}

func (a *App) drawPill(x, cy int32, label string, fg, bg, bdr gdi.Color) int32 {
	tw, _ := a.surf.MeasureText(label, fontSans, a.sp(9.8), fwSemi, a.dp(240), gdi.DTSingleLine)
	pw := tw + a.dp(14)
	ph := a.dp(19)
	py := cy - ph/2
	a.surf.FillBorderedRoundRect(x, py, pw, ph, a.dp(9), bg, bdr)
	a.surf.DrawText(label, gdi.WinRect{Left: x, Top: py, Right: x + pw, Bottom: py + ph}, fontSans, a.sp(9.8), fwSemi, fg, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	return pw
}

func (a *App) drawPillRight(rx, cy int32, label string, fg, bg, bdr gdi.Color) int32 {
	tw, _ := a.surf.MeasureText(label, fontSans, a.sp(9.8), fwSemi, a.dp(240), gdi.DTSingleLine)
	pw := tw + a.dp(14)
	a.drawPill(rx-pw, cy, label, fg, bg, bdr)
	return rx - pw
}

func (a *App) drawPillDot(x, cy int32, label string, fg, bg, bdr gdi.Color) int32 {
	tw, _ := a.surf.MeasureText(label, fontSans, a.sp(9.8), fwSemi, a.dp(180), gdi.DTSingleLine)
	ds := a.dp(6)
	pw := ds + tw + a.dp(18)
	ph := a.dp(19)
	py := cy - ph/2
	a.surf.FillBorderedRoundRect(x, py, pw, ph, a.dp(9), bg, bdr)
	a.surf.FillDot(x+a.dp(7), cy-ds/2, ds, fg)
	a.surf.DrawText(label, gdi.WinRect{Left: x + a.dp(12) + ds, Top: py, Right: x + pw - a.dp(5), Bottom: py + ph}, fontSans, a.sp(9.8), fwSemi, fg, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	return pw
}

func (a *App) drawBtnRect(id string, x, y, w, h int32, label string, fg, bg, bdr gdi.Color, clipBody bool) {
	hovered := a.hoverID == id && id != ""
	drawBg, drawBdr := bg, bdr
	if hovered {
		if drawBg.A == 0 {
			drawBg = gdi.RGBA(255, 255, 255, 22)
		} else {
			drawBg = drawBg.Mix(gdi.RGB(0xFFFFFF), 0.08)
		}
		if drawBdr.A > 0 {
			drawBdr = drawBdr.Mix(gdi.RGB(0xFFFFFF), 0.14)
		}
	}
	if drawBg.A > 0 || drawBdr.A > 0 {
		a.surf.FillBorderedRoundRect(x, y, w, h, a.dp(7), drawBg, drawBdr)
	}
	a.surf.DrawText(label, gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + h}, fontSans, a.sp(10.8), fwMed, fg, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	a.addHit(id, gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + h}, clipBody)
}

func (a *App) drawBtnLeft(x, cy int32, id, label string, fg, bg, bdr gdi.Color, clipBody bool) int32 {
	tw, _ := a.surf.MeasureText(label, fontSans, a.sp(10.8), fwMed, a.dp(180), gdi.DTSingleLine)
	bw := tw + a.dp(16)
	bh := a.dp(24)
	a.drawBtnRect(id, x, cy-bh/2, bw, bh, label, fg, bg, bdr, clipBody)
	return x + bw
}

func (a *App) drawBtnRight(rx, cy int32, id, label string, fg, bg, bdr gdi.Color, clipBody bool) int32 {
	tw, _ := a.surf.MeasureText(label, fontSans, a.sp(10.8), fwMed, a.dp(180), gdi.DTSingleLine)
	bw := tw + a.dp(16)
	bh := a.dp(24)
	a.drawBtnRect(id, rx-bw, cy-bh/2, bw, bh, label, fg, bg, bdr, clipBody)
	return rx - bw
}

func (a *App) drawBtnDotRight(rx, cy int32, id, label string, fg, bg, bdr gdi.Color, clipBody bool) int32 {
	tw, _ := a.surf.MeasureText(label, fontSans, a.sp(10.5), fwMed, a.dp(140), gdi.DTSingleLine)
	ds := a.dp(6)
	bw := ds + tw + a.dp(20)
	bh := a.dp(23)
	x := rx - bw
	y := cy - bh/2
	drawBg := bg
	if a.hoverID == id {
		drawBg = bg.Mix(gdi.RGB(0xFFFFFF), 0.1)
	}
	a.surf.FillBorderedRoundRect(x, y, bw, bh, a.dp(8), drawBg, bdr)
	a.surf.FillDot(x+a.dp(8), cy-ds/2, ds, fg)
	a.surf.DrawText(label, gdi.WinRect{Left: x + a.dp(13) + ds, Top: y, Right: x + bw - a.dp(6), Bottom: y + bh}, fontSans, a.sp(10.5), fwMed, fg, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
	a.addHit(id, gdi.WinRect{Left: x, Top: y, Right: x + bw, Bottom: y + bh}, clipBody)
	return x
}

func (a *App) drawFilterBtnLeft(x, cy int32, id, label string, active bool) int32 {
	fg, bg, bdr := colTextSec, colNone, colNone
	if active {
		fg, bg, bdr = colTextPri, colCardElev, colBorderStr
	}
	return a.drawBtnLeft(x, cy, id, label, fg, bg, bdr, true)
}

func (a *App) drawFilterBtnRight(rx, cy int32, id, label string, active bool) int32 {
	fg, bg, bdr := colTextSec, colNone, colNone
	if active {
		fg, bg, bdr = colTextPri, colCardElev, colBorderStr
	}
	return a.drawBtnRight(rx, cy, id, label, fg, bg, bdr, true)
}

func (a *App) findExt(snap backend.LiveSnapshot, id string) *discovery.ExternalMcp {
	for i := range snap.External {
		if snap.External[i].ID == id {
			return &snap.External[i]
		}
	}
	return nil
}

func snapshotChanged(a, b backend.LiveSnapshot) bool {
	if a.Locked != b.Locked || a.Autostart != b.Autostart || a.SoundMuted != b.SoundMuted ||
		a.AutoFocusPin != b.AutoFocusPin || a.BackupCount != b.BackupCount ||
		a.Tunnel.Running != b.Tunnel.Running || a.Tunnel.PID != b.Tunnel.PID ||
		len(a.PendingOAuth) != len(b.PendingOAuth) || len(a.PendingCalls) != len(b.PendingCalls) ||
		len(a.Owned) != len(b.Owned) || len(a.External) != len(b.External) ||
		len(a.FigcraftLogs) != len(b.FigcraftLogs) || len(a.HarnLogs) != len(b.HarnLogs) ||
		len(a.Audit) != len(b.Audit) ||
		a.Calibration.LastRunSecs != b.Calibration.LastRunSecs ||
		a.Calibration.BrokenCount != b.Calibration.BrokenCount ||
		len(a.Calibration.UnregisteredFolders) != len(b.Calibration.UnregisteredFolders) ||
		a.DriftCount() != b.DriftCount() {
		return true
	}
	for i := range a.Owned {
		if a.Owned[i].Status != b.Owned[i].Status || a.Owned[i].Locked != b.Owned[i].Locked ||
			a.Owned[i].PID != b.Owned[i].PID || a.Owned[i].ApprovalMode != b.Owned[i].ApprovalMode ||
			a.Owned[i].CompanionRunning != b.Owned[i].CompanionRunning ||
			len(a.Owned[i].Sessions) != len(b.Owned[i].Sessions) ||
			a.Owned[i].UptimeSecs/60 != b.Owned[i].UptimeSecs/60 {
			return true
		}
	}
	for i := range a.External {
		if a.External[i].ID != b.External[i].ID || a.External[i].Health != b.External[i].Health ||
			a.External[i].Drift != b.External[i].Drift {
			return true
		}
	}
	return false
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}
