package adapters

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/redact"
	_ "modernc.org/sqlite"
)

type AntigravityAdapter struct{}

type AgySummaryMeta struct {
	Title     string
	Workspace string
	RootID    string
}

func (AntigravityAdapter) Name() string { return "agy" }

func (AntigravityAdapter) DiscoverSources(root string) []string {
	cliDir := root
	if st, err := os.Stat(filepath.Join(root, "antigravity-cli")); err == nil && st.IsDir() {
		cliDir = filepath.Join(root, "antigravity-cli")
	}
	brain := filepath.Join(cliDir, "brain")
	entries, err := os.ReadDir(brain)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		tr := filepath.Join(brain, e.Name(), ".system_generated", "logs", "transcript.jsonl")
		if _, err := os.Stat(tr); err == nil {
			out = append(out, tr)
		}
	}
	return out
}

func (AntigravityAdapter) ParseSource(path string, retention *config.RetentionConfig) (*NormalizedSession, error) {
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read agy transcript %s: %w", path, err)
	}
	fileSha := redact.Sha256Hex(rawBytes)

	// Layout: .../antigravity-cli/brain/<conv_id>/.system_generated/logs/transcript.jsonl
	brainConvDir := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	convID := filepath.Base(brainConvDir)
	if convID == "" || convID == "." {
		convID = "unknown"
	}
	cliRoot := filepath.Dir(filepath.Dir(brainConvDir))
	metaMap := readAgySummariesSnapshot(cliRoot)
	meta := metaMap[convID]

	now := time.Now().UTC().Format(time.RFC3339)
	var startedAt, lastActivityAt string
	derivedTitle := meta.Title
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

		stepIdx := int64(idx)
		if f, ok := v["step_index"].(float64); ok {
			stepIdx = int64(f)
		}
		ts := strField(v, "created_at")
		if ts != "" {
			if startedAt == "" {
				startedAt = ts
			}
			lastActivityAt = ts
		}

		stepType := strField(v, "type")
		source := strField(v, "source")

		var role, toolName, extracted string
		switch stepType {
		case "USER_INPUT":
			turnIdx++
			cleanReq := extractUserRequestTag(strField(v, "content"))
			if derivedTitle == "" {
				firstLine := strings.TrimSpace(strings.SplitN(cleanReq, "\n", 2)[0])
				if firstLine != "" {
					derivedTitle = truncateRunes(firstLine, 80)
				}
			}
			role, extracted = "user", cleanReq
		case "PLANNER_RESPONSE", "FINAL_RESPONSE", "MODEL_RESPONSE":
			var parts []string
			if c := strField(v, "content"); strings.TrimSpace(c) != "" {
				parts = append(parts, c)
			}
			if r := strField(v, "response"); strings.TrimSpace(r) != "" {
				parts = append(parts, r)
			}
			if calls, ok := v["tool_calls"].([]any); ok {
				for _, tc := range calls {
					obj, ok := tc.(map[string]any)
					if !ok {
						continue
					}
					name := strField(obj, "name")
					if name == "" {
						name = "tool"
					}
					if toolName == "" {
						toolName = name
					}
					argsBytes, _ := json.Marshal(obj["args"])
					parts = append(parts, fmt.Sprintf("call %s(%s)", name, truncateRunes(string(argsBytes), 500)))
				}
			}
			hasNonCall := false
			for _, p := range parts {
				if !strings.HasPrefix(p, "call ") {
					hasNonCall = true
					break
				}
			}
			if hasNonCall {
				role = "assistant"
			} else {
				role = "tool_call"
			}
			extracted = strings.Join(parts, "\n")
		case "GENERIC", "TOOL_RESULT":
			role = "tool_result"
			extracted = strField(v, "content")
		default:
			if source == "USER_EXPLICIT" {
				turnIdx++
				role = "user"
				extracted = extractUserRequestTag(strField(v, "content"))
			} else {
				continue
			}
		}

		if strings.TrimSpace(extracted) == "" {
			continue
		}

		cleaned := redact.SanitizeAndTrim(role, extracted, retention)
		rawBlob := redact.CompressRawBlob(trimmed, retention)
		parentEv := ""
		if stepIdx > 0 {
			parentEv = fmt.Sprintf("step-%d", stepIdx-1)
		}
		evTS := ts
		if evTS == "" {
			evTS = now
		}
		events = append(events, NormalizedEvent{
			NativeEventID: fmt.Sprintf("step-%d", stepIdx),
			ParentEventID: parentEv,
			TurnIndex:     turnIdx,
			Role:          role,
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
		Harness:         "agy",
		NativeSessionID: convID,
		RootSessionID:   meta.RootID,
		Title:           derivedTitle,
		Cwd:             meta.Workspace,
		StartedAt:       startedAt,
		LastActivityAt:  lastActivityAt,
		StagingPath:     brainConvDir,
		SourceFile:      path,
		FileSha256:      fileSha,
		LineCount:       lineCount,
		Events:          events,
	}, nil
}

