package calibrate

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/proc"
	"github.com/lustresense/harnsense/internal/setup"
)

type Action string

const (
	ActionAdoptExisting   Action = "adopt"
	ActionMoveAndJunction Action = "junction"
	ActionMoveAndEnvVar   Action = "env_var"
	ActionKeepAsIs        Action = "keep"
	ActionSkip            Action = "skip"
)

func (a Action) Label() string {
	switch a {
	case ActionAdoptExisting:
		return "Adopsi Eksisting"
	case ActionMoveAndJunction:
		if runtime.GOOS == "windows" {
			return "Pindah & Junction"
		}
		return "Pindah & Symlink"
	case ActionMoveAndEnvVar:
		return "Pindah & Env Var"
	case ActionKeepAsIs:
		return "Biarkan di Lokasi Asal"
	case ActionSkip:
		return "Lewati (Skip)"
	default:
		return string(a)
	}
}

func (a Action) Next(hasLink, hasEnv bool) Action {
	order := []Action{}
	if hasLink {
		order = append(order, ActionAdoptExisting)
	}
	order = append(order, ActionMoveAndJunction)
	if hasEnv {
		order = append(order, ActionMoveAndEnvVar)
	}
	order = append(order, ActionKeepAsIs, ActionSkip)
	for i, v := range order {
		if v == a {
			return order[(i+1)%len(order)]
		}
	}
	return order[0]
}

type HarnessProbe struct {
	Slug              string `json:"slug"`
	DisplayName       string `json:"display_name"`
	Installed         bool   `json:"installed"`
	ProcessRunning    bool   `json:"process_running"`
	DefaultHomePath   string `json:"default_home_path"`
	IsJunctionOrLink  bool   `json:"is_junction_or_link"`
	CurrentTarget     string `json:"current_target,omitempty"`
	EnvVarName        string `json:"env_var_name,omitempty"`
	EnvVarValue       string `json:"env_var_value,omitempty"`
	SizeBytesOnC      int64  `json:"size_bytes_on_c"`
	DesiredTargetDir  string `json:"desired_target_dir"`
	SupportsHooks     bool   `json:"supports_hooks"`
	InstallHooksMCP   bool   `json:"install_hooks_and_mcp"`
	Action            Action `json:"action"`
}

type Plan struct {
	DataDir             string         `json:"data_dir"`
	InstallSweepTask    bool           `json:"install_sweep_task"`
	EnableTrayAutostart bool           `json:"enable_tray_autostart"`
	Harnesses           []HarnessProbe `json:"harnesses"`
}

type BloatEntry struct {
	Label  string  `json:"label"`
	Path   string  `json:"path"`
	SizeMB float64 `json:"size_mb"`
}

