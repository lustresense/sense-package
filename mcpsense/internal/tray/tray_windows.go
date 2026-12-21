//go:build windows

package tray

import (
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Event string

const (
	EventToggle    Event = "toggle"
	EventSnap      Event = "snap"
	EventCalibrate Event = "calibrate"
	EventKill      Event = "kill"
	EventUnlock    Event = "unlock"
	EventQuit      Event = "quit"
)

const (
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmUserTray    = 0x8001
	wmTaskbarCreatedName = "TaskbarCreated"

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifWarning = 0x00000002
	niifNoSound = 0x00000010

	mbIconAsterisk = 0x00000040

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	idToggle    = 1001
	idSnap      = 1002
	idCalibrate = 1003
	idKill      = 1004
	idUnlock    = 1005
	idQuit      = 1006
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")
	procBeep             = modKernel32.NewProc("Beep")

	procRegisterClassExW      = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW       = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW        = modUser32.NewProc("DefWindowProcW")
	procGetMessageW           = modUser32.NewProc("GetMessageW")
	procTranslateMessage      = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW      = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage       = modUser32.NewProc("PostQuitMessage")
	procPostMessageW          = modUser32.NewProc("PostMessageW")
	procCreatePopupMenu       = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW           = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu        = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu           = modUser32.NewProc("DestroyMenu")
	procGetCursorPos          = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow   = modUser32.NewProc("SetForegroundWindow")
	procCreateIconFromResEx   = modUser32.NewProc("CreateIconFromResourceEx")
	procMessageBeep           = modUser32.NewProc("MessageBeep")
	procShellNotifyIconW      = modShell32.NewProc("Shell_NotifyIconW")
	procRegisterWindowMessage = modUser32.NewProc("RegisterWindowMessageW")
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

type point struct{ x, y int32 }

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

type Tray struct {
	mu          sync.Mutex
	hwnd        uintptr
	iconOK      uintptr
	iconPending uintptr
	iconLocked  uintptr
	nid         notifyIconDataW
	onEvent     func(Event)
}

	var (
		globalTray       *Tray
		chimeMu          sync.Mutex
		wmTaskbarCreated uint32
	)

func createIconFromPNG(png []byte) uintptr {
	if len(png) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&png[0])),
		uintptr(len(png)),
		1,          // fIcon = TRUE
		0x00030000, // dwVer
		32,
		32,
		0,
	)
	return h
}

func setUTF16Buf(dst []uint16, s string) {
	for i := range dst {
		dst[i] = 0
	}
	if len(dst) <= 1 {
		return
	}
	runes := make([]rune, 0, len(s))
	for _, r := range s {
		if r == 0 {
			continue
		}
		runes = append(runes, r)
	}
	u16 := utf16.Encode(runes)
	n := len(u16)
	if n > len(dst)-1 {
		n = len(dst) - 1
		// Avoid splitting a UTF-16 surrogate pair.
		if n > 0 && u16[n-1] >= 0xD800 && u16[n-1] <= 0xDBFF {
			n--
		}
	}
	copy(dst[:n], u16[:n])
}

func setTip(dst *[128]uint16, s string) {
	setUTF16Buf(dst[:], s)
}

func Start(okPNG, pendingPNG, lockedPNG []byte, onEvent func(Event)) *Tray {
	t := &Tray{onEvent: onEvent}
	globalTray = t
	ready := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		t.iconOK = createIconFromPNG(okPNG)
		t.iconPending = createIconFromPNG(pendingPNG)
		t.iconLocked = createIconFromPNG(lockedPNG)

		hInst, _, _ := procGetModuleHandleW.Call(0)
		clsName, _ := syscall.UTF16PtrFromString("MCPSenseTrayMsgWnd")
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   syscall.NewCallback(wndProc),
			hInstance:     uintptr(hInst),
			lpszClassName: clsName,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		hwnd, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(clsName)), 0, 0, 0, 0, 0, 0, 0, 0, uintptr(hInst), 0)
		t.mu.Lock()
		t.hwnd = hwnd
		t.nid = notifyIconDataW{
			cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
			hWnd:             hwnd,
			uID:              1,
			uFlags:           nifMessage | nifIcon | nifTip,
			uCallbackMessage: wmUserTray,
			hIcon:            t.iconOK,
		}
		setTip(&t.nid.szTip, "MCPSense — Healthy")
		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&t.nid)))
		t.mu.Unlock()
		taskbarName, _ := syscall.UTF16PtrFromString(wmTaskbarCreatedName)
		registeredMessage, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(taskbarName)))
		wmTaskbarCreated = uint32(registeredMessage)
		close(ready)

		var m msg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	<-ready
	return t
}

