//go:build !windows

package devproc

import (
	"os/exec"
	"syscall"
	"time"
)

type procHandle struct{}

func (p *procHandle) Close() {}

func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
}

func attachProcTree(cmd *exec.Cmd) *procHandle {
	return &procHandle{}
}

func killProcTree(cmd *exec.Cmd, _ *procHandle) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pgid := cmd.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	time.Sleep(300 * time.Millisecond)
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}
