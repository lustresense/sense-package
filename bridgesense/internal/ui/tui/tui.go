//go:build linux

package tui

import (
	"context"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/uninstall"
	"devbridge/internal/version"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	ioctlTCGETS = 0x5401
	ioctlTCSETS = 0x5402
)

type termios struct {
	Iflag  uint32
	Oflag  uint32
	Cflag  uint32
	Lflag  uint32
	Line   uint8
	Cc     [32]uint8
	Ispeed uint32
	Ospeed uint32
}

func setRaw(fd int) (*termios, error) {
	var old termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlTCGETS, uintptr(unsafe.Pointer(&old)))
	if errno != 0 {
		return nil, errno
	}
	raw := old
	raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Iflag &^= syscall.IXON | syscall.ICRNL
	raw.Cc[syscall.VMIN] = 0
	raw.Cc[syscall.VTIME] = 1
	_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlTCSETS, uintptr(unsafe.Pointer(&raw)))
	if errno != 0 {
		return nil, errno
	}
	return &old, nil
}

func restoreTerm(fd int, old *termios) {
	if old != nil {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlTCSETS, uintptr(unsafe.Pointer(old)))
	}
}

func Run(client *ipc.Client) error {
	fd := int(os.Stdin.Fd())
	old, err := setRaw(fd)
	if err != nil {
		return fmt.Errorf("terminal raw mode failed (run inside an interactive SSH TTY): %w", err)
	}
	defer func() {
		fmt.Print("\x1b[?25h\x1b[?1049l")
		restoreTerm(fd, old)
	}()

	fmt.Print("\x1b[?1049h\x1b[?25l")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	refreshCh := make(chan struct{}, 8)
	go func() {
		_ = client.Watch(ctx, func(_ ipc.Event) {
			select {
			case refreshCh <- struct{}{}:
			default:
			}
		})
	}()

	keyCh := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 8)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				keyCh <- cp
			}
		}
	}()

	pane := 0
	sel := 0
	toast := ""
	uninstallModal := false
	var snap *ipc.StatusSnapshot

	reload := func() {
		s, err := client.Status()
		if err != nil {
			toast = "daemon offline: " + err.Error()
			snap = nil
			return
		}
		snap = s
	}

	reload()
	render(snap, pane, sel, toast, uninstallModal)

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if !uninstallModal {
				reload()
				render(snap, pane, sel, toast, uninstallModal)
			}

		case <-refreshCh:
			if !uninstallModal {
				reload()
				render(snap, pane, sel, toast, uninstallModal)
			}

		case k := <-keyCh:
			if len(k) == 0 {
				continue
			}
			toast = ""

			if uninstallModal {
				switch k[0] {
				case '1':
					rep := uninstall.Run(uninstall.Options{PurgeData: false})
					uninstallModal = false
					toast = fmt.Sprintf("Uninstall App selesai (%d item dihapus, data tetap disimpan).", len(rep.Removed))
					reload()
				case '2':
					rep := uninstall.Run(uninstall.Options{PurgeData: true})
					uninstallModal = false
					toast = fmt.Sprintf("Clean Purge Total selesai (%d item dihapus, tunnel lama tetap aman).", len(rep.Removed))
					reload()
				case 27, 'q', 'c':
					uninstallModal = false
					toast = "Uninstall dibatalkan."
				}
				render(snap, pane, sel, toast, uninstallModal)
				continue
			}

			if k[0] == 'q' || k[0] == 3 {
				return nil
			}
			if k[0] == 'U' {
				uninstallModal = true
			} else if k[0] == '\t' {
				pane = (pane + 1) % 2
				sel = 0
			} else if k[0] == 'j' || (len(k) >= 3 && k[0] == 27 && k[1] == '[' && k[2] == 'B') {
				sel++
			} else if k[0] == 'k' || (len(k) >= 3 && k[0] == 27 && k[1] == '[' && k[2] == 'A') {
				if sel > 0 {
					sel--
				}
			} else if k[0] == 'c' && snap != nil {
				if rep, err := client.Calibrate(); err != nil {
					toast = "calibrate err: " + err.Error()
				} else {
					toast = fmt.Sprintf("calibrate [%s] %s", rep.Verdict, rep.CloudflareState)
				}
				reload()
			} else if k[0] == 'm' && snap != nil {
				next := config.ModeSafe
				switch snap.Mode {
				case config.ModeSafe:
					next = config.ModeYolo
				case config.ModeYolo:
					next = config.ModeAuto
				default:
					next = config.ModeSafe
				}
				if err := client.SetMode(next); err != nil {
					toast = err.Error()
				} else {
					toast = "mode -> " + strings.ToUpper(string(next))
				}
				reload()
			} else if k[0] == 't' && snap != nil {
				next := config.TunnelTrial
				switch snap.Tunnel.Mode {
				case config.TunnelOff:
					next = config.TunnelTrial
				case config.TunnelTrial:
					next = config.TunnelFixed
				default:
					next = config.TunnelOff
				}
				if err := client.SetTunnel(ipc.TunnelRequest{Mode: next}); err != nil {
					toast = err.Error()
				} else {
					toast = "tunnel -> " + strings.ToUpper(string(next))
				}
				reload()
			} else if k[0] == 'K' {
				if err := client.KillAll(); err != nil {
					toast = err.Error()
				} else {
					toast = "KILL SWITCH triggered"
				}
				reload()
			} else if (k[0] == '\r' || k[0] == '\n') && snap != nil {
				if len(snap.Pending) > 0 {
					idx := sel % len(snap.Pending)
					req := snap.Pending[idx]
					proj := snap.DefaultProject
					if proj == "" && len(snap.AllowedRoots) > 0 {
						proj = snap.AllowedRoots[0]
					}
					if _, err := client.Approve(req.ReqID, proj); err != nil {
						toast = err.Error()
					} else {
						toast = "approved " + req.ReqID
					}
					reload()
				} else if pane == 1 && len(snap.DevServers) > 0 {
					idx := sel % len(snap.DevServers)
					srv := snap.DevServers[idx]
					if err := client.StopDev(srv.Name); err != nil {
						toast = err.Error()
					} else {
						toast = "stopped " + srv.Name
					}
					reload()
				}
			} else if k[0] == 'd' && snap != nil && len(snap.Pending) > 0 {
				idx := sel % len(snap.Pending)
				req := snap.Pending[idx]
				if err := client.Deny(req.ReqID, "denied in tui"); err != nil {
					toast = err.Error()
				} else {
					toast = "denied " + req.ReqID
				}
				reload()
			}
			render(snap, pane, sel, toast, uninstallModal)
		}
	}
}

