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
	"unicode"

	"github.com/lustresense/mcpsense/internal/config"
)

var allowedEnvKeysOrder = []string{
	"PUBLIC_URL",
	"GATEKEEPER_PORT",
	"ADMIN_PORT",
	"APPROVAL_MODE",
	"FIGCRAFT_CLI_PATH",
	"FIGCRAFT_ROOT",
	"FIGCRAFT_HEADLESS",
	"SESSION_TTL_MINUTES",
	"IDLE_LOCK_MINUTES",
	"APPROVAL_TIMEOUT_SECONDS",
	"RATE_LIMIT_PER_MIN",
	"OAUTH_TOKEN_TTL_SECONDS",
	"ALLOWED_ORIGINS",
}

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

var positiveIntEnvKeys = map[string]bool{
	"SESSION_TTL_MINUTES":      true,
	"IDLE_LOCK_MINUTES":        true,
	"APPROVAL_TIMEOUT_SECONDS": true,
	"RATE_LIMIT_PER_MIN":       true,
	"OAUTH_TOKEN_TTL_SECONDS":  true,
}

// AllowedEnvKeysOrder returns the 13 allowed gatekeeper env keys in form order.
func AllowedEnvKeysOrder() []string {
	out := make([]string, len(allowedEnvKeysOrder))
	copy(out, allowedEnvKeysOrder)
	return out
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

func cleanEnvVal(v string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(v))
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validatePublicURL(v string) error {
	if strings.HasPrefix(v, "https://") {
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("invalid PUBLIC_URL: %s", v)
		}
		return nil
	}
	if strings.HasPrefix(v, "http://127.0.0.1") || strings.HasPrefix(v, "http://localhost") {
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "http" || u.User != nil {
			return fmt.Errorf("invalid PUBLIC_URL: %s", v)
		}
		host := u.Hostname()
		if host != "127.0.0.1" && host != "localhost" {
			return fmt.Errorf("invalid PUBLIC_URL host: %s", host)
		}
		return nil
	}
	return fmt.Errorf("PUBLIC_URL must start with https://, http://127.0.0.1, or http://localhost")
}

func WriteAllowedEnv(envPath string, updates map[string]string, hubPort uint16) error {
	merged := ReadAllowedEnv(envPath)
	cleanUpdates := make(map[string]string, len(updates))
	for k, v := range updates {
		if !allowedEnvKeys[k] {
			continue
		}
		cv := cleanEnvVal(v)
		cleanUpdates[k] = cv
		merged[k] = cv
	}

	if root, ok := cleanUpdates["FIGCRAFT_ROOT"]; ok {
		norm := strings.TrimRight(root, `\/`)
		if norm != "" && len(norm) <= 2 && strings.HasSuffix(norm, ":") {
			return fmt.Errorf("FIGCRAFT_ROOT cannot be a drive root (%s)", root)
		}
	}

	for _, portKey := range []string{"GATEKEEPER_PORT", "ADMIN_PORT"} {
		if v, ok := cleanUpdates[portKey]; ok && v != "" {
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 {
				return fmt.Errorf("%s must be a port between 1 and 65535", portKey)
			}
		}
	}

	gkPort, gkErr := strconv.Atoi(merged["GATEKEEPER_PORT"])
	adPort, adErr := strconv.Atoi(merged["ADMIN_PORT"])
	gkOK := merged["GATEKEEPER_PORT"] != "" && gkErr == nil && gkPort >= 1 && gkPort <= 65535
	adOK := merged["ADMIN_PORT"] != "" && adErr == nil && adPort >= 1 && adPort <= 65535
	if (gkOK && adOK && gkPort == adPort) ||
		(gkOK && hubPort != 0 && gkPort == int(hubPort)) ||
		(adOK && hubPort != 0 && adPort == int(hubPort)) {
		return fmt.Errorf("ports must be distinct (GATEKEEPER_PORT, ADMIN_PORT, %d)", hubPort)
	}

	for key := range positiveIntEnvKeys {
		if v, ok := cleanUpdates[key]; ok && v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("%s must be an integer >= 1", key)
			}
		}
	}

	if headless, ok := cleanUpdates["FIGCRAFT_HEADLESS"]; ok && headless != "" {
		if headless != "true" && headless != "false" {
			return fmt.Errorf("FIGCRAFT_HEADLESS must be \"true\" or \"false\"")
		}
	}

	if pubURL, ok := cleanUpdates["PUBLIC_URL"]; ok && pubURL != "" {
		if err := validatePublicURL(pubURL); err != nil {
			return err
		}
	}

	if mode, ok := cleanUpdates["APPROVAL_MODE"]; ok {
		if mode != "per_chat" && mode != "oauth_once" && mode != "write_guard" {
			return fmt.Errorf("invalid APPROVAL_MODE: %s", mode)
		}
	}

	raw, _ := os.ReadFile(envPath)
	content := strings.TrimSuffix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var lines []string
	if content != "" {
		lines = strings.Split(content, "\n")
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(lines)+len(cleanUpdates))
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t != "" && !strings.HasPrefix(t, "#") {
			if k, _, ok := strings.Cut(t, "="); ok {
				key := strings.TrimSpace(k)
				if allowedEnvKeys[key] {
					if v, has := cleanUpdates[key]; has {
						out = append(out, key+"="+v)
						seen[key] = true
						continue
					}
				}
			}
		}
		out = append(out, line)
	}
	keys := make([]string, 0, len(cleanUpdates))
	for k := range cleanUpdates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !seen[k] {
			out = append(out, k+"="+cleanUpdates[k])
		}
	}
	return config.AtomicWriteWithBackup(envPath, []byte(strings.Join(out, "\n")+"\n"))
}

