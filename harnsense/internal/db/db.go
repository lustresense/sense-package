package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lustresense/harnsense/internal/adapters"
	"github.com/lustresense/harnsense/internal/classifier"
	"github.com/lustresense/harnsense/internal/embed"
	_ "modernc.org/sqlite"
)

const schemaSQL = `
PRAGMA journal_mode = WAL;
PRAGMA busy_timeout = 10000;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

INSERT OR IGNORE INTO meta(key, value) VALUES ('schema_version', '1');

CREATE TABLE IF NOT EXISTS sessions (
  id                TEXT PRIMARY KEY,
  harness           TEXT NOT NULL,
  native_session_id TEXT NOT NULL,
  parent_session_id TEXT,
  root_session_id   TEXT,
  title             TEXT,
  cwd               TEXT,
  detected_project  TEXT,
  git_branch        TEXT,
  started_at        TEXT NOT NULL,
  last_activity_at  TEXT NOT NULL,
  state             TEXT NOT NULL DEFAULT 'active',
  staging_path      TEXT,
  distilled_at      TEXT,
  UNIQUE(harness, native_session_id)
);

CREATE INDEX IF NOT EXISTS idx_sessions_harness_state ON sessions(harness, state);
CREATE INDEX IF NOT EXISTS idx_sessions_last_activity ON sessions(last_activity_at DESC);
CREATE INDEX IF NOT EXISTS idx_sessions_root ON sessions(root_session_id);

CREATE TABLE IF NOT EXISTS events (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id        TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  native_event_id   TEXT NOT NULL,
  parent_event_id   TEXT,
  branch_id         TEXT,
  turn_index        INTEGER NOT NULL,
  role              TEXT NOT NULL,
  tool_name         TEXT,
  content           TEXT NOT NULL,
  char_len          INTEGER NOT NULL,
  truncated         INTEGER NOT NULL DEFAULT 0,
  created_at        TEXT NOT NULL,
  UNIQUE(session_id, native_event_id)
);

CREATE INDEX IF NOT EXISTS idx_events_session_turn ON events(session_id, turn_index, id);
CREATE INDEX IF NOT EXISTS idx_events_role ON events(role);

CREATE TABLE IF NOT EXISTS raw_blobs (
  event_id          INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
  zstd_payload      BLOB NOT NULL,
  raw_bytes         INTEGER NOT NULL,
  sha256            TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS topics (
  slug              TEXT PRIMARY KEY,
  display_name      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS session_topics (
  session_id        TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  topic_slug        TEXT NOT NULL REFERENCES topics(slug) ON DELETE CASCADE,
  confidence        REAL NOT NULL,
  method            TEXT NOT NULL,
  manual_lock       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (session_id, topic_slug)
);

CREATE INDEX IF NOT EXISTS idx_session_topics_slug ON session_topics(topic_slug, confidence DESC);

CREATE TABLE IF NOT EXISTS imports (
  source_path       TEXT PRIMARY KEY,
  harness           TEXT NOT NULL,
  session_id        TEXT REFERENCES sessions(id) ON DELETE SET NULL,
  byte_offset       INTEGER NOT NULL DEFAULT 0,
  line_count        INTEGER NOT NULL DEFAULT 0,
  file_sha256       TEXT NOT NULL,
  verified          INTEGER NOT NULL DEFAULT 0,
  quarantined_at    TEXT,
  purged_at         TEXT,
  updated_at        TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS event_vectors (
  event_id          INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
  model             TEXT NOT NULL,
  dims              INTEGER NOT NULL,
  vector_blob       BLOB NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
  content,
  content='events',
  content_rowid='id',
  tokenize='unicode61 remove_diacritics 2'
);

CREATE TRIGGER IF NOT EXISTS events_ai AFTER INSERT ON events BEGIN
  INSERT INTO events_fts(rowid, content) VALUES (new.id, new.content);
END;

CREATE TRIGGER IF NOT EXISTS events_ad AFTER DELETE ON events BEGIN
  INSERT INTO events_fts(events_fts, rowid, content) VALUES('delete', old.id, old.content);
END;

CREATE TRIGGER IF NOT EXISTS events_au AFTER UPDATE ON events BEGIN
  INSERT INTO events_fts(events_fts, rowid, content) VALUES('delete', old.id, old.content);
  INSERT INTO events_fts(rowid, content) VALUES (new.id, new.content);
END;
`