func ScanDevice(cfg *config.Config) *Plan {
	home, _ := os.UserHomeDir()
	staging := cfg.StagingDir()

	specs := []struct {
		slug          string
		name          string
		relHome       string
		stagingSub    string
		envVar        string
		procs         []string
		supportsHooks bool
	}{
		{"claude_code", "Claude Code", ".claude", "claude", "CLAUDE_CONFIG_DIR", []string{"claude", "claude.exe"}, true},
		{"agy", "Antigravity (AGY)", ".gemini", "agy", "", []string{"antigravity", "agy", "antigravity.exe", "agy.exe"}, true},
		{"omp", "Oh My Pi (OMP)", ".omp", "omp", "OMP_HOME", []string{"omp", "omp.exe"}, true},
		{"opencode", "OpenCode", filepath.Join(".local", "share", "opencode"), "opencode", "OPENCODE_DATA_DIR", []string{"opencode", "opencode.exe"}, false},
		{"codex", "Codex CLI", ".codex", "codex", "CODEX_HOME", []string{"codex", "codex.exe"}, false},
		{"cursor", "Cursor IDE", ".cursor", "cursor", "", []string{"cursor", "Cursor.exe"}, false},
	}

	plan := &Plan{
		DataDir:             cfg.DataDir,
		InstallSweepTask:    true,
		EnableTrayAutostart: true,
	}

	runningSet := proc.RunningProcessSet()
	for _, sp := range specs {
		defPath := filepath.Join(home, sp.relHome)
		envVal := ""
		if sp.envVar != "" {
			envVal = os.Getenv(sp.envVar)
		}

		isLink := false
		curTarget := ""
		installed := false
		var sizeOnC int64

		if linfo, err := os.Lstat(defPath); err == nil {
			installed = true
			if linfo.Mode()&os.ModeSymlink != 0 {
				isLink = true
				if resolved, rerr := os.Readlink(defPath); rerr == nil {
					curTarget = resolved
				}
			} else if resolved, rerr := filepath.EvalSymlinks(defPath); rerr == nil && !strings.EqualFold(filepath.Clean(resolved), filepath.Clean(defPath)) {
				isLink = true
				curTarget = resolved
			} else {
				sizeOnC = dirSizeCapped(defPath, 4000)
			}
		} else if envVal != "" {
			if _, err := os.Stat(envVal); err == nil {
				installed = true
				curTarget = envVal
			}
		}

		running := false
		for _, pn := range sp.procs {
			lpn := strings.ToLower(pn)
			if runningSet[lpn] || runningSet[strings.TrimSuffix(lpn, ".exe")] {
				running = true
				break
			}
		}
		desired := filepath.Join(staging, sp.stagingSub)
		if curTarget != "" {
			desired = curTarget
		}

		act := ActionSkip
		if installed {
			if isLink || envVal != "" {
				act = ActionAdoptExisting
			} else {
				act = ActionMoveAndJunction
			}
		}

		plan.Harnesses = append(plan.Harnesses, HarnessProbe{
			Slug:             sp.slug,
			DisplayName:      sp.name,
			Installed:        installed,
			ProcessRunning:   running,
			DefaultHomePath:  defPath,
			IsJunctionOrLink: isLink,
			CurrentTarget:    curTarget,
			EnvVarName:       sp.envVar,
			EnvVarValue:      envVal,
			SizeBytesOnC:     sizeOnC,
			DesiredTargetDir: desired,
			SupportsHooks:    sp.supportsHooks,
			InstallHooksMCP:  installed && sp.supportsHooks,
			Action:           act,
		})
	}
	return plan
}

func ApplyCalibration(plan *Plan, dryRun bool) ([]setup.StepLog, error) {
	cfg, _ := config.Load(plan.DataDir)
	cfg.DataDir = plan.DataDir
	var logs []setup.StepLog

	if dryRun {
		logs = append(logs, setup.StepLog{Target: "DataDir", Status: "DRY_RUN", Detail: "Would ensure " + cfg.DataDir})
	} else {
		if err := cfg.EnsureDirs(); err != nil {
			return logs, err
		}
		logs = append(logs, setup.StepLog{Target: "DataDir", Status: "OK", Detail: "Ready: " + cfg.DataDir})
	}

	home, _ := os.UserHomeDir()
	cliExe := setup.ResolveCliExe()

	for _, h := range plan.Harnesses {
		if h.Action == ActionSkip {
			logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "SKIP", Detail: "Dilewati oleh user"})
			continue
		}

		effectiveRoot := h.DefaultHomePath
		switch h.Action {
		case ActionAdoptExisting:
			if h.CurrentTarget != "" {
				effectiveRoot = h.CurrentTarget
			}
			logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: statusTag(dryRun, "OK"), Detail: "Adopsi jalur aktif: " + effectiveRoot})

		case ActionMoveAndJunction:
			if h.ProcessRunning {
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "BLOCKED", Detail: "Proses sedang berjalan — tutup aplikasi dulu sebelum memindahkan folder"})
				continue
			}
			if dryRun {
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "DRY_RUN", Detail: fmt.Sprintf("Move %s -> %s + Junction/Symlink", h.DefaultHomePath, h.DesiredTargetDir)})
			} else {
				if err := moveAndLink(h.DefaultHomePath, h.DesiredTargetDir); err != nil {
					logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "ERROR", Detail: err.Error()})
					continue
				}
				effectiveRoot = h.DesiredTargetDir
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "OK", Detail: fmt.Sprintf("Dipindah & Junction aktif -> %s", h.DesiredTargetDir)})
			}

		case ActionMoveAndEnvVar:
			if h.ProcessRunning {
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "BLOCKED", Detail: "Proses sedang berjalan — tutup dulu"})
				continue
			}
			if h.EnvVarName == "" {
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "ERROR", Detail: "Harness ini tidak mendukung Env Var"})
				continue
			}
			if dryRun {
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "DRY_RUN", Detail: fmt.Sprintf("Move %s -> %s & set %s", h.DefaultHomePath, h.DesiredTargetDir, h.EnvVarName)})
			} else {
				if err := moveDir(h.DefaultHomePath, h.DesiredTargetDir); err != nil {
					logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "ERROR", Detail: err.Error()})
					continue
				}
				if err := proc.SetUserEnvVar(h.EnvVarName, h.DesiredTargetDir); err != nil {
					logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "ERROR", Detail: err.Error()})
					continue
				}
				effectiveRoot = h.DesiredTargetDir
				logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: "OK", Detail: fmt.Sprintf("Set %s=%s", h.EnvVarName, h.DesiredTargetDir)})
			}

		case ActionKeepAsIs:
			logs = append(logs, setup.StepLog{Target: h.DisplayName, Status: statusTag(dryRun, "OK"), Detail: "Tetap di lokasi asal: " + effectiveRoot})
		}

		switch h.Slug {
		case "claude_code":
			cfg.Harnesses.ClaudeCodeRoot = effectiveRoot
		case "agy":
			cfg.Harnesses.AntigravityRoot = effectiveRoot
		case "omp":
			cfg.Harnesses.OmpRoot = effectiveRoot
		}

		if h.SupportsHooks && h.InstallHooksMCP {
			switch h.Slug {
			case "agy":
				logs = append(logs, setup.PatchAntigravity(effectiveRoot, cliExe, dryRun)...)
			case "claude_code":
				logs = append(logs, setup.PatchClaudeCode(effectiveRoot, home, cliExe, dryRun)...)
			case "omp":
				logs = append(logs, setup.PatchOmp(effectiveRoot, cliExe, dryRun)...)
			}
		}
	}

	if plan.InstallSweepTask {
		logs = append(logs, setup.InstallSweepTask(cfg, dryRun))
	}
	logs = append(logs, setup.SetTrayAutostart(plan.EnableTrayAutostart, dryRun))

	if !dryRun {
		if err := cfg.Save(); err != nil {
			logs = append(logs, setup.StepLog{Target: "config.toml", Status: "ERROR", Detail: err.Error()})
		} else {
			logs = append(logs, setup.StepLog{Target: "config.toml", Status: "OK", Detail: "Saved " + cfg.ConfigPath()})
		}
	}
	return logs, nil
}