func render(snap *ipc.StatusSnapshot, pane, sel int, toast string, uninstallModal bool) {
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J")

	// 2-line Unicode/ANSI DevBridge bridge-node mini-logo
	b.WriteString("\x1b[1;36m  ╭─┬─┬─╮  \x1b[1;37mDEVBRIDGE\x1b[0m \x1b[2mv" + version.Version + "\x1b[0m\r\n")
	b.WriteString("\x1b[1;34m  ◉━╩━╩━◉  \x1b[2mRemote MCP Bridge · Pure Go\x1b[0m\r\n\r\n")

	if uninstallModal {
		b.WriteString("\x1b[1;31m┌─ UNINSTALL DEVBRIDGE ─────────────────────────────────────────────┐\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m  Pilih mode uninstall:                                            \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m                                                                   \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m  \x1b[1;36m[1] Uninstall App Saja (Simpan Data)\x1b[0m                             \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m      Stop systemd & hapus service; config/tunnel tetap disimpan.  \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m                                                                   \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m  \x1b[1;33m[2] Clean Purge Total (Hapus Semua Data)\x1b[0m                         \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m      Hapus total config/data DevBridge & bersihkan blok           \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m      /devbridge di ~/.cloudflared/config.yml (tunnel lain aman!).    \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m                                                                   \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m│\x1b[0m  \x1b[2m[ESC] Batal & kembali ke TUI\x1b[0m                                     \x1b[1;31m│\x1b[0m\r\n")
		b.WriteString("\x1b[1;31m└───────────────────────────────────────────────────────────────────┘\x1b[0m\r\n")
		fmt.Print(b.String())
		return
	}

	if snap == nil {
		b.WriteString("\x1b[1;31m● OFFLINE\x1b[0m\r\n\r\n")
		b.WriteString("Service belum jalan. Jalankan: devbridge setup && sudo systemctl start devbridge\r\n")
		if toast != "" {
			b.WriteString("\x1b[33m* " + toast + "\x1b[0m\r\n")
		}
		b.WriteString("\r\n\x1b[2m[U] uninstall · [q] quit\x1b[0m")
		fmt.Print(b.String())
		return
	}

	calBadge := "\x1b[32mCAL:OK\x1b[0m"
	if snap.Calibrate != nil {
		switch snap.Calibrate.Verdict {
		case calibrate.VerdictWarn:
			calBadge = "\x1b[33mCAL:WARN\x1b[0m"
		case calibrate.VerdictBlocked:
			calBadge = "\x1b[1;31mCAL:BLOCKED\x1b[0m"
		}
	}
	lockStr := "--"
	if snap.YoloLockSecLeft > 0 {
		lockStr = fmt.Sprintf("%02d:%02d", snap.YoloLockSecLeft/60, snap.YoloLockSecLeft%60)
	}
	b.WriteString(fmt.Sprintf("\x1b[32m● ONLINE\x1b[0m | %s | mode: \x1b[1;33m%s\x1b[0m | tunnel: \x1b[1m%s\x1b[0m (%s) | lock %s\r\n",
		calBadge,
		strings.ToUpper(string(snap.Mode)),
		strings.ToUpper(string(snap.Tunnel.Mode)),
		snap.Tunnel.State,
		lockStr,
	))
	if snap.Calibrate != nil && snap.Calibrate.Verdict != calibrate.VerdictSafe {
		color := "\x1b[33m"
		if snap.Calibrate.Verdict == calibrate.VerdictBlocked {
			color = "\x1b[31m"
		}
		b.WriteString(fmt.Sprintf("%s! %s\x1b[0m\r\n", color, snap.Calibrate.Summary))
	}
	if snap.Tunnel.MCPURL != "" {
		b.WriteString(fmt.Sprintf("\x1b[2mmcp:\x1b[0m \x1b[36m%s\x1b[0m\r\n", snap.Tunnel.MCPURL))
	} else if snap.Tunnel.LastError != "" {
		b.WriteString(fmt.Sprintf("\x1b[31mtunnel err:\x1b[0m %s\r\n", snap.Tunnel.LastError))
	}
	b.WriteString("\r\n")

	if len(snap.Pending) > 0 {
		b.WriteString("\x1b[1;33mINBOX\x1b[0m \x1b[2m(enter acc · d deny)\x1b[0m\r\n")
		for i, p := range snap.Pending {
			mark := "  "
			if i == sel%len(snap.Pending) {
				mark = "\x1b[36m> \x1b[0m"
			}
			b.WriteString(fmt.Sprintf("%sNEW CHAT · %s · PIN \x1b[1;36m%s\x1b[0m (%s)\r\n", mark, p.ClientName, p.PIN, p.ReqID))
		}
		b.WriteString("\r\n")
	}

	sTitle := "SESSIONS"
	pTitle := "PORTS"
	if pane == 0 {
		sTitle = "\x1b[1;36m[SESSIONS]\x1b[0m"
	} else {
		pTitle = "\x1b[1;36m[PORTS]\x1b[0m"
	}
	b.WriteString(fmt.Sprintf("%-42s %s\r\n", sTitle, pTitle))

	maxRows := len(snap.Sessions)
	if len(snap.DevServers) > maxRows {
		maxRows = len(snap.DevServers)
	}
	if maxRows == 0 {
		b.WriteString(fmt.Sprintf("%-42s %s\r\n", "\x1b[2m(no active sessions)\x1b[0m", "\x1b[2m(no dev ports)\x1b[0m"))
	}
	for i := 0; i < maxRows; i++ {
		left := ""
		if i < len(snap.Sessions) {
			s := snap.Sessions[i]
			left = fmt.Sprintf("%s  %s (%d)", s.SessionID, filepath.Base(s.Project), s.CallCount)
		}
		right := ""
		if i < len(snap.DevServers) {
			d := snap.DevServers[i]
			st := "\x1b[31mDOWN\x1b[0m"
			if d.Running {
				st = "\x1b[32mUP\x1b[0m"
			}
			ptr := "  "
			if pane == 1 && i == sel%len(snap.DevServers) {
				ptr = "> "
			}
			right = fmt.Sprintf("%s%s :%d %s", ptr, d.Name, d.Port, st)
		}
		b.WriteString(fmt.Sprintf("%-42s %s\r\n", left, right))
	}

	b.WriteString("\r\n\x1b[2mLOGS\x1b[0m\r\n")
	logs := snap.RecentLogs
	if len(logs) > 3 {
		logs = logs[len(logs)-3:]
	}
	if len(logs) == 0 {
		b.WriteString("\x1b[2m(idle)\x1b[0m\r\n")
	}
	for _, l := range logs {
		b.WriteString(fmt.Sprintf("\x1b[2m%s\x1b[0m %s\r\n", l.TS, l.Message))
	}

	if toast != "" {
		b.WriteString("\r\n\x1b[33m* " + toast + "\x1b[0m\r\n")
	} else {
		b.WriteString("\r\n")
	}
	b.WriteString("\x1b[2mtab pane · ↑↓ select · enter acc · d deny · c cal · m mode · t tunnel · K kill · U uninstall · q quit\x1b[0m")
	fmt.Print(b.String())
}
