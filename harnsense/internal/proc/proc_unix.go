//go:build !windows

package proc

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// RunHidden executes a command and captures stdout/stderr.
func RunHidden(name string, args ...string) (string, string, error) {
	cmd := exec.Command(name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// RunHiddenDir executes a command in a specific working directory.
func RunHiddenDir(dir, name string, args ...string) (string, string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// SpawnDetached starts a background process.
func SpawnDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	return cmd.Start()
}

// IsProcessRunning checks if any of the given process names are running via ps.
func IsProcessRunning(names []string) bool {
	if len(names) == 0 {
		return false
	}
	out, _, err := RunHidden("ps", "-eo", "comm=")
	if err != nil {
		return false
	}
	lines := strings.Split(strings.ToLower(out), "\n")
	for _, n := range names {
		needle := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), ".exe"))
		if needle == "" {
			continue
		}
		for _, l := range lines {
			if strings.TrimSpace(l) == needle {
				return true
			}
		}
	}
	return false
}

// CreateDirLink creates a POSIX symlink on Linux/macOS.
func CreateDirLink(linkPath, targetPath string) error {
	if err := os.Symlink(targetPath, linkPath); err != nil {
		return fmt.Errorf("symlink failed: %w", err)
	}
	return nil
}

// SetUserEnvVar is a no-op hint on Linux (persisted in config.toml instead).
func SetUserEnvVar(key, val string) error {
	return os.Setenv(key, val)
}

// OpenInExplorer opens the folder in the default file manager on Linux.
func OpenInExplorer(path string) {
	_ = SpawnDetached("xdg-open", path)
}

// RunningProcessSet snapshots all running process names in a single ps call.
func RunningProcessSet() map[string]bool {
	set := make(map[string]bool)
	out, _, err := RunHidden("ps", "-eo", "comm=")
	if err != nil {
		return set
	}
	for _, line := range strings.Split(strings.ToLower(out), "\n") {
		name := strings.TrimSpace(line)
		if name != "" {
			set[name] = true
		}
	}
	return set
}
