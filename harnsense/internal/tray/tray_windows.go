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
	EventShow      Event = "show"
	EventCalibrate Event = "calibrate"
	EventSweepNow  Event = "sweep"
	EventQuit      Event = "quit"
)

const (
	wmDestroy   = 0x0002
	wmLButtonUp = 0x0202
	wmRButtonUp = 0x0205
	wmUserTray  = 0x8001

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifNoSound = 0x00000010

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	idShow      = 2001
	idCalibrate = 2002
	idSweepNow  = 2003
	idQuit      = 2004
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procGetModuleHandleW      = modKernel32.NewProc("GetModuleHandleW")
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
}

type Tray struct {
	mu           sync.Mutex
	hwnd         uintptr
	hIcon        uintptr
	tip          string
	onEvent      func(Event)
	taskbarMsgID uint32
}

var activeTray *Tray

func Start(iconPNG []byte, tooltip string, onEvent func(Event)) *Tray {
	t := &Tray{
		tip:     tooltip,
		onEvent: onEvent,
	}
	activeTray = t
	ready := make(chan struct{})
	go t.run(iconPNG, ready)
	<-ready
	return t
}

func (t *Tray) run(iconPNG []byte, ready chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("HarnSenseTrayHiddenWnd")
	tbName, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tbID, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(tbName)))
	t.taskbarMsgID = uint32(tbID)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(trayWndProc),
		hInstance:     hInst,
		lpszClassName: clsName,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(clsName)), uintptr(unsafe.Pointer(clsName)),
		0, 0, 0, 0, 0, 0, 0, hInst, 0,
	)
	t.hwnd = hwnd

	if len(iconPNG) > 0 {
		h, _, _ := procCreateIconFromResEx.Call(
			uintptr(unsafe.Pointer(&iconPNG[0])),
			uintptr(len(iconPNG)),
			1, 0x00030000, 32, 32, 0,
		)
		t.hIcon = h
	}

	t.addIcon()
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
	t.removeIcon()
}

func (t *Tray) addIcon() {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = t.hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmUserTray
	nid.hIcon = t.hIcon
	copyUTF16(nid.szTip[:], t.tip)
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) removeIcon() {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = t.hwnd
	nid.uID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) Notify(title, body string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = t.hwnd
	nid.uID = 1
	nid.uFlags = nifInfo
	nid.dwInfoFlags = niifInfo | niifNoSound
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], body)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) Stop() {
	if t == nil || t.hwnd == 0 {
		return
	}
	_, _, _ = procPostMessageW.Call(t.hwnd, wmDestroy, 0, 0)
}

func trayWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	t := activeTray
	if t != nil && t.taskbarMsgID != 0 && message == t.taskbarMsgID {
		t.addIcon()
		return 0
	}
	switch message {
	case wmUserTray:
		switch uint32(lParam) {
		case wmLButtonUp:
			if t != nil && t.onEvent != nil {
				go t.onEvent(EventShow)
			}
		case wmRButtonUp:
			if t != nil {
				t.showMenu()
			}
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (t *Tray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	appendItem := func(id uintptr, label string) {
		p, _ := syscall.UTF16PtrFromString(label)
		_, _, _ = procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(p)))
	}
	appendItem(idShow, "Buka HarnSense")
	appendItem(idCalibrate, "Calibrate Harnesses")
	appendItem(idSweepNow, "Sweep Sekarang")
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	appendItem(idQuit, "Keluar HarnSense")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign|tpmReturnCmd, uintptr(pt.x), uintptr(pt.y), 0, t.hwnd, 0)
	if t.onEvent == nil {
		return
	}
	switch cmd {
	case idShow:
		go t.onEvent(EventShow)
	case idCalibrate:
		go t.onEvent(EventCalibrate)
	case idSweepNow:
		go t.onEvent(EventSweepNow)
	case idQuit:
		go t.onEvent(EventQuit)
	}
}

func copyUTF16(dst []uint16, s string) {
	u := utf16.Encode([]rune(s))
	if len(u) >= len(dst) {
		u = u[:len(dst)-1]
	}
	copy(dst, u)
	dst[len(u)] = 0
}
