package tunnel

import (
	"devbridge/internal/core/procutil"
	"bufio"
	"context"
	"devbridge/internal/core/config"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type State string

const (
	StateStopped      State = "STOPPED"
	StateStarting     State = "STARTING"
	StateConnected    State = "CONNECTED"
	StateReconnecting State = "RECONNECTING"
	StateError        State = "ERROR"
)

var tryCloudflareRe = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

type Status struct {
	Mode      config.TunnelMode `json:"mode"`
	State     State             `json:"state"`
	PublicURL string            `json:"public_url"`
	MCPURL    string            `json:"mcp_url"`
	BasePath  string            `json:"base_path,omitempty"`
	LastError string            `json:"last_error,omitempty"`
	Binary    string            `json:"binary,omitempty"`
}

type EventFunc func(evType string, data map[string]any)

type Supervisor struct {
	mu           sync.RWMutex
	listenMCP    string
	cfg          config.TunnelConfig
	status       Status
	cancel       context.CancelFunc
	onEvent      EventFunc
	backoffSteps []time.Duration
}

func NewSupervisor(listenMCP string, cfg config.TunnelConfig, onEvent EventFunc) *Supervisor {
	return &Supervisor{
		listenMCP: listenMCP,
		cfg:       cfg,
		status: Status{
			Mode:     cfg.Mode,
			State:    StateStopped,
			BasePath: config.NormalizeBasePath(cfg.BasePath),
		},
		onEvent:      onEvent,
		backoffSteps: []time.Duration{1 * time.Second, 2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second},
	}
}

func (s *Supervisor) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Supervisor) emit(evType string, data map[string]any) {
	if s.onEvent != nil {
		s.onEvent(evType, data)
	}
}

