//go:build windows

package win32

import (
	"syscall"
	"unsafe"
)

var (
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modGdi32    = syscall.NewLazyDLL("gdi32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modDwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procRegisterClassExW      = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW       = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW        = modUser32.NewProc("DefWindowProcW")
	procShowWindow            = modUser32.NewProc("ShowWindow")
	procUpdateWindow          = modUser32.NewProc("UpdateWindow")
	procGetMessageW           = modUser32.NewProc("GetMessageW")
	procTranslateMessage      = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW      = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage       = modUser32.NewProc("PostQuitMessage")
	procPostMessageW          = modUser32.NewProc("PostMessageW")
	procSendMessageW          = modUser32.NewProc("SendMessageW")
	procBeginPaint            = modUser32.NewProc("BeginPaint")
	procEndPaint              = modUser32.NewProc("EndPaint")
	procInvalidateRect        = modUser32.NewProc("InvalidateRect")
	procGetClientRect         = modUser32.NewProc("GetClientRect")
	procFillRect              = modUser32.NewProc("FillRect")
	procDrawTextW             = modUser32.NewProc("DrawTextW")
	procLoadCursorW           = modUser32.NewProc("LoadCursorW")
	procLoadIconW             = modUser32.NewProc("LoadIconW")
	procOpenClipboard         = modUser32.NewProc("OpenClipboard")
	procCloseClipboard        = modUser32.NewProc("CloseClipboard")
	procEmptyClipboard        = modUser32.NewProc("EmptyClipboard")
	procSetClipboardData      = modUser32.NewProc("SetClipboardData")
	procSetForegroundWindow   = modUser32.NewProc("SetForegroundWindow")
	procFindWindowW           = modUser32.NewProc("FindWindowW")
	procSetProcessDpiAwareCtx = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetDpiForWindow       = modUser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem       = modUser32.NewProc("GetDpiForSystem")
	procMoveWindow            = modUser32.NewProc("MoveWindow")
	procGetWindowTextW        = modUser32.NewProc("GetWindowTextW")
	procSetWindowTextW        = modUser32.NewProc("SetWindowTextW")
	procMessageBoxW           = modUser32.NewProc("MessageBoxW")

	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procCreateSolidBrush       = modGdi32.NewProc("CreateSolidBrush")
	procCreatePen              = modGdi32.NewProc("CreatePen")
	procRoundRect              = modGdi32.NewProc("RoundRect")
	procEllipse                = modGdi32.NewProc("Ellipse")
	procSetBkMode              = modGdi32.NewProc("SetBkMode")
	procSetBkColor             = modGdi32.NewProc("SetBkColor")
	procSetTextColor           = modGdi32.NewProc("SetTextColor")
	procCreateFontW            = modGdi32.NewProc("CreateFontW")

	procGetModuleHandleW = modKernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc      = modKernel32.NewProc("GlobalAlloc")
	procGlobalLock       = modKernel32.NewProc("GlobalLock")
	procRtlMoveMemory    = modKernel32.NewProc("RtlMoveMemory")
	procGlobalFree       = modKernel32.NewProc("GlobalFree")
	procGlobalUnlock     = modKernel32.NewProc("GlobalUnlock")

	procShellExecuteW        = modShell32.NewProc("ShellExecuteW")
	procShellNotifyIconW     = modShell32.NewProc("Shell_NotifyIconW")
	procSHBrowseForFolderW   = modShell32.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListW = modShell32.NewProc("SHGetPathFromIDListW")

	procDwmSetWindowAttribute = modDwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	wsChild            = 0x40000000
	wsBorder           = 0x00800000
	wsTabStop          = 0x00010000
	wsClipChildren     = 0x02000000
	esLeft             = 0x0000
	esAutoHScroll      = 0x0080
	cwUseDefault       = 0x80000000
	swHide             = 0
	swShow             = 5
	swRestore          = 9

	wmDestroy      = 0x0002
	wmSize         = 0x0005
	wmPaint        = 0x000F
	wmClose        = 0x0010
	wmEraseBkgnd   = 0x0014
	wmSetFont      = 0x0030
	wmCommand      = 0x0111
	wmCtlColorEdit = 0x0133
	wmLButtonUp    = 0x0202
	wmRButtonUp    = 0x0205
	wmDpiChanged   = 0x02E0
	wmTrayIcon     = 0x0400 + 1
	wmAppUpdate    = 0x0400 + 42
	enChange       = 0x0300

	idcArrow       = 32512
	idiApplication = 32512
	transparent    = 1
	opaque         = 2
	srccopy        = 0x00CC0020
	cfUnicodeText  = 13
	gmemMoveable   = 0x0002
	dtLeft         = 0x00000000
	dtCenter       = 0x00000001
	dtVCenter      = 0x00000004
	dtSingleLine   = 0x00000020
	dtNoPrefix     = 0x00000800
	dtEndEllipsis  = 0x00008000
	psSolid        = 0

	mbOK              = 0x00000000
	mbYesNoCancel     = 0x00000003
	mbIconQuestion    = 0x00000020
	mbIconInformation = 0x00000040
	mbSetForeground   = 0x00010000
	idYes             = 6
	idNo              = 7

	nimAdd     = 0x00000000
	nimDelete  = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaWindowCornerPreference = 33
	dwmwcpRound                 = 2
	bifReturnOnlyFSDirs         = 0x0001
	bifNewDialogStyle           = 0x0040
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

type rect struct {
	Left, Top, Right, Bottom int32
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
}

type browseInfoW struct {
	hwndOwner      uintptr
	pidlRoot       uintptr
	pszDisplayName *uint16
	lpszTitle      *uint16
	ulFlags        uint32
	lpfn           uintptr
	lParam         uintptr
	iImage         int32
}

type hitButton struct {
	id  string
	box rect
	arg string
}

func dp(px int32, dpi uint32) int32 {
	return scaleDP(px, dpi)
}

func getSystemDPI() uint32 {
	if procGetDpiForSystem.Find() != nil {
		return 96
	}
	r, _, _ := procGetDpiForSystem.Call()
	if r < 96 {
		return 96
	}
	return uint32(r)
}

func getWindowDPI(hwnd uintptr) uint32 {
	if hwnd == 0 || procGetDpiForWindow.Find() != nil {
		return getSystemDPI()
	}
	r, _, _ := procGetDpiForWindow.Call(hwnd)
	if r < 96 {
		return 96
	}
	return uint32(r)
}

func getEditText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 512)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func setEditText(hwnd uintptr, text string) {
	if hwnd == 0 {
		return
	}
	ptr, _ := syscall.UTF16PtrFromString(text)
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
}

func showMessageBox(title, body string, flags uint32) int {
	t, _ := syscall.UTF16PtrFromString(title)
	b, _ := syscall.UTF16PtrFromString(body)
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(t)), uintptr(flags))
	return int(r)
}
