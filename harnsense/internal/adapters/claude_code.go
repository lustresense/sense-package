package adapters

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/redact"
)

type ClaudeCodeAdapter struct{}

func (ClaudeCodeAdapter) Name() string { return "claude_code" }

func (ClaudeCodeAdapter) DiscoverSources(root string) []string {
	projectsDir := root
	if st, err := os.Stat(filepath.Join(root, "projects")); err == nil && st.IsDir() {
		projectsDir = filepath.Join(root, "projects")
	}
	if _, err := os.Stat(projectsDir); err != nil {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(projectsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".jsonl") && !strings.EqualFold(filepath.Base(p), "history.jsonl") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (ClaudeCodeAdapter) ParseSource(path string, retention *config.RetentionConfig) (*NormalizedSession, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read Claude Code session %s: %w", path, err)
	}
	fileSha := redact.Sha256Hex(rawBytes)
	base := filepath.Base(path)
	nativeID := strings.TrimSuffix(base, filepath.Ext(base))
	now := time.Now().UTC().Format(time.RFC3339)

	var parentSessionID, title, cwd, gitBranch, startedAt, lastActivityAt string
	var events []NormalizedEvent
	var turnIdx int64
	lineCount := 0

	lines := strings.Split(string(rawBytes), "\n")
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lineCount++
		var v map[string]any
		if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
			continue
		}

		if sid := strField(v, "sessionId"); sid != "" {
			nativeID = sid
		}
		if c := strField(v, "cwd"); c != "" && cwd == "" {
			cwd = c
		}
		if b := strField(v, "gitBranch"); b != "" && gitBranch == "" {
			gitBranch = b
		}
		if ps := strField(v, "parentSessionId"); ps != "" {
			parentSessionID = ps
		}

		ts := strField(v, "timestamp")
		if ts != "" {
			if startedAt == "" {
				startedAt = ts
			}
			lastActivityAt = ts
		}

		recType := strField(v, "type")
		if recType == "summary" {
			if s := strings.TrimSpace(strField(v, "summary")); s != "" {
				title = s
			}
			continue
		}
		if recType != "user" && recType != "assistant" {
			continue
		}

		uuid := strField(v, "uuid")
		if uuid == "" {
			uuid = fmt.Sprintf("cc-line-%d", idx+1)
		}
		parentUUID := strField(v, "parentUuid")

		msg := v
		if m, ok := v["message"].(map[string]any); ok {
			msg = m
		}

		normRole, toolName, extracted := extractClaudeContent(recType, msg)
		if strings.TrimSpace(extracted) == "" {
			continue
		}
		if normRole == "user" {
			turnIdx++
			if title == "" {
				firstLine := strings.TrimSpace(strings.SplitN(extracted, "\n", 2)[0])
				if firstLine != "" {
					title = truncateRunes(firstLine, 80)
				}
			}
		}

		cleaned := redact.SanitizeAndTrim(normRole, extracted, retention)
		rawBlob := redact.CompressRawBlob(trimmed, retention)
		evTS := ts
		if evTS == "" {
			evTS = now
		}
		events = append(events, NormalizedEvent{
			NativeEventID: uuid,
			ParentEventID: parentUUID,
			TurnIndex:     turnIdx,
			Role:          normRole,
			ToolName:      toolName,
			Content:       cleaned.Text,
			CharLen:       cleaned.OriginalLen,
			Truncated:     cleaned.Truncated,
			CreatedAt:     evTS,
			RawBlob:       rawBlob,
		})
	}

	if startedAt == "" {
		startedAt = now
	}
	if lastActivityAt == "" {
		lastActivityAt = now
	}

	return &NormalizedSession{
		Harness:         "claude_code",
		NativeSessionID: nativeID,
		ParentSessionID: parentSessionID,
		Title:           title,
		Cwd:             cwd,
		GitBranch:       gitBranch,
		StartedAt:       startedAt,
		LastActivityAt:  lastActivityAt,
		StagingPath:     path,
		SourceFile:      path,
		FileSha256:      fileSha,
		LineCount:       lineCount,
		Events:          events,
	}, nil
}

func extractClaudeContent(recType string, msg map[string]any) (string, string, string) {
	if s, ok := msg["content"].(string); ok {
		role := "assistant"
		if recType == "user" {
			role = "user"
		}
		return role, "", s
	}

	var parts []string
	var firstTool string
	sawToolResult := false
	sawText := false

	if arr, ok := msg["content"].([]any); ok {
		for _, item := range arr {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			itype := strField(obj, "type")
			switch itype {
			case "text":
				if t := strField(obj, "text"); strings.TrimSpace(t) != "" {
					sawText = true
					parts = append(parts, t)
				}
			case "tool_use":
				name := strField(obj, "name")
				if name == "" {
					name = "tool"
				}
				if firstTool == "" {
					firstTool = name
				}
				inBytes, _ := json.Marshal(obj["input"])
				short := truncateRunes(string(inBytes), 600)
				parts = append(parts, fmt.Sprintf("call %s(%s)", name, short))
			case "tool_result":
				sawToolResult = true
				switch sub := obj["content"].(type) {
				case string:
					parts = append(parts, sub)
				case []any:
					for _, b := range sub {
						if bo, ok := b.(map[string]any); ok {
							if t := strField(bo, "text"); t != "" {
								parts = append(parts, t)
							}
						}
					}
				}
			case "image":
				parts = append(parts, "[IMAGE]")
			case "thinking":
			}
		}
	}

	role := "tool_call"
	if sawToolResult && !sawText {
		role = "tool_result"
	} else if recType == "user" {
		role = "user"
	} else if sawText {
		role = "assistant"
	}
	return role, firstTool, strings.Join(parts, "\n")
}
