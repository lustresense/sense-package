package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateHostname(t *testing.T) {
	good := []struct {
		in   string
		want string
	}{
		{"laptop.lustresense.me", "laptop.lustresense.me"},
		{"https://Server.Example.COM/", "server.example.com"},
		{"my-dev.app", "my-dev.app"},
	}
	for _, tc := range good {
		got, err := ValidateHostname(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ValidateHostname(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	bad := []string{
		"",
		"localhost",
		"bad host.com",
		"evil.com\n  - service: http://127.0.0.1:22",
		"-bad.com",
		"bad..com",
		"semi;colon.com",
	}
	for _, in := range bad {
		if got, err := ValidateHostname(in); err == nil {
			t.Fatalf("expected error for invalid hostname %q, got %q", in, got)
		}
	}
}

func TestWriteIsolatedTunnelYAML(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "devbridge-tunnel.yml")
	credPath := filepath.Join(dir, "11111111-2222-3333-4444-555555555555.json")
	err := WriteIsolatedTunnelYAML(yamlPath, "11111111-2222-3333-4444-555555555555", credPath, "laptop.lustresense.me", "127.0.0.1:44570")
	if err != nil {
		t.Fatalf("WriteIsolatedTunnelYAML failed: %v", err)
	}
	raw, err := os.ReadFile(yamlPath)
	if err != nil {
		t.Fatalf("read yaml: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, "hostname: laptop.lustresense.me") {
		t.Fatalf("missing hostname in yaml:\n%s", s)
	}
	if !strings.Contains(s, "service: http://127.0.0.1:44570") {
		t.Fatalf("missing origin service in yaml:\n%s", s)
	}
	if !strings.Contains(s, "service: http_status:404") {
		t.Fatalf("missing mandatory catch-all 404 in yaml:\n%s", s)
	}
}
