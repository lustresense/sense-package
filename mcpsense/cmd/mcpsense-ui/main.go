package main

import (
	"os"
	"runtime/debug"

	"golang.org/x/sys/windows"

	"github.com/lustresense/mcpsense/assets"
	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/ui"
	"github.com/lustresense/mcpsense/internal/winutil"
)

func main() {
	// On-demand pure Win32 + GDI+ UI process (zero GPU driver DLLs, zero WebView2, zero CGO).
	// Closing exits cleanly to 0 MB while mcpsense.exe background daemon stays running.
	debug.SetGCPercent(25)
	debug.SetMemoryLimit(16 << 20)

	hMutex, ok := winutil.AcquireSingleInstance(`Local\MCPSenseUI`)
	if !ok {
		winutil.FocusExistingUI()
		return
	}
	defer func() { _ = windows.CloseHandle(hMutex) }()

	dir := config.BaseDir()
	_ = os.Chdir(os.TempDir())
	be := backend.New(dir)
	cfg := be.Config()

	_ = ui.Run(be, assets.TrayOKPNG, cfg.WindowWidth, cfg.WindowHeight)
}
