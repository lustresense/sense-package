//go:build windows

package win32

import (
	"syscall"
	"unsafe"
)

var (
	modAdvapi32     = syscall.NewLazyDLL("advapi32.dll")
	procRegGetValue = modAdvapi32.NewProc("RegGetValueW")
	procLoadImageW  = modUser32.NewProc("LoadImageW")
	procDrawIconEx  = modUser32.NewProc("DrawIconEx")
)

const (
	hkeyCurrentUser = 0x80000001
	rrfRtRegDword   = 0x00000010
	imageIcon       = 1
	diNormal        = 0x0003

	iconResWhiteFull = 1 // Default for Dark Task Manager / Dark Taskbar
	iconResBlackFull = 2 // Responsive for Light Taskbar / Light Titlebar
	iconResColorFull = 3 // Brand color transparent logo for Dark App Header
)

func isWindowsLightTheme(valueName string) bool {
	subKey, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`)
	valPtr, _ := syscall.UTF16PtrFromString(valueName)
	var data uint32
	var dataSize uint32 = 4
	r1, _, _ := procRegGetValue.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		uintptr(unsafe.Pointer(valPtr)),
		rrfRtRegDword,
		0,
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&dataSize)),
	)
	if r1 != 0 {
		return false
	}
	return data == 1
}

func loadIconRes(hInst, resID uintptr, size int) uintptr {
	ic, _, _ := procLoadImageW.Call(hInst, resID, imageIcon, uintptr(size), uintptr(size), 0)
	if ic == 0 {
		ic, _, _ = procLoadIconW.Call(hInst, resID)
	}
	if ic == 0 {
		ic, _, _ = procLoadIconW.Call(0, idiApplication)
	}
	return ic
}

func loadResponsiveWindowIcon(hInst uintptr, size int) uintptr {
	if isWindowsLightTheme("AppsUseLightTheme") {
		return loadIconRes(hInst, iconResBlackFull, size)
	}
	return loadIconRes(hInst, iconResWhiteFull, size)
}

func loadResponsiveTrayIcon(hInst uintptr) uintptr {
	if isWindowsLightTheme("SystemUsesLightTheme") {
		return loadIconRes(hInst, iconResBlackFull, 32)
	}
	return loadIconRes(hInst, iconResWhiteFull, 32)
}

func loadHeaderLogoIcon(hInst uintptr, size int) uintptr {
	return loadIconRes(hInst, iconResColorFull, size)
}
