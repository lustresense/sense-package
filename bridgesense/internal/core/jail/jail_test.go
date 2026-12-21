package jail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJailBlocksTraversalAndSymlinks(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	outside := filepath.Join(base, "secret.txt")
	if err := os.MkdirAll(proj, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("top-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(proj, "escape.txt")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatal(err)
	}

	j, err := New(proj)
	if err != nil {
		t.Fatal(err)
	}

	cases := []string{
		"../secret.txt",
		"sub/../../secret.txt",
		"/etc/passwd",
		"escape.txt",
		"COM1",
		"sub/NUL.txt",
	}
	for _, tc := range cases {
		if _, err := j.Resolve(tc); !errors.Is(err, ErrSandboxViolation) {
			t.Errorf("expected ErrSandboxViolation for %q, got %v", tc, err)
		}
	}
}

func TestJailReadWritePatchSearch(t *testing.T) {
	proj := t.TempDir()
	j, err := New(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.WriteFile("src/app.go", "package main\nfunc main() { println(\"hello\") }\n"); err != nil {
		t.Fatal(err)
	}
	got, lines, err := j.ReadFile("src/app.go", 1, 10)
	if err != nil || lines < 2 || !strings.Contains(got, "hello") {
		t.Fatalf("unexpected read result: err=%v lines=%d got=%q", err, lines, got)
	}
	n, err := j.PatchFile("src/app.go", "hello", "devbridge", false)
	if err != nil || n != 1 {
		t.Fatalf("patch failed: n=%d err=%v", n, err)
	}
	matches, err := j.Search("devbridge", 10)
	if err != nil || len(matches) != 1 {
		t.Fatalf("search failed: matches=%v err=%v", matches, err)
	}
}

func TestSanitizedEnvStripsTunnelToken(t *testing.T) {
	t.Setenv("TUNNEL_TOKEN", "super-secret-token")
	t.Setenv("DEVBRIDGE_IPC_TOKEN", "ipc-secret")
	env := SanitizedEnv()
	for _, kv := range env {
		if strings.HasPrefix(kv, "TUNNEL_TOKEN=") || strings.HasPrefix(kv, "DEVBRIDGE_") {
			t.Fatalf("secret leaked in sanitized env: %s", kv)
		}
	}
	if err := ValidateCommand("rm -rf /"); !errors.Is(err, ErrSandboxViolation) {
		t.Fatalf("expected destructive command to be blocked, got %v", err)
	}
	proj := t.TempDir()
	j, _ := New(proj)
	res, err := j.RunCommand(context.Background(), "echo ok", 5*time.Second)
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Output, "ok") {
		t.Fatalf("unexpected cmd_run: res=%+v err=%v", res, err)
	}
}

func TestCappedBufferPreventsOOM(t *testing.T) {
	cb := &cappedBuffer{max: 64}
	chunk := make([]byte, 1024)
	for i := range chunk {
		chunk[i] = 'A'
	}
	for i := 0; i < 100; i++ {
		n, err := cb.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("unexpected write result: %d, %v", n, err)
		}
	}
	if !cb.truncated {
		t.Fatalf("expected truncated=true")
	}
	if cb.buf.Len() != 64 {
		t.Fatalf("expected buffer capped at 64 bytes, got %d", cb.buf.Len())
	}
}
