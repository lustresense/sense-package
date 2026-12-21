package tunnel

import (
	"devbridge/internal/core/procutil"
	"bufio"
	"context"
	"crypto/sha256"
	"devbridge/internal/core/config"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (p *Provisioner) ProvisionFixed(
	bin string,
	cfg *config.Config,
	req ProvisionRequest,
	onSuccess func(res ProvisionResult) error,
) error {
	host, err := ValidateHostname(req.Hostname)
	if err != nil {
		p.setState(false, WizardError, err.Error(), "", req.Hostname, err.Error())
		return err
	}
	if bin == "" {
		err := errors.New("cloudflared belum terpasang; klik Pasang cloudflared dulu")
		p.setState(false, WizardError, err.Error(), "", host, err.Error())
		return err
	}

	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	p.cancel = cancel
	p.mu.Unlock()

	go func() {
		defer cancel()
		p.runProvision(ctx, bin, cfg, host, req, onSuccess)
	}()
	return nil
}

func (p *Provisioner) runProvision(
	ctx context.Context,
	bin string,
	cfg *config.Config,
	host string,
	req ProvisionRequest,
	onSuccess func(res ProvisionResult) error,
) {
	// Step 1: DNS Safety Check (especially for Apex domains)
	p.setState(true, WizardCheckingDNS, "Memeriksa DNS "+host+"...", "", host, "")
	hasConflict, detail := CheckExistingDNS(host)
	if req.IsApex && hasConflict && !req.ForceApex {
		msg := fmt.Sprintf("Domain mentah %s sudah aktif (%s). Disarankan pakai Subdomain agar website utama aman, atau klik Lanjut Timpa Apex.", host, detail)
		p.setState(false, WizardNeedApexConf, msg, "", host, "")
		return
	}

	tunnelsDir := config.DefaultTunnelsDir()
	if err := os.MkdirAll(tunnelsDir, 0700); err != nil {
		p.setState(false, WizardError, "Gagal membuat folder tunnels terisolasi", "", host, err.Error())
		return
	}
	certPath := config.DefaultOriginCertPath()

	// Step 2: Isolated Cloudflare Certificate (safely copy existing ~/.cloudflared/cert.pem if present, else true isolated login)
	needLogin := req.ForceRelogin
	reusedExistingCert := false
	if !needLogin {
		if _, err := os.Stat(certPath); err != nil {
			if copied, cerr := copyExistingUserOriginCert(certPath); cerr == nil && copied {
				reusedExistingCert = true
				p.setState(true, WizardCreating, "Memakai salinan terisolasi cert.pem Cloudflare yang sudah ada (config lama tetap aman)...", "", host, "")
			} else {
				needLogin = true
			}
		}
	}
	doIsolatedLogin := func() bool {
		_ = os.Remove(certPath)
		p.setState(true, WizardWaitingLogin, "Membuka login Cloudflare... Silakan klik Authorize di browser (batas 3 menit).", "", host, "")
		loginCtx, loginCancel := context.WithTimeout(ctx, 3*time.Minute)
		err := p.runIsolatedLogin(loginCtx, bin, certPath, host)
		loginCancel()
		if err != nil {
			if ctx.Err() != nil {
				p.setState(false, WizardCanceled, "Login Cloudflare dibatalkan atau timeout (3 menit).", "", host, "")
				return false
			}
			p.setState(false, WizardError, "Login Cloudflare gagal: "+err.Error(), "", host, err.Error())
			return false
		}
		if _, err := os.Stat(certPath); err != nil {
			p.setState(false, WizardError, "Sertifikat login Cloudflare (cert.pem terisolasi) tidak ditemukan setelah login.", "", host, "missing cert.pem")
			return false
		}
		return true
	}
	if needLogin {
		if !doIsolatedLogin() {
			return
		}
	}
	_ = reusedExistingCert

	// Step 3: Idempotent Tunnel Create (reuse local credentials if valid)
	tunnelName := cfg.Tunnel.TunnelName
	if strings.TrimSpace(tunnelName) == "" {
		tunnelName = sanitizeTunnelName(cfg.DeviceName, cfg.DeviceID)
	}
	tunnelID := strings.TrimSpace(cfg.Tunnel.TunnelID)
	credPath := ""
	if tunnelID != "" {
		cand := filepath.Join(tunnelsDir, tunnelID+".json")
		if _, err := os.Stat(cand); err == nil {
			credPath = cand
		} else {
			tunnelID = ""
		}
	}

	if tunnelID == "" {
		p.setState(true, WizardCreating, "Membuat tunnel terisolasi "+tunnelName+"...", "", host, "")
		tmpCred := filepath.Join(tunnelsDir, tunnelName+".json")
		id, err := p.runCreateTunnel(ctx, bin, certPath, tmpCred, tunnelName)
		if err != nil {
			// Idempotent retry with fresh suffix if tunnel name already existed remotely
			tunnelName = sanitizeTunnelName(cfg.DeviceName, fmt.Sprintf("%x", time.Now().Unix()%0xffff))
			tmpCred = filepath.Join(tunnelsDir, tunnelName+".json")
			id, err = p.runCreateTunnel(ctx, bin, certPath, tmpCred, tunnelName)
			if err != nil {
				p.setState(false, WizardError, "Gagal membuat tunnel Cloudflare: "+err.Error(), "", host, err.Error())
				return
			}
		}
		tunnelID = id
		credPath = filepath.Join(tunnelsDir, tunnelID+".json")
		if tmpCred != credPath {
			_ = os.Rename(tmpCred, credPath)
		}
		_ = os.Chmod(credPath, 0600)
	}

	// Step 4: Route DNS CNAME
	p.setState(true, WizardRoutingDNS, "Menghubungkan DNS "+host+" ke tunnel "+tunnelName+"...", "", host, "")
	// Always allow --overwrite-dns for subdomains (!req.IsApex) or explicitly confirmed apex domains
	// so reinstalling/re-provisioning avoids Cloudflare error code 1003 (record already exists).
	routeArgs := []string{"tunnel", "--origincert", certPath, "route", "dns"}
	if !req.IsApex || req.ForceApex || !hasConflict {
		routeArgs = append(routeArgs, "--overwrite-dns")
	}
	routeArgs = append(routeArgs, tunnelID, host)
	if out, err := runIsolatedCF(ctx, bin, certPath, routeArgs...); err != nil {
		// Retry once with --overwrite-dns if Cloudflare reported existing record (code: 1003)
		lout := strings.ToLower(out)
		if (!req.IsApex || req.ForceApex) && (strings.Contains(lout, "1003") || strings.Contains(lout, "already exists")) {
			ovArgs := []string{"tunnel", "--origincert", certPath, "route", "dns", "--overwrite-dns", tunnelID, host}
			out, err = runIsolatedCF(ctx, bin, certPath, ovArgs...)
		}
		// If we reused an existing cert from another domain/zone, trigger a fresh isolated login for this domain and retry once
		if err != nil && reusedExistingCert && doIsolatedLogin() {
			reusedExistingCert = false
			p.setState(true, WizardRoutingDNS, "Menghubungkan ulang DNS "+host+" ke tunnel "+tunnelName+"...", "", host, "")
			ovArgs := []string{"tunnel", "--origincert", certPath, "route", "dns", "--overwrite-dns", tunnelID, host}
			out, err = runIsolatedCF(ctx, bin, certPath, ovArgs...)
		}
		if err != nil {
			msg := strings.TrimSpace(out)
			if msg == "" {
				msg = err.Error()
			}
			p.setState(false, WizardError, "Gagal routing DNS Cloudflare: "+msg, "", host, msg)
			return
		}
	}

	// Step 5: Write Isolated bridgesense-tunnel.yml with mandatory catch-all 404
	p.setState(true, WizardWritingCfg, "Menulis config tunnel terisolasi (bridgesense-tunnel.yml)...", "", host, "")
	yamlPath := config.DefaultTunnelConfigPath()
	if err := WriteIsolatedTunnelYAML(yamlPath, tunnelID, credPath, host, cfg.ListenMCP); err != nil {
		p.setState(false, WizardError, "Gagal menulis config tunnel: "+err.Error(), "", host, err.Error())
		return
	}

	// Step 6: Activate tunnel via Daemon callback
	p.setState(true, WizardStarting, "Menyalakan tunnel "+host+"...", "", host, "")
	res := ProvisionResult{
		Hostname:   host,
		TunnelID:   tunnelID,
		TunnelName: tunnelName,
		ConfigFile: yamlPath,
	}
	if onSuccess != nil {
		if err := onSuccess(res); err != nil {
			p.setState(false, WizardError, "Gagal menyalakan tunnel: "+err.Error(), "", host, err.Error())
			return
		}
	}
	p.setState(false, WizardConnected, "Fixed Tunnel siap: https://"+host+"/mcp", "", host, "")
}

func copyExistingUserOriginCert(destCertPath string) (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false, nil
	}
	src := filepath.Join(home, ".cloudflared", "cert.pem")
	raw, err := os.ReadFile(src)
	if err != nil || len(raw) == 0 {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(destCertPath), 0700); err != nil {
		return false, err
	}
	if err := os.WriteFile(destCertPath, raw, 0600); err != nil {
		return false, err
	}
	return true, nil
}

