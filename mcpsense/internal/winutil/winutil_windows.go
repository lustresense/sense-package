//go:build windows

package winutil

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modDwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procFindWindowW         = modUser32.NewProc("FindWindowW")
	procSetWindowLongPtrW   = modUser32.NewProc("SetWindowLongPtrW")
	procSetWindowPos        = modUser32.NewProc("SetWindowPos")
	procShowWindow          = modUser32.NewProc("ShowWindowAsync")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procIsIconic            = modUser32.NewProc("IsIconic")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procSystemParametersW   = modUser32.NewProc("SystemParametersInfoW")
	procReleaseCapture      = modUser32.NewProc("ReleaseCapture")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procOpenClipboard       = modUser32.NewProc("OpenClipboard")
	procEmptyClipboard      = modUser32.NewProc("EmptyClipboard")
	procSetClipboardData    = modUser32.NewProc("SetClipboardData")
	procCloseClipboard      = modUser32.NewProc("CloseClipboard")
	procGetDC               = modUser32.NewProc("GetDC")
	procReleaseDC           = modUser32.NewProc("ReleaseDC")
	procDwmSetWindowAttr    = modDwmapi.NewProc("DwmSetWindowAttribute")
	procGlobalAlloc         = modKernel32.NewProc("GlobalAlloc")
	procGlobalLock          = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock        = modKernel32.NewProc("GlobalUnlock")
	modGdi32                = windows.NewLazySystemDLL("gdi32.dll")
	procGetDeviceCaps       = modGdi32.NewProc("GetDeviceCaps")
)

const (
	gwlStyle   = ^uintptr(15) // -16
	gwlExStyle = ^uintptr(19) // -20

	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsClipChildren = 0x02000000
	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080

	swHide    = 0
	swShow    = 5
	swRestore = 9

	swpNoSize         = 0x0001
	swpNoZOrder       = 0x0004
	swpNoActivate     = 0x0010
	swpFrameChanged   = 0x0020
	swpShowWindow     = 0x0040
	swpAsyncWindowPos = 0x4000

	spiGetWorkArea = 0x0030

	wmClose         = 0x0010
	wmNCLButtonDown = 0x00A1
	htCaption       = 2

	dwmwaUseImmersiveDarkMode    = 20
	dwmwaWindowCornerPreference  = 33
	dwmwaBorderColor             = 34
	dwmwaCaptionColor            = 35
	dwmwcpRound                  = 2
	cfUnicodeText                = 13
	gmemMoveable                 = 0x0002
	logPixelsX                   = 88
)

type Rect struct {
	Left, Top, Right, Bottom int32
}

func AcquireSingleInstance(name string) (windows.Handle, bool) {
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	h, err := windows.CreateMutex(nil, true, ptr)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
			return 0, false
		}
		return 0, false
	}
	return h, true
}

func FindWindowByTitle(title string) uintptr {
	ptr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0
	}
	h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(ptr)))
	return h
}

func DPIScale() float32 {
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 1.0
	}
	defer procReleaseDC.Call(0, hdc)
	dpi, _, _ := procGetDeviceCaps.Call(hdc, logPixelsX)
	if dpi == 0 {
		return 1.0
	}
	return float32(dpi) / 96.0
}

func BottomRightPos(width, height int32) (int32, int32) {
	wa := Rect{0, 0, 1920, 1080}
	_, _, _ = procSystemParametersW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	marginX := int32(16)
	marginY := int32(18)
	x := wa.Right - width - marginX
	y := wa.Bottom - height - marginY
	if x < wa.Left+8 {
		x = wa.Left + 8
	}
	if y < wa.Top+8 {
		y = wa.Top + 8
	}
	return x, y
}

func ApplyBottomRightFrameless(hwnd uintptr, width, height int32) {
	if hwnd == 0 {
		return
	}
	dark := uint32(1)
	corner := uint32(dwmwcpRound)
	border := uint32(0x00242B28)  // BGR dark emerald
	caption := uint32(0x0012120D) // BGR dark shell
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&caption)), 4)

	x, y := BottomRightPos(width, height)
	const hwndTopmost = ^uintptr(0) // -1
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(width), uintptr(height), swpShowWindow|swpAsyncWindowPos)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}

func FocusExistingUI() bool {
	h := FindWindowByTitle("MCPSense")
	if h == 0 {
		return false
	}
	if iconic, _, _ := procIsIconic.Call(h); iconic != 0 {
		_, _, _ = procShowWindow.Call(h, swRestore)
	} else {
		_, _, _ = procShowWindow.Call(h, swShow)
	}
	_, _, _ = procSetForegroundWindow.Call(h)
	return true
}

func RequestClose(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
}

func SnapBottomRight(hwnd uintptr, width, height int32) {
	if hwnd == 0 {
		return
	}
	x, y := BottomRightPos(width, height)
	const hwndTopmost = ^uintptr(0) // -1
	_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoActivate|swpAsyncWindowPos)
}

func IsVisible(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindowVisible.Call(hwnd)
	return r != 0
}

func Show(hwnd uintptr, width, height int32) {
	if hwnd == 0 {
		return
	}
	SnapBottomRight(hwnd, width, height)
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}

func Hide(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(hwnd, swHide)
}

func StartDrag(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procReleaseCapture.Call()
	// Non-blocking PostMessageW prevents cross-thread deadlock / "Tidak Merespon"
	_, _, _ = procPostMessageW.Call(hwnd, wmNCLButtonDown, htCaption, 0)
}

func CopyToClipboard(text string) {
	if text == "" {
		return
	}
	utf16, err := syscall.UTF16FromString(text)
	if err != nil {
		return
	}
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return
	}
	defer procCloseClipboard.Call()
	_, _, _ = procEmptyClipboard.Call()

	byteLen := uintptr(len(utf16) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(utf16))
	copy(dst, utf16)
	_, _, _ = procGlobalUnlock.Call(hMem)
	_, _, _ = procSetClipboardData.Call(cfUnicodeText, hMem)
}