func (s *Supervisor) FindBinary() (string, error) {
	s.mu.RLock()
	custom := strings.TrimSpace(s.cfg.CloudflaredPath)
	s.mu.RUnlock()
	if custom != "" {
		if _, err := os.Stat(custom); err == nil {
			return custom, nil
		}
	}
	exeName := "cloudflared"
	if runtime.GOOS == "windows" {
		exeName = "cloudflared.exe"
	}
	if self, err := os.Executable(); err == nil {
		localBin := filepath.Join(filepath.Dir(self), "bin", exeName)
		if _, err := os.Stat(localBin); err == nil {
			return localBin, nil
		}
		siblingBin := filepath.Join(filepath.Dir(self), exeName)
		if _, err := os.Stat(siblingBin); err == nil {
			return siblingBin, nil
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		for _, c := range []string{
			`C:\Program Files (x86)\cloudflared\cloudflared.exe`,
			`C:\Program Files\cloudflared\cloudflared.exe`,
		} {
			if _, err := os.Stat(c); err == nil {
				return c, nil
			}
		}
	}
	return "", errors.New("cloudflared binary not found in PATH or ./bin/")
}

func (s *Supervisor) Configure(cfg config.TunnelConfig) error {
	s.Stop()
	s.mu.Lock()
	s.cfg = cfg
	s.status = Status{
		Mode:     cfg.Mode,
		State:    StateStopped,
		BasePath: config.NormalizeBasePath(cfg.BasePath),
	}
	s.mu.Unlock()
	if cfg.Mode == config.TunnelOff {
		return nil
	}
	return s.Start()
}

func (s *Supervisor) Start() error {
	s.Stop()
	s.mu.Lock()
	mode := s.cfg.Mode
	basePath := config.NormalizeBasePath(s.cfg.BasePath)
	fixedHost := strings.TrimSpace(s.cfg.FixedHostname)
	if mode == config.TunnelOff {
		s.status.State = StateStopped
		s.mu.Unlock()
		return nil
	}

	// Shared Path Mode: rides on the user's existing Cloudflare tunnel (e.g. app.domainanda.com/devbridge/mcp)
	// No duplicate cloudflared process is spawned.
	if mode == config.TunnelShared {
		host := strings.TrimPrefix(strings.TrimPrefix(fixedHost, "https://"), "http://")
		host = strings.TrimSuffix(host, "/")
		if host == "" {
			s.status = Status{
				Mode:      mode,
				State:     StateError,
				BasePath:  basePath,
				LastError: "hostname shared path belum diatur",
			}
			s.mu.Unlock()
			return errors.New("hostname shared path belum diatur")
		}
		pub := "https://" + host + basePath
		s.status = Status{
			Mode:      mode,
			State:     StateConnected,
			BasePath:  basePath,
			PublicURL: pub,
			MCPURL:    strings.TrimSuffix(pub, "/") + "/mcp",
		}
		st := s.status
		s.mu.Unlock()
		s.emit("tunnel.connected", map[string]any{
			"mode":    string(st.Mode),
			"mcp_url": st.MCPURL,
		})
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.status = Status{
		Mode:     mode,
		State:    StateStarting,
		BasePath: basePath,
	}
	s.mu.Unlock()

	go s.runLoop(ctx)
	return nil
}

func (s *Supervisor) Stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.status.State = StateStopped
	s.status.PublicURL = ""
	s.status.MCPURL = ""
	s.mu.Unlock()
	s.emit("tunnel.stopped", map[string]any{"mode": string(s.cfg.Mode)})
}

func (s *Supervisor) runLoop(ctx context.Context) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		bin, err := s.FindBinary()
		if err != nil {
			s.setError(err.Error())
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
				continue
			}
		}
		s.mu.Lock()
		s.status.Binary = bin
		mode := s.cfg.Mode
		fixedHost := strings.TrimSpace(s.cfg.FixedHostname)
		basePath := config.NormalizeBasePath(s.cfg.BasePath)
		configFile := strings.TrimSpace(s.cfg.ConfigFile)
		tokenFile := s.cfg.TokenFile
		s.mu.Unlock()

		var cmd *exec.Cmd
		if mode == config.TunnelTrial {
			targetURL := "http://" + s.listenMCP
			cmd = exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "--url", targetURL)
			cmd.Env = os.Environ()
		} else if mode == config.TunnelFixed {
			// Mode A (Wizard Isolated Config): uses devbridge-tunnel.yml without touching ~/.cloudflared/
			if configFile != "" {
				if _, err := os.Stat(configFile); err == nil {
					cmd = exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "--config", configFile, "run")
					cmd.Env = os.Environ()
				}
			}
			// Mode B (Manual Token Fallback): passes TUNNEL_TOKEN strictly via child env var
			if cmd == nil {
				token, err := config.LoadTunnelToken(tokenFile)
				if err != nil || token == "" {
					s.setError("fixed tunnel belum dikonfigurasi (jalankan Setup Wizard di UI atau devbridge setup)")
					select {
					case <-ctx.Done():
						return
					case <-time.After(10 * time.Second):
						continue
					}
				}
				cmd = exec.CommandContext(ctx, bin, "tunnel", "--no-autoupdate", "run")
				cmd.Env = append(os.Environ(), "TUNNEL_TOKEN="+token)
			}
		} else {
			return
		}

		cmd.Dir = os.TempDir()
		hideWindow(cmd)
		stderr, err := cmd.StderrPipe()
		if err != nil {
			s.setError(err.Error())
			return
		}
		if err := cmd.Start(); err != nil {
			s.setError(fmt.Sprintf("failed to start cloudflared: %v", err))
		} else {
			writeOwnedCloudflaredPID(cmd.Process.Pid)
			attempt = 0
			sc := bufio.NewScanner(stderr)
			buf := make([]byte, 0, 16*1024)
			sc.Buffer(buf, 128*1024)
			for sc.Scan() {
				line := sc.Text()
				if mode == config.TunnelTrial {
					if u := tryCloudflareRe.FindString(line); u != "" {
						s.setConnected(u)
					}
				} else if mode == config.TunnelFixed {
					if strings.Contains(line, "Registered tunnel connection") || strings.Contains(line, "Connection registered") {
						pub := ""
						if fixedHost != "" {
							host := strings.TrimPrefix(strings.TrimPrefix(fixedHost, "https://"), "http://")
							host = strings.TrimSuffix(host, "/")
							pub = "https://" + host + basePath
						}
						s.setConnected(pub)
					}
				}
			}
			_ = cmd.Wait()
			clearOwnedCloudflaredPID()
		}

		if ctx.Err() != nil {
			return
		}
		step := s.backoffSteps[len(s.backoffSteps)-1]
		if attempt < len(s.backoffSteps) {
			step = s.backoffSteps[attempt]
		}
		attempt++
		s.mu.Lock()
		s.status.State = StateReconnecting
		s.mu.Unlock()
		s.emit("tunnel.reconnecting", map[string]any{"retry_in": step.String()})
		select {
		case <-ctx.Done():
			return
		case <-time.After(step):
		}
	}
}

func (s *Supervisor) setConnected(pubURL string) {
	s.mu.Lock()
	s.status.State = StateConnected
	s.status.LastError = ""
	if pubURL != "" {
		s.status.PublicURL = pubURL
		s.status.MCPURL = strings.TrimSuffix(pubURL, "/") + "/mcp"
	}
	st := s.status
	s.mu.Unlock()
	s.emit("tunnel.connected", map[string]any{
		"mode":    string(st.Mode),
		"mcp_url": st.MCPURL,
	})
}

