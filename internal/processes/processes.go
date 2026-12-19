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
		case "figcraftgatekeeper.exe", "figcraft-cli.exe", "cloudflared.exe", "harn.exe", "harn-app.exe":
			ram, up := queryProcessStats(pe.ProcessID)
			info := &ProcInfo{PID: pe.ProcessID, RAMMB: ram, UptimeSecs: up}
			switch name {
			case "figcraftgatekeeper.exe":
				snap.FigCraftGatekeeper = info
			case "figcraft-cli.exe":
				snap.FigCraftCLI = info
			case "cloudflared.exe":
				snap.Cloudflared = info
			case "harn.exe":
				snap.HarnMCP = info
			case "harn-app.exe":
				snap.HarnApp = info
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

var allowedStop = map[string]bool{
	"figcraftgatekeeper.exe": true,
	"cloudflared.exe":        true,
	"harn.exe":               true,
	"harn-app.exe":           true,
}

func StopByName(imageName string) error {
	target := strings.ToLower(imageName)
	if !allowedStop[target] {
		return fmt.Errorf("refusing to stop unmanaged process: %s", imageName)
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
