package gatekeeper

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lustresense/mcpsense/internal/config"
)

var allowedEnvKeys = map[string]bool{
	"PUBLIC_URL":               true,
	"GATEKEEPER_PORT":          true,
	"ADMIN_PORT":               true,
	"FIGCRAFT_CLI_PATH":        true,
	"FIGCRAFT_ROOT":            true,
	"FIGCRAFT_HEADLESS":        true,
	"APPROVAL_MODE":            true,
	"SESSION_TTL_MINUTES":      true,
	"IDLE_LOCK_MINUTES":        true,
	"APPROVAL_TIMEOUT_SECONDS": true,
	"RATE_LIMIT_PER_MIN":       true,
	"OAUTH_TOKEN_TTL_SECONDS":  true,
	"ALLOWED_ORIGINS":          true,
}

type TunnelRule struct {
	Hostname  string
	PathRegex string
	Service   string
	TargetOK  bool
	Safety    string
}

var httpClient = &http.Client{Timeout: 1400 * time.Millisecond}

func validateLoopback(baseURL string) error {
	u, err := url.Parse(baseURL)
	if err != nil {
		return err
	}
	if u.Scheme != "http" {
		return fmt.Errorf("gatekeeper admin_url must use http loopback")
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return fmt.Errorf("refusing non-loopback target: %s", host)
	}
	return nil
}

func FetchState(adminURL string) map[string]any {
	if validateLoopback(adminURL) != nil {
		return nil
	}
	resp, err := httpClient.Get(strings.TrimRight(adminURL, "/") + "/api/state")
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil
	}
	return out
}

func Post(adminURL, path string, payload any) error {
	if err := validateLoopback(adminURL); err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(adminURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gatekeeper %s returned HTTP %d", path, resp.StatusCode)
	}
	return nil
}

func ReadAllowedEnv(envPath string) map[string]string {
	out := map[string]string{}
	if envPath == "" {
		return out
	}
	raw, err := os.ReadFile(envPath)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if allowedEnvKeys[key] {
			out[key] = strings.TrimSpace(v)
		}
	}
	return out
}

func WriteAllowedEnv(envPath string, updates map[string]string, hubPort uint16) error {
	if root, ok := updates["FIGCRAFT_ROOT"]; ok {
		norm := strings.TrimRight(strings.TrimSpace(root), `\/`)
		if len(norm) <= 2 && strings.HasSuffix(norm, ":") {
			return fmt.Errorf("FIGCRAFT_ROOT cannot be a drive root (%s)", root)
		}
	}
	gkPort, gkErr := strconv.Atoi(updates["GATEKEEPER_PORT"])
	adPort, adErr := strconv.Atoi(updates["ADMIN_PORT"])
	if gkErr == nil && adErr == nil {
		if gkPort == adPort || gkPort == int(hubPort) || adPort == int(hubPort) {
			return fmt.Errorf("ports must be distinct (GATEKEEPER_PORT, ADMIN_PORT, %d)", hubPort)
		}
	}
	if mode, ok := updates["APPROVAL_MODE"]; ok {
		if mode != "per_chat" && mode != "oauth_once" && mode != "write_guard" {
			return fmt.Errorf("invalid APPROVAL_MODE: %s", mode)
		}
	}

	raw, _ := os.ReadFile(envPath)
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	seen := map[string]bool{}
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t != "" && !strings.HasPrefix(t, "#") {
			if k, _, ok := strings.Cut(t, "="); ok {
				key := strings.TrimSpace(k)
				if allowedEnvKeys[key] {
					if v, has := updates[key]; has {
						clean := strings.NewReplacer("\r", "", "\n", "").Replace(v)
						out = append(out, key+"="+clean)
						seen[key] = true
						continue
					}
				}
			}
		}
		out = append(out, line)
	}
	keys := make([]string, 0, len(updates))
	for k := range updates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if allowedEnvKeys[k] && !seen[k] {
			clean := strings.NewReplacer("\r", "", "\n", "").Replace(updates[k])
			out = append(out, k+"="+clean)
		}
	}
	return config.AtomicWriteWithBackup(envPath, []byte(strings.Join(out, "\n")+"\n"))
}

// Safe line-based parser for cloudflared config.yml ingress rules.
func ParseTunnelRules(cfg config.FigcraftConfig, hubPort uint16, gatekeeperAlive bool) (string, []TunnelRule) {
	if cfg.TunnelConfig == "" {
		return "", nil
	}
	raw, err := os.ReadFile(cfg.TunnelConfig)
	if err != nil {
		return "", nil
	}
	var tunnelID string
	var rules []TunnelRule
	inIngress := false
	var curHost, curPath, curSvc string
	adminPortStr := fmt.Sprintf(":%d", cfg.AdminPort)
	hubPortStr := fmt.Sprintf(":%d", hubPort)
	localPortStr := fmt.Sprintf(":%d", cfg.LocalPort)

	flush := func() {
		if curHost != "" && curSvc != "" {
			safety := "warn_wide"
			if strings.HasSuffix(curSvc, adminPortStr) || strings.Contains(curSvc, adminPortStr+"/") ||
				strings.HasSuffix(curSvc, hubPortStr) || strings.Contains(curSvc, hubPortStr+"/") {
				safety = "blocked_admin"
			} else if curPath != "" {
				safety = "path_locked"
			}
			p := curPath
			if p == "" {
				p = "(all paths)"
			}
			rules = append(rules, TunnelRule{
				Hostname:  curHost,
				PathRegex: p,
				Service:   curSvc,
				TargetOK:  strings.Contains(curSvc, localPortStr) && gatekeeperAlive,
				Safety:    safety,
			})
		}
		curHost, curPath, curSvc = "", "", ""
	}

	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "tunnel:") {
			tunnelID = strings.TrimSpace(strings.TrimPrefix(t, "tunnel:"))
			continue
		}
		if t == "ingress:" {
			inIngress = true
			continue
		}
		if !inIngress {
			continue
		}
		if strings.HasPrefix(t, "- ") {
			flush()
			rest := strings.TrimPrefix(t, "- ")
			if strings.HasPrefix(rest, "hostname:") {
				curHost = strings.Trim(strings.TrimSpace(strings.TrimPrefix(rest, "hostname:")), `"`)
			} else if strings.HasPrefix(rest, "service:") {
				curSvc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(rest, "service:")), `"`)
			}
		} else if strings.HasPrefix(t, "hostname:") {
			curHost = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "hostname:")), `"`)
		} else if strings.HasPrefix(t, "path:") {
			curPath = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "path:")), `"`)
		} else if strings.HasPrefix(t, "service:") {
			curSvc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "service:")), `"`)
		}
	}
	flush()
	return tunnelID, rules
}
