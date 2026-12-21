package tunnel

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestKillOwnedCloudflaredSurgical(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix process signal test")
	}
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", tmp)

	// Spawn two dummy sleep processes: one owned by DevBridge, one unrelated (like FigCraft)
	owned := exec.Command("sleep", "30")
	if err := owned.Start(); err != nil {
		t.Fatalf("failed to start owned process: %v", err)
	}
	unrelated := exec.Command("sleep", "30")
	if err := unrelated.Start(); err != nil {
		_ = owned.Process.Kill()
		t.Fatalf("failed to start unrelated process: %v", err)
	}
	defer func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	}()

	writeOwnedCloudflaredPID(owned.Process.Pid)

	if !KillOwnedCloudflared() {
		t.Fatalf("expected KillOwnedCloudflared() to return true")
	}

	// Reap owned process and verify it terminated
	done := make(chan error, 1)
	go func() { done <- owned.Wait() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("owned process was NOT terminated by KillOwnedCloudflared()")
	}

	// Verify PID file was cleaned up
	if _, err := os.Stat(ownedCloudflaredPIDPath()); !os.IsNotExist(err) {
		t.Fatalf("expected cloudflared.pid to be removed")
	}

	// Verify unrelated process (simulating FigCraft) is STILL ALIVE
	if err := unrelated.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated process should still be alive, got: %v", err)
	}
}