func (s *Supervisor) setError(msg string) {
	s.mu.Lock()
	s.status.State = StateError
	s.status.LastError = msg
	s.mu.Unlock()
	s.emit("tunnel.error", map[string]any{"error": msg})
}

func ownedCloudflaredPIDPath() string {
	return filepath.Join(config.DefaultDataDir(), "cloudflared.pid")
}

func writeOwnedCloudflaredPID(pid int) {
	if pid <= 0 {
		return
	}
	p := ownedCloudflaredPIDPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(strconv.Itoa(pid)), 0o600)
}

func clearOwnedCloudflaredPID() {
	_ = os.Remove(ownedCloudflaredPIDPath())
}

// KillOwnedCloudflared surgically terminates ONLY the cloudflared process spawned by DevBridge
// (tracked via cloudflared.pid), without ever touching unrelated tunnels like FigCraft.
func KillOwnedCloudflared() bool {
	p := ownedCloudflaredPIDPath()
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	pidStr := strings.TrimSpace(string(b))
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		_ = os.Remove(p)
		return false
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("taskkill", "/F", "/T", "/PID", pidStr)
		procutil.HideWindow(cmd)
		cmd.Dir = os.TempDir()
		hideWindow(cmd)
		_ = cmd.Run()
	} else if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Kill()
	}
	_ = os.Remove(p)
	return true
}

// Restart restarts either DevBridge's own managed tunnel (fixed/trial) or the existing
// shared cloudflared tunnel (service or background process) so updated ingress rules take effect immediately.
func (s *Supervisor) Restart() error {
	s.mu.Lock()
	mode := s.cfg.Mode
	sharedCfg := strings.TrimSpace(s.cfg.SharedConfigFile)
	s.mu.Unlock()

	if mode == config.TunnelOff {
		return errors.New("tunnel sedang nonaktif")
	}
	if mode == config.TunnelShared {
		bin, err := s.FindBinary()
		if err != nil {
			return err
		}
		return restartSharedCloudflared(bin, sharedCfg)
	}
	s.Stop()
	time.Sleep(350 * time.Millisecond)
	return s.Start()
}

func restartSharedCloudflared(bin, sharedCfg string) error {
	if strings.TrimSpace(sharedCfg) == "" {
		return errors.New("tunnel dikelola via Cloudflare Dashboard (remote-managed); tidak perlu restart cloudflared lokal")
	}
	if runtime.GOOS == "windows" {
		// Check if cloudflared is installed as a Windows Service
		chk := exec.Command("sc", "query", "cloudflared")
		procutil.HideWindow(chk)
		chk.Dir = os.TempDir()
		hideWindow(chk)
		if chk.Run() == nil {
			stopCmd := exec.Command("sc", "stop", "cloudflared")
			procutil.HideWindow(stopCmd)
			stopCmd.Dir = os.TempDir()
			hideWindow(stopCmd)
			_ = stopCmd.Run()
			time.Sleep(1200 * time.Millisecond)
			startCmd := exec.Command("sc", "start", "cloudflared")
			procutil.HideWindow(startCmd)
			startCmd.Dir = os.TempDir()
			hideWindow(startCmd)
			if out, err := startCmd.CombinedOutput(); err != nil {
				return fmt.Errorf("gagal restart service cloudflared (butuh Run as Administrator): %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		// Standard background process: stop cloudflared.exe and start cleanly with --config
		killCmd := exec.Command("taskkill", "/F", "/IM", "cloudflared.exe")
		procutil.HideWindow(killCmd)
		killCmd.Dir = os.TempDir()
		hideWindow(killCmd)
		_ = killCmd.Run()
		time.Sleep(500 * time.Millisecond)

		args := []string{"tunnel", "--no-autoupdate", "--config", sharedCfg, "run"}
		cmd := exec.Command(bin, args...)
		procutil.HideWindow(cmd)
		cmd.Dir = os.TempDir()
		hideWindow(cmd)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("gagal menjalankan ulang cloudflared: %w", err)
		}
		return nil
	}

	// Linux: prefer systemd service if present, else restart background cloudflared process
	if exec.Command("systemctl", "is-active", "--quiet", "cloudflared").Run() == nil {
		if out, err := exec.Command("systemctl", "restart", "cloudflared").CombinedOutput(); err != nil {
			return fmt.Errorf("gagal restart systemd cloudflared: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	_ = exec.Command("pkill", "-x", "cloudflared").Run()
	time.Sleep(400 * time.Millisecond)
	cmd := exec.Command(bin, "tunnel", "--no-autoupdate", "--config", sharedCfg, "run")
	cmd.Dir = os.TempDir()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("gagal menjalankan ulang cloudflared: %w", err)
	}
	return nil
}
