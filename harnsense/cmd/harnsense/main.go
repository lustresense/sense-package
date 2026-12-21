package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/calibrate"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/embed"
	"github.com/lustresense/harnsense/internal/lifecycle"
	"github.com/lustresense/harnsense/internal/mcp"
	"github.com/lustresense/harnsense/internal/setup"
	"github.com/lustresense/harnsense/internal/tui"
)

func main() {
	var dataDir string
	args := os.Args[1:]

	// Extract global --data-dir before subcommand
	var filtered []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--data-dir" && i+1 < len(args) {
			dataDir = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--data-dir=") {
			dataDir = strings.TrimPrefix(args[i], "--data-dir=")
			continue
		}
		filtered = append(filtered, args[i])
	}

	cfg, err := config.Load(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(1)
	}

	if len(filtered) == 0 {
		if err := tui.Run(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "tui error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	cmd := filtered[0]
	subArgs := filtered[1:]

	switch cmd {
	case "version", "-v", "--version":
		fmt.Printf("HarnSense v%s by Lustresense (Pure Go, CGO_ENABLED=0)\n", config.Version)

	case "tui":
		if err := tui.Run(cfg); err != nil {
			fatal(err)
		}

	case "setup":
		fs := flag.NewFlagSet("setup", flag.ExitOnError)
		dryRun := fs.Bool("dry-run", false, "Preview setup changes without writing")
		_ = fs.Parse(subArgs)
		logs, err := setup.RunSetup(cfg, *dryRun)
		if err != nil {
			fatal(err)
		}
		for _, l := range logs {
			fmt.Printf("[%s] %s: %s\n", l.Status, l.Target, l.Detail)
		}

	case "calibrate-scan":
		plan := calibrate.ScanDevice(cfg)
		b, _ := json.MarshalIndent(plan, "", "  ")
		fmt.Println(string(b))

	case "brain":
		fs := flag.NewFlagSet("brain", flag.ExitOnError)
		stdout := fs.Bool("stdout", false, "Print frozen snapshot directly to stdout")
		agyHook := fs.Bool("agy-hook", false, "Output Antigravity SessionStart hook JSON")
		_ = fs.Parse(subArgs)
		snap, err := brain.RenderFrozenSnapshot(cfg.BrainDir())
		if err != nil {
			fatal(err)
		}
		if *agyHook {
			resp := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "SessionStart",
					"additionalContext": snap,
				},
			}
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		} else {
			_ = stdout
			fmt.Print(snap)
		}

	case "enqueue":
		fs := flag.NewFlagSet("enqueue", flag.ExitOnError)
		harness := fs.String("harness", "", "Harness slug (omp, agy, claude_code)")
		path := fs.String("path", "", "Explicit session file path")
		agyHook := fs.Bool("agy-hook", false, "Emit empty JSON for AGY hook compatibility")
		_ = fs.Parse(subArgs)
		var stdinBytes []byte
		if st, err := os.Stdin.Stat(); err == nil && (st.Mode()&os.ModeCharDevice) == 0 {
			stdinBytes, _ = io.ReadAll(io.LimitReader(os.Stdin, 256*1024))
		}
		if err := lifecycle.Enqueue(cfg, *harness, *path, stdinBytes); err != nil {
			fmt.Fprintf(os.Stderr, "enqueue warning: %v\n", err)
		}
		if *agyHook {
			fmt.Println("{}")
		}

	case "worker":
		procCnt, evCnt, err := lifecycle.ProcessQueue(cfg)
		if err != nil {
			fatal(err)
		}
		if procCnt > 0 {
			fmt.Printf("worker processed %d sessions (%d new events)\n", procCnt, evCnt)
		}

	case "sweep":
		fs := flag.NewFlagSet("sweep", flag.ExitOnError)
		dryRun := fs.Bool("dry-run", false, "Preview sweep actions without mutating files")
		_ = fs.Parse(subArgs)
		rep, err := lifecycle.RunSweep(cfg, *dryRun)
		if err != nil {
			fatal(err)
		}
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))

	case "import":
		fs := flag.NewFlagSet("import", flag.ExitOnError)
		harness := fs.String("harness", "", "Harness slug (omp, agy, claude_code)")
		_ = fs.Parse(subArgs)
		if *harness == "" || fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: harnsense import --harness <omp|agy|claude_code> <path>"))
		}
		res, err := lifecycle.ImportSingle(cfg, *harness, fs.Arg(0))
		if err != nil {
			fatal(err)
		}
		fmt.Printf("Imported session %s (%d new events)\n", res.SessionID, res.NewEvents)

	case "drain":
		fs := flag.NewFlagSet("drain", flag.ExitOnError)
		now := fs.Bool("now", false, "Drain immediately")
		_ = fs.Parse(subArgs)
		_ = now
		if fs.NArg() < 1 {
			fatal(fmt.Errorf("usage: harnsense drain --now <session_id>"))
		}
		msg, err := lifecycle.DrainNow(cfg, fs.Arg(0))
		if err != nil {
			fatal(err)
		}
		fmt.Println(msg)

	case "rehydrate":
		fs := flag.NewFlagSet("rehydrate", flag.ExitOnError)
		out := fs.String("o", "", "Output JSONL path")
		_ = fs.Parse(subArgs)
		if fs.NArg() < 1 || *out == "" {
			fatal(fmt.Errorf("usage: harnsense rehydrate <session_id> -o <output.jsonl>"))
		}
		cnt, err := lifecycle.Rehydrate(cfg, fs.Arg(0), *out)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("Rehydrated %d raw lines to %s\n", cnt, *out)

	case "search":
		fs := flag.NewFlagSet("search", flag.ExitOnError)
		topic := fs.String("topic", "", "Topic filter")
		harness := fs.String("harness", "", "Harness filter")
		mode := fs.String("mode", "hybrid", "Search mode: hybrid|lexical|semantic")
		limit := fs.Int("limit", 8, "Max results")
		_ = fs.Parse(subArgs)
		query := strings.Join(fs.Args(), " ")
		if strings.TrimSpace(query) == "" {
			fatal(fmt.Errorf("usage: harnsense search <query> [--topic t] [--harness h] [--mode hybrid] [--limit 8]"))
		}
		hub, err := db.Open(cfg.DBPath())
		if err != nil {
			fatal(err)
		}
		defer hub.Close()
		emb := embed.New(cfg.Embeddings)
		hits, err := hub.SearchHybrid(query, *topic, *harness, *mode, *limit, emb)
		if err != nil {
			fatal(err)
		}
		b, _ := json.MarshalIndent(hits, "", "  ")
		fmt.Println(string(b))

	case "mcp":
		if err := mcp.ServeStdio(cfg); err != nil {
			fatal(err)
		}

	case "doctor":
		runDoctor(cfg)

	case "uninstall-cleanup":
		logs := setup.UninstallCleanup()
		for _, l := range logs {
			fmt.Printf("[%s] %s: %s\n", l.Status, l.Target, l.Detail)
		}

	default:
		printHelp()
		os.Exit(1)
	}
}

