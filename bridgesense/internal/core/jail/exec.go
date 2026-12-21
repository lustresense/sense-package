package jail

import (
	"devbridge/internal/core/procutil"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func SanitizedEnv() []string {
	blockedPrefixes := []string{
		"TUNNEL_TOKEN=",
		"TUNNEL_ORIGIN_CERT=",
		"DEVBRIDGE_",
		"CLOUDFLARE_",
		"CF_API_",
		"AWS_SECRET",
		"GITHUB_TOKEN=",
		"OPENAI_API_KEY=",
		"ANTHROPIC_API_KEY=",
		"GEMINI_API_KEY=",
	}
	out := make([]string, 0, 16)
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		skip := false
		for _, p := range blockedPrefixes {
			if strings.HasPrefix(upper, p) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	return out
}

func ValidateCommand(command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("empty command")
	}
	for _, pat := range dangerousCmdPatterns {
		if pat.MatchString(command) {
			return fmt.Errorf("%w: destructive command blocked", ErrSandboxViolation)
		}
	}
	for _, pat := range sensitivePathPatterns {
		if pat.MatchString(command) {
			return fmt.Errorf("%w: sensitive host path access blocked", ErrSandboxViolation)
		}
	}
	return nil
}

type CmdResult struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	Duration string `json:"duration"`
	TimedOut bool   `json:"timed_out"`
}

func (j *Jail) RunCommand(ctx context.Context, command string, timeout time.Duration) (*CmdResult, error) {
	if err := ValidateCommand(command); err != nil {
		return nil, err
	}
	if timeout <= 0 || timeout > 5*time.Minute {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cctx, "cmd.exe", "/C", command)
		procutil.HideWindow(cmd)
	} else {
		cmd = exec.CommandContext(cctx, "/bin/sh", "-c", command)
	}
	cmd.Dir = j.Root
	cmd.Env = SanitizedEnv()

	start := time.Now()
	buf := &cappedBuffer{max: MaxReadBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf

	err := cmd.Run()
	elapsed := time.Since(start).Round(time.Millisecond)
	out := buf.String()
	if len(out) > MaxOutputBytes {
		out = "...[truncated]\n" + out[len(out)-MaxOutputBytes:]
	}

	res := &CmdResult{
		Output:   out,
		Duration: elapsed.String(),
		TimedOut: errors.Is(cctx.Err(), context.DeadlineExceeded),
	}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}
	return res, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// cappedBuffer prevents OOM DoS when a subprocess emits unbounded stdout/stderr.
type cappedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	remain := c.max - c.buf.Len()
	if remain > 0 {
		if len(p) <= remain {
			_, _ = c.buf.Write(p)
		} else {
			_, _ = c.buf.Write(p[:remain])
			c.truncated = true
		}
	} else {
		c.truncated = true
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	if c.truncated {
		return c.buf.String() + "\n...[output truncated at 256KB]"
	}
	return c.buf.String()
}
