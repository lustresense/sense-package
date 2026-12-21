package calibrate

import (
	"devbridge/internal/core/config"
	"net"
	"net/http"
	"testing"
)

func TestCalibrateDetectsPortConflict(t *testing.T) {
	// Occupy a random local port to simulate another non-DevBridge process
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	cfg := config.Default()
	cfg.ListenMCP = ln.Addr().String()
	cfg.AdminSocket = ""
	cfg.AdminAddr = ""

	rep := Run(cfg, t.TempDir()+"/nonexistent.json")
	if rep.Verdict != VerdictBlocked {
		t.Fatalf("expected VerdictBlocked on port conflict, got %s (%s)", rep.Verdict, rep.Summary)
	}
}

func TestCalibrateSafeOnFreePort(t *testing.T) {
	cfg := config.Default()
	cfg.ListenMCP = "127.0.0.1:0"
	cfg.AdminSocket = t.TempDir() + "/admin.sock"
	cfg.Tunnel.FixedHostname = ""

	rep := Run(cfg, t.TempDir()+"/nonexistent.json")
	if rep.Verdict == VerdictBlocked {
		t.Fatalf("expected SAFE or WARN (not BLOCKED) on free port, got %+v", rep)
	}
}

func TestCheckLocalPortRecognizesOwnAdminIPC(t *testing.T) {
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/ping" {
				w.Header().Set("X-DevBridge-Admin", "1")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("devbridge-admin"))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}),
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	chk, _ := checkLocalPort("admin_ipc", "Port Admin IPC", ln.Addr().String(), "admin")
	if chk.Status != "OK" {
		t.Fatalf("expected OK for own DevBridge Admin IPC port, got %+v", chk)
	}
}
