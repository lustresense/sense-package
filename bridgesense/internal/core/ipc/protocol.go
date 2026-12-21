package ipc

import (
	"devbridge/internal/core/auth"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/devproc"
	"devbridge/internal/core/mcp"
	"devbridge/internal/core/tunnel"
	"sync"
	"time"
)

type LogEntry struct {
	TS      string `json:"ts"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

type StatusSnapshot struct {
	Version         string              `json:"version"`
	DeviceName      string              `json:"device_name"`
	Mode            config.Mode         `json:"mode"`
	AutoAccept      bool                `json:"auto_accept"`
	YoloLockSecLeft int                 `json:"yolo_lock_sec_left"`
	ListenMCP       string              `json:"listen_mcp"`
	DefaultProject  string              `json:"default_project,omitempty"`
	AllowedRoots    []string            `json:"allowed_roots"`
	FavoriteFolders []string            `json:"favorite_folders,omitempty"`
	RecentFolders   []string            `json:"recent_folders,omitempty"`
	Doors           []config.DoorConfig `json:"doors,omitempty"`
	Tunnel          tunnel.Status       `json:"tunnel"`
	Wizard          tunnel.WizardStatus `json:"wizard"`
	FixedHostname   string              `json:"fixed_hostname,omitempty"`
	BasePath        string              `json:"base_path,omitempty"`
	Calibrate       *calibrate.Report   `json:"calibrate,omitempty"`
	Pending         []*auth.PendingAuth `json:"pending"`
	Sessions        []mcp.SessionInfo   `json:"sessions"`
	DevServers      []devproc.ProcInfo  `json:"dev_servers"`
	RecentLogs      []LogEntry          `json:"recent_logs"`
}

type Event struct {
	TS    string         `json:"ts"`
	Event string         `json:"event"`
	Data  map[string]any `json:"data,omitempty"`
}

type ApproveRequest struct {
	ReqID   string `json:"req_id"`
	Project string `json:"project"`
}

type DenyRequest struct {
	ReqID  string `json:"req_id"`
	Reason string `json:"reason,omitempty"`
}

type WorkspaceFolderRequest struct {
	Path   string `json:"path"`
	Select bool   `json:"select,omitempty"`
}

type SessionActionRequest struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project,omitempty"`
}

type ModeRequest struct {
	Mode config.Mode `json:"mode"`
}

type SetupConfigRequest struct {
	DefaultProject string      `json:"default_project,omitempty"`
	AllowedRoots   []string    `json:"allowed_roots,omitempty"`
	DefaultMode    config.Mode `json:"default_mode,omitempty"`
	ListenMCP      string      `json:"listen_mcp,omitempty"`
}

type TunnelRequest struct {
	Mode          config.TunnelMode `json:"mode"`
	FixedHostname string            `json:"fixed_hostname,omitempty"`
	BasePath      string            `json:"base_path,omitempty"`
	Token         string            `json:"token,omitempty"`
}

type EventBus struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
	logs []LogEntry
}

func NewEventBus() *EventBus {
	return &EventBus{
		subs: make(map[chan Event]struct{}),
		logs: make([]LogEntry, 0, 64),
	}
}

func (b *EventBus) Publish(evName string, data map[string]any, logMsg string) {
	now := time.Now().UTC().Format(time.RFC3339)
	ev := Event{TS: now, Event: evName, Data: data}
	b.mu.Lock()
	if logMsg != "" {
		if len(b.logs) >= 50 {
			b.logs = b.logs[1:]
		}
		b.logs = append(b.logs, LogEntry{TS: time.Now().Format("15:04:05"), Level: "info", Message: logMsg})
	}
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.Unlock()
}

func (b *EventBus) RecentLogs() []LogEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]LogEntry, len(b.logs))
	copy(out, b.logs)
	return out
}

func (b *EventBus) Subscribe() (chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		close(ch)
		b.mu.Unlock()
	}
}
