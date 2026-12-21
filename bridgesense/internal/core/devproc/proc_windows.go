//go:build windows

package devproc

import (
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	modKernel32Proc              = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = modKernel32Proc.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = modKernel32Proc.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = modKernel32Proc.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = modKernel32Proc.NewProc("TerminateJobObject")
	procOpenProcess              = modKernel32Proc.NewProc("OpenProcess")
)

const (
	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
	processAllAccess                  = 0x1F0FFF
	createNoWindow                    = 0x08000000
)

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectBasicLimitInfo struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInfo
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type procHandle struct {
	job syscall.Handle
}

func (p *procHandle) Close() {
	if p != nil && p.job != 0 {
		_ = syscall.CloseHandle(p.job)
		p.job = 0
	}
}

func prepareCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

func attachProcTree(cmd *exec.Cmd) *procHandle {
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return &procHandle{}
	}
	var info jobObjectExtendedLimitInfo
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	_, _, _ = procSetInformationJobObject.Call(
		job,
		jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if cmd != nil && cmd.Process != nil {
		ph, _, _ := procOpenProcess.Call(processAllAccess, 0, uintptr(cmd.Process.Pid))
		if ph != 0 {
			_, _, _ = procAssignProcessToJobObject.Call(job, ph)
			_ = syscall.CloseHandle(syscall.Handle(ph))
		}
	}
	return &procHandle{job: syscall.Handle(job)}
}

func killProcTree(cmd *exec.Cmd, h *procHandle) {
	if h != nil && h.job != 0 {
		_, _, _ = procTerminateJobObject.Call(uintptr(h.job), 1)
		h.Close()
		return
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
