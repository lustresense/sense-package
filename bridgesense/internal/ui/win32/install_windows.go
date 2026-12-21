//go:build windows

package win32

import (
	"devbridge/internal/core/uninstall"
	"devbridge/internal/version"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func runRegHidden(args ...string) {
	cmd := exec.Command("reg", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	_ = cmd.Run()
}

// RegisterWindowsApp registers BridgeSense natively into Windows Settings -> Apps -> Installed Apps
// and Windows User Startup (HKCU) without needing any external PowerShell (.ps1) scripts.
func RegisterWindowsApp() {
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return
	}
	installDir := filepath.Dir(exePath)

	// 1. Windows Settings -> Apps -> Installed Apps entry
	key := `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\BridgeSense`
	runRegHidden("add", key, "/v", "DisplayName", "/t", "REG_SZ", "/d", "BridgeSense", "/f")
	runRegHidden("add", key, "/v", "DisplayVersion", "/t", "REG_SZ", "/d", version.Version, "/f")
	runRegHidden("add", key, "/v", "Publisher", "/t", "REG_SZ", "/d", version.Publisher, "/f")
	runRegHidden("add", key, "/v", "DisplayIcon", "/t", "REG_SZ", "/d", exePath+",0", "/f")
	runRegHidden("add", key, "/v", "InstallLocation", "/t", "REG_SZ", "/d", installDir, "/f")
	runRegHidden("add", key, "/v", "UninstallString", "/t", "REG_SZ", "/d", fmt.Sprintf(`"%s" --uninstall`, exePath), "/f")
	runRegHidden("add", key, "/v", "NoModify", "/t", "REG_DWORD", "/d", "1", "/f")
	runRegHidden("add", key, "/v", "NoRepair", "/t", "REG_DWORD", "/d", "1", "/f")

	// 2. Native Windows Autostart (background daemon only)
	runRegHidden("add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "BridgeSense", "/t", "REG_SZ", "/d", fmt.Sprintf(`"%s" --daemon`, exePath), "/f")
}

// RunNativeUninstall is invoked automatically by Windows Settings -> Apps -> BridgeSense -> Uninstall
// (or via `BridgeSense.exe --uninstall`). It shows a native Windows dialog asking whether to
// Clean Purge all BridgeSense data or keep config/tunnels for reinstall.
func RunNativeUninstall() {
	_, _, _ = procSetProcessDpiAwareCtx.Call(^uintptr(3))

	msg := "Anda akan menghapus BridgeSense dari Windows.\n\n" +
		"Apakah Anda juga ingin MENGHAPUS SEMUA DATA (Clean Purge)?\n\n" +
		"• Klik YES = Hapus Semua Data (%LOCALAPPDATA%\\BridgeSense & bersihkan blok /bridgesense di config.yml — tunnel Cloudflare lain Anda tetap 100% aman).\n" +
		"• Klik NO = Uninstall App & Autostart saja (simpan config & tunnel untuk reinstall nanti).\n" +
		"• Klik CANCEL = Batal."

	choice := showMessageBox("Uninstall BridgeSense v"+version.Version, msg, mbYesNoCancel|mbIconQuestion|mbSetForeground)
	if choice != idYes && choice != idNo {
		return
	}

	purge := choice == idYes
	rep := uninstall.Run(uninstall.Options{PurgeData: purge})

	var summary strings.Builder
	if purge {
		summary.WriteString("Clean Purge Total BridgeSense selesai.\n\n")
	} else {
		summary.WriteString("BridgeSense berhasil dihapus (data & config tetap disimpan).\n\n")
	}
	if len(rep.Removed) > 0 {
		summary.WriteString("Dihapus:\n")
		for _, r := range rep.Removed {
			summary.WriteString("  - " + r + "\n")
		}
	}
	if len(rep.Kept) > 0 {
		summary.WriteString("\nDisimpan:\n")
		for _, k := range rep.Kept {
			summary.WriteString("  + " + k + "\n")
		}
	}
	if len(rep.Warnings) > 0 {
		summary.WriteString("\nCatatan:\n")
		for _, w := range rep.Warnings {
			summary.WriteString("  ! " + w + "\n")
		}
	}
	summary.WriteString("\nAnda dapat menghapus file BridgeSense.exe jika sudah tidak digunakan.")

	showMessageBox("Uninstall BridgeSense Selesai", summary.String(), mbOK|mbIconInformation|mbSetForeground)
}
