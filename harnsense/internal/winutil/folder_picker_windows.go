//go:build windows

package winutil

import (
	"runtime"
	"syscall"
	"unsafe"
)

var (
	modOle32             = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = modOle32.NewProc("CoTaskMemFree")
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	// CLSID_FileOpenDialog = {DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}
	clsidFileOpenDialog = comGUID{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	// IID_IFileOpenDialog  = {D57C7288-D4AD-4768-BE02-9D969532D960}
	iidIFileOpenDialog = comGUID{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
)

const (
	coinitApartmentThreaded = 0x2
	coinitDisableOLE1DDE    = 0x4
	clsctxAll               = 0x17
	fosPickFolders          = 0x00000020
	fosForceFileSystem      = 0x00000040
	fosPathMustExist        = 0x00000800
	sigdnFileSysPath        = 0x80058000
	hrErrorCancelled        = 0x800704C7
)

type iUnknownVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
}

// IFileDialog / IFileOpenDialog vtable layout (inherits IModalWindow : IUnknown)
type iFileOpenDialogVtbl struct {
	iUnknownVtbl
	Show                uintptr // 3: IModalWindow::Show(HWND)
	SetFileTypes        uintptr // 4
	SetFileTypeIndex    uintptr // 5
	GetFileTypeIndex    uintptr // 6
	Advise              uintptr // 7
	Unadvise            uintptr // 8
	SetOptions          uintptr // 9
	GetOptions          uintptr // 10
	SetDefaultFolder    uintptr // 11
	SetFolder           uintptr // 12
	GetFolder           uintptr // 13
	GetCurrentSelection uintptr // 14
	SetFileName         uintptr // 15
	GetFileName         uintptr // 16
	SetTitle            uintptr // 17
	SetOkButtonLabel    uintptr // 18
	SetFileNameLabel    uintptr // 19
	GetResult           uintptr // 20
}

type iFileOpenDialog struct {
	vtbl *iFileOpenDialogVtbl
}

type iShellItemVtbl struct {
	iUnknownVtbl
	BindToHandler  uintptr // 3
	GetParent      uintptr // 4
	GetDisplayName uintptr // 5
}

type iShellItem struct {
	vtbl *iShellItemVtbl
}

// pickFolderModern opens the modern Windows 10/11 Explorer "Select Folder" dialog
// (identical to VS Code / Zed) using COM IFileOpenDialog with FOS_PICKFOLDERS.
// Returns (path, true) if dialog ran cleanly (path=="" means user canceled),
// or ("", false) if COM initialization/creation failed so caller can fall back.
func pickFolderModern(hwnd uintptr, title string) (string, bool) {
	type res struct {
		path string
		ok   bool
	}
	ch := make(chan res, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOLE1DDE)
		// S_OK (0) or S_FALSE (1) means we must call CoUninitialize
		if hr == 0 || hr == 1 {
			defer procCoUninitialize.Call()
		}

		var dlg *iFileOpenDialog
		hr, _, _ = procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidFileOpenDialog)),
			0,
			clsctxAll,
			uintptr(unsafe.Pointer(&iidIFileOpenDialog)),
			uintptr(unsafe.Pointer(&dlg)),
		)
		if hr != 0 || dlg == nil {
			ch <- res{"", false}
			return
		}
		defer syscall.Syscall(dlg.vtbl.Release, 1, uintptr(unsafe.Pointer(dlg)), 0, 0)

		var opts uint32
		syscall.Syscall(dlg.vtbl.GetOptions, 2, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&opts)), 0)
		opts |= fosPickFolders | fosForceFileSystem | fosPathMustExist
		syscall.Syscall(dlg.vtbl.SetOptions, 2, uintptr(unsafe.Pointer(dlg)), uintptr(opts), 0)

		if title != "" {
			if tPtr, err := syscall.UTF16PtrFromString(title); err == nil {
				syscall.Syscall(dlg.vtbl.SetTitle, 2, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(tPtr)), 0)
			}
		}

		hr, _, _ = syscall.Syscall(dlg.vtbl.Show, 2, uintptr(unsafe.Pointer(dlg)), hwnd, 0)
		if hr != 0 {
			// User clicked Cancel (hrErrorCancelled) or closed dialog
			ch <- res{"", true}
			return
		}

		var item *iShellItem
		hr, _, _ = syscall.Syscall(dlg.vtbl.GetResult, 2, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&item)), 0)
		if hr != 0 || item == nil {
			ch <- res{"", true}
			return
		}
		defer syscall.Syscall(item.vtbl.Release, 1, uintptr(unsafe.Pointer(item)), 0, 0)

		var pszName uintptr
		hr, _, _ = syscall.Syscall(item.vtbl.GetDisplayName, 3, uintptr(unsafe.Pointer(item)), sigdnFileSysPath, uintptr(unsafe.Pointer(&pszName)))
		if hr != 0 || pszName == 0 {
			ch <- res{"", true}
			return
		}
		defer procCoTaskMemFree.Call(pszName)

		// Convert UTF-16 LPWSTR to Go string safely
		var buf []uint16
		for i := uintptr(0); i < 32768; i++ {
			ch16 := *(*uint16)(unsafe.Pointer(pszName + i*2))
			if ch16 == 0 {
				break
			}
			buf = append(buf, ch16)
		}
		ch <- res{syscall.UTF16ToString(buf), true}
	}()
	r := <-ch
	return r.path, r.ok
}