type HubDB struct {
	conn *sql.DB
	path string
}

type SessionSummary struct {
	ID             string   `json:"id"`
	Harness        string   `json:"harness"`
	NativeID       string   `json:"native_session_id"`
	Title          string   `json:"title"`
	Cwd            string   `json:"cwd"`
	State          string   `json:"state"`
	StartedAt      string   `json:"started_at"`
	LastActivityAt string   `json:"last_activity_at"`
	EventCount     int      `json:"event_count"`
	Topics         []string `json:"topics"`
	StagingPath    string   `json:"staging_path"`
}

type SearchHit struct {
	SessionID string   `json:"session_id"`
	EventID   int64    `json:"event_id"`
	Harness   string   `json:"harness"`
	Title     string   `json:"title"`
	Role      string   `json:"role"`
	TurnIndex int64    `json:"turn_index"`
	CreatedAt string   `json:"created_at"`
	Score     float64  `json:"score"`
	Snippet   string   `json:"snippet"`
	Topics    []string `json:"topics"`
}

type DBStats struct {
	Sessions  int64            `json:"sessions"`
	Events    int64            `json:"events"`
	RawBlobs  int64            `json:"raw_blobs"`
	Vectors   int64            `json:"vectors"`
	ByHarness map[string]int64 `json:"by_harness"`
	ByState   map[string]int64 `json:"by_state"`
}

type UpsertResult struct {
	SessionID string
	NewEvents int
}

func Open(dbPath string) (*HubDB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	_, _ = conn.Exec("PRAGMA busy_timeout = 10000; PRAGMA foreign_keys = ON;")
	var ver string
	if err := conn.QueryRow("SELECT value FROM meta WHERE key = 'schema_version'").Scan(&ver); err != nil {
		if _, err := conn.Exec(schemaSQL); err != nil {
			conn.Close()
			return nil, fmt.Errorf("init schema failed: %w", err)
		}
	}
	return &HubDB{conn: conn, path: dbPath}, nil
}

func (h *HubDB) Close() error {
	if h == nil || h.conn == nil {
		return nil
	}
	return h.conn.Close()
}

func (h *HubDB) SeedTopics(topics []classifier.TopicRule) {
	for _, t := range topics {
		name := t.Name
		if name == "" {
			name = t.Slug
		}
		_, _ = h.conn.Exec(`INSERT OR IGNORE INTO topics(slug, display_name) VALUES(?, ?)`, t.Slug, name)
	}
}

