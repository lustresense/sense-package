package uninstall

import (
	"devbridge/internal/core/tunnel"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallKeepDataVsPurgeAll(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "devbridge-data")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dataDir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"device_name":"test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfCfg := filepath.Join(tmp, "cf-config.yml")
	origCF := "ingress:\n  - hostname: mcpfig.lustresense.me\n    service: http://127.0.0.1:8787\n  - service: http_status:404\n"
	if err := os.WriteFile(cfCfg, []byte(origCF), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := tunnel.ApplyPathRoute("", cfCfg, "mcpfig.lustresense.me", "/devbridge", "127.0.0.1:44570"); err != nil {
		t.Fatal(err)
	}

	// 1. Keep Data mode must preserve config.json and cfCfg
	repKeep := Run(Options{
		PurgeData:      false,
		ConfigPath:     cfgPath,
		DataDir:        dataDir,
		SharedCFConfig: cfCfg,
		SkipOSServices: true,
	})
	if repKeep.PurgeData {
		t.Fatalf("expected PurgeData=false")
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("config.json should be kept in Keep Data mode")
	}

	// 2. Purge All mode must delete dataDir and strip DevBridge route while preserving FigCraft
	repPurge := Run(Options{
		PurgeData:      true,
		ConfigPath:     cfgPath,
		DataDir:        dataDir,
		SharedCFConfig: cfCfg,
		SkipOSServices: true,
	})
	if !repPurge.PurgeData {
		t.Fatalf("expected PurgeData=true")
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("expected dataDir to be completely deleted")
	}
	afterCF, err := os.ReadFile(cfCfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterCF), "devbridge") {
		t.Fatalf("expected DevBridge block removed from cloudflared config")
	}
	if !strings.Contains(string(afterCF), "service: http://127.0.0.1:8787") {
		t.Fatalf("expected FigCraft rule preserved after Clean Purge")
	}
}
