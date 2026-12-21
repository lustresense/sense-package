package lifecycle

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lustresense/harnsense/internal/adapters"
	"github.com/lustresense/harnsense/internal/classifier"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/distiller"
	"github.com/lustresense/harnsense/internal/embed"
	"github.com/lustresense/harnsense/internal/proc"
	"github.com/lustresense/harnsense/internal/redact"
)

type QueueItem struct {
	Harness     string `json:"harness"`
	Path        string `json:"path,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	SessionFile string `json:"session_file,omitempty"`
	Event       string `json:"event,omitempty"`
	EnqueuedAt  string `json:"enqueued_at"`
}

type SweepReport struct {
	IngestedSessions int      `json:"ingested_sessions"`
	NewEvents        int      `json:"new_events"`
	DistilledFacts   int      `json:"distilled_facts"`
	Quarantined      int      `json:"quarantined"`
	Purged           int      `json:"purged"`
	SkippedActive    int      `json:"skipped_active"`
	Errors           []string `json:"errors,omitempty"`
}

type WriterLock struct {
	path string
}

func AcquireWriterLock(lockPath string) (*WriterLock, error) {
	_ = os.MkdirAll(filepath.Dir(lockPath), 0o755)
	if info, err := os.Stat(lockPath); err == nil {
		// Stale lock recovery (>10 minutes)
		if time.Since(info.ModTime()) > 10*time.Minute {
			_ = os.Remove(lockPath)
		}
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("writer lock busy: %w", err)
	}
	_, _ = fmt.Fprintf(f, "pid=%d\ntime=%s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339))
	_ = f.Close()
	return &WriterLock{path: lockPath}, nil
}

func (l *WriterLock) Release() {
	if l != nil && l.path != "" {
		_ = os.Remove(l.path)
	}
}

func Enqueue(cfg *config.Config, harness, explicitPath string, stdinPayload []byte) error {
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	item := QueueItem{
		Harness:    harness,
		Path:       explicitPath,
		EnqueuedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if len(stdinPayload) > 0 {
		var raw map[string]any
		if json.Unmarshal(stdinPayload, &raw) == nil {
			if sf, ok := raw["session_file"].(string); ok && sf != "" {
				item.SessionFile = sf
			}
			if tp, ok := raw["transcript_path"].(string); ok && tp != "" && item.SessionFile == "" {
				item.SessionFile = tp
			}
			if sid, ok := raw["session_id"].(string); ok && sid != "" {
				item.SessionID = sid
			}
			if ev, ok := raw["event"].(string); ok && ev != "" {
				item.Event = ev
			}
		}
	}
	if item.Path == "" && item.SessionFile != "" {
		item.Path = item.SessionFile
	}

	fname := fmt.Sprintf("%d-%s.json", time.Now().UTC().UnixNano(), harness)
	target := filepath.Join(cfg.QueueDir(), fname)
	data, _ := json.MarshalIndent(item, "", "  ")
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return err
	}

	// Spawn detached hidden worker (never flashes CMD)
	if exe, err := os.Executable(); err == nil {
		_ = proc.SpawnDetached(exe, "--data-dir", cfg.DataDir, "worker")
	}
	return nil
}

func ProcessQueue(cfg *config.Config) (int, int, error) {
	if err := cfg.EnsureDirs(); err != nil {
		return 0, 0, err
	}
	lock, err := AcquireWriterLock(cfg.LockPath())
	if err != nil {
		return 0, 0, nil // Another worker is already processing
	}
	defer lock.Release()

	entries, err := os.ReadDir(cfg.QueueDir())
	if err != nil || len(entries) == 0 {
		return 0, 0, nil
	}

	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		return 0, 0, err
	}
	defer hub.Close()

	emb := embed.New(cfg.Embeddings)
	topics := classifier.LoadOrInitTopics(cfg.TopicsPath())

	processed := 0
	newEvents := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		qPath := filepath.Join(cfg.QueueDir(), e.Name())
		raw, err := os.ReadFile(qPath)
		if err != nil {
			continue
		}
		var item QueueItem
		if json.Unmarshal(raw, &item) != nil {
			_ = os.Remove(qPath)
			continue
		}

		adapter := adapters.GetAdapter(item.Harness)
		if adapter == nil {
			_ = os.Remove(qPath)
			continue
		}

		var targets []string
		if item.Path != "" {
			if _, err := os.Stat(item.Path); err == nil {
				targets = []string{item.Path}
			}
		}
		if len(targets) == 0 {
			for _, root := range resolveHarnessRoots(cfg, item.Harness) {
				targets = append(targets, adapter.DiscoverSources(root)...)
			}
		}

		for _, t := range targets {
			rawBytes, rerr := os.ReadFile(t)
			if rerr != nil {
				continue
			}
			sha := redact.Sha256Hex(rawBytes)
			if hub.GetImportSha(t) == sha {
				continue
			}
			sess, perr := adapter.ParseSource(t, &cfg.Retention)
			if perr != nil || len(sess.Events) == 0 {
				continue
			}
			res, uerr := hub.UpsertSession(sess, emb, topics)
			if uerr == nil {
				processed++
				newEvents += res.NewEvents
				if res.NewEvents > 0 {
					_ = distiller.DistillSession(cfg, sess)
					_ = hub.MarkDistilled(res.SessionID)
				}
			}
		}
		_ = os.Remove(qPath)
	}
	return processed, newEvents, nil
}

func ImportSingle(cfg *config.Config, harness, path string) (*db.UpsertResult, error) {
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	adapter := adapters.GetAdapter(harness)
	if adapter == nil {
		return nil, fmt.Errorf("unknown harness %q (supported: omp, agy, claude_code)", harness)
	}
	sess, err := adapter.ParseSource(path, &cfg.Retention)
	if err != nil {
		return nil, err
	}
	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		return nil, err
	}
	defer hub.Close()

	emb := embed.New(cfg.Embeddings)
	topics := classifier.LoadOrInitTopics(cfg.TopicsPath())
	res, err := hub.UpsertSession(sess, emb, topics)
	if err != nil {
		return nil, err
	}
	if res.NewEvents > 0 {
		_ = distiller.DistillSession(cfg, sess)
		_ = hub.MarkDistilled(res.SessionID)
	}
	return res, nil
}

func RunSweep(cfg *config.Config, dryRun bool) (*SweepReport, error) {
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	lock, err := AcquireWriterLock(cfg.LockPath())
	if err != nil {
		return nil, err
	}
	defer lock.Release()

	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		return nil, err
	}
	defer hub.Close()

	emb := embed.New(cfg.Embeddings)
	topics := classifier.LoadOrInitTopics(cfg.TopicsPath())
	rep := &SweepReport{}

	harnessSpecs := []struct {
		slug      string
		processes []string
	}{
		{"claude_code", []string{"claude", "claude.exe"}},
		{"agy", []string{"antigravity", "agy", "antigravity.exe", "agy.exe"}},
		{"omp", []string{"omp", "omp.exe"}},
	}

	cooldown := time.Duration(cfg.Lifecycle.CooldownHours) * time.Hour

	for _, hs := range harnessSpecs {
		adapter := adapters.GetAdapter(hs.slug)
		if adapter == nil {
			continue
		}
		running := proc.IsProcessRunning(hs.processes)
		roots := resolveHarnessRoots(cfg, hs.slug)
		for _, root := range roots {
			sources := adapter.DiscoverSources(root)
			for _, src := range sources {
				info, err := os.Stat(src)
				if err != nil {
					continue
				}
				rawBytes, err := os.ReadFile(src)
				if err != nil {
					continue
				}
				sha := redact.Sha256Hex(rawBytes)
				existingSha := hub.GetImportSha(src)

				var sid string
				if existingSha != sha {
					sess, perr := adapter.ParseSource(src, &cfg.Retention)
					if perr != nil {
						rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", filepath.Base(src), perr))
						continue
					}
					if len(sess.Events) == 0 {
						continue
					}
					if !dryRun {
						res, uerr := hub.UpsertSession(sess, emb, topics)
						if uerr != nil {
							rep.Errors = append(rep.Errors, fmt.Sprintf("upsert %s: %v", filepath.Base(src), uerr))
							continue
						}
						sid = res.SessionID
						rep.IngestedSessions++
						rep.NewEvents += res.NewEvents
						if res.NewEvents > 0 {
							rep.DistilledFacts += distiller.DistillSession(cfg, sess)
							_ = hub.MarkDistilled(sid)
						}
					} else {
						rep.IngestedSessions++
						rep.NewEvents += len(sess.Events)
					}
				}

				// Safe Drain check (only if auto_drain_enabled, past cooldown, not running, no .lock)
				if cfg.Lifecycle.AutoDrainEnabled && !running && time.Since(info.ModTime()) >= cooldown {
					if hasActiveLock(src) {
						rep.SkippedActive++
						continue
					}
					if !dryRun && sid != "" && hub.GetSessionEventCount(sid) > 0 {
						if err := quarantineFile(cfg, sid, src); err == nil {
							_ = hub.MarkQuarantined(src)
							_ = hub.UpdateSessionState(sid, "quarantined")
							rep.Quarantined++
						}
					} else if dryRun {
						rep.Quarantined++
					}
				} else if running {
					rep.SkippedActive++
				}
			}
		}
	}

	// Purge quarantine older than quarantine_days
	purgeAge := time.Duration(cfg.Lifecycle.QuarantineDays) * 24 * time.Hour
	if qEntries, err := os.ReadDir(cfg.QuarantineDir()); err == nil {
		for _, qe := range qEntries {
			info, err := qe.Info()
			if err != nil {
				continue
			}
			if time.Since(info.ModTime()) >= purgeAge {
				if !dryRun {
					_ = os.RemoveAll(filepath.Join(cfg.QuarantineDir(), qe.Name()))
				}
				rep.Purged++
			}
		}
	}

	return rep, nil
}

func DrainNow(cfg *config.Config, sessionID string) (string, error) {
	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		return "", err
	}
	defer hub.Close()

	srcPath, _, _, err := hub.GetSessionSourcePath(sessionID)
	if err != nil {
		return "", fmt.Errorf("source path not found for session %s: %w", sessionID, err)
	}
	if _, err := os.Stat(srcPath); err != nil {
		_ = hub.UpdateSessionState(sessionID, "archived")
		return "Source file already removed; session marked archived.", nil
	}
	if hub.GetSessionEventCount(sessionID) == 0 {
		return "", fmt.Errorf("refusing to drain: 0 verified events in hub.db")
	}
	if err := quarantineFile(cfg, sessionID, srcPath); err != nil {
		return "", err
	}
	_ = hub.MarkQuarantined(srcPath)
	_ = hub.UpdateSessionState(sessionID, "quarantined")
	return fmt.Sprintf("Session %s verified and moved to _quarantine.", sessionID[:8]), nil
}

func Rehydrate(cfg *config.Config, sessionID, outPath string) (int, error) {
	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		return 0, err
	}
	defer hub.Close()

	blobs, _, err := hub.GetSessionRawBlobs(sessionID)
	if err != nil {
		return 0, err
	}
	if len(blobs) == 0 {
		return 0, fmt.Errorf("no raw_blobs stored for session %s", sessionID)
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return 0, err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	written := 0
	for _, b := range blobs {
		raw, err := redact.DecompressRawBlob(b)
		if err != nil {
			continue
		}
		_, _ = f.Write(raw)
		_, _ = f.WriteString("\n")
		written++
	}
	return written, nil
}

func quarantineFile(cfg *config.Config, sessionID, srcPath string) error {
	safeSID := filepath.Base(strings.TrimSpace(sessionID))
	if safeSID == "" || safeSID == "." || safeSID == ".." || strings.ContainsAny(safeSID, `/\:`) {
		return fmt.Errorf("invalid session ID for quarantine: %q", sessionID)
	}
	destDir := filepath.Join(cfg.QuarantineDir(), safeSID)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(destDir, filepath.Base(srcPath))
	if err := os.Rename(srcPath, dest); err == nil {
		return nil
	}
	// Cross-drive fallback: copy + verify SHA-256 + remove
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		return err
	}
	verify, err := os.ReadFile(dest)
	if err != nil || redact.Sha256Hex(raw) != redact.Sha256Hex(verify) {
		return fmt.Errorf("quarantine copy checksum mismatch")
	}
	return os.Remove(srcPath)
}

func hasActiveLock(srcPath string) bool {
	if _, err := os.Stat(srcPath + ".lock"); err == nil {
		return true
	}
	dir := filepath.Dir(srcPath)
	if _, err := os.Stat(filepath.Join(dir, ".lock")); err == nil {
		return true
	}
	return false
}

func resolveHarnessRoots(cfg *config.Config, harness string) []string {
	home, _ := os.UserHomeDir()
	var roots []string
	add := func(p string) {
		if p == "" {
			return
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			for _, ex := range roots {
				if strings.EqualFold(ex, p) {
					return
				}
			}
			roots = append(roots, p)
		}
	}

	switch harness {
	case "claude_code":
		add(cfg.Harnesses.ClaudeCodeRoot)
		add(filepath.Join(home, ".claude"))
		add(filepath.Join(cfg.StagingDir(), "claude"))
	case "agy":
		add(cfg.Harnesses.AntigravityRoot)
		add(filepath.Join(home, ".gemini"))
		add(filepath.Join(cfg.StagingDir(), "agy"))
	case "omp":
		add(cfg.Harnesses.OmpRoot)
		add(filepath.Join(home, ".omp"))
		add(filepath.Join(cfg.StagingDir(), "omp"))
	}
	return roots
}
