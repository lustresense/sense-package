package tunnel

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCopyExistingUserOriginCert(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)

	origDir := filepath.Join(tmpHome, ".cloudflared")
	if err := os.MkdirAll(origDir, 0700); err != nil {
		t.Fatal(err)
	}
	origCert := filepath.Join(origDir, "cert.pem")
	want := "-----BEGIN CERTIFICATE-----\nFAKE-EXISTING-CERT\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(origCert, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}

	destCert := filepath.Join(t.TempDir(), "tunnels", "cert.pem")
	copied, err := copyExistingUserOriginCert(destCert)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !copied {
		t.Fatalf("expected existing cert.pem to be copied")
	}
	got, err := os.ReadFile(destCert)
	if err != nil {
		t.Fatalf("failed reading dest cert: %v", err)
	}
	if string(got) != want {
		t.Fatalf("dest cert mismatch: got %q", string(got))
	}
	stillThere, err := os.ReadFile(origCert)
	if err != nil || string(stillThere) != want {
		t.Fatalf("original cert was modified or removed")
	}
}

func TestRunIsolatedLoginWritesToIsolatedHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake cloudflared test runs on Unix")
	}
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "cloudflared")
	script := `#!/bin/sh
mkdir -p "$HOME/.cloudflared"
printf '%s\n' "-----BEGIN CERTIFICATE-----" "ISOLATED-CERT" "-----END CERTIFICATE-----" > "$HOME/.cloudflared/cert.pem"
echo "You have successfully logged in."
exit 0
`
	if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	destCert := filepath.Join(tmp, "tunnels", "cert.pem")
	if err := os.MkdirAll(filepath.Dir(destCert), 0700); err != nil {
		t.Fatal(err)
	}
	p := NewProvisioner(nil)
	if err := p.runIsolatedLogin(context.Background(), fakeBin, destCert, "bridgesense.lustresense.me"); err != nil {
		t.Fatalf("runIsolatedLogin failed: %v", err)
	}
	raw, err := os.ReadFile(destCert)
	if err != nil {
		t.Fatalf("dest cert not created: %v", err)
	}
	if !strings.Contains(string(raw), "ISOLATED-CERT") {
		t.Fatalf("unexpected cert content: %q", string(raw))
	}
}
