package config

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/pelletier/go-toml/v2"
)

const Version = "1.2.2"

type Config struct {
	DataDir    string           `toml:"data_dir"`
	Lifecycle  LifecycleConfig  `toml:"lifecycle"`
	Retention  RetentionConfig  `toml:"retention"`
	Embeddings EmbeddingsConfig `toml:"embeddings"`
	Distiller  DistillerConfig  `toml:"distiller"`
	Harnesses  HarnessesConfig  `toml:"harnesses"`
}

type LifecycleConfig struct {
	CooldownHours       uint64 `toml:"cooldown_hours"`
	QuarantineDays      uint64 `toml:"quarantine_days"`
	SweepIntervalMin    uint64 `toml:"sweep_interval_minutes"`
	AutoDrainEnabled    bool   `toml:"auto_drain_enabled"`
}

type RetentionConfig struct {
	MaxUserAssistantChars int `toml:"max_user_assistant_chars"`
	MaxToolOutputChars    int `toml:"max_tool_output_chars"`
	ToolHeadTailChars     int `toml:"tool_head_tail_chars"`
	MaxRawBlobBytes       int `toml:"max_raw_blob_bytes"`
}

type EmbeddingsConfig struct {
	Mode    string `toml:"mode"` // "offline_hash" | "openai_compatible"
	BaseURL string `toml:"base_url,omitempty"`
	Model   string `toml:"model,omitempty"`
	APIKey  string `toml:"api_key,omitempty"`
}

type DistillerConfig struct {
	Mode    string `toml:"mode"` // "rule_based" | "openai_compatible"
	BaseURL string `toml:"base_url,omitempty"`
	Model   string `toml:"model,omitempty"`
	APIKey  string `toml:"api_key,omitempty"`
}

type HarnessesConfig struct {
	ClaudeCodeRoot  string `toml:"claude_code_root,omitempty"`
	AntigravityRoot string `toml:"antigravity_root,omitempty"`
	OmpRoot         string `toml:"omp_root,omitempty"`
}

func DefaultDataDir() string {
	if env := os.Getenv("HARNSENSE_DATA_DIR"); env != "" {
		return env
	}
	if env := os.Getenv("HARN_DATA_DIR"); env != "" {
		return env
	}
	if runtime.GOOS == "windows" {
		if st, err := os.Stat(`D:\`); err == nil && st.IsDir() {
			return `D:\AI-Data`
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "HarnSense", "data")
		}
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".harnsense")
	}
	home, _ := os.UserHomeDir()
	// Backward compatibility: adopt ~/.harn if it already exists
	legacy := filepath.Join(home, ".harn")
	if st, err := os.Stat(filepath.Join(legacy, "hub.db")); err == nil && !st.IsDir() {
		return legacy
	}
	return filepath.Join(home, ".harnsense")
}

func Default() *Config {
	return &Config{
		DataDir: DefaultDataDir(),
		Lifecycle: LifecycleConfig{
			CooldownHours:    48,
			QuarantineDays:   7,
			SweepIntervalMin: 30,
			AutoDrainEnabled: true,
		},
		Retention: RetentionConfig{
			MaxUserAssistantChars: 65536,
			MaxToolOutputChars:    4096,
			ToolHeadTailChars:     1536,
			MaxRawBlobBytes:       262144,
		},
		Embeddings: EmbeddingsConfig{
			Mode: "offline_hash",
		},
		Distiller: DistillerConfig{
			Mode: "rule_based",
		},
	}
}

func Load(overrideDataDir string) (*Config, error) {
	cfg := Default()
	if overrideDataDir != "" {
		cfg.DataDir = overrideDataDir
	}
	cfgPath := filepath.Join(cfg.DataDir, "config.toml")
	raw, err := os.ReadFile(cfgPath)
	if err == nil {
		var loaded Config
		if err := toml.Unmarshal(raw, &loaded); err == nil {
			// Merge with defaults for zero fields
			if loaded.DataDir != "" && overrideDataDir == "" {
				cfg.DataDir = loaded.DataDir
			}
			if loaded.Lifecycle.CooldownHours > 0 {
				cfg.Lifecycle.CooldownHours = loaded.Lifecycle.CooldownHours
			}
			if loaded.Lifecycle.QuarantineDays > 0 {
				cfg.Lifecycle.QuarantineDays = loaded.Lifecycle.QuarantineDays
			}
			if loaded.Lifecycle.SweepIntervalMin > 0 {
				cfg.Lifecycle.SweepIntervalMin = loaded.Lifecycle.SweepIntervalMin
			}
			cfg.Lifecycle.AutoDrainEnabled = loaded.Lifecycle.AutoDrainEnabled
			if loaded.Retention.MaxUserAssistantChars > 0 {
				cfg.Retention.MaxUserAssistantChars = loaded.Retention.MaxUserAssistantChars
			}
			if loaded.Retention.MaxToolOutputChars > 0 {
				cfg.Retention.MaxToolOutputChars = loaded.Retention.MaxToolOutputChars
			}
			if loaded.Retention.ToolHeadTailChars > 0 {
				cfg.Retention.ToolHeadTailChars = loaded.Retention.ToolHeadTailChars
			}
			if loaded.Retention.MaxRawBlobBytes > 0 {
				cfg.Retention.MaxRawBlobBytes = loaded.Retention.MaxRawBlobBytes
			}
			if loaded.Embeddings.Mode != "" {
				cfg.Embeddings = loaded.Embeddings
			}
			if loaded.Distiller.Mode != "" {
				cfg.Distiller = loaded.Distiller
			}
			cfg.Harnesses = loaded.Harnesses
		}
	}
	return cfg, nil
}

func (c *Config) Save() error {
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		return err
	}
	data, err := toml.Marshal(c)
	if err != nil {
		return err
	}
	target := filepath.Join(c.DataDir, "config.toml")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func (c *Config) DBPath() string         { return filepath.Join(c.DataDir, "hub.db") }
func (c *Config) BrainDir() string       { return filepath.Join(c.DataDir, "brain") }
func (c *Config) QueueDir() string       { return filepath.Join(c.DataDir, "queue") }
func (c *Config) QuarantineDir() string  { return filepath.Join(c.DataDir, "_quarantine") }
func (c *Config) StagingDir() string     { return filepath.Join(c.DataDir, "staging") }
func (c *Config) TopicsPath() string     { return filepath.Join(c.DataDir, "topics.toml") }
func (c *Config) LockPath() string       { return filepath.Join(c.DataDir, "harn-writer.lock") }
func (c *Config) ConfigPath() string     { return filepath.Join(c.DataDir, "config.toml") }

func (c *Config) EnsureDirs() error {
	dirs := []string{
		c.DataDir,
		c.BrainDir(),
		c.QueueDir(),
		c.QuarantineDir(),
		c.StagingDir(),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}
