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

type OmpAdapter struct{}

func (OmpAdapter) Name() string { return "omp" }

func (OmpAdapter) DiscoverSources(root string) []string {
	sessionsDir := root
	if st, err := os.Stat(filepath.Join(root, "agent", "sessions")); err == nil && st.IsDir() {
		sessionsDir = filepath.Join(root, "agent", "sessions")
	} else if st, err := os.Stat(filepath.Join(root, "sessions")); err == nil && st.IsDir() {
		sessionsDir = filepath.Join(root, "sessions")
	}
	if _, err := os.Stat(sessionsDir); err != nil {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(sessionsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (OmpAdapter) ParseSource(path string, retention *config.RetentionConfig) (*NormalizedSession, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read OMP session %s: %w", path, err)
	}
	fileSha := redact.Sha256Hex(rawBytes)
	base := filepath.Base(path)
	fallbackID := strings.TrimSuffix(base, filepath.Ext(base))
	now := time.Now().UTC().Format(time.RFC3339)

	nativeID := fallbackID
	var title, cwd, startedAt, lastActivityAt string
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

		recType := strField(v, "type")
		ts := strField(v, "timestamp")
		if ts != "" {
			if startedAt == "" {
				startedAt = ts
			}
			lastActivityAt = ts
		}

		switch recType {
		case "title", "title_change":
			if t := strings.TrimSpace(strField(v, "title")); t != "" {
				title = t
			}
		case "session":
			if id := strField(v, "id"); id != "" {
				nativeID = id
			}
			if c := strField(v, "cwd"); c != "" {
				cwd = c
			}
			if t := strings.TrimSpace(strField(v, "title")); title == "" && t != "" {
				title = t
			}
		case "message":
			eventID := strField(v, "id")
			if eventID == "" {
				eventID = fmt.Sprintf("line-%d", idx+1)
			}
			parentID := strField(v, "parentId")
			msgObj, ok := v["message"].(map[string]any)
			if !ok {
				continue
			}
			rawRole := strField(msgObj, "role")
			if rawRole == "" {
				rawRole = "system"
			}
			if rawRole == "user" {
				turnIdx++
			}

			normRole, toolName, extracted := extractOmpMessage(rawRole, msgObj)
			if strings.TrimSpace(extracted) == "" {
				continue
			}

			cleaned := redact.SanitizeAndTrim(normRole, extracted, retention)
			rawBlob := redact.CompressRawBlob(trimmed, retention)
			evTS := ts
			if evTS == "" {
				evTS = now
			}
			events = append(events, NormalizedEvent{
				NativeEventID: eventID,
				ParentEventID: parentID,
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
	}

	if startedAt == "" {
		startedAt = now
	}
	if lastActivityAt == "" {
		lastActivityAt = now
	}

	return &NormalizedSession{
		Harness:         "omp",
		NativeSessionID: nativeID,
		Title:           title,
		Cwd:             cwd,
		StartedAt:       startedAt,
		LastActivityAt:  lastActivityAt,
		StagingPath:     path,
		SourceFile:      path,
		FileSha256:      fileSha,
		LineCount:       lineCount,
		Events:          events,
	}, nil
}

func extractOmpMessage(rawRole string, msg map[string]any) (string, string, string) {
	if rawRole == "toolResult" {
		toolName := strField(msg, "toolName")
		return "tool_result", toolName, flattenOmpContent(msg["content"])
	}

	var textParts []string
	var toolCalls []string
	var firstTool string

	switch content := msg["content"].(type) {
	case string:
		textParts = append(textParts, content)
	case []any:
		for _, item := range content {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			itype := strField(obj, "type")
			switch itype {
			case "text":
				if t := strField(obj, "text"); strings.TrimSpace(t) != "" {
					textParts = append(textParts, t)
				}
			case "toolCall":
				name := strField(obj, "name")
				if name == "" {
					name = "tool"
				}
				if firstTool == "" {
					firstTool = name
				}
				argsBytes, _ := json.Marshal(obj["arguments"])
				shortArgs := truncateRunes(string(argsBytes), 600)
				toolCalls = append(toolCalls, fmt.Sprintf("call %s(%s)", name, shortArgs))
			case "image":
				mime := strField(obj, "mimeType")
				if mime == "" {
					mime = "image"
				}
				textParts = append(textParts, fmt.Sprintf("[IMAGE: %s]", mime))
			case "thinking":
				// Omit internal scratchpad
			}
		}
	}

	if len(textParts) > 0 {
		role := "system"
		if rawRole == "user" || rawRole == "assistant" {
			role = rawRole
		}
		combined := strings.Join(textParts, "\n")
		if len(toolCalls) > 0 {
			combined += "\n" + strings.Join(toolCalls, "\n")
		}
		return role, firstTool, combined
	}
	if len(toolCalls) > 0 {
		return "tool_call", firstTool, strings.Join(toolCalls, "\n")
	}
	return "system", "", ""
}

func flattenOmpContent(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var out []string
		for _, item := range c {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			itype := strField(obj, "type")
			if itype == "text" {
				if t := strField(obj, "text"); t != "" {
					out = append(out, t)
				}
			} else if itype == "image" {
				out = append(out, "[IMAGE]")
			}
		}
		return strings.Join(out, "\n")
	default:
		return ""
	}
}
