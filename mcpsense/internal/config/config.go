package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	toml "github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/windows/registry"
)

type FigcraftConfig struct {
	Dir          string `toml:"dir"`
	EnvFile      string `toml:"env_file"`
	ExePath      string `toml:"exe_path"`
	AdminURL     string `toml:"admin_url"`
	LocalPort    uint16 `toml:"local_port"`
	AdminPort    uint16 `toml:"admin_port"`
	TunnelName   string `toml:"tunnel_name"`
	TunnelConfig string `toml:"tunnel_config"`
	LogOut       string `toml:"log_out"`
	LogErr       string `toml:"log_err"`
	AutoRestart  bool   `toml:"auto_restart"`
}

type HarnConfig struct {
	ExePath      string `toml:"exe_path"`
	CompanionExe string `toml:"companion_exe"`
	DataDir      string `toml:"data_dir"`
	DBPath       string `toml:"db_path"`
	AutoRestart  bool   `toml:"auto_restart"`
}

type CustomOwnedMCP struct {
	ID          string   `toml:"id"`
	Name        string   `toml:"name"`
	Command     string   `toml:"command"`
	Args        []string `toml:"args,omitempty"`
	Cwd         string   `toml:"cwd,omitempty"`
	HealthURL   string   `toml:"health_url,omitempty"`
	AutoStart   bool     `toml:"auto_start,omitempty"`
	AutoRestart bool     `toml:"auto_restart,omitempty"`
}

type ExternalMeta struct {
	Alias    string   `toml:"alias,omitempty"`
	Category string   `toml:"category,omitempty"`
	RiskTags []string `toml:"risk_tags,omitempty"`
	Note     string   `toml:"note,omitempty"`
}

type WrapRule struct {
	ID             string `toml:"id"`
	UpstreamURL    string `toml:"upstream_url"`
	ListenPort     uint16 `toml:"listen_port"`
	TunnelHostname string `toml:"tunnel_hostname,omitempty"`
	TunnelPath     string `toml:"tunnel_path,omitempty"`
	Enabled        bool   `toml:"enabled"`
}

type AppConfig struct {
	Port           uint16                  `toml:"port"`
	SoundMuted     bool                    `toml:"sound_muted"`
	AutoFocusPin   bool                    `toml:"auto_focus_pin"`
	LogBufferSize  int                     `toml:"log_buffer_size"`
	WindowWidth    int                     `toml:"window_width"`
	WindowHeight   int                     `toml:"window_height"`
	WatchFolders   []string                `toml:"watch_folders"`
	HiddenExternal []string                `toml:"hidden_external,omitempty"`
	CustomOwned    []CustomOwnedMCP        `toml:"custom_owned,omitempty"`
	ExternalMeta   map[string]ExternalMeta `toml:"external_meta,omitempty"`
	WrapRules      []WrapRule              `toml:"wrap_rules,omitempty"`
	Figcraft       FigcraftConfig          `toml:"figcraft"`
	Harn           HarnConfig              `toml:"harn"`
}

func Default() AppConfig {
	home := UserHome()
	return AppConfig{
		Port:          7780,
		SoundMuted:    false,
		AutoFocusPin:  true,
		LogBufferSize: 500,
		WindowWidth:   560,
		WindowHeight:  810,
		WatchFolders:  []string{},
		Figcraft: FigcraftConfig{
			AdminURL:     "http://127.0.0.1:7790",
			LocalPort:    7789,
			AdminPort:    7790,
			TunnelConfig: filepath.Join(home, ".cloudflared", "config.yml"),
		},
		Harn: HarnConfig{
			ExePath: "harn.exe",
		},
	}
}

func UserHome() string {
	if h := os.Getenv("USERPROFILE"); h != "" {
		return h
	}
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return "."
}

func BaseDir() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if _, err := os.Stat(filepath.Join(dir, "mcpsense.toml")); err == nil {
			return dir
		}
		if strings.HasSuffix(strings.ToLower(exe), "mcpsense.exe") {
			return dir
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "."
}

