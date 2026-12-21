//go:build windows

package proc

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const createNoWindow = 0x08000000
const detachedProcess = 0x00000008

// RunHidden executes a command without flashing any CMD/console window.
func RunHidden(name string, args ...string) (string, string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// RunHiddenDir executes a command in a specific working directory without console popups.
func RunHiddenDir(dir, name string, args ...string) (string, string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// SpawnDetached launches a background process completely detached with zero visible console.
func SpawnDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | detachedProcess,
	}
	return cmd.Start()
}

// RunningProcessSet snapshots all running process image names in a single tasklist call.
func RunningProcessSet() map[string]bool {
	set := make(map[string]bool)
	out, _, err := RunHidden("tasklist", "/FO", "CSV", "/NH")
	if err != nil {
		return set
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, `"`) {
			continue
		}
		end := strings.Index(line[1:], `"`)
		if end > 0 {
			set[strings.ToLower(line[1:1+end])] = true
		}
	}
	return set
}

// IsProcessRunning checks if any of the given process image names are running on Windows.
func IsProcessRunning(names []string) bool {
	if len(names) == 0 {
		return false
	}
	set := RunningProcessSet()
	for _, n := range names {
		needle := strings.ToLower(strings.TrimSpace(n))
		if needle == "" {
			continue
		}
		if !strings.HasSuffix(needle, ".exe") {
			needle += ".exe"
		}
		if set[needle] {
			return true
		}
	}
	return false
}

func validateSafeWindowsPath(p string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || !filepath.IsAbs(clean) {
		return "", fmt.Errorf("path must be absolute: %q", p)
	}
	if strings.ContainsAny(clean, "&|<>^%!\"\r\n\x00") {
		return "", fmt.Errorf("path contains unsafe shell characters: %q", p)
	}
	return clean, nil
}

// CreateDirLink creates an NTFS directory junction without admin privileges,
// strictly validating paths against cmd.exe metacharacter injection.
func CreateDirLink(linkPath, targetPath string) error {
	cleanLink, err := validateSafeWindowsPath(linkPath)
	if err != nil {
		return err
	}
	cleanTarget, err := validateSafeWindowsPath(targetPath)
	if err != nil {
		return err
	}
	if st, err := os.Stat(cleanTarget); err != nil || !st.IsDir() {
		return fmt.Errorf("junction target is not an existing directory: %s", cleanTarget)
	}
	_, stderr, err := RunHidden("cmd", "/C", "mklink", "/J", cleanLink, cleanTarget)
	if err != nil {
		return fmt.Errorf("mklink /J failed: %v (%s)", err, strings.TrimSpace(stderr))
	}
	return nil
}

// SetUserEnvVar sets a persistent user environment variable via setx (hidden).
func SetUserEnvVar(key, val string) error {
	if key == "" || strings.ContainsAny(key, " \t\r\n=&|<>^%\"'") {
		return fmt.Errorf("invalid env var name: %q", key)
	}
	cleanVal, err := validateSafeWindowsPath(val)
	if err != nil {
		return err
	}
	_, stderr, err := RunHidden("setx", key, cleanVal)
	if err != nil {
		return fmt.Errorf("setx %s failed: %v (%s)", key, err, strings.TrimSpace(stderr))
	}
	return nil
}

// OpenInExplorer selects an existing file/folder in Windows Explorer safely.
func OpenInExplorer(path string) {
	clean, err := validateSafeWindowsPath(path)
	if err != nil {
		return
	}
	if _, err := os.Stat(clean); err != nil {
		return
	}
	_ = SpawnDetached("explorer.exe", "/select,"+clean)
}