func (h *HubDB) UpsertSession(sess *adapters.NormalizedSession, emb *embed.Embedder, topics []classifier.TopicRule) (*UpsertResult, error) {
	h.SeedTopics(topics)

	tx, err := h.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var sid string
	err = tx.QueryRow(`SELECT id FROM sessions WHERE harness = ? AND native_session_id = ?`,
		sess.Harness, sess.NativeSessionID).Scan(&sid)
	if err == sql.ErrNoRows {
		sid = uuid.New().String()
		_, err = tx.Exec(`
			INSERT INTO sessions(id, harness, native_session_id, parent_session_id, root_session_id, title, cwd, git_branch, started_at, last_activity_at, state, staging_path)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?)`,
			sid, sess.Harness, sess.NativeSessionID, nullStr(sess.ParentSessionID), nullStr(sess.RootSessionID),
			nullStr(sess.Title), nullStr(sess.Cwd), nullStr(sess.GitBranch),
			sess.StartedAt, sess.LastActivityAt, nullStr(sess.StagingPath))
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else {
		_, err = tx.Exec(`
			UPDATE sessions
			SET title = COALESCE(NULLIF(?, ''), title),
			    cwd = COALESCE(NULLIF(?, ''), cwd),
			    git_branch = COALESCE(NULLIF(?, ''), git_branch),
			    last_activity_at = ?,
			    staging_path = COALESCE(NULLIF(?, ''), staging_path)
			WHERE id = ?`,
			sess.Title, sess.Cwd, sess.GitBranch, sess.LastActivityAt, sess.StagingPath, sid)
		if err != nil {
			return nil, err
		}
	}

	newEvents := 0
	modelName := "hashed-multilingual-384"
	if emb != nil {
		modelName = emb.ModelName()
	}

	var sampleBuilder strings.Builder
	for _, ev := range sess.Events {
		if sampleBuilder.Len() < 2000 && (ev.Role == "user" || ev.Role == "assistant") {
			sampleBuilder.WriteString(ev.Content)
			sampleBuilder.WriteByte('\n')
		}
		truncInt := 0
		if ev.Truncated {
			truncInt = 1
		}
		res, execErr := tx.Exec(`
			INSERT OR IGNORE INTO events(session_id, native_event_id, parent_event_id, branch_id, turn_index, role, tool_name, content, char_len, truncated, created_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sid, ev.NativeEventID, nullStr(ev.ParentEventID), nullStr(ev.BranchID),
			ev.TurnIndex, ev.Role, nullStr(ev.ToolName), ev.Content, ev.CharLen, truncInt, ev.CreatedAt)
		if execErr != nil {
			err = execErr
			return nil, err
		}
		affected, _ := res.RowsAffected()
		if affected > 0 {
			newEvents++
			evID, _ := res.LastInsertId()
			if ev.RawBlob != nil {
				_, _ = tx.Exec(`INSERT OR IGNORE INTO raw_blobs(event_id, zstd_payload, raw_bytes, sha256) VALUES(?, ?, ?, ?)`,
					evID, ev.RawBlob.Compressed, ev.RawBlob.OriginalSize, ev.RawBlob.Sha256)
			}
			if emb != nil && (ev.Role == "user" || ev.Role == "assistant") && len(strings.TrimSpace(ev.Content)) >= 12 {
				vec := emb.Embed(ev.Content)
				_, _ = tx.Exec(`INSERT OR REPLACE INTO event_vectors(event_id, model, dims, vector_blob) VALUES(?, ?, ?, ?)`,
					evID, modelName, len(vec), embed.EncodeF32LE(vec))
			}
		}
	}

	// Auto-classify if no manual lock exists
	var hasManual int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM session_topics WHERE session_id = ? AND manual_lock = 1`, sid).Scan(&hasManual)
	if hasManual == 0 && len(topics) > 0 {
		cls := classifier.Classify(sess.Cwd, sess.Title, sampleBuilder.String(), topics, emb)
		_, _ = tx.Exec(`INSERT OR IGNORE INTO topics(slug, display_name) VALUES(?, ?)`, cls.Slug, cls.Slug)
		_, _ = tx.Exec(`
			INSERT INTO session_topics(session_id, topic_slug, confidence, method, manual_lock)
			VALUES(?, ?, ?, ?, 0)
			ON CONFLICT(session_id, topic_slug) DO UPDATE SET confidence = excluded.confidence, method = excluded.method`,
			sid, cls.Slug, cls.Confidence, cls.Source)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, err = tx.Exec(`
		INSERT INTO imports(source_path, harness, session_id, line_count, file_sha256, verified, updated_at)
		VALUES(?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT(source_path) DO UPDATE SET
			session_id = excluded.session_id,
			line_count = excluded.line_count,
			file_sha256 = excluded.file_sha256,
			verified = 1,
			updated_at = excluded.updated_at`,
		sess.SourceFile, sess.Harness, sid, sess.LineCount, sess.FileSha256, now)
	if err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &UpsertResult{SessionID: sid, NewEvents: newEvents}, nil
}

func (h *HubDB) GetImportSha(sourcePath string) string {
	var sha string
	_ = h.conn.QueryRow(`SELECT file_sha256 FROM imports WHERE source_path = ?`, sourcePath).Scan(&sha)
	return sha
}

func (h *HubDB) SetSessionTopic(sessionID, slug string, confidence float64, method string, manualLock bool) error {
	_, _ = h.conn.Exec(`INSERT OR IGNORE INTO topics(slug, display_name) VALUES(?, ?)`, slug, slug)
	lockInt := 0
	if manualLock {
		lockInt = 1
	}
	_, err := h.conn.Exec(`
		INSERT INTO session_topics(session_id, topic_slug, confidence, method, manual_lock)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(session_id, topic_slug) DO UPDATE SET
			confidence = excluded.confidence,
			method = excluded.method,
			manual_lock = excluded.manual_lock`,
		sessionID, slug, confidence, method, lockInt)
	return err
}

func (h *HubDB) UpdateSessionState(sessionID, state string) error {
	_, err := h.conn.Exec(`UPDATE sessions SET state = ? WHERE id = ?`, state, sessionID)
	return err
}

func (h *HubDB) MarkDistilled(sessionID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := h.conn.Exec(`UPDATE sessions SET distilled_at = ? WHERE id = ?`, now, sessionID)
	return err
}

func (h *HubDB) MarkQuarantined(sourcePath string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := h.conn.Exec(`UPDATE imports SET quarantined_at = ?, updated_at = ? WHERE source_path = ?`, now, now, sourcePath)
	return err
}

func (h *HubDB) MarkPurged(sourcePath string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := h.conn.Exec(`UPDATE imports SET purged_at = ?, updated_at = ? WHERE source_path = ?`, now, now, sourcePath)
	return err
}

func (h *HubDB) ListSessions(topic, harness, state string, limit int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = 50
	}
	var where []string
	var args []any
	if harness != "" && harness != "all" {
		where = append(where, "s.harness = ?")
		args = append(args, harness)
	}
	if state != "" && state != "all" {
		where = append(where, "s.state = ?")
		args = append(args, state)
	}
	if topic != "" && topic != "all" {
		where = append(where, "EXISTS (SELECT 1 FROM session_topics st WHERE st.session_id = s.id AND st.topic_slug = ?)")
		args = append(args, topic)
	}

	q := `SELECT s.id, s.harness, s.native_session_id, COALESCE(s.title, ''), COALESCE(s.cwd, ''), s.state, s.started_at, s.last_activity_at, COALESCE(s.staging_path, ''),
	      (SELECT COUNT(*) FROM events e WHERE e.session_id = s.id) AS ev_cnt
	      FROM sessions s`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY s.last_activity_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := h.conn.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SessionSummary
	for rows.Next() {
		var s SessionSummary
		if err := rows.Scan(&s.ID, &s.Harness, &s.NativeID, &s.Title, &s.Cwd, &s.State, &s.StartedAt, &s.LastActivityAt, &s.StagingPath, &s.EventCount); err != nil {
			continue
		}
		out = append(out, s)
	}
	for i := range out {
		out[i].Topics = h.sessionTopics(out[i].ID)
	}
	return out, nil
}

func (h *HubDB) sessionTopics(sid string) []string {
	rows, err := h.conn.Query(`SELECT topic_slug FROM session_topics WHERE session_id = ? ORDER BY manual_lock DESC, confidence DESC`, sid)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var slug string
		if rows.Scan(&slug) == nil {
			out = append(out, slug)
		}
	}
	return out
}

func (h *HubDB) ReadSessionTranscript(sessionID string, turnStart, turnEnd, maxChars int) (string, error) {
	if maxChars <= 0 {
		maxChars = 16000
	}
	var title, harness, cwd, startedAt string
	err := h.conn.QueryRow(`SELECT COALESCE(title, '(untitled)'), harness, COALESCE(cwd, ''), started_at FROM sessions WHERE id = ?`, sessionID).
		Scan(&title, &harness, &cwd, &startedAt)
	if err != nil {
		return "", fmt.Errorf("session %s not found: %w", sessionID, err)
	}

	var where []string
	var args []any
	where = append(where, "session_id = ?")
	args = append(args, sessionID)
	if turnStart > 0 {
		where = append(where, "turn_index >= ?")
		args = append(args, turnStart)
	}
	if turnEnd > 0 {
		where = append(where, "turn_index <= ?")
		args = append(args, turnEnd)
	}

	q := fmt.Sprintf(`SELECT turn_index, role, COALESCE(tool_name, ''), content, created_at FROM events WHERE %s ORDER BY turn_index ASC, id ASC`, strings.Join(where, " AND "))
	rows, err := h.conn.Query(q, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	var b strings.Builder
	topics := h.sessionTopics(sessionID)
	b.WriteString(fmt.Sprintf("# %s\nHarness: %s | Started: %s | Topics: %s\n", title, harness, startedAt, strings.Join(topics, ", ")))
	if cwd != "" {
		b.WriteString(fmt.Sprintf("CWD: %s\n", cwd))
	}
	b.WriteString("\n")

	for rows.Next() {
		var turn int64
		var role, tool, content, ts string
		if rows.Scan(&turn, &role, &tool, &content, &ts) != nil {
			continue
		}
		header := fmt.Sprintf("[Turn %d | %s", turn, role)
		if tool != "" {
			header += ":" + tool
		}
		header += "]\n"
		entry := header + content + "\n\n"
		if b.Len()+len(entry) > maxChars {
			rem := maxChars - b.Len()
			if rem > 40 {
				b.WriteString(entry[:rem-24])
				b.WriteString("\n... [truncated]\n")
			}
			break
		}
		b.WriteString(entry)
	}
	return b.String(), nil
}

func (h *HubDB) SearchHybrid(query, topic, harness, mode string, limit int, emb *embed.Embedder) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 8
	}
	if mode == "" {
		mode = "hybrid"
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	const kRRF = 60.0
	scores := make(map[int64]float64)
	hits := make(map[int64]SearchHit)

	// 1. Lexical FTS5 BM25
	if mode == "hybrid" || mode == "lexical" {
		ftsQuery := buildFTSQuery(query)
		if ftsQuery != "" {
			var where []string
			var args []any
			where = append(where, "events_fts MATCH ?")
			args = append(args, ftsQuery)
			if harness != "" && harness != "all" {
				where = append(where, "s.harness = ?")
				args = append(args, harness)
			}
			if topic != "" && topic != "all" {
				where = append(where, "EXISTS (SELECT 1 FROM session_topics st WHERE st.session_id = s.id AND st.topic_slug = ?)")
				args = append(args, topic)
			}
			q := fmt.Sprintf(`
				SELECT e.id, e.session_id, s.harness, COALESCE(s.title, ''), e.role, e.turn_index, e.created_at,
				       snippet(events_fts, 0, '[', ']', '...', 24)
				FROM events_fts
				JOIN events e ON e.id = events_fts.rowid
				JOIN sessions s ON s.id = e.session_id
				WHERE %s
				ORDER BY bm25(events_fts) ASC
				LIMIT 60`, strings.Join(where, " AND "))

			if rows, err := h.conn.Query(q, args...); err == nil {
				rank := 0
				for rows.Next() {
					var hit SearchHit
					if rows.Scan(&hit.EventID, &hit.SessionID, &hit.Harness, &hit.Title, &hit.Role, &hit.TurnIndex, &hit.CreatedAt, &hit.Snippet) == nil {
						rank++
						scores[hit.EventID] += 1.0 / (kRRF + float64(rank))
						hits[hit.EventID] = hit
					}
				}
				rows.Close()
			}
		}
	}

	// 2. Semantic Cosine Similarity over event_vectors
	if (mode == "hybrid" || mode == "semantic") && emb != nil {
		qVec := emb.Embed(query)
		var where []string
		var args []any
		if harness != "" && harness != "all" {
			where = append(where, "s.harness = ?")
			args = append(args, harness)
		}
		if topic != "" && topic != "all" {
			where = append(where, "EXISTS (SELECT 1 FROM session_topics st WHERE st.session_id = s.id AND st.topic_slug = ?)")
			args = append(args, topic)
		}
		q := `SELECT ev.event_id, ev.vector_blob, e.session_id, s.harness, COALESCE(s.title, ''), e.role, e.turn_index, e.created_at, e.content
		      FROM event_vectors ev
		      JOIN events e ON e.id = ev.event_id
		      JOIN sessions s ON s.id = e.session_id`
		if len(where) > 0 {
			q += " WHERE " + strings.Join(where, " AND ")
		}
		q += " ORDER BY e.id DESC LIMIT 20000"

		type semCand struct {
			hit SearchHit
			sim float32
		}
		var cands []semCand
		if rows, err := h.conn.Query(q, args...); err == nil {
			for rows.Next() {
				var hit SearchHit
				var blob []byte
				var content string
				if rows.Scan(&hit.EventID, &blob, &hit.SessionID, &hit.Harness, &hit.Title, &hit.Role, &hit.TurnIndex, &hit.CreatedAt, &content) == nil {
					vec := embed.DecodeF32LE(blob)
					sim := embed.Cosine(qVec, vec)
					if sim > 0.05 {
						runes := []rune(content)
						if len(runes) > 220 {
							hit.Snippet = string(runes[:220]) + "..."
						} else {
							hit.Snippet = content
						}
						cands = append(cands, semCand{hit: hit, sim: sim})
					}
				}
			}
			rows.Close()
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].sim > cands[j].sim })
		if len(cands) > 60 {
			cands = cands[:60]
		}
		for idx, c := range cands {
			scores[c.hit.EventID] += 1.0 / (kRRF + float64(idx+1))
			if _, exists := hits[c.hit.EventID]; !exists {
				hits[c.hit.EventID] = c.hit
			}
		}
	}

	var merged []SearchHit
	for id, hit := range hits {
		hit.Score = scores[id]
		hit.Topics = h.sessionTopics(hit.SessionID)
		merged = append(merged, hit)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Score > merged[j].Score })
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged, nil
}

