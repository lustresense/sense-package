package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateBasePath(t *testing.T) {
	if p, err := ValidateBasePath(""); err != nil || p != "/devbridge" {
		t.Fatalf("expected default /devbridge, got %q err=%v", p, err)
	}
	if p, err := ValidateBasePath("devbridge/"); err != nil || p != "/devbridge" {
		t.Fatalf("expected normalized /devbridge, got %q err=%v", p, err)
	}
	if _, err := ValidateBasePath("/mcp"); err == nil {
		t.Fatalf("expected /mcp to be rejected")
	}
	if _, err := ValidateBasePath("/../etc"); err == nil {
		t.Fatalf("expected path traversal to be rejected")
	}
}

func TestApplyAndRemovePathRoutePreservesFigCraft(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "config.yml")
	initial := `tunnel: 11111111-2222-3333-4444-555555555555
credentials-file: /home/user/.cloudflared/11111111.json

ingress:
  - hostname: mcpfig.lustresense.me
    service: http://127.0.0.1:8787
  - service: http_status:404
`
	if err := os.WriteFile(cfgFile, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}

	res, err := ApplyPathRoute("", cfgFile, "mcpfig.lustresense.me", "/devbridge", "127.0.0.1:44570")
	if err != nil {
		t.Fatalf("ApplyPathRoute failed: %v", err)
	}
	if res.MCPURL != "https://mcpfig.lustresense.me/devbridge/mcp" {
		t.Fatalf("unexpected MCPURL: %s", res.MCPURL)
	}
	if res.BackupPath == "" {
		t.Fatalf("expected backup path to be created")
	}
	if _, err := os.Stat(res.BackupPath); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	patchedBytes, err := os.ReadFile(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	patched := string(patchedBytes)
	devIdx := strings.Index(patched, "path: ^/devbridge(/.*)?$")
	figIdx := strings.Index(patched, "service: http://127.0.0.1:8787")
	if devIdx == -1 || figIdx == -1 || devIdx >= figIdx {
		t.Fatalf("devbridge path rule must appear strictly ABOVE existing FigCraft rule:\n%s", patched)
	}

	// Idempotent second run should not duplicate block
	if _, err := ApplyPathRoute("", cfgFile, "mcpfig.lustresense.me", "/devbridge", "127.0.0.1:44570"); err != nil {
		t.Fatalf("second ApplyPathRoute failed: %v", err)
	}
	patched2, _ := os.ReadFile(cfgFile)
	if strings.Count(string(patched2), pathRouteBegin) != 1 {
		t.Fatalf("expected exactly 1 guarded block, got:\n%s", string(patched2))
	}

	// RemovePathRoute must strip ONLY DevBridge block and leave FigCraft intact
	changed, err := RemovePathRoute(cfgFile)
	if err != nil || !changed {
		t.Fatalf("RemovePathRoute failed: changed=%v err=%v", changed, err)
	}
	after, _ := os.ReadFile(cfgFile)
	if strings.Contains(string(after), "devbridge") {
		t.Fatalf("devbridge block still present:\n%s", string(after))
	}
	if !strings.Contains(string(after), "service: http://127.0.0.1:8787") {
		t.Fatalf("existing FigCraft rule was damaged:\n%s", string(after))
	}
}

func TestInsertPathRouteYAMLHandlesCRLFAndReversedKeys(t *testing.T) {
	orig := "tunnel: abc\r\ningress:\r\n  - service: http://127.0.0.1:8787\r\n    hostname: app.example.test\r\n  - service: http_status:404\r\n"
	patched, err := insertPathRouteYAML(orig, "app.example.test", "/devbridge", "http://127.0.0.1:44570")
	if err != nil {
		t.Fatalf("insertPathRouteYAML failed: %v", err)
	}
	if !strings.Contains(patched, "\r\n") {
		t.Fatalf("expected CRLF preserved")
	}
	idxDB := strings.Index(patched, "http://127.0.0.1:44570")
	idxOld := strings.Index(patched, "http://127.0.0.1:8787")
	if idxDB < 0 || idxOld < 0 || idxDB > idxOld {
		t.Fatalf("DevBridge path route must appear strictly ABOVE reversed-key existing rule:\n%s", patched)
	}
}

func TestValidateIngressFlagOrderBeforeSubcommand(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.yml")
	orig := "tunnel: abc\ningress:\n  - hostname: app.example.test\n    service: http://127.0.0.1:8787\n  - service: http_status:404\n"
	if err := os.WriteFile(cfgFile, []byte(orig), 0600); err != nil {
		t.Fatal(err)
	}

	// Mock cloudflared that strictly enforces urfave/cli flag order:
	//   cloudflared tunnel --config <file> ingress validate
	//   cloudflared tunnel --config <file> ingress rule <url>
	mockCF := filepath.Join(tmpDir, "mock-cloudflared")
	script := `#!/bin/sh
set -e
if [ "$1" != "tunnel" ] || [ "$2" != "--config" ] || [ -z "$3" ] || [ "$4" != "ingress" ]; then
  echo "BAD FLAG ORDER: $@" >&2
  exit 2
fi
CFG="$3"
SUB="$5"
if [ "$SUB" = "validate" ]; then
  grep -q "http://127.0.0.1:44570" "$CFG"
  echo "OK"
  exit 0
fi
if [ "$SUB" = "rule" ]; then
  grep -q "http://127.0.0.1:44570" "$CFG"
  echo "Matched rule #1 service: http://127.0.0.1:44570"
  exit 0
fi
exit 3
`
	if err := os.WriteFile(mockCF, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	res, err := ApplyPathRoute(mockCF, cfgFile, "app.example.test", "/devbridge", "127.0.0.1:44570")
	if err != nil {
		t.Fatalf("ApplyPathRoute with strict mock cloudflared failed: %v", err)
	}
	if !res.Validated {
		t.Fatalf("expected Validated=true")
	}
}

func TestInsertPathRouteYAMLZeroIndentAndInlineComment(t *testing.T) {
	orig := "tunnel: abc\ningress:\n- hostname: app.example.test # existing app\n  service: http://127.0.0.1:8787\n- service: http_status:404\n"
	patched, err := insertPathRouteYAML(orig, "app.example.test", "/devbridge", "http://127.0.0.1:44570")
	if err != nil {
		t.Fatalf("insertPathRouteYAML failed on 0-indent + inline comment: %v", err)
	}
	idxDB := strings.Index(patched, "http://127.0.0.1:44570")
	idxOld := strings.Index(patched, "http://127.0.0.1:8787")
	if idxDB < 0 || idxOld < 0 || idxDB > idxOld {
		t.Fatalf("DevBridge path route must appear strictly ABOVE 0-indent rule:\n%s", patched)
	}
}
