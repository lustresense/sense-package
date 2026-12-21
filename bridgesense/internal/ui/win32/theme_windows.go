//go:build windows

package win32

import (
	"strings"
	"syscall"
	"unsafe"
)

func rgb(r, g, b byte) uintptr {
	return uintptr(uint32(r) | (uint32(g) << 8) | (uint32(b) << 16))
}

func toRect(b Box) rect {
	return rect{Left: b.Left, Top: b.Top, Right: b.Right, Bottom: b.Bottom}
}

var (
	colBg         = rgb(11, 17, 32)
	colCard       = rgb(17, 24, 39)
	colCardBorder = rgb(36, 48, 68)
	colInputBg    = rgb(22, 31, 48)
	colText       = rgb(241, 245, 249)
	colMuted      = rgb(148, 163, 184)
	colAccent     = rgb(14, 165, 233)
	colAccentDark = rgb(22, 78, 99)
	colGreen      = rgb(16, 185, 129)
	colGreenBg    = rgb(6, 78, 59)
	colAmber      = rgb(245, 158, 11)
	colAmberBg    = rgb(120, 53, 15)
	colRed        = rgb(239, 68, 68)
	colRedBg      = rgb(127, 29, 29)
	colBtnIdle    = rgb(30, 41, 59)
)

func createFont(height int32, weight int32, face string) uintptr {
	f, _ := syscall.UTF16PtrFromString(face)
	h, _, _ := procCreateFontW.Call(
		uintptr(height), 0, 0, 0,
		uintptr(weight), 0, 0, 0,
		1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(f)),
	)
	return h
}

func fillRounded(hdc uintptr, r rect, radius int32, fillCol, borderCol uintptr) {
	brush, _, _ := procCreateSolidBrush.Call(fillCol)
	pen, _, _ := procCreatePen.Call(psSolid, 1, borderCol)
	oldB, _, _ := procSelectObject.Call(hdc, brush)
	oldP, _, _ := procSelectObject.Call(hdc, pen)
	procRoundRect.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(radius), uintptr(radius))
	procSelectObject.Call(hdc, oldB)
	procSelectObject.Call(hdc, oldP)
	procDeleteObject.Call(brush)
	procDeleteObject.Call(pen)
}

func drawText(hdc uintptr, text string, r rect, font, color uintptr, flags uint32) {
	if text == "" {
		return
	}
	oldF, _, _ := procSelectObject.Call(hdc, font)
	procSetBkMode.Call(hdc, transparent)
	procSetTextColor.Call(hdc, color)
	u16, _ := syscall.UTF16FromString(text)
	rc := r
	// Always pass DT_NOPREFIX so '&' renders literally instead of turning into an underscore mnemonic.
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtNoPrefix))
	procSelectObject.Call(hdc, oldF)
}

func (a *App) drawButton(hdc uintptr, id, arg, label string, r rect, bg, border, fg uintptr) {
	fillRounded(hdc, r, dp(8, a.dpi), bg, border)
	drawText(hdc, label, r, a.fontSmall, fg, dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis)
	a.buttons = append(a.buttons, hitButton{id: id, arg: arg, box: r})
}

func copyToClipboard(hwnd uintptr, text string) {
	if text == "" {
		return
	}
	u16, err := syscall.UTF16FromString(text)
	if err != nil {
		return
	}
	size := uintptr(len(u16) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, size)
	if hMem == 0 {
		return
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return
	}
	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u16[0])), size)
	procGlobalUnlock.Call(hMem)

	ok, _, _ := procOpenClipboard.Call(hwnd)
	if ok != 0 {
		procEmptyClipboard.Call()
		setOK, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
		procCloseClipboard.Call()
		if setOK == 0 {
			procGlobalFree.Call(hMem)
		}
	} else {
		procGlobalFree.Call(hMem)
	}
}

func openURL(rawURL string) {
	if !strings.HasPrefix(rawURL, "https://") {
		return
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	u, _ := syscall.UTF16PtrFromString(rawURL)
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(u)), 0, 0, swShow)
}

func pickFolder(hwnd uintptr, title string) string {
	if p, ok := pickFolderModern(hwnd, title); ok {
		return p
	}
	t, _ := syscall.UTF16PtrFromString(title)
	disp := make([]uint16, 260)
	bi := browseInfoW{
		hwndOwner:      hwnd,
		pszDisplayName: &disp[0],
		lpszTitle:      t,
		ulFlags:        bifReturnOnlyFSDirs | bifNewDialogStyle,
	}
	pidl, _, _ := procSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return ""
	}
	pathBuf := make([]uint16, 260)
	ok, _, _ := procSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&pathBuf[0])))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(pathBuf)
}

func extractParentDomain(domains []string) string {
	for _, d := range domains {
		d = strings.TrimSpace(strings.ToLower(d))
		parts := strings.Split(d, ".")
		if len(parts) >= 2 {
			return strings.Join(parts[len(parts)-2:], ".")
		}
	}
	return ""
}
