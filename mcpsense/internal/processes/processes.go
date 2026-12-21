package processes

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/lustresense/mcpsense/internal/config"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type ProcInfo struct {
	PID        uint32
	RAMMB      float64
	UptimeSecs int64
}

type Snapshot struct {
	FigCraftGatekeeper *ProcInfo
	FigCraftCLI        *ProcInfo
	Cloudflared        *ProcInfo
	HarnMCP            *ProcInfo
	HarnApp            *ProcInfo
	DevBridge          *ProcInfo
}

type processMemoryCounters struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
}

var (
	modPsapi                 = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo = modPsapi.NewProc("GetProcessMemoryInfo")
)

func queryProcessStats(pid uint32) (float64, int64) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, 0
	}
	defer windows.CloseHandle(h)

	var mc processMemoryCounters
	mc.cb = uint32(unsafe.Sizeof(mc))
	var ramMB float64
	if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mc)), uintptr(mc.cb)); r != 0 {
		ramMB = float64(int((float64(mc.workingSetSize)/(1024*1024))*10+0.5)) / 10
	}

	var createTime, exitTime, kernelTime, userTime windows.Filetime
	var uptime int64
	if windows.GetProcessTimes(h, &createTime, &exitTime, &kernelTime, &userTime) == nil {
		created := time.Unix(0, createTime.Nanoseconds())
		uptime = int64(time.Since(created).Seconds())
		if uptime < 0 {
			uptime = 0
		}
	}
	return ramMB, uptime
}

func TakeSnapshot() Snapshot {
	var snap Snapshot
	hSnap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return snap
	}
	defer windows.CloseHandle(hSnap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(hSnap, &pe); err != nil {
		return snap
	}
	for {
		name := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		switch name {
		case "figcraftgatekeeper.exe", "figcraft-cli.exe", "cloudflared.exe", "harn.exe", "harn-app.exe", "harnsense.exe", "harnsense-app.exe", "bridgesense.exe", "devbridge.exe":
			ram, up := queryProcessStats(pe.ProcessID)
			info := &ProcInfo{PID: pe.ProcessID, RAMMB: ram, UptimeSecs: up}
			switch name {
			case "figcraftgatekeeper.exe":
				snap.FigCraftGatekeeper = info
			case "figcraft-cli.exe":
				snap.FigCraftCLI = info
			case "cloudflared.exe":
				snap.Cloudflared = info
			case "harn.exe", "harnsense.exe":
				snap.HarnMCP = info
			case "harn-app.exe", "harnsense-app.exe":
				snap.HarnApp = info
			case "bridgesense.exe", "devbridge.exe":
				snap.DevBridge = info
			}
		}
		if windows.Process32Next(hSnap, &pe) != nil {
			break
		}
	}
	return snap
}

func startHidden(exe, dir string, args ...string) error {
	if exe == "" {
		return fmt.Errorf("executable path not configured")
	}
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("executable not found: %s", exe)
	}
	cmd := exec.Command(exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd.Start()
}

func StartFigCraftGatekeeper(cfg config.FigcraftConfig) error {
	return startHidden(cfg.ExePath, cfg.Dir)
}

func StartHarnCompanion(cfg config.HarnConfig) error {
	return startHidden(cfg.CompanionExe, filepath.Dir(cfg.CompanionExe), "--minimized")
}

