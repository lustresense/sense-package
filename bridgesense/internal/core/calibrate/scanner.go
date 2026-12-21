package calibrate

import (
	"devbridge/internal/core/procutil"
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

func FindFreePort(preferredAddr string) string {
	host, portStr, err := net.SplitHostPort(preferredAddr)
	if err != nil {
		host = "127.0.0.1"
		portStr = "44570"
	}
	startPort, err := strconv.Atoi(portStr)
	if err != nil || startPort < 1024 {
		startPort = 44570
	}
	for p := startPort; p < startPort+50; p++ {
		cand := net.JoinHostPort(host, strconv.Itoa(p))
		if ln, err := net.Listen("tcp", cand); err == nil {
			_ = ln.Close()
			return cand
		}
	}
	if ln, err := net.Listen("tcp", host+":0"); err == nil {
		addr := ln.Addr().String()
		_ = ln.Close()
		return addr
	}
	return preferredAddr
}

func detectCloudflared(customPath string) (string, string) {
	candidates := make([]string, 0, 6)
	if strings.TrimSpace(customPath) != "" {
		candidates = append(candidates, customPath)
	}
	exeName := "cloudflared"
	if runtime.GOOS == "windows" {
		exeName = "cloudflared.exe"
	}
	if self, err := os.Executable(); err == nil {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(self), "bin", exeName),
			filepath.Join(filepath.Dir(self), exeName),
		)
	}
	if p, err := exec.LookPath(exeName); err == nil {
		candidates = append(candidates, p)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\Program Files (x86)\cloudflared\cloudflared.exe`,
			`C:\Program Files\cloudflared\cloudflared.exe`,
		)
	} else {
		candidates = append(candidates, "/usr/local/bin/cloudflared", "/usr/bin/cloudflared")
	}

	for _, c := range candidates {
		if c == "" {
			continue
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			cmd := exec.CommandContext(ctx, c, "--version")
			procutil.HideWindow(cmd)
			out, err := cmd.CombinedOutput()
			cancel()
			ver := "installed"
			if err == nil {
				line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
				if line != "" {
					ver = line
				}
			}
			return c, ver
		}
	}
	return "", ""
}

func scanExistingCloudflareConfigs() (bool, string, []string, map[string]string) {
	home, _ := os.UserHomeDir()
	dirs := []string{}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".cloudflared"))
	}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/etc/cloudflared")
	} else if progData := os.Getenv("PROGRAMDATA"); progData != "" {
		dirs = append(dirs, filepath.Join(progData, "cloudflared"))
	}
	return scanCloudflareDirs(dirs)
}

func scanCloudflareDirs(dirs []string) (bool, string, []string, map[string]string) {
	certFound := false
	foundCfgPath := ""
	domSet := map[string]bool{}
	domCfgs := map[string]string{}

	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, "cert.pem")); err == nil {
			certFound = true
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		// Prioritize config.yml/config.yaml first, then any other *.yml/*.yaml files
		var files []string
		for _, name := range []string{"config.yml", "config.yaml"} {
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				files = append(files, name)
			}
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			low := strings.ToLower(name)
			if low == "config.yml" || low == "config.yaml" || low == "devbridge-tunnel.yml" {
				continue
			}
			if strings.HasPrefix(low, ".") || strings.Contains(low, ".bak") || strings.Contains(low, "devbridge-bak") || strings.Contains(low, "devbridge-tmp") {
				continue
			}
			if strings.HasSuffix(low, ".yml") || strings.HasSuffix(low, ".yaml") {
				files = append(files, name)
			}
		}
		for _, name := range files {
			p := filepath.Join(d, name)
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			if foundCfgPath == "" {
				foundCfgPath = p
			}
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if strings.HasPrefix(line, "#") {
					continue
				}
				if strings.Contains(line, "hostname:") {
					parts := strings.SplitN(line, "hostname:", 2)
					if len(parts) == 2 {
						rawH := parts[1]
						if idx := strings.Index(rawH, "#"); idx >= 0 {
							rawH = rawH[:idx]
						}
						h := strings.Trim(strings.TrimSpace(rawH), `"'`)
						if h != "" && !strings.Contains(h, " ") {
							domSet[h] = true
							if _, exists := domCfgs[h]; !exists {
								domCfgs[h] = p
							}
						}
					}
				}
			}
			_ = f.Close()
		}
	}

	domains := make([]string, 0, len(domSet))
	for d := range domSet {
		domains = append(domains, d)
	}
	sort.Strings(domains)
	return certFound, foundCfgPath, domains, domCfgs
}

func isCloudflaredRunning() bool {
	if runtime.GOOS == "linux" {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return false
		}
		for _, e := range entries {
			if !e.IsDir() || e.Name()[0] < '0' || e.Name()[0] > '9' {
				continue
			}
			comm, err := os.ReadFile(filepath.Join("/proc", e.Name(), "comm"))
			if err == nil && strings.TrimSpace(string(comm)) == "cloudflared" {
				return true
			}
		}
		return false
	}
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq cloudflared.exe", "/NH")
		procutil.HideWindow(cmd)
		out, err := cmd.Output()
		if err == nil && strings.Contains(strings.ToLower(string(out)), "cloudflared.exe") {
			return true
		}
	}
	return false
}

func hasCloudflaredService() bool {
	if runtime.GOOS == "linux" {
		for _, p := range []string{"/etc/systemd/system/cloudflared.service", "/lib/systemd/system/cloudflared.service"} {
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
	}
	return false
}

func checkLocalPort(id, title, addr string, probeKind string) (CheckItem, string) {
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		_ = ln.Close()
		return CheckItem{
			ID:     id,
			Title:  title,
			Status: "OK",
			Detail: "Port bebas dan aman digunakan.",
		}, addr
	}
	client := &http.Client{Timeout: 800 * time.Millisecond}
	if probeKind == "mcp" {
		if resp, err := client.Get("http://" + addr + "/healthz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return CheckItem{
					ID:     id,
					Title:  title,
					Status: "OK",
					Detail: "DevBridge MCP sudah berjalan aktif di port ini.",
				}, addr
			}
		}
	} else if probeKind == "admin" {
		if resp, err := client.Get("http://" + addr + "/v1/ping"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && resp.Header.Get("X-DevBridge-Admin") == "1" {
				return CheckItem{
					ID:     id,
					Title:  title,
					Status: "OK",
					Detail: "DevBridge Admin IPC sudah berjalan aktif di port ini.",
				}, addr
			}
		}
	}
	alt := FindFreePort(addr)
	return CheckItem{
		ID:     id,
		Title:  title,
		Status: "FAIL",
		Detail: fmt.Sprintf("Port %s sudah dipakai aplikasi lain (saran port bebas: %s).", addr, alt),
		Action: fmt.Sprintf("Installer otomatis bisa memakai port bebas %s.", alt),
	}, alt
}
