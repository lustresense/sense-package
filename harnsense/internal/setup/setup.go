package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/lustresense/harnsense/assets"
	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/classifier"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/proc"
)

type StepLog struct {
	Target string `json:"target"`
	Status string `json:"status"` // "OK" | "DRY_RUN" | "SKIP" | "BLOCKED" | "ERROR"
	Detail string `json:"detail"`
}

func ResolveCliExe() string {
	exe, err := os.Executable()
	if err != nil {
		if runtime.GOOS == "windows" {
			return "harnsense.exe"
		}
		return "harnsense"
	}
	dir := filepath.Dir(exe)
	base := strings.ToLower(filepath.Base(exe))
	if runtime.GOOS == "windows" {
		if strings.Contains(base, "app") {
			cli := filepath.Join(dir, "harnsense.exe")
			if _, err := os.Stat(cli); err == nil {
				return cli
			}
		}
		return exe
	}
	return exe
}

func ResolveAppExe() string {
	exe, err := os.Executable()
	if err != nil {
		return "harnsense-app.exe"
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "windows" {
		app := filepath.Join(dir, "harnsense-app.exe")
		if _, err := os.Stat(app); err == nil {
			return app
		}
	}
	return exe
}

func RunSetup(cfg *config.Config, dryRun bool) ([]StepLog, error) {
	var logs []StepLog
	if dryRun {
		logs = append(logs, StepLog{"DataDir", "DRY_RUN", "Would initialize " + cfg.DataDir + " (hub.db, brain/, config.toml, topics.toml)"})
	} else {
		if err := cfg.EnsureDirs(); err != nil {
			return logs, err
		}
		if err := cfg.Save(); err != nil {
			return logs, err
		}
		_ = brain.EnsureInitialized(cfg.BrainDir())
		_ = classifier.LoadOrInitTopics(cfg.TopicsPath())
		if hub, err := db.Open(cfg.DBPath()); err == nil {
			hub.Close()
		}
		logs = append(logs, StepLog{"DataDir", "OK", "Initialized " + cfg.DataDir})
	}

	home, _ := os.UserHomeDir()
	cliExe := ResolveCliExe()

	// Patch Antigravity
	agyRoot := cfg.Harnesses.AntigravityRoot
	if agyRoot == "" {
		agyRoot = filepath.Join(home, ".gemini")
	}
	if st, err := os.Stat(agyRoot); err == nil && st.IsDir() {
		logs = append(logs, PatchAntigravity(agyRoot, cliExe, dryRun)...)
	}

	// Patch Claude Code
	claudeRoot := cfg.Harnesses.ClaudeCodeRoot
	if claudeRoot == "" {
		claudeRoot = filepath.Join(home, ".claude")
	}
	if st, err := os.Stat(claudeRoot); err == nil && st.IsDir() {
		logs = append(logs, PatchClaudeCode(claudeRoot, home, cliExe, dryRun)...)
	}

	// Patch OMP
	ompRoot := cfg.Harnesses.OmpRoot
	if ompRoot == "" {
		ompRoot = filepath.Join(home, ".omp")
	}
	if st, err := os.Stat(ompRoot); err == nil && st.IsDir() {
		logs = append(logs, PatchOmp(ompRoot, cliExe, dryRun)...)
	}

	if runtime.GOOS == "windows" {
		logs = append(logs, InstallSweepTask(cfg, dryRun))
	}
	return logs, nil
}

func PatchAntigravity(agyRoot, cliExe string, dryRun bool) []StepLog {
	var logs []StepLog
	// 1. config/hooks.json
	hooksPath := filepath.Join(agyRoot, "config", "hooks.json")
	if dryRun {
		logs = append(logs, StepLog{"agy:hooks", "DRY_RUN", "Would patch " + hooksPath})
	} else {
		doc := readJSONMap(hooksPath)
		hooks, _ := doc["hooks"].(map[string]any)
		if hooks == nil {
			hooks = make(map[string]any)
		}
		hooks["SessionStart"] = []any{
			map[string]any{
				"matcher": "*",
				"hooks": []any{
					map[string]any{"type": "command", "command": fmt.Sprintf(`"%s" brain --agy-hook`, cliExe)},
				},
			},
		}
		hooks["Stop"] = []any{
			map[string]any{
				"matcher": "*",
				"hooks": []any{
					map[string]any{"type": "command", "command": fmt.Sprintf(`"%s" enqueue --harness agy --agy-hook`, cliExe)},
				},
			},
		}
		doc["hooks"] = hooks
		if err := writeJSONMap(hooksPath, doc); err != nil {
			logs = append(logs, StepLog{"agy:hooks", "ERROR", err.Error()})
		} else {
			logs = append(logs, StepLog{"agy:hooks", "OK", "Patched " + hooksPath})
		}
	}

	// 2. MCP config files
	for _, rel := range []string{
		filepath.Join("config", "mcp_config.json"),
		filepath.Join("antigravity", "mcp_config.json"),
	} {
		mcpPath := filepath.Join(agyRoot, rel)
		if dryRun {
			logs = append(logs, StepLog{"agy:mcp", "DRY_RUN", "Would add 'harnsense' MCP to " + mcpPath})
			continue
		}
		doc := readJSONMap(mcpPath)
		servers, _ := doc["mcpServers"].(map[string]any)
		if servers == nil {
			servers = make(map[string]any)
		}
		// Migrate legacy "harn" key cleanly to "harnsense"
		delete(servers, "harn")
		servers["harnsense"] = map[string]any{
			"command": cliExe,
			"args":    []string{"mcp"},
		}
		doc["mcpServers"] = servers
		if err := writeJSONMap(mcpPath, doc); err != nil {
			logs = append(logs, StepLog{"agy:mcp", "ERROR", err.Error()})
		} else {
			logs = append(logs, StepLog{"agy:mcp", "OK", "Patched " + mcpPath})
		}
	}
	return logs
}

func PatchClaudeCode(claudeRoot, home, cliExe string, dryRun bool) []StepLog {
	var logs []StepLog
	// 1. settings.json hooks
	settingsPath := filepath.Join(claudeRoot, "settings.json")
	if dryRun {
		logs = append(logs, StepLog{"claude:hooks", "DRY_RUN", "Would patch " + settingsPath})
	} else {
		doc := readJSONMap(settingsPath)
		hooks, _ := doc["hooks"].(map[string]any)
		if hooks == nil {
			hooks = make(map[string]any)
		}
		hooks["SessionStart"] = []any{
			map[string]any{
				"matcher": "*",
				"hooks": []any{
					map[string]any{"type": "command", "command": fmt.Sprintf(`"%s" brain --stdout`, cliExe)},
				},
			},
		}
		hooks["Stop"] = []any{
			map[string]any{
				"matcher": "*",
				"hooks": []any{
					map[string]any{"type": "command", "command": fmt.Sprintf(`"%s" enqueue --harness claude_code`, cliExe)},
				},
			},
		}
		doc["hooks"] = hooks
		if err := writeJSONMap(settingsPath, doc); err != nil {
			logs = append(logs, StepLog{"claude:hooks", "ERROR", err.Error()})
		} else {
			logs = append(logs, StepLog{"claude:hooks", "OK", "Patched " + settingsPath})
		}
	}

	// 2. ~/.claude.json mcpServers
	claudeJSON := filepath.Join(home, ".claude.json")
	if dryRun {
		logs = append(logs, StepLog{"claude:mcp", "DRY_RUN", "Would add 'harnsense' MCP to " + claudeJSON})
	} else {
		doc := readJSONMap(claudeJSON)
		servers, _ := doc["mcpServers"].(map[string]any)
		if servers == nil {
			servers = make(map[string]any)
		}
		delete(servers, "harn")
		servers["harnsense"] = map[string]any{
			"type":    "stdio",
			"command": cliExe,
			"args":    []string{"mcp"},
		}
		doc["mcpServers"] = servers
		if err := writeJSONMap(claudeJSON, doc); err != nil {
			logs = append(logs, StepLog{"claude:mcp", "ERROR", err.Error()})
		} else {
			logs = append(logs, StepLog{"claude:mcp", "OK", "Patched " + claudeJSON})
		}
	}
	return logs
}

func PatchOmp(ompRoot, cliExe string, dryRun bool) []StepLog {
	var logs []StepLog
	// 1. agent/extensions/harn-memory.ts
	extPath := filepath.Join(ompRoot, "agent", "extensions", "harn-memory.ts")
	if dryRun {
		logs = append(logs, StepLog{"omp:extension", "DRY_RUN", "Would write " + extPath})
	} else {
		escaped := strings.ReplaceAll(cliExe, `\`, `\\`)
		content := strings.ReplaceAll(assets.OmpExtensionTemplate, "__HARN_EXE__", escaped)
		if err := os.MkdirAll(filepath.Dir(extPath), 0o755); err == nil {
			if err := os.WriteFile(extPath, []byte(content), 0o644); err != nil {
				logs = append(logs, StepLog{"omp:extension", "ERROR", err.Error()})
			} else {
				logs = append(logs, StepLog{"omp:extension", "OK", "Installed " + extPath})
			}
		}
	}

	// 2. agent/mcp.json
	mcpPath := filepath.Join(ompRoot, "agent", "mcp.json")
	if dryRun {
		logs = append(logs, StepLog{"omp:mcp", "DRY_RUN", "Would add 'harnsense' MCP to " + mcpPath})
	} else {
		doc := readJSONMap(mcpPath)
		servers, _ := doc["mcpServers"].(map[string]any)
		if servers == nil {
			servers = make(map[string]any)
		}
		delete(servers, "harn")
		servers["harnsense"] = map[string]any{
			"command": cliExe,
			"args":    []string{"mcp"},
		}
		doc["mcpServers"] = servers
		if err := writeJSONMap(mcpPath, doc); err != nil {
			logs = append(logs, StepLog{"omp:mcp", "ERROR", err.Error()})
		} else {
			logs = append(logs, StepLog{"omp:mcp", "OK", "Patched " + mcpPath})
		}
	}
	return logs
}

func InstallSweepTask(cfg *config.Config, dryRun bool) StepLog {
	if runtime.GOOS != "windows" {
		return StepLog{"Scheduler", "SKIP", "Linux: gunakan cron/systemd user timer untuk `harnsense sweep`"}
	}
	appExe := ResolveAppExe()
	mins := cfg.Lifecycle.SweepIntervalMin
	if mins == 0 {
		mins = 30
	}
	tr := fmt.Sprintf(`"%s" --sweep-once --data-dir "%s"`, appExe, cfg.DataDir)
	if dryRun {
		return StepLog{"Windows Task", "DRY_RUN", fmt.Sprintf("Would register HarnSense-Sweep every %dm: %s", mins, tr)}
	}
	// Clean up legacy HARN-Sweep task if present
	_, _, _ = proc.RunHidden("schtasks", "/Delete", "/TN", "HARN-Sweep", "/F")
	_, stderr, err := proc.RunHidden("schtasks", "/Create", "/F", "/SC", "MINUTE", "/MO", fmt.Sprintf("%d", mins), "/TN", "HarnSense-Sweep", "/TR", tr)
	if err != nil {
		return StepLog{"Windows Task", "ERROR", fmt.Sprintf("schtasks failed: %v (%s)", err, strings.TrimSpace(stderr))}
	}
	return StepLog{"Windows Task", "OK", fmt.Sprintf("Registered silent HarnSense-Sweep every %d min (zero CMD)", mins)}
}

func SetTrayAutostart(enable, dryRun bool) StepLog {
	if runtime.GOOS != "windows" {
		return StepLog{"Autostart", "SKIP", "Windows-only registry autostart"}
	}
	appExe := ResolveAppExe()
	val := fmt.Sprintf(`"%s" --minimized`, appExe)
	if dryRun {
		if enable {
			return StepLog{"Autostart", "DRY_RUN", "Would set HKCU Run\\HarnSense = " + val}
		}
		return StepLog{"Autostart", "DRY_RUN", "Would remove HKCU Run\\HarnSense"}
	}
	// Remove legacy HARN Run key
	_, _, _ = proc.RunHidden("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "HARN", "/f")
	if enable {
		_, stderr, err := proc.RunHidden("reg", "add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "HarnSense", "/t", "REG_SZ", "/d", val, "/f")
		if err != nil {
			return StepLog{"Autostart", "ERROR", strings.TrimSpace(stderr)}
		}
		return StepLog{"Autostart", "OK", "Enabled Windows Tray autostart (--minimized)"}
	}
	_, _, _ = proc.RunHidden("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "HarnSense", "/f")
	return StepLog{"Autostart", "OK", "Disabled Windows Tray autostart"}
}

func UninstallCleanup() []StepLog {
	var logs []StepLog
	if runtime.GOOS == "windows" {
		_, _, _ = proc.RunHidden("schtasks", "/Delete", "/TN", "HarnSense-Sweep", "/F")
		_, _, _ = proc.RunHidden("schtasks", "/Delete", "/TN", "HARN-Sweep", "/F")
		_, _, _ = proc.RunHidden("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "HarnSense", "/f")
		_, _, _ = proc.RunHidden("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "HARN", "/f")
		logs = append(logs, StepLog{"Windows Integration", "OK", "Removed HarnSense-Sweep/HARN-Sweep tasks and Run keys (hub.db preserved)"})
	} else {
		logs = append(logs, StepLog{"Cleanup", "OK", "Cleanup complete (hub.db & brain preserved)"})
	}
	return logs
}

func readJSONMap(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return make(map[string]any)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return make(map[string]any)
	}
	return m
}

func writeJSONMap(path string, m map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		if orig, err := os.ReadFile(path); err == nil {
			_ = os.WriteFile(path+".bak", orig, 0o644)
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