func runDoctor(cfg *config.Config) {
	out := map[string]any{
		"name":     "HarnSense",
		"version":  config.Version,
		"data_dir": cfg.DataDir,
		"db_path":  cfg.DBPath(),
	}
	if info, err := os.Stat(cfg.DBPath()); err == nil {
		out["db_bytes"] = info.Size()
		if hub, err := db.Open(cfg.DBPath()); err == nil {
			if st, err := hub.Stats(); err == nil {
				out["stats"] = st
			}
			out["integrity"] = hub.IntegrityCheck()
			hub.Close()
		}
	}
	brainSizes := map[string]int64{}
	for _, f := range []string{"SOUL.md", "USER.md", "MEMORY.md"} {
		if info, err := os.Stat(filepath.Join(cfg.BrainDir(), f)); err == nil {
			brainSizes[f] = info.Size()
		}
	}
	out["brain_bytes"] = brainSizes
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

func printHelp() {
	fmt.Printf(`HarnSense v%s by Lustresense — Unified AI Session Hub

Usage: harnsense [--data-dir <dir>] <command> [flags]

Commands:
  tui                   Launch interactive terminal dashboard (default on Linux)
  setup [--dry-run]     Initialize data dir, patch hooks & MCP, register sweep task
  calibrate-scan        Probe installed harnesses & print JSON calibration plan
  brain [--stdout|--agy-hook]
                        Emit Frozen Hermes Brain snapshot (<harn_hermes_brain>)
  enqueue --harness <h> Fire-and-forget session enqueue (<50ms) + detached worker
  worker                Process pending queue/ items into hub.db
  sweep [--dry-run]     Ingest, distill, safe-drain quarantine & purge expired
  import --harness <h> <path>
                        Directly import a single session file
  drain --now <sid>     Verify and move a session source file to _quarantine
  rehydrate <sid> -o <file>
                        Decompress Zstd raw_blobs back to original JSONL
  search <query>        Hybrid FTS5 + 384-dim semantic RRF search
  mcp                   Run pure stdio JSON-RPC 2.0 MCP server (5 tools)
  doctor                Print JSON health diagnostics
  uninstall-cleanup     Remove Windows scheduled tasks & autostart (preserves hub.db)
  version               Show version info
`, config.Version)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	os.Exit(1)
}
