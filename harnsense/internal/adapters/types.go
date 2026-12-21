package adapters

import (
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/redact"
)

type NormalizedSession struct {
	Harness         string
	NativeSessionID string
	ParentSessionID string
	RootSessionID   string
	Title           string
	Cwd             string
	GitBranch       string
	StartedAt       string
	LastActivityAt  string
	StagingPath     string
	SourceFile      string
	FileSha256      string
	LineCount       int
	Events          []NormalizedEvent
}

type NormalizedEvent struct {
	NativeEventID string
	ParentEventID string
	BranchID      string
	TurnIndex     int64
	Role          string
	ToolName      string
	Content       string
	CharLen       int
	Truncated     bool
	CreatedAt     string
	RawBlob       *redact.RawBlob
}

type HarnessAdapter interface {
	Name() string
	DiscoverSources(root string) []string
	ParseSource(path string, retention *config.RetentionConfig) (*NormalizedSession, error)
}

func GetAdapter(harness string) HarnessAdapter {
	switch harness {
	case "omp":
		return &OmpAdapter{}
	case "agy", "antigravity":
		return &AntigravityAdapter{}
	case "claude_code", "claude":
		return &ClaudeCodeAdapter{}
	default:
		return nil
	}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func strField(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