func buildFTSQuery(q string) string {
	var clean []string
	for _, tok := range strings.Fields(q) {
		t := strings.Trim(tok, `"'*():^~+-`)
		if len(t) >= 2 {
			clean = append(clean, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
		}
	}
	return strings.Join(clean, " OR ")
}

func (h *HubDB) GetSessionRawBlobs(sessionID string) ([][]byte, string, error) {
	var harness string
	if err := h.conn.QueryRow(`SELECT harness FROM sessions WHERE id = ?`, sessionID).Scan(&harness); err != nil {
		return nil, "", err
	}
	rows, err := h.conn.Query(`
		SELECT rb.zstd_payload
		FROM events e
		JOIN raw_blobs rb ON rb.event_id = e.id
		WHERE e.session_id = ?
		ORDER BY e.turn_index ASC, e.id ASC`, sessionID)
	if err != nil {
		return nil, harness, err
	}
	defer rows.Close()
	var blobs [][]byte
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) == nil {
			blobs = append(blobs, b)
		}
	}
	return blobs, harness, nil
}

func (h *HubDB) GetSessionSourcePath(sessionID string) (string, string, int, error) {
	var srcPath, sha string
	var lineCount int
	err := h.conn.QueryRow(`SELECT source_path, file_sha256, line_count FROM imports WHERE session_id = ? ORDER BY updated_at DESC LIMIT 1`, sessionID).
		Scan(&srcPath, &sha, &lineCount)
	return srcPath, sha, lineCount, err
}

