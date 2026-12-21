package calibrate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanAllCloudflareYAMLMultiDomain(t *testing.T) {
	tmp := t.TempDir()
	// config.yml with 2 domains
	cfg1 := filepath.Join(tmp, "config.yml")
	_ = os.WriteFile(cfg1, []byte(`
tunnel: main-1
ingress:
  - hostname: alpha.example.com
    service: http://127.0.0.1:3000
  - hostname: beta.example.org
    service: http://127.0.0.1:4000
  - service: http_status:404
`), 0o600)

	// second custom tunnel file web2.yaml with 1 domain
	cfg2 := filepath.Join(tmp, "web2.yaml")
	_ = os.WriteFile(cfg2, []byte(`
tunnel: web-2
ingress:
  - hostname: gamma.mysite.io
    service: http://127.0.0.1:5000
  - service: http_status:404
`), 0o600)

	// backup file & devbridge-tunnel.yml must be IGNORED
	_ = os.WriteFile(filepath.Join(tmp, "config.yml.bak"), []byte("  - hostname: stale.backup.invalid\n"), 0o600)
	_ = os.WriteFile(filepath.Join(tmp, "devbridge-tunnel.yml"), []byte("  - hostname: ignored.devbridge.invalid\n"), 0o600)

	_, primary, domains, domCfgs := scanCloudflareDirs([]string{tmp})
	if primary != cfg1 {
		t.Fatalf("expected primary config %s, got %s", cfg1, primary)
	}
	if len(domains) != 3 {
		t.Fatalf("expected 3 detected domains, got %d: %v", len(domains), domains)
	}
	if domCfgs["alpha.example.com"] != cfg1 {
		t.Errorf("expected alpha.example.com -> %s, got %s", cfg1, domCfgs["alpha.example.com"])
	}
	if domCfgs["beta.example.org"] != cfg1 {
		t.Errorf("expected beta.example.org -> %s, got %s", cfg1, domCfgs["beta.example.org"])
	}
	if domCfgs["gamma.mysite.io"] != cfg2 {
		t.Errorf("expected gamma.mysite.io -> %s, got %s", cfg2, domCfgs["gamma.mysite.io"])
	}
	if _, bad := domCfgs["stale.backup.invalid"]; bad {
		t.Errorf("backup file .bak should NOT be scanned")
	}
	if _, bad := domCfgs["ignored.devbridge.invalid"]; bad {
		t.Errorf("devbridge-tunnel.yml should NOT be scanned")
	}
}
