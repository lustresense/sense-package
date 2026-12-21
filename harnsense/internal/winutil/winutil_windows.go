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
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")

	procFindWindowW         = modUser32.NewProc("FindWindowW")
	procSetWindowPos        = modUser32.NewProc("SetWindowPos")
	procShowWindow          = modUser32.NewProc("ShowWindowAsync")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procIsIconic            = modUser32.NewProc("IsIconic")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procSystemParametersW   = modUser32.NewProc("SystemParametersInfoW")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procGetDC               = modUser32.NewProc("GetDC")
	procReleaseDC           = modUser32.NewProc("ReleaseDC")
	procDwmSetWindowAttr    = modDwmapi.NewProc("DwmSetWindowAttribute")
	procGetDeviceCaps       = modGdi32.NewProc("GetDeviceCaps")
)

const (
	swHide    = 0
	swShow    = 5
	swRestore = 9

	spiGetWorkArea = 0x0030
	wmClose        = 0x0010

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwaCaptionColor           = 35
	dwmwcpRound                 = 2
	logPixelsX                  = 88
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

func FocusExistingWindow(title string) bool {
	ptr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(ptr)))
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

func CenterPos(width, height int32) (int32, int32) {
	wa := Rect{0, 0, 1920, 1080}
	_, _, _ = procSystemParametersW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	x := wa.Left + (wa.Right-wa.Left-width)/2
	y := wa.Top + (wa.Bottom-wa.Top-height)/2
	if x < wa.Left+16 {
		x = wa.Left + 16
	}
	if y < wa.Top+16 {
		y = wa.Top + 16
	}
	return x, y
}

func ApplyWindowChrome(hwnd uintptr, dark bool) {
	if hwnd == 0 {
		return
	}
	var darkVal uint32
	var caption, border uint32
	if dark {
		darkVal = 1
		caption = 0x00161312 // BGR for #121316
		border = 0x002A2624
	} else {
		darkVal = 0
		caption = 0x00ECF4F7 // BGR for #F7F4EC
		border = 0x00D8D4CC
	}
	corner := uint32(dwmwcpRound)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&darkVal)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&caption)), 4)
	_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&border)), 4)
}

func ShowWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procSetForegroundWindow.Call(hwnd)
}

func HideWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procShowWindow.Call(hwnd, swHide)
}

func IsVisible(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procIsWindowVisible.Call(hwnd)
	return r != 0
}

func RequestClose(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
}

// PickFolder opens the modern Windows Explorer folder picker (IFileOpenDialog FOS_PICKFOLDERS).
func PickFolder(hwnd uintptr, title string) (string, bool) {
	return pickFolderModern(hwnd, title)
}