func Load(dir string) AppConfig {
	cfg := Default()
	path := filepath.Join(dir, "mcpsense.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	_ = toml.Unmarshal(raw, &cfg)
	if cfg.WindowWidth < 460 {
		cfg.WindowWidth = 560
	}
	if cfg.WindowHeight < 560 {
		cfg.WindowHeight = 810
	}
	if cfg.LogBufferSize < 50 {
		cfg.LogBufferSize = 500
	}
	if cfg.Port == 0 {
		cfg.Port = 7780
	}
	if cfg.Figcraft.AdminURL == "" {
		cfg.Figcraft.AdminURL = "http://127.0.0.1:7790"
	}
	return cfg
}

func Save(dir string, cfg AppConfig) error {
	raw, err := toml.Marshal(cfg)
	if err != nil {
		return err
	}
	return AtomicWriteWithBackup(filepath.Join(dir, "mcpsense.toml"), raw)
}

func AtomicWriteWithBackup(path string, contents []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		if old, err := os.ReadFile(path); err == nil {
			_ = os.WriteFile(path+".bak", old, 0o600)
		}
	}
	tmp := path + ".mcpsense.tmp"
	if err := os.WriteFile(tmp, contents, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

var (
	reJSONSecret   = regexp.MustCompile(`(?i)("(?:token|secret|password|api_key|apikey|authorization|cookie)"\s*:\s*")([^"]+)(")`)
	reTokenPrefix  = regexp.MustCompile(`\b(?:sk-|ghp_|gho_|github_pat_|xoxb-|AIza)[A-Za-z0-9_-]{4,}`)
	reBearerSecret = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._-]+`)
)

func RedactSecrets(s string) string {
	s = reJSONSecret.ReplaceAllString(s, `${1}••••••${3}`)
	s = reBearerSecret.ReplaceAllString(s, `${1}••••••`)
	s = reTokenPrefix.ReplaceAllString(s, `••••••`)
	return s
}

func FormatFileSize(path string) string {
	if path == "" {
		return "(not configured)"
	}
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Sprintf("%s (not found)", path)
	}
	mb := float64(st.Size()) / (1024.0 * 1024.0)
	return fmt.Sprintf("%s (%.1f MB)", path, mb)
}

func FormatDuration(secs int64) string {
	if secs < 0 {
		secs = 0
	}
	d := secs / 86400
	h := (secs % 86400) / 3600
	m := (secs % 3600) / 60
	s := secs % 60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm", m)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func CheckAutostartEnabled() bool {
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE); err == nil {
		_, _, err2 := k.GetStringValue("MCPSense")
		_ = k.Close()
		if err2 == nil {
			return true
		}
	}
	for _, name := range []string{"MCPSense", "FigCraftMCPGatekeeper"} {
		cmd := exec.Command("schtasks", "/Query", "/TN", name)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		if err := cmd.Run(); err == nil {
			return true
		}
	}
	return false
}

const (
	autostartRunKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	autostartRunValue = "MCPSense"
)

func SetAutostartEnabled(enable bool, exePath string) error {
	if !enable {
		k, err := registry.OpenKey(registry.CURRENT_USER, autostartRunKey, registry.SET_VALUE)
		if err != nil {
			if err == registry.ErrNotExist {
				return nil
			}
			return err
		}
		defer k.Close()
		if err := k.DeleteValue(autostartRunValue); err != nil && err != registry.ErrNotExist {
			return err
		}
		return nil
	}

	cleaned := strings.TrimSpace(exePath)
	cleaned = strings.Trim(cleaned, `"`)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return fmt.Errorf("exePath is required to enable autostart")
	}
	if strings.ContainsAny(cleaned, "\r\n\x00\"") {
		return fmt.Errorf("exePath contains invalid characters")
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, autostartRunKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(autostartRunValue, `"`+cleaned+`"`)
}

func IsDriveRoot(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	if trimmed == `\` || trimmed == `/` {
		return true
	}
	noTrail := strings.TrimRight(trimmed, `\/`)
	if len(noTrail) == 2 && noTrail[1] == ':' && isASCIIAlpha(noTrail[0]) {
		return true
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == `\` || cleaned == `/` {
		return true
	}
	if vol := filepath.VolumeName(cleaned); vol != "" {
		rest := strings.TrimPrefix(cleaned, vol)
		if rest == "" || rest == `\` || rest == `/` || rest == "." {
			return true
		}
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		if vol := filepath.VolumeName(abs); vol != "" {
			rest := strings.TrimPrefix(abs, vol)
			if rest == "" || rest == `\` || rest == `/` {
				return true
			}
		}
		if filepath.Dir(abs) == abs {
			return true
		}
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func NowSecs() int64 {
	return time.Now().Unix()
}