func (h *HubDB) GetSessionEventCount(sessionID string) int {
	var cnt int
	_ = h.conn.QueryRow(`SELECT COUNT(*) FROM events WHERE session_id = ?`, sessionID).Scan(&cnt)
	return cnt
}

func (h *HubDB) Stats() (*DBStats, error) {
	st := &DBStats{
		ByHarness: make(map[string]int64),
		ByState:   make(map[string]int64),
	}
	_ = h.conn.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&st.Sessions)
	_ = h.conn.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&st.Events)
	_ = h.conn.QueryRow(`SELECT COUNT(*) FROM raw_blobs`).Scan(&st.RawBlobs)
	_ = h.conn.QueryRow(`SELECT COUNT(*) FROM event_vectors`).Scan(&st.Vectors)

	if rows, err := h.conn.Query(`SELECT harness, COUNT(*) FROM sessions GROUP BY harness`); err == nil {
		for rows.Next() {
			var k string
			var v int64
			if rows.Scan(&k, &v) == nil {
				st.ByHarness[k] = v
			}
		}
		rows.Close()
	}
	if rows, err := h.conn.Query(`SELECT state, COUNT(*) FROM sessions GROUP BY state`); err == nil {
		for rows.Next() {
			var k string
			var v int64
			if rows.Scan(&k, &v) == nil {
				st.ByState[k] = v
			}
		}
		rows.Close()
	}
	return st, nil
}

func nullStr(s string) sql.NullString {
	if strings.TrimSpace(s) == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func (h *HubDB) IntegrityCheck() string {
	var res string
	if err := h.conn.QueryRow("PRAGMA quick_check(1)").Scan(&res); err != nil {
		return "error: " + err.Error()
	}
	return res
}
