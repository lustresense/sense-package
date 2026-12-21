package calibrate

import (
	"devbridge/internal/core/config"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

type Verdict string

const (
	VerdictSafe    Verdict = "SAFE"
	VerdictWarn    Verdict = "WARN"
	VerdictBlocked Verdict = "BLOCKED"
)

type CloudflareState string

const (
	CFNotInstalled   CloudflareState = "NOT_INSTALLED"
	CFFreshReady     CloudflareState = "FRESH_READY"
	CFExistingConfig CloudflareState = "MULTI_TUNNEL_READY"
	CFActiveRunning  CloudflareState = "MULTI_TUNNEL_ACTIVE"
)

const (
	TunnelMgmtNone   = "NONE"
	TunnelMgmtLocal  = "LOCAL_CONFIG"
	TunnelMgmtRemote = "REMOTE_MANAGED"
)

type CheckItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // OK, WARN, FAIL
	Detail string `json:"detail"`
	Action string `json:"action,omitempty"`
}

type Report struct {
	CheckedAt          string            `json:"checked_at"`
	OS                 string            `json:"os"`
	Verdict            Verdict           `json:"verdict"`
	CloudflareState    CloudflareState   `json:"cloudflare_state"`
	TunnelManagement   string            `json:"tunnel_management"`
	ExistingConfigPath string            `json:"existing_config_path,omitempty"`
	CloudflaredBinary  string            `json:"cloudflared_binary,omitempty"`
	CloudflaredVersion string            `json:"cloudflared_version,omitempty"`
	ExistingDomains    []string          `json:"existing_domains,omitempty"`
	DomainConfigs      map[string]string `json:"domain_configs,omitempty"`
	ExistingCertPem    bool              `json:"existing_cert_pem"`
	ActiveCFProcess    bool              `json:"active_cf_process"`
	ActiveCFService    bool              `json:"active_cf_service"`
	ExistingDevConfig  bool              `json:"existing_devbridge_config"`
	SuggestedMCPAddr   string            `json:"suggested_mcp_addr,omitempty"`
	SuggestedAdminAddr string            `json:"suggested_admin_addr,omitempty"`
	Summary            string            `json:"summary"`
	Checks             []CheckItem       `json:"checks"`
}

