package devproc

import (
	"bufio"
	"devbridge/internal/core/jail"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxLogLines = 2000

var portRegex = regexp.MustCompile(`(?i)(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::\]|port\s+):?(\d{2,5})`)

type ProcInfo struct {
	Name      string `json:"name"`
	Command   string `json:"command"`
	Root      string `json:"root"`
	Port      int    `json:"port"`
	Running   bool   `json:"running"`
	PID       int    `json:"pid"`
	StartedAt string `json:"started_at"`
	ExitError string `json:"exit_error,omitempty"`
}

type managedProc struct {
	mu        sync.Mutex
	info      ProcInfo
	cmd       *exec.Cmd
	handle    *procHandle
	logs      []string
	stoppedBy bool
}

func (m *managedProc) appendLog(line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.logs) >= maxLogLines {
		m.logs = m.logs[len(m.logs)-maxLogLines+1:]
	}
	m.logs = append(m.logs, line)
	if m.info.Port == 0 {
		if sub := portRegex.FindStringSubmatch(line); len(sub) == 2 {
			if p, err := strconv.Atoi(sub[1]); err == nil && p >= 80 && p <= 65535 {
				m.info.Port = p
			}
		}
	}
}

type Manager struct {
	mu    sync.RWMutex
	procs map[string]*managedProc
}

func NewManager() *Manager {
	return &Manager{
		procs: make(map[string]*managedProc),
	}
}

func (m *Manager) Start(name, projectRoot, command string, portHint int) (ProcInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ProcInfo{}, errors.New("dev server name is required")
	}
	if err := jail.ValidateCommand(command); err != nil {
		return ProcInfo{}, err
	}
	// Stop existing process with same name first
	_ = m.Stop(name)

	// Prevent runaway process exhaustion (max 8 concurrent running dev servers)
	m.mu.RLock()
	runningCount := 0
	for _, existing := range m.procs {
		existing.mu.Lock()
		if existing.info.Running {
			runningCount++
		}
		existing.mu.Unlock()
	}
	m.mu.RUnlock()
	if runningCount >= 8 {
		return ProcInfo{}, errors.New("maximum 8 concurrent dev servers reached; stop an existing server first")
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd.exe", "/C", command)
	} else {
		cmd = exec.Command("/bin/sh", "-c", command)
	}
	cmd.Dir = projectRoot
	cmd.Env = jail.SanitizedEnv()
	prepareCmd(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ProcInfo{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return ProcInfo{}, err
	}

	if err := cmd.Start(); err != nil {
		return ProcInfo{}, err
	}
	h := attachProcTree(cmd)

	mp := &managedProc{
		info: ProcInfo{
			Name:      name,
			Command:   command,
			Root:      projectRoot,
			Port:      portHint,
			Running:   true,
			PID:       cmd.Process.Pid,
			StartedAt: time.Now().UTC().Format(time.RFC3339),
		},
		cmd:    cmd,
		handle: h,
		logs:   make([]string, 0, 128),
	}

	m.mu.Lock()
	m.procs[name] = mp
	m.mu.Unlock()

	readPipe := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		buf := make([]byte, 0, 16*1024)
		sc.Buffer(buf, 256*1024)
		for sc.Scan() {
			mp.appendLog(sc.Text())
		}
	}
	go readPipe(stdout)
	go readPipe(stderr)
	go func() {
		err := cmd.Wait()
		mp.mu.Lock()
		mp.info.Running = false
		if err != nil && !mp.stoppedBy {
			mp.info.ExitError = err.Error()
		}
		if mp.handle != nil {
			mp.handle.Close()
		}
		mp.mu.Unlock()
	}()

	return mp.info, nil
}

func (m *Manager) Stop(name string) error {
	m.mu.RLock()
	mp, ok := m.procs[name]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("dev server %q not found", name)
	}
	mp.mu.Lock()
	mp.stoppedBy = true
	running := mp.info.Running
	cmd := mp.cmd
	h := mp.handle
	mp.mu.Unlock()
	if running && cmd != nil && cmd.Process != nil {
		killProcTree(cmd, h)
	}
	return nil
}

func (m *Manager) Restart(name string) (ProcInfo, error) {
	m.mu.RLock()
	mp, ok := m.procs[name]
	m.mu.RUnlock()
	if !ok {
		return ProcInfo{}, fmt.Errorf("dev server %q not found", name)
	}
	mp.mu.Lock()
	root := mp.info.Root
	command := mp.info.Command
	port := mp.info.Port
	mp.mu.Unlock()
	return m.Start(name, root, command, port)
}

func (m *Manager) Logs(name string, tail int) ([]string, error) {
	if tail <= 0 || tail > maxLogLines {
		tail = 100
	}
	m.mu.RLock()
	mp, ok := m.procs[name]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("dev server %q not found", name)
	}
	mp.mu.Lock()
	defer mp.mu.Unlock()
	n := len(mp.logs)
	if n <= tail {
		out := make([]string, n)
		copy(out, mp.logs)
		return out, nil
	}
	out := make([]string, tail)
	copy(out, mp.logs[n-tail:])
	return out, nil
}

func (m *Manager) List() []ProcInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ProcInfo, 0, len(m.procs))
	for _, mp := range m.procs {
		mp.mu.Lock()
		out = append(out, mp.info)
		mp.mu.Unlock()
	}
	return out
}

func (m *Manager) StopAll() {
	m.mu.RLock()
	names := make([]string, 0, len(m.procs))
	for name := range m.procs {
		names = append(names, name)
	}
	m.mu.RUnlock()
	for _, name := range names {
		_ = m.Stop(name)
	}
}