func FindCloudflared() string {
	for _, c := range []string{
		`C:\Program Files (x86)\cloudflared\cloudflared.exe`,
		`C:\Program Files\cloudflared\cloudflared.exe`,
	} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func StartCloudflared(cfg config.FigcraftConfig) error {
	if TakeSnapshot().Cloudflared != nil {
		return nil // anti-duplicate
	}
	exe := FindCloudflared()
	if exe == "" {
		return fmt.Errorf("cloudflared.exe not found")
	}
	if cfg.TunnelName == "" {
		return fmt.Errorf("tunnel_name not configured in mcpsense.toml")
	}
	return startHidden(exe, "", "tunnel", "run", cfg.TunnelName)
}

var protectedSystemProcs = map[string]bool{
	"system":          true,
	"registry":        true,
	"smss.exe":        true,
	"csrss.exe":       true,
	"wininit.exe":     true,
	"winlogon.exe":    true,
	"services.exe":    true,
	"lsass.exe":       true,
	"svchost.exe":     true,
	"explorer.exe":    true,
	"dwm.exe":         true,
	"mcpsense.exe":    true,
	"mcpsense-ui.exe": true,
}

func StopByName(imageName string) error {
	target := strings.ToLower(strings.TrimSpace(imageName))
	if target == "" || protectedSystemProcs[target] {
		return fmt.Errorf("refusing to stop protected system process: %s", imageName)
	}
	hSnap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(hSnap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(hSnap, &pe); err != nil {
		return err
	}
	for {
		name := strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))
		if name == target {
			if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pe.ProcessID); err == nil {
				_ = windows.TerminateProcess(h, 0)
				_ = windows.CloseHandle(h)
			}
		}
		if windows.Process32Next(hSnap, &pe) != nil {
			break
		}
	}
	return nil
}

// Custom owned MCP child process tracking (in-process PID table).
var (
	customMu   sync.Mutex
	customPIDs = map[string]uint32{}
)

func isPIDAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func StartCustom(id, command string, args []string, cwd string) (uint32, error) {
	if id == "" || strings.TrimSpace(command) == "" {
		return 0, fmt.Errorf("id and command are required")
	}
	customMu.Lock()
	if old := customPIDs[id]; isPIDAlive(old) {
		customMu.Unlock()
		return old, nil
	}
	customMu.Unlock()

	exePath := command
	if _, err := os.Stat(exePath); err != nil {
		if resolved, err2 := exec.LookPath(command); err2 == nil {
			exePath = resolved
		} else {
			return 0, fmt.Errorf("executable not found: %s", command)
		}
	}
	cmd := exec.Command(exePath, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := uint32(cmd.Process.Pid)
	customMu.Lock()
	customPIDs[id] = pid
	customMu.Unlock()
	go func() {
		_ = cmd.Wait()
		customMu.Lock()
		if customPIDs[id] == pid {
			delete(customPIDs, id)
		}
		customMu.Unlock()
	}()
	return pid, nil
}

func StopCustom(id string) error {
	customMu.Lock()
	pid := customPIDs[id]
	delete(customPIDs, id)
	customMu.Unlock()
	if !isPIDAlive(pid) {
		return nil
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 0)
}

func CustomStats(id string) *ProcInfo {
	customMu.Lock()
	pid := customPIDs[id]
	customMu.Unlock()
	if !isPIDAlive(pid) {
		return nil
	}
	ram, up := queryProcessStats(pid)
	return &ProcInfo{PID: pid, RAMMB: ram, UptimeSecs: up}
}

func StopAllCustom() {
	customMu.Lock()
	ids := make([]string, 0, len(customPIDs))
	for id := range customPIDs {
		ids = append(ids, id)
	}
	customMu.Unlock()
	for _, id := range ids {
		_ = StopCustom(id)
	}
}

// FindDevBridgeExe locates an installed DevBridge.exe via Windows Uninstall Registry or %LOCALAPPDATA%\Programs\DevBridge.
func FindDevBridgeExe() string {
	for _, pair := range [][2]string{
		{`Software\Microsoft\Windows\CurrentVersion\Uninstall\BridgeSense`, "BridgeSense.exe"},
		{`Software\Microsoft\Windows\CurrentVersion\Uninstall\DevBridge`, "DevBridge.exe"},
	} {
		if k, err := registry.OpenKey(registry.CURRENT_USER, pair[0], registry.QUERY_VALUE); err == nil {
			loc, _, rerr := k.GetStringValue("InstallLocation")
			_ = k.Close()
			if rerr == nil && strings.TrimSpace(loc) != "" {
				cand := filepath.Join(strings.TrimSpace(loc), pair[1])
				if _, err := os.Stat(cand); err == nil {
					return cand
				}
			}
		}
	}
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		for _, sub := range [][2]string{{"BridgeSense", "BridgeSense.exe"}, {"DevBridge", "DevBridge.exe"}} {
			cand := filepath.Join(localApp, "Programs", sub[0], sub[1])
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func StartDevBridge() error {
	exe := FindDevBridgeExe()
	if exe == "" {
		return fmt.Errorf("BridgeSense.exe tidak ditemukan (install BridgeSense dulu)")
	}
	return startHidden(exe, os.TempDir(), "--daemon")
}

func OpenDevBridgeUI() error {
	exe := FindDevBridgeExe()
	if exe == "" {
		return fmt.Errorf("BridgeSense.exe tidak ditemukan")
	}
	cmd := exec.Command(exe)
	cmd.Dir = os.TempDir()
	return cmd.Start()
}

func StopDevBridge() error {
	if exe := FindDevBridgeExe(); exe != "" {
		cmd := exec.Command(exe, "--stop-children")
		cmd.Dir = os.TempDir()
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		_ = cmd.Run()
	}
	_ = StopByName("DevBridge.exe")
	return StopByName("BridgeSense.exe")
}

// FindHarnExe locates HarnSense or legacy HARN binaries via Registry, configured path, %LOCALAPPDATA%\Programs, or PATH.
func FindHarnExe(configuredExe, configuredCompanion string) (exePath string, companionPath string, isHarnSense bool) {
	for _, pair := range [][3]string{
		{`Software\Microsoft\Windows\CurrentVersion\Uninstall\HarnSense`, "harnsense.exe", "harnsense-app.exe"},
		{`Software\Microsoft\Windows\CurrentVersion\Uninstall\HARN`, "harn.exe", "harn-app.exe"},
	} {
		if k, err := registry.OpenKey(registry.CURRENT_USER, pair[0], registry.QUERY_VALUE); err == nil {
			loc, _, rerr := k.GetStringValue("InstallLocation")
			_ = k.Close()
			if rerr == nil && strings.TrimSpace(loc) != "" {
				dir := strings.TrimSpace(loc)
				c1 := filepath.Join(dir, pair[1])
				c2 := filepath.Join(dir, pair[2])
				if _, err := os.Stat(c1); err == nil {
					exePath = c1
					if _, err := os.Stat(c2); err == nil {
						companionPath = c2
					}
					return exePath, companionPath, strings.EqualFold(pair[1], "harnsense.exe")
				}
			}
		}
	}
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		for _, sub := range [][3]string{
			{"HarnSense", "harnsense.exe", "harnsense-app.exe"},
			{"HARN", "harn.exe", "harn-app.exe"},
		} {
			c1 := filepath.Join(localApp, "Programs", sub[0], sub[1])
			c2 := filepath.Join(localApp, "Programs", sub[0], sub[2])
			if _, err := os.Stat(c1); err == nil {
				exePath = c1
				if _, err := os.Stat(c2); err == nil {
					companionPath = c2
				}
				return exePath, companionPath, strings.EqualFold(sub[1], "harnsense.exe")
			}
		}
	}
	if configuredExe != "" {
		if _, err := os.Stat(configuredExe); err == nil {
			exePath = configuredExe
		} else if resolved, err := exec.LookPath(configuredExe); err == nil {
			exePath = resolved
		}
	}
	if exePath == "" {
		for _, bin := range []string{"harnsense.exe", "harn.exe"} {
			if resolved, err := exec.LookPath(bin); err == nil {
				exePath = resolved
				break
			}
		}
	}
	if configuredCompanion != "" {
		if _, err := os.Stat(configuredCompanion); err == nil {
			companionPath = configuredCompanion
		}
	}
	if companionPath == "" && exePath != "" {
		dir := filepath.Dir(exePath)
		for _, comp := range []string{"harnsense-app.exe", "harn-app.exe"} {
			cand := filepath.Join(dir, comp)
			if _, err := os.Stat(cand); err == nil {
				companionPath = cand
				break
			}
		}
	}
	isHS := strings.Contains(strings.ToLower(exePath), "harnsense") || strings.Contains(strings.ToLower(companionPath), "harnsense")
	return exePath, companionPath, isHS
}
