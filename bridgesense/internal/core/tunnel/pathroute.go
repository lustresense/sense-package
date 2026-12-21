package tunnel

import (
	"devbridge/internal/core/procutil"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	pathRouteBegin = "# BEGIN DEVBRIDGE PATH ROUTE"
	pathRouteEnd   = "# END DEVBRIDGE PATH ROUTE"
)

var validBasePathRe = regexp.MustCompile(`^/[a-z0-9][a-z0-9_-]{0,31}$`)

type PathRouteRequest struct {
	Hostname   string `json:"hostname"`
	BasePath   string `json:"base_path"`
	ConfigPath string `json:"config_path,omitempty"`
}

type PathRouteResult struct {
	Hostname      string `json:"hostname"`
	BasePath      string `json:"base_path"`
	MCPURL        string `json:"mcp_url"`
	Mode          string `json:"mode"` // "local_patched" or "remote_manual"
	ConfigPath    string `json:"config_path,omitempty"`
	BackupPath    string `json:"backup_path,omitempty"`
	Validated     bool   `json:"validated"`
	ServiceTarget string `json:"service_target"`
	Instructions  string `json:"instructions,omitempty"`
}

// ValidateBasePath enforces a safe, single-segment URL prefix (e.g. "/devbridge")
// that cannot collide with root /mcp, /oauth, or /.well-known endpoints.
func ValidateBasePath(raw string) (string, error) {
	p := strings.TrimSpace(strings.ToLower(raw))
	if p == "" {
		return "/devbridge", nil
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if !validBasePathRe.MatchString(p) {
		return "", errors.New("path tidak valid (gunakan format seperti /devbridge, huruf kecil, angka, tanda - atau _)")
	}
	switch p {
	case "/mcp", "/oauth", "/.well-known", "/healthz":
		return "", fmt.Errorf("path %s dicadangkan oleh service root, gunakan nama lain seperti /devbridge", p)
	}
	return p, nil
}

// ApplyPathRoute safely inserts a guarded path ingress block strictly ABOVE the existing
// hostname rule in a local cloudflared config.yml, creating a timestamped backup and
// verifying the result with `cloudflared tunnel --config <tmp> ingress validate/rule` before committing.
func ApplyPathRoute(cfBin, configPath, hostname, basePath, listenMCP string) (*PathRouteResult, error) {
	cleanHost, err := ValidateHostname(hostname)
	if err != nil {
		return nil, err
	}
	cleanPath, err := ValidateBasePath(basePath)
	if err != nil {
		return nil, err
	}
	serviceURL := "http://" + strings.TrimPrefix(strings.TrimPrefix(listenMCP, "http://"), "https://")
	mcpURL := fmt.Sprintf("https://%s%s/mcp", cleanHost, cleanPath)

	// Remote-managed tunnel (no local config.yml): return ready-to-paste instructions for Cloudflare Dashboard
	if strings.TrimSpace(configPath) == "" {
		return &PathRouteResult{
			Hostname:      cleanHost,
			BasePath:      cleanPath,
			MCPURL:        mcpURL,
			Mode:          "remote_manual",
			ServiceTarget: serviceURL,
			Instructions: fmt.Sprintf(
				"Tunnel ini dikelola via Cloudflare Zero Trust Dashboard. Tambahkan 1 Public Hostname baru: Subdomain/Domain = %s | Path = %s | Service = %s (rule lama tetap aman).",
				cleanHost, strings.TrimPrefix(cleanPath, "/"), serviceURL,
			),
		}, nil
	}

	rawBytes, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca %s: %w", configPath, err)
	}
	origContent := string(rawBytes)

	// Create timestamped backup before making any changes
	bakPath := fmt.Sprintf("%s.devbridge-bak-%s", configPath, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(bakPath, rawBytes, 0600); err != nil {
		return nil, fmt.Errorf("gagal membuat backup config: %w", err)
	}

	patched, err := insertPathRouteYAML(origContent, cleanHost, cleanPath, serviceURL)
	if err != nil {
		return nil, err
	}

	// Write to temp file and validate with cloudflared if binary is available
	tmpPath := configPath + ".devbridge-tmp.yml"
	if err := os.WriteFile(tmpPath, []byte(patched), 0600); err != nil {
		return nil, fmt.Errorf("gagal menulis temp config: %w", err)
	}
	defer func() { _ = os.Remove(tmpPath) }()

	validated := false
	if strings.TrimSpace(cfBin) != "" {
		if err := validateIngressWithCloudflared(cfBin, tmpPath, cleanHost, cleanPath, serviceURL); err != nil {
			return nil, fmt.Errorf("validasi cloudflared gagal (config lama tetap utuh): %w", err)
		}
		validated = true
	}

	if err := os.Rename(tmpPath, configPath); err != nil {
		// Cross-device or Windows overwrite fallback
		if wErr := os.WriteFile(configPath, []byte(patched), 0600); wErr != nil {
			return nil, fmt.Errorf("gagal menyimpan config baru: %w", wErr)
		}
	}

	return &PathRouteResult{
		Hostname:      cleanHost,
		BasePath:      cleanPath,
		MCPURL:        mcpURL,
		Mode:          "local_patched",
		ConfigPath:    configPath,
		BackupPath:    bakPath,
		Validated:     validated,
		ServiceTarget: serviceURL,
		Instructions: fmt.Sprintf(
			"Rule %s aktif di atas %s (backup: %s). Restart cloudflared eksisting agar route langsung jalan.",
			cleanPath, cleanHost, filepath.Base(bakPath),
		),
	}, nil
}

// RemovePathRoute strips ONLY the guarded DevBridge path route block from config.yml,
// leaving all existing rules untouched.
func RemovePathRoute(configPath string) (bool, error) {
	if strings.TrimSpace(configPath) == "" {
		return false, nil
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	cleaned, changed := stripPathRouteBlock(string(raw))
	if !changed {
		return false, nil
	}
	tmp := configPath + ".devbridge-clean.tmp"
	if err := os.WriteFile(tmp, []byte(cleaned), 0600); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, configPath); err != nil {
		_ = os.Remove(tmp)
		return false, os.WriteFile(configPath, []byte(cleaned), 0600)
	}
	return true, nil
}

func stripPathRouteBlock(content string) (string, bool) {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	removed := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, pathRouteBegin) {
			inBlock = true
			removed = true
			continue
		}
		if inBlock {
			if strings.HasPrefix(trim, pathRouteEnd) {
				inBlock = false
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, eol), removed
}

func insertPathRouteYAML(content, hostname, basePath, serviceURL string) (string, error) {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	cleaned, _ := stripPathRouteBlock(content)
	norm := strings.ReplaceAll(cleaned, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	// Find ingress: section and locate the exact start line (`- `) of either the matching
	// hostname entry (even if `service:` precedes `hostname:` in that YAML item) or the catch-all rule.
	inIngress := false
	insertIdx := -1
	catchAllIdx := -1
	indent := "  "
	catchAllIndent := "  "
	curItemIdx := -1
	curItemIndent := "  "

	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			if strings.HasPrefix(trim, "ingress:") {
				inIngress = true
				continue
			}
			if inIngress && !strings.HasPrefix(trim, "- ") && trim != "-" {
				break
			}
		}
		if !inIngress {
			continue
		}
		if strings.HasPrefix(trim, "- ") {
			curItemIdx = i
			curItemIndent = leadingWhitespace(line)
		}
		// Match hostname on either `- hostname: ...` or subsequent indented `hostname: ...` line
		if strings.Contains(trim, "hostname:") {
			parts := strings.SplitN(trim, "hostname:", 2)
			if len(parts) == 2 {
				rawH := parts[1]
				if idx := strings.Index(rawH, "#"); idx >= 0 {
					rawH = rawH[:idx]
				}
				h := strings.Trim(strings.TrimSpace(rawH), `"'`)
				if strings.EqualFold(h, hostname) {
					if curItemIdx >= 0 {
						insertIdx = curItemIdx
						indent = curItemIndent
					} else {
						insertIdx = i
						indent = leadingWhitespace(line)
					}
					break
				}
			}
		}
		// Fallback: catch-all rule (`- service: http_status:404`)
		if catchAllIdx == -1 && strings.HasPrefix(trim, "- ") && strings.Contains(trim, "service:") && !strings.Contains(trim, "hostname:") {
			catchAllIdx = i
			catchAllIndent = leadingWhitespace(line)
		}
	}

	if insertIdx == -1 {
		if catchAllIdx != -1 {
			insertIdx = catchAllIdx
			indent = catchAllIndent
		} else {
			return "", fmt.Errorf("bagian 'ingress:' atau hostname '%s' tidak ditemukan di config.yml", hostname)
		}
	}

	block := []string{
		indent + pathRouteBegin + " (managed by DevBridge)",
		fmt.Sprintf("%s- hostname: %s", indent, hostname),
		fmt.Sprintf("%s  path: ^%s(/.*)?$", indent, basePath),
		fmt.Sprintf("%s  service: %s", indent, serviceURL),
		indent + pathRouteEnd,
	}

	out := make([]string, 0, len(lines)+len(block))
	out = append(out, lines[:insertIdx]...)
	out = append(out, block...)
	out = append(out, lines[insertIdx:]...)
	return strings.Join(out, eol), nil
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func validateIngressWithCloudflared(cfBin, cfgFile, hostname, basePath, expectedService string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	// CRITICAL: In cloudflared (urfave/cli), `--config <file>` MUST precede the `ingress`
	// subcommand and positional `<url>` argument, otherwise cloudflared silently ignores it
	// and validates the default ~/.cloudflared/config.yml instead!
	cmd := exec.CommandContext(ctx, cfBin, "tunnel", "--config", cfgFile, "ingress", "validate")
	procutil.HideWindow(cmd)
	cmd.Dir = os.TempDir()
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ingress validate: %s (%v)", strings.TrimSpace(string(out)), err)
	}

	// Verify that /<basePath>/mcp resolves to DevBridge's local service in the staged temp config
	testURL := fmt.Sprintf("https://%s%s/mcp", hostname, basePath)
	ruleCmd := exec.CommandContext(ctx, cfBin, "tunnel", "--config", cfgFile, "ingress", "rule", testURL)
	procutil.HideWindow(ruleCmd)
	ruleCmd.Dir = os.TempDir()
	hideWindow(ruleCmd)
	if out, err := ruleCmd.CombinedOutput(); err == nil {
		if !strings.Contains(string(out), expectedService) {
			return fmt.Errorf("ingress rule %s tidak mengarah ke %s (hasil: %s)", testURL, expectedService, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