func isolatedHomeEnv(baseEnv []string, tmpHome string) []string {
	stripKeys := map[string]bool{
		"HOME": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"XDG_CONFIG_HOME": true, "TUNNEL_ORIGIN_CERT": true,
	}
	env := make([]string, 0, len(baseEnv)+6)
	for _, kv := range baseEnv {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			k := strings.ToUpper(kv[:idx])
			if stripKeys[k] {
				continue
			}
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+tmpHome, "USERPROFILE="+tmpHome, "XDG_CONFIG_HOME="+tmpHome)
	if vol := filepath.VolumeName(tmpHome); vol != "" {
		rest := strings.TrimPrefix(tmpHome, vol)
		if rest == "" {
			rest = `\`
		}
		env = append(env, "HOMEDRIVE="+vol, "HOMEPATH="+rest)
	}
	return env
}

func (p *Provisioner) runIsolatedLogin(ctx context.Context, bin, certPath, host string) error {
	tmpHome := filepath.Join(filepath.Dir(certPath), "cf-login-home")
	_ = os.RemoveAll(tmpHome)
	if err := os.MkdirAll(filepath.Join(tmpHome, ".cloudflared"), 0700); err != nil {
		return err
	}
	defer os.RemoveAll(tmpHome)

	cmd := exec.CommandContext(ctx, bin, "tunnel", "login")
	procutil.HideWindow(cmd)
	cmd.Env = isolatedHomeEnv(os.Environ(), tmpHome)
	cmd.Dir = tmpHome
	hideWindow(cmd)

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return err
	}

	var tailLines []string
	doneScan := make(chan struct{})
	go func() {
		defer close(doneScan)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line != "" {
				tailLines = append(tailLines, line)
				if len(tailLines) > 8 {
					tailLines = tailLines[len(tailLines)-8:]
				}
			}
			if u := cfAuthRe.FindString(line); u != "" {
				p.setState(true, WizardWaitingLogin, "Klik Authorize di browser untuk domain "+host+" (timeout 3 menit).", u, host, "")
			}
		}
	}()

	err := cmd.Wait()
	_ = pw.Close()
	<-doneScan
	_ = pr.Close()

	// Locate newly created cert.pem inside isolated home (or fallback) and copy to certPath
	candidates := []string{
		filepath.Join(tmpHome, ".cloudflared", "cert.pem"),
		filepath.Join(tmpHome, "cert.pem"),
		certPath,
	}
	for _, cand := range candidates {
		if raw, rerr := os.ReadFile(cand); rerr == nil && len(raw) > 0 {
			if cand != certPath {
				if werr := os.WriteFile(certPath, raw, 0600); werr != nil {
					return werr
				}
			}
			return nil
		}
	}

	if err != nil {
		if len(tailLines) > 0 {
			return fmt.Errorf("%v (%s)", err, strings.Join(tailLines, " | "))
		}
		return err
	}
	// Last fallback: if cloudflared still wrote to user's default ~/.cloudflared/cert.pem
	if copied, cerr := copyExistingUserOriginCert(certPath); cerr == nil && copied {
		return nil
	}
	if len(tailLines) > 0 {
		return fmt.Errorf("cert.pem tidak ditemukan (%s)", strings.Join(tailLines, " | "))
	}
	return nil
}

func (p *Provisioner) runCreateTunnel(ctx context.Context, bin, certPath, credPath, tunnelName string) (string, error) {
	out, err := runIsolatedCF(ctx, bin, certPath,
		"tunnel", "--origincert", certPath,
		"create", "--credentials-file", credPath, tunnelName,
	)
	if err != nil {
		return "", fmt.Errorf("%v (%s)", err, strings.TrimSpace(out))
	}
	// Prefer TunnelID from generated credentials JSON for 100% accuracy
	if raw, rerr := os.ReadFile(credPath); rerr == nil {
		var creds struct {
			TunnelID string `json:"TunnelID"`
		}
		if json.Unmarshal(raw, &creds) == nil && uuidRe.MatchString(creds.TunnelID) {
			return creds.TunnelID, nil
		}
	}
	if id := uuidRe.FindString(out); id != "" {
		return id, nil
	}
	return "", errors.New("tidak dapat membaca Tunnel UUID dari output cloudflared")
}

func runIsolatedCF(ctx context.Context, bin, certPath string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	procutil.HideWindow(cmd)
	cmd.Env = append(os.Environ(), "TUNNEL_ORIGIN_CERT="+certPath)
	cmd.Dir = os.TempDir()
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// InstallCloudflared downloads the official cloudflared binary from GitHub Releases
// into ./bin/ and verifies its SHA-256 hash against the GitHub release API digest.
func (p *Provisioner) InstallCloudflared(onInstalled func(binPath string)) error {
	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	p.cancel = cancel
	p.mu.Unlock()

	go func() {
		defer cancel()
		p.setState(true, WizardInstallingCF, "Mengunduh rilis resmi cloudflared (verifikasi SHA-256)...", "", "", "")
		binPath, err := downloadVerifiedCloudflared(ctx)
		if err != nil {
			hint := "winget install Cloudflare.cloudflared"
			if runtime.GOOS != "windows" {
				hint = "curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg | sudo tee /usr/share/keyrings/cloudflare-main.gpg >/dev/null"
			}
			p.setState(false, WizardError, fmt.Sprintf("Unduh otomatis gagal (%v). Pasang manual via: %s", err, hint), "", "", err.Error())
			return
		}
		if onInstalled != nil {
			onInstalled(binPath)
		}
		p.setState(false, WizardIdle, "cloudflared terpasang & terverifikasi SHA-256 di "+binPath, "", "", "")
	}()
	return nil
}

func downloadVerifiedCloudflared(ctx context.Context) (string, error) {
	assetName := "cloudflared-linux-amd64"
	localName := "cloudflared"
	if runtime.GOOS == "windows" {
		assetName = "cloudflared-windows-amd64.exe"
		localName = "cloudflared.exe"
	}

	client := &http.Client{Timeout: 2 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/cloudflare/cloudflared/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "DevBridge-Installer")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github api status %d", resp.StatusCode)
	}

	var rel struct {
		Body   string `json:"body"`
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
			Digest             string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&rel); err != nil {
		return "", err
	}

	var dlURL, expectedSHA string
	for _, a := range rel.Assets {
		if a.Name == assetName {
			dlURL = a.BrowserDownloadURL
			if strings.HasPrefix(a.Digest, "sha256:") {
				expectedSHA = strings.TrimPrefix(a.Digest, "sha256:")
			}
			break
		}
	}
	if dlURL == "" || !strings.HasPrefix(dlURL, "https://github.com/cloudflare/cloudflared/releases/download/") {
		return "", errors.New("asset resmi cloudflared tidak ditemukan di rilis terbaru")
	}
	if expectedSHA == "" {
		// Fallback: extract SHA-256 listed alongside assetName in GitHub release body
		for _, line := range strings.Split(rel.Body, "\n") {
			if strings.Contains(line, assetName) {
				if h := sha256Re.FindString(line); h != "" {
					expectedSHA = strings.ToLower(h)
					break
				}
			}
		}
	}
	if expectedSHA == "" {
		return "", errors.New("checksum SHA-256 resmi tidak tersedia; batalkan demi keamanan")
	}

	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	binDir := filepath.Join(filepath.Dir(self), "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", err
	}
	targetPath := filepath.Join(binDir, localName)
	tmpPath := targetPath + ".download"
	defer func() { _ = os.Remove(tmpPath) }()

	dReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", err
	}
	dReq.Header.Set("User-Agent", "DevBridge-Installer")
	dResp, err := client.Do(dReq)
	if err != nil {
		return "", err
	}
	defer dResp.Body.Close()
	if dResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download status %d", dResp.StatusCode)
	}

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(dResp.Body, 120*1024*1024)); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return "", fmt.Errorf("SHA-256 tidak cocok (dapat %s, seharusnya %s)", actualSHA[:12], expectedSHA[:12])
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return "", err
	}
	return targetPath, nil
}