func (t *Tray) SetState(kind, tooltip string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hwnd == 0 {
		return
	}
	switch kind {
	case "pending":
		t.nid.hIcon = t.iconPending
	case "locked":
		t.nid.hIcon = t.iconLocked
	default:
		t.nid.hIcon = t.iconOK
	}
	setTip(&t.nid.szTip, tooltip)
	t.nid.uFlags = nifIcon | nifTip
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&t.nid)))
}

// Notify displays a Windows tray balloon notification without altering the tray icon or tooltip.
func (t *Tray) Notify(title, msg string, warn bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hwnd == 0 {
		return
	}
	nid := t.nid
	nid.uFlags = nifInfo
	setUTF16Buf(nid.szInfoTitle[:], title)
	setUTF16Buf(nid.szInfo[:], msg)
	flags := uint32(niifInfo | niifNoSound)
	if warn {
		flags = niifWarning | niifNoSound
	}
	nid.dwInfoFlags = flags
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

// PlayChime plays a short, soft non-blocking alert chime via Win32 Beep, falling back to MessageBeep.
func PlayChime() {
	go func() {
		if !chimeMu.TryLock() {
			return
		}
		defer chimeMu.Unlock()
		r1, _, _ := procBeep.Call(880, 80)
		if r1 == 0 {
			_, _, _ = procMessageBeep.Call(mbIconAsterisk)
			return
		}
		r2, _, _ := procBeep.Call(1175, 110)
		if r2 == 0 {
			_, _, _ = procMessageBeep.Call(mbIconAsterisk)
		}
	}()
}

func (t *Tray) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	hwnd := t.hwnd
	nid := t.nid
	t.hwnd = 0
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		_, _, _ = procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if message == wmTaskbarCreated && globalTray != nil {
		globalTray.mu.Lock()
		globalTray.nid.hWnd = hwnd
		globalTray.nid.uFlags = nifMessage | nifIcon | nifTip
		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&globalTray.nid)))
		globalTray.mu.Unlock()
		return 0
	}
	switch message {
	case wmUserTray:
		switch lParam & 0xFFFF {
		case wmLButtonUp:
			if globalTray != nil && globalTray.onEvent != nil {
				globalTray.onEvent(EventToggle)
			}
		case wmRButtonUp:
			showContextMenu(hwnd)
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func appendMenu(hMenu uintptr, id uintptr, label string) {
	ptr, _ := syscall.UTF16PtrFromString(label)
	_, _, _ = procAppendMenuW.Call(hMenu, mfString, id, uintptr(unsafe.Pointer(ptr)))
}

func showContextMenu(hwnd uintptr) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)
	appendMenu(hMenu, idToggle, "Show / Hide MCPSense")
	appendMenu(hMenu, idSnap, "Snap Bottom-Right")
	appendMenu(hMenu, idCalibrate, "Calibrate / Rescan MCPs")
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	appendMenu(hMenu, idKill, "Kill All & Lock")
	appendMenu(hMenu, idUnlock, "Unlock All")
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	appendMenu(hMenu, idQuit, "Quit MCPSense (Keep Daemons)")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(hMenu, tpmRightButton|tpmBottomAlign|tpmReturnCmd, uintptr(pt.x), uintptr(pt.y), 0, hwnd, 0)
	if globalTray == nil || globalTray.onEvent == nil {
		return
	}
	switch cmd {
	case idToggle:
		globalTray.onEvent(EventToggle)
	case idSnap:
		globalTray.onEvent(EventSnap)
	case idCalibrate:
		globalTray.onEvent(EventCalibrate)
	case idKill:
		globalTray.onEvent(EventKill)
	case idUnlock:
		globalTray.onEvent(EventUnlock)
	case idQuit:
		globalTray.onEvent(EventQuit)
	}
}
