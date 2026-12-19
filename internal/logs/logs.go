package logs

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lustresense/mcpsense/internal/config"
)

type LogEntry struct {
	TS    string
	Level string
	Msg   string
}

type AuditEntry struct {
	TS     string
	MCP    string
	Event  string
	Actor  string
	Detail string
}

type FileOffset struct {
	Out int
	Err int
}

type Store struct {
	mu      sync.Mutex
	maxBuf  int
	logs    map[string][]LogEntry
	audit   []AuditEntry
	offsets map[string]FileOffset
}

func NewStore(maxBuf int) *Store {
	if maxBuf < 50 {
		maxBuf = 50
	}
	if maxBuf > 2000 {
		maxBuf = 2000
	}
	return &Store{
		maxBuf:  maxBuf,
		logs:    map[string][]LogEntry{},
		offsets: map[string]FileOffset{},
	}
}

func (s *Store) PushLog(mcp, lvl, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := append(s.logs[mcp], LogEntry{
		TS:    time.Now().Format("15:04:05"),
		Level: lvl,
		Msg:   config.RedactSecrets(msg),
	})
	if len(list) > s.maxBuf {
		list = list[len(list)-s.maxBuf:]
	}
	s.logs[mcp] = list
}

func (s *Store) PushAudit(mcp, event, actor, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := AuditEntry{
		TS:     "today " + time.Now().Format("15:04:05"),
		MCP:    mcp,
		Event:  event,
		Actor:  actor,
		Detail: config.RedactSecrets(detail),
	}
	s.audit = append([]AuditEntry{entry}, s.audit...)
	if len(s.audit) > 250 {
		s.audit = s.audit[:250]
	}
}

func (s *Store) GetLogs(mcp string) []LogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.logs[mcp]
	out := make([]LogEntry, len(src))
	copy(out, src)
	return out
}

func (s *Store) GetAudit() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditEntry, len(s.audit))
	copy(out, s.audit)
	return out
}

func (s *Store) GetOffsets(mcp string) FileOffset {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.offsets[mcp]
}

func (s *Store) ClearMCP(mcp, outPath, errPath string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.logs, mcp)
	if outPath != "" || errPath != "" {
		s.offsets[mcp] = FileOffset{
			Out: CountLines(outPath),
			Err: CountLines(errPath),
		}
	}
}

func CountLines(path string) int {
	if path == "" {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

func TailLinesAfter(path string, skip, maxLines int, defaultLvl string) []LogEntry {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) <= skip {
		return nil
	}
	slice := lines[skip:]
	if len(slice) > maxLines {
		slice = slice[len(slice)-maxLines:]
	}
	out := make([]LogEntry, 0, len(slice))
	for _, l := range slice {
		up := strings.ToUpper(l)
		lvl := defaultLvl
		if strings.Contains(up, "ERR") || strings.Contains(up, "FATAL") || strings.Contains(up, "FAIL") {
			lvl = "ERR"
		} else if strings.Contains(up, "WARN") {
			lvl = "WARN"
		}
		out = append(out, LogEntry{
			TS:    "--:--:--",
			Level: lvl,
			Msg:   config.RedactSecrets(l),
		})
	}
	return out
}