func extractUserRequestTag(raw string) string {
	s := strings.Index(raw, "<USER_REQUEST>")
	e := strings.Index(raw, "</USER_REQUEST>")
	if s >= 0 && e > s {
		return strings.TrimSpace(raw[s+len("<USER_REQUEST>") : e])
	}
	return strings.TrimSpace(raw)
}

func readAgySummariesSnapshot(cliRoot string) map[string]AgySummaryMeta {
	out := make(map[string]AgySummaryMeta)
	dbPath := filepath.Join(cliRoot, "conversation_summaries.db")
	if _, err := os.Stat(dbPath); err != nil {
		return out
	}

	tmpDir, err := os.MkdirTemp("", "harnsense-agy-snap-*")
	if err != nil {
		return out
	}
	defer os.RemoveAll(tmpDir)

	snap := filepath.Join(tmpDir, "conversation_summaries.db")
	if err := copyFile(dbPath, snap); err != nil {
		return out
	}
	for _, ext := range []string{"-wal", "-shm"} {
		side := dbPath + ext
		if _, err := os.Stat(side); err == nil {
			_ = copyFile(side, snap+ext)
		}
	}

	conn, err := sql.Open("sqlite", snap+"?mode=ro")
	if err != nil {
		return out
	}
	defer conn.Close()

	rows, err := conn.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return out
	}
	var tables []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			tables = append(tables, name)
		}
	}
	rows.Close()

	for _, table := range tables {
		colRows, err := conn.Query(fmt.Sprintf("PRAGMA table_info(%s)", quoteSQLIdent(table)))
		if err != nil {
			continue
		}
		var cols []string
		for colRows.Next() {
			var cid int
			var cname, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if colRows.Scan(&cid, &cname, &ctype, &notnull, &dflt, &pk) == nil {
				cols = append(cols, cname)
			}
		}
		colRows.Close()

		var idCol, titleCol, wsCol string
		for _, c := range cols {
			lc := strings.ToLower(c)
			if idCol == "" && (lc == "conversation_id" || lc == "id") {
				idCol = c
			}
			if titleCol == "" && (lc == "title" || lc == "summary") {
				titleCol = c
			}
			if wsCol == "" && (lc == "workspace" || lc == "workspace_uris" || lc == "cwd") {
				wsCol = c
			}
		}
		if idCol == "" {
			continue
		}
		tExpr := "NULL"
		if titleCol != "" {
			tExpr = quoteSQLIdent(titleCol)
		}
		wExpr := "NULL"
		if wsCol != "" {
			wExpr = quoteSQLIdent(wsCol)
		}
		q := fmt.Sprintf("SELECT %s, %s, %s FROM %s", quoteSQLIdent(idCol), tExpr, wExpr, quoteSQLIdent(table))
		dRows, err := conn.Query(q)
		if err != nil {
			continue
		}
		for dRows.Next() {
			var id string
			var title, ws sql.NullString
			if dRows.Scan(&id, &title, &ws) == nil && id != "" {
				out[id] = AgySummaryMeta{
					Title:     title.String,
					Workspace: ws.String,
				}
			}
		}
		dRows.Close()
	}
	return out
}

func quoteSQLIdent(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, "\x00", ""), `"`, `""`) + `"`
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