func AuditCBloat() []BloatEntry {
	home, _ := os.UserHomeDir()
	candidates := []struct {
		label string
		path  string
	}{
		{"Claude Code (~/.claude)", filepath.Join(home, ".claude")},
		{"Antigravity (~/.gemini)", filepath.Join(home, ".gemini")},
		{"OMP (~/.omp)", filepath.Join(home, ".omp")},
		{"Cursor (~/.cursor)", filepath.Join(home, ".cursor")},
		{"Codex (~/.codex)", filepath.Join(home, ".codex")},
		{"HuggingFace Cache", filepath.Join(home, ".cache", "huggingface")},
		{"Ollama Models", filepath.Join(home, ".ollama", "models")},
		{"Rust Cargo Cache", filepath.Join(home, ".cargo")},
		{"NPM Cache", filepath.Join(home, "AppData", "Local", "npm-cache")},
	}

	var entries []BloatEntry
	for _, c := range candidates {
		linfo, err := os.Lstat(c.path)
		if err != nil {
			continue
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if resolved, rerr := filepath.EvalSymlinks(c.path); rerr == nil && !strings.EqualFold(filepath.Clean(resolved), filepath.Clean(c.path)) {
			continue
		}
		sz := dirSizeCapped(c.path, 5000)
		mb := float64(sz) / (1024.0 * 1024.0)
		if mb >= 10.0 {
			entries = append(entries, BloatEntry{Label: c.label, Path: c.path, SizeMB: mb})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].SizeMB > entries[j].SizeMB })
	return entries
}

func statusTag(dryRun bool, ok string) string {
	if dryRun {
		return "DRY_RUN"
	}
	return ok
}

func moveAndLink(src, dst string) error {
	if err := moveDir(src, dst); err != nil {
		return err
	}
	return proc.CreateDirLink(src, dst)
}

func moveDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Cross-drive copy + remove
	if err := copyDirRecursive(src, dst); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

func dirSizeCapped(root string, maxFiles int) int64 {
	var total int64
	count := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		count++
		if count > maxFiles {
			return fmt.Errorf("cap")
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