func leadingWS(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' {
			return s[:i]
		}
	}
	return s
}

func isWidePathRegex(p string) bool {
	trimmed := strings.Trim(p, "^$")
	switch trimmed {
	case "", "/", ".*", "/.*", "/*", "(.*)", "(/.*)?", "/*$":
		return true
	}
	return false
}

// AppendTunnelIngressRule safely appends a path-locked loopback-only cloudflared ingress rule
// before the http_status:404 catch-all (or at the end of ingress: if absent) using atomic .bak write.
func AppendTunnelIngressRule(configPath, hostname, pathRegex, serviceURL string, adminPort, hubPort uint16) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("tunnel config path is required")
	}
	if hasControlChar(hostname) || hasControlChar(pathRegex) || hasControlChar(serviceURL) {
		return fmt.Errorf("tunnel ingress fields must not contain control characters")
	}
	hostname = strings.TrimSpace(hostname)
	pathRegex = strings.TrimSpace(pathRegex)
	serviceURL = strings.TrimSpace(serviceURL)

	if hostname == "" || strings.ContainsAny(hostname, " \t\"") {
		return fmt.Errorf("invalid tunnel hostname: %q", hostname)
	}
	if pathRegex == "" || isWidePathRegex(pathRegex) {
		return fmt.Errorf("tunnel path regex must be path-locked (cannot be empty, /, or .*)")
	}
	if serviceURL == "" || strings.ContainsAny(serviceURL, " \t\"") {
		return fmt.Errorf("invalid tunnel service URL: %q", serviceURL)
	}
	u, err := url.Parse(serviceURL)
	if err != nil {
		return fmt.Errorf("invalid tunnel service URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("tunnel service URL must use http or https scheme")
	}
	if u.User != nil {
		return fmt.Errorf("tunnel service URL must not embed credentials")
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return fmt.Errorf("refusing non-loopback tunnel target host: %s", host)
	}
	var port int
	if ps := u.Port(); ps != "" {
		p, err := strconv.Atoi(ps)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("invalid tunnel service port: %s", ps)
		}
		port = p
	} else if u.Scheme == "https" {
		port = 443
	} else {
		port = 80
	}
	if (adminPort != 0 && port == int(adminPort)) || (hubPort != 0 && port == int(hubPort)) {
		return fmt.Errorf("refusing to expose protected port %d in tunnel ingress", port)
	}

	raw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	content := strings.TrimSuffix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var lines []string
	if content != "" {
		lines = strings.Split(content, "\n")
	}

	hasIngress := false
	inIngress := false
	insertIdx := -1
	lastIngressIdx := -1
	indent := ""

	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if t == "ingress:" {
			hasIngress = true
			inIngress = true
			lastIngressIdx = i
			continue
		}
		if !inIngress {
			continue
		}
		isIndented := len(line) > 0 && (line[0] == ' ' || line[0] == '\t')
		if !isIndented && !strings.HasPrefix(t, "- ") {
			inIngress = false
			continue
		}
		lastIngressIdx = i
		if strings.HasPrefix(t, "- ") {
			if indent == "" {
				indent = leadingWS(line)
			}
			rest := strings.TrimSpace(strings.TrimPrefix(t, "- "))
			if strings.HasPrefix(rest, "service:") {
				svc := strings.Trim(strings.TrimSpace(strings.TrimPrefix(rest, "service:")), `"'`)
				if svc == "http_status:404" {
					insertIdx = i
					indent = leadingWS(line)
					break
				}
			}
		}
	}

	if indent == "" {
		indent = "  "
	}
	ruleLines := []string{
		indent + "- hostname: " + strconv.Quote(hostname),
		indent + "  path: " + strconv.Quote(pathRegex),
		indent + "  service: " + strconv.Quote(serviceURL),
	}

	var out []string
	switch {
	case insertIdx >= 0:
		out = make([]string, 0, len(lines)+len(ruleLines))
		out = append(out, lines[:insertIdx]...)
		out = append(out, ruleLines...)
		out = append(out, lines[insertIdx:]...)
	case hasIngress:
		pos := lastIngressIdx + 1
		out = make([]string, 0, len(lines)+len(ruleLines))
		out = append(out, lines[:pos]...)
		out = append(out, ruleLines...)
		out = append(out, lines[pos:]...)
	default:
		out = make([]string, 0, len(lines)+len(ruleLines)+1)
		out = append(out, lines...)
		out = append(out, "ingress:")
		out = append(out, ruleLines...)
	}

	return config.AtomicWriteWithBackup(configPath, []byte(strings.Join(out, "\n")+"\n"))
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