// Run performs a 100% read-only, non-destructive preflight calibration.
// Multi-tunnel and shared-domain path routing on the same device are fully supported.
func Run(cfg *config.Config, cfgPath string) *Report {
	if cfg == nil {
		cfg = config.Default()
	}
	rep := &Report{
		CheckedAt:          time.Now().UTC().Format(time.RFC3339),
		OS:                 runtime.GOOS,
		Verdict:            VerdictSafe,
		TunnelManagement:   TunnelMgmtNone,
		SuggestedMCPAddr:   cfg.ListenMCP,
		SuggestedAdminAddr: cfg.AdminAddr,
		Checks:             make([]CheckItem, 0, 6),
	}

	// 1. Check cloudflared binary
	bin, ver := detectCloudflared(cfg.Tunnel.CloudflaredPath)
	rep.CloudflaredBinary = bin
	rep.CloudflaredVersion = ver
	if bin == "" {
		rep.CloudflareState = CFNotInstalled
		rep.Checks = append(rep.Checks, CheckItem{
			ID:     "cloudflared_bin",
			Title:  "Binary cloudflared",
			Status: "WARN",
			Detail: "cloudflared belum terpasang di PATH atau folder ./bin/.",
			Action: "Pasang cloudflared dulu (atau klik Pasang CF di Wizard) sebelum menyalakan tunnel.",
		})
	} else {
		rep.Checks = append(rep.Checks, CheckItem{
			ID:     "cloudflared_bin",
			Title:  "Binary cloudflared",
			Status: "OK",
			Detail: fmt.Sprintf("Ditemukan di %s (%s)", bin, ver),
		})
	}

	// 2. Inspect existing Cloudflare tunnels/configs (local config.yml vs remote token)
	certFound, cfCfgPath, domains, domCfgs := scanExistingCloudflareConfigs()
	rep.ExistingCertPem = certFound
	rep.ExistingConfigPath = cfCfgPath
	rep.ExistingDomains = domains
	rep.DomainConfigs = domCfgs
	rep.ActiveCFProcess = isCloudflaredRunning()
	rep.ActiveCFService = hasCloudflaredService()

	if cfCfgPath != "" && len(domains) > 0 {
		rep.TunnelManagement = TunnelMgmtLocal
	} else if rep.ActiveCFProcess || rep.ActiveCFService {
		rep.TunnelManagement = TunnelMgmtRemote
	} else {
		rep.TunnelManagement = TunnelMgmtNone
	}

	if bin != "" {
		switch {
		case rep.ActiveCFProcess || rep.ActiveCFService:
			rep.CloudflareState = CFActiveRunning
			domInfo := ""
			if len(domains) > 0 {
				domInfo = fmt.Sprintf(" (%s, %s)", strings.Join(domains, ", "), rep.TunnelManagement)
			} else {
				domInfo = fmt.Sprintf(" (%s)", rep.TunnelManagement)
			}
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "cloudflare_existing",
				Title:  "Multi-Tunnel Cloudflare",
				Status: "OK",
				Detail: "Tunnel Cloudflare lain aktif" + domInfo + " - aman berdampingan atau numpang path /devbridge tanpa menimpa service lama.",
			})
		case certFound || len(domains) > 0:
			rep.CloudflareState = CFExistingConfig
			domInfo := "cert.pem"
			if len(domains) > 0 {
				domInfo = strings.Join(domains, ", ")
			}
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "cloudflare_existing",
				Title:  "Multi-Tunnel Cloudflare",
				Status: "OK",
				Detail: fmt.Sprintf("Config Cloudflare lama terdeteksi (%s, %s) - siap numpang path /devbridge atau bikin subdomain baru.", domInfo, rep.TunnelManagement),
			})
		default:
			rep.CloudflareState = CFFreshReady
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "cloudflare_existing",
				Title:  "Status Cloudflare",
				Status: "OK",
				Detail: "Belum ada config Cloudflare lama - bersih dan siap dipakai.",
			})
		}
	}

	// 3. Check configured Fixed Hostname DNS if user set a real domain
	host := strings.TrimSpace(cfg.Tunnel.FixedHostname)
	if host != "" && !strings.HasSuffix(host, ".domain.com") && host != "domain.com" {
		cleanHost := strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
		cleanHost = strings.TrimSuffix(cleanHost, "/")
		cname, cnameErr := net.LookupCNAME(cleanHost)
		addrs, addrErr := net.LookupHost(cleanHost)
		if cnameErr == nil && strings.Contains(strings.ToLower(cname), "cfargotunnel.com") {
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "fixed_domain_dns",
				Title:  "DNS Domain Fixed",
				Status: "OK",
				Detail: fmt.Sprintf("%s sudah mengarah ke Cloudflare Tunnel (%s).", cleanHost, strings.TrimSuffix(cname, ".")),
			})
		} else if addrErr == nil && len(addrs) > 0 {
			inExisting := false
			for _, ed := range rep.ExistingDomains {
				if strings.EqualFold(ed, cleanHost) {
					inExisting = true
					break
				}
			}
			if inExisting || cfg.Tunnel.Mode == config.TunnelShared || cfg.Tunnel.Mode == config.TunnelFixed {
				rep.Checks = append(rep.Checks, CheckItem{
					ID:     "fixed_domain_dns",
					Title:  "DNS Domain Fixed",
					Status: "OK",
					Detail: fmt.Sprintf("%s aktif di Cloudflare (%s).", cleanHost, addrs[0]),
				})
			} else {
				rep.Checks = append(rep.Checks, CheckItem{
					ID:     "fixed_domain_dns",
					Title:  "DNS Domain Fixed",
					Status: "WARN",
					Detail: fmt.Sprintf("%s sudah aktif di DNS (%s). Pastikan subdomain atau path khusus untuk DevBridge.", cleanHost, addrs[0]),
				})
			}
		} else {
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "fixed_domain_dns",
				Title:  "DNS Domain Fixed",
				Status: "WARN",
				Detail: fmt.Sprintf("Domain %s belum ter-resolve di DNS.", cleanHost),
				Action: "Tambahkan Public Hostname di Cloudflare Zero Trust atau gunakan mode Trial dulu.",
			})
		}
	}

	// 4. Check MCP local port + auto-suggest next free port if busy
	mcpCheck, mcpSuggested := checkLocalPort("mcp_port", "Port Lokal MCP ("+cfg.ListenMCP+")", cfg.ListenMCP, "mcp")
	rep.SuggestedMCPAddr = mcpSuggested
	rep.Checks = append(rep.Checks, mcpCheck)

	// 5. Check Admin IPC safety (Windows port or Linux Unix socket)
	if runtime.GOOS == "windows" && cfg.AdminAddr != "" {
		adminCheck, adminSuggested := checkLocalPort("admin_ipc", "Port Admin IPC ("+cfg.AdminAddr+")", cfg.AdminAddr, "admin")
		rep.SuggestedAdminAddr = adminSuggested
		rep.Checks = append(rep.Checks, adminCheck)
	} else if cfg.AdminSocket != "" {
		if _, err := os.Stat(cfg.AdminSocket); err == nil {
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "admin_ipc",
				Title:  "Unix Socket Admin",
				Status: "OK",
				Detail: fmt.Sprintf("Socket %s aktif (DevBridge sudah berjalan).", cfg.AdminSocket),
			})
		} else {
			rep.Checks = append(rep.Checks, CheckItem{
				ID:     "admin_ipc",
				Title:  "Unix Socket Admin",
				Status: "OK",
				Detail: fmt.Sprintf("Path %s bersih dan siap dipakai.", cfg.AdminSocket),
			})
		}
	}

	// 6. Check existing DevBridge config so installer never overwrites
	if cfgPath == "" {
		cfgPath = config.DefaultConfigPath()
	}
	if _, err := os.Stat(cfgPath); err == nil {
		rep.ExistingDevConfig = true
		rep.Checks = append(rep.Checks, CheckItem{
			ID:     "devbridge_config",
			Title:  "Config DevBridge",
			Status: "OK",
			Detail: fmt.Sprintf("Config ditemukan di %s (tidak akan ditimpa).", cfgPath),
		})
	} else {
		rep.Checks = append(rep.Checks, CheckItem{
			ID:     "devbridge_config",
			Title:  "Config DevBridge",
			Status: "OK",
			Detail: "Belum ada config DevBridge sebelumnya - aman untuk instalasi baru.",
		})
	}

	// Compute overall verdict
	hasFail := false
	hasWarn := false
	for _, c := range rep.Checks {
		if c.Status == "FAIL" {
			hasFail = true
		} else if c.Status == "WARN" {
			hasWarn = true
		}
	}
	switch {
	case hasFail:
		rep.Verdict = VerdictBlocked
		rep.Summary = fmt.Sprintf("BENTROK PORT: Gunakan port bebas saran %s / %s.", rep.SuggestedMCPAddr, rep.SuggestedAdminAddr)
	case hasWarn:
		rep.Verdict = VerdictWarn
		if rep.CloudflareState == CFNotInstalled {
			rep.Summary = "PERHATIAN: cloudflared belum terpasang. Service lokal aman, tapi tunnel butuh cloudflared."
		} else {
			rep.Summary = "PERHATIAN: Cek catatan di atas - aman dilanjutkan."
		}
	default:
		rep.Verdict = VerdictSafe
		if rep.CloudflareState == CFActiveRunning || rep.CloudflareState == CFExistingConfig {
			rep.Summary = fmt.Sprintf("AMAN (Multi-Tunnel): Siap numpang path /devbridge atau jalan berdampingan di port %s.", cfg.ListenMCP)
		} else {
			rep.Summary = fmt.Sprintf("AMAN: Lingkungan bersih, cloudflared siap, port %s bebas.", cfg.ListenMCP)
		}
	}

	return rep
}
