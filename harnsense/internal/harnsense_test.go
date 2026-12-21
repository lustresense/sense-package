package internal_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lustresense/harnsense/internal/adapters"
	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/classifier"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/embed"
	"github.com/lustresense/harnsense/internal/lifecycle"
	"github.com/lustresense/harnsense/internal/mcp"
	"github.com/lustresense/harnsense/internal/redact"
)

func TestRedactAndZstdRoundTrip(t *testing.T) {
	raw := "My key is sk-" + "ant-abcdefghijklmnop12345 and Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk123456 slack xoxb-" + "1234567890-abcdef1234567890 aws AKIA" + "IOSFODNN7EXAMPLE"
	clean := redact.RedactSecrets(raw)
	if strings.Contains(clean, "sk-ant-") || strings.Contains(clean, "eyJhbGci") || strings.Contains(clean, "xoxb-") || strings.Contains(clean, "AKIA" + "IOSFODNN7EXAMPLE") {
		t.Fatalf("secret leaked: %s", clean)
	}
	ret := config.Default().Retention
	blob := redact.CompressRawBlob(raw, &ret)
	if blob == nil || len(blob.Compressed) == 0 {
		t.Fatalf("expected non-empty zstd blob")
	}
	decomp, err := redact.DecompressRawBlob(blob.Compressed)
	if err != nil || string(decomp) != raw {
		t.Fatalf("zstd roundtrip failed: err=%v got=%q", err, string(decomp))
	}
}

func TestSecurityHardeningAndLegacyHubDB(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	// 1. Brain path traversal rejection + allowlist verification
	if err := brain.SaveManualFile(cfg.BrainDir(), "../evil.md", "pwned"); err == nil {
		t.Fatalf("expected path traversal in SaveManualFile to be rejected")
	}
	if err := brain.SaveManualFile(cfg.BrainDir(), "SOUL.md", "# Soul\nAman"); err != nil {
		t.Fatalf("expected SOUL.md save to succeed: %v", err)
	}

	// 2. Config file permission check (0o600 on Unix)
	if err := cfg.Save(); err != nil {
		t.Fatalf("cfg.Save failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(cfg.ConfigPath())
		if err != nil {
			t.Fatal(err)
		}
		if perm := st.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected config.toml mode 0600, got %04o", perm)
		}
	}

	// 3. HubDB integrity check + legacy Rust HARN row with NULL optional columns
	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if res := hub.IntegrityCheck(); res != "ok" {
		hub.Close()
		t.Fatalf("IntegrityCheck failed: res=%q", res)
	}
	hub.Close()

	rawDB, err := sql.Open("sqlite", cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		INSERT INTO sessions (id, harness, native_session_id, title, cwd, started_at, last_activity_at, state, staging_path)
		VALUES ('legacy-rust-1', 'agy', 'ext-1', NULL, NULL, '2026-12-01T00:00:00Z', '2026-12-01T01:00:00Z', 'active', NULL)
	`)
	rawDB.Close()
	if err != nil {
		t.Fatalf("insert legacy row failed: %v", err)
	}

	hub2, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer hub2.Close()
	sessions, err := hub2.ListSessions("", "", "", 20)
	if err != nil {
		t.Fatalf("ListSessions on legacy NULL row failed: %v", err)
	}
	found := false
	for _, s := range sessions {
		if s.ID == "legacy-rust-1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("legacy Rust HARN session not returned by ListSessions")
	}
}

func TestEndToEndIngestSearchRehydrateBrainMCP(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(tmp, "data")
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	// Create sample Claude Code JSONL
	ccPath := filepath.Join(tmp, "session-demo.jsonl")
	lines := []string{
		`{"type":"user","uuid":"u1","sessionId":"cc-101","cwd":"D:\\Projects\\gestouch","timestamp":"2026-12-21T01:00:00Z","message":{"role":"user","content":"Implementasi engine precision trackpad HID di Gestouch dengan Go native"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"cc-101","timestamp":"2026-12-21T01:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Keputusan: Gestouch memakai Win32 Raw Input WM_INPUT untuk latency di bawah 2ms."}]}}`,
	}
	if err := os.WriteFile(ccPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Import via lifecycle
	res, err := lifecycle.ImportSingle(cfg, "claude_code", ccPath)
	if err != nil {
		t.Fatalf("ImportSingle failed: %v", err)
	}
	if res.NewEvents != 2 {
		t.Fatalf("expected 2 events, got %d", res.NewEvents)
	}

	// 2. Hybrid Search (FTS5 + 384-dim Cosine RRF)
	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	emb := embed.New(cfg.Embeddings)
	hits, err := hub.SearchHybrid("precision trackpad HID", "gestouch", "claude_code", "hybrid", 5, emb)
	if err != nil || len(hits) == 0 {
		t.Fatalf("expected hybrid search hits, err=%v len=%d", err, len(hits))
	}

	// 3. Rehydrate Zstd raw blobs back to JSONL
	rehydPath := filepath.Join(tmp, "rehydrated.jsonl")
	n, err := lifecycle.Rehydrate(cfg, res.SessionID, rehydPath)
	if err != nil || n != 2 {
		t.Fatalf("rehydrate failed: n=%d err=%v", n, err)
	}

	// 4. Hermes Brain SOUL.md protection + MEMORY.md mutation
	if _, err := brain.ApplyFactMutation(cfg.BrainDir(), "soul", "hack", "add"); err == nil {
		t.Fatalf("SOUL.md mutation should be rejected")
	}
	if _, err := brain.ApplyFactMutation(cfg.BrainDir(), "memory", "HarnSense v1.2.2 pure Go aktif", "add"); err != nil {
		t.Fatalf("MEMORY.md add failed: %v", err)
	}
	snap, err := brain.RenderFrozenSnapshot(cfg.BrainDir())
	if err != nil || !strings.Contains(snap, `<harn_hermes_brain snapshot="frozen">`) || !strings.Contains(snap, "HarnSense v1.2.2 pure Go aktif") {
		t.Fatalf("unexpected frozen snapshot: %s", snap)
	}

	// 5. MCP JSON-RPC 2.0 stdio test (initialize + tools/list + memory_search)
	rpcIn := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"trackpad","limit":3}}}`,
	}, "\n") + "\n"
	var rpcOut bytes.Buffer
	if err := mcp.Serve(cfg, strings.NewReader(rpcIn), &rpcOut); err != nil {
		t.Fatalf("mcp.Serve failed: %v", err)
	}
	outLines := strings.Split(strings.TrimSpace(rpcOut.String()), "\n")
	if len(outLines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses, got %d: %s", len(outLines), rpcOut.String())
	}
	var listResp map[string]any
	if err := json.Unmarshal([]byte(outLines[1]), &listResp); err != nil {
		t.Fatal(err)
	}
	result := listResp["result"].(map[string]any)
	tools := result["tools"].([]any)
	if len(tools) != 5 {
		t.Fatalf("expected 5 MCP tools, got %d", len(tools))
	}

	// 6. Verify classifier & adapters exist
	if adapters.GetAdapter("omp") == nil || adapters.GetAdapter("agy") == nil {
		t.Fatalf("missing omp/agy adapters")
	}
	cls := classifier.Classify("D:\\Projects\\hitl-momo", "Skripsi", "bab 1", classifier.DefaultTopics(), emb)
	if cls.Slug != "pa" || cls.Source != "path_rule" {
		t.Fatalf("expected path_rule pa, got %+v", cls)
	}
}
