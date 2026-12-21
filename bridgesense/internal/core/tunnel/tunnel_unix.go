//go:build !windows

package tunnel

import "os/exec"

func hideWindow(_ *exec.Cmd) {}
