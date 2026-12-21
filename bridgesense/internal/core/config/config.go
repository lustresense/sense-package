package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	DefaultListenMCP = "127.0.0.1:44570"
	DefaultAdminAddr = "127.0.0.1:44571"
)

type Mode string

const (
	ModeSafe Mode = "safe"
	ModeYolo Mode = "yolo"
	ModeAuto Mode = "auto"
)

type TunnelMode string

const (
	TunnelOff    TunnelMode = "off"
	TunnelTrial  TunnelMode = "trial"
	TunnelFixed  TunnelMode = "fixed"
	TunnelShared TunnelMode = "shared"
)

type TunnelConfig struct {
	Mode             TunnelMode `json:"mode"`
	FixedHostname    string     `json:"fixed_hostname,omitempty"`
	BasePath         string     `json:"base_path,omitempty"`
	SharedConfigFile string     `json:"shared_config_file,omitempty"`
	ConfigFile       string     `json:"config_file,omitempty"`
	TunnelID         string     `json:"tunnel_id,omitempty"`
	TunnelName       string     `json:"tunnel_name,omitempty"`
	TokenFile        string     `json:"token_file,omitempty"`
	CloudflaredPath  string     `json:"cloudflared_path,omitempty"`
}

type Config struct {
	DeviceName          string       `json:"device_name"`
	DeviceID            string       `json:"device_id,omitempty"`
	ListenMCP           string       `json:"listen_mcp"`
	AdminAddr           string       `json:"admin_addr,omitempty"`
	AdminSocket         string       `json:"admin_socket,omitempty"`
	DefaultMode         Mode         `json:"default_mode"`
	YoloIdleLockMinutes int          `json:"yolo_idle_lock_minutes"`
	AutoAccept          bool         `json:"auto_accept"`
	TrustedClients      []string     `json:"trusted_clients,omitempty"`
	DefaultProject      string       `json:"default_project,omitempty"`
	AllowedRoots        []string     `json:"allowed_roots"`
	FavoriteFolders []string     `json:"favorite_folders,omitempty"`
	RecentFolders   []string     `json:"recent_folders,omitempty"`
	Doors           []DoorConfig `json:"doors,omitempty"`
	Tunnel              TunnelConfig `json:"tunnel"`
}

type DoorConfig struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Open bool   `json:"open"`
}

func NormalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	return p
}

func DefaultDataDir() string {
	if runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			return filepath.Join(base, "BridgeSense")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "AppData", "Local", "BridgeSense")
		}
		return "."
	}
	if os.Geteuid() == 0 {
		return "/etc/bridgesense"
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "bridgesense")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "bridgesense")
	}
	return "/tmp/bridgesense"
}

func DefaultConfigPath() string {
	return filepath.Join(DefaultDataDir(), "config.json")
}

func DefaultTunnelsDir() string {
	return filepath.Join(DefaultDataDir(), "tunnels")
}

func DefaultOriginCertPath() string {
	return filepath.Join(DefaultTunnelsDir(), "cert.pem")
}

func DefaultTunnelConfigPath() string {
	return filepath.Join(DefaultTunnelsDir(), "bridgesense-tunnel.yml")
}

func DefaultSocketPath() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	if os.Geteuid() == 0 {
		return "/run/bridgesense/admin.sock"
	}
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		return filepath.Join(xdg, "bridgesense.sock")
	}
	return "/tmp/bridgesense-admin.sock"
}

func DefaultIPCTokenPath() string {
	return filepath.Join(DefaultDataDir(), ".ipc_token")
}

func DefaultTokenFilePath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(DefaultDataDir(), "tunnel.dpapi")
	}
	return filepath.Join(DefaultDataDir(), "tunnel.token")
}

func newShortID() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func Default() *Config {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		proj := filepath.Join(home, "Projects")
		return &Config{
			DeviceName:          "laptop-windows",
			DeviceID:            newShortID(),
			ListenMCP:           DefaultListenMCP,
			AdminAddr:           DefaultAdminAddr,
			DefaultMode:         ModeSafe,
			YoloIdleLockMinutes: 30,
			AutoAccept:          false,
			AllowedRoots:        []string{proj},
			Tunnel: TunnelConfig{
				Mode:          TunnelTrial,
				FixedHostname: "",
				TokenFile:     DefaultTokenFilePath(),
			},
		}
	}
	return &Config{
		DeviceName:          "server-linux",
		DeviceID:            newShortID(),
		ListenMCP:           DefaultListenMCP,
		AdminSocket:         DefaultSocketPath(),
		DefaultMode:         ModeAuto,
		YoloIdleLockMinutes: 0,
		AutoAccept:          true,
		DefaultProject:      "/srv/projects",
		AllowedRoots:        []string{"/srv/projects", home},
		Tunnel: TunnelConfig{
			Mode:          TunnelTrial,
			FixedHostname: "",
			TokenFile:     DefaultTokenFilePath(),
		},
	}
}


func legacyDataDir() string {
	if runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			return filepath.Join(base, "DevBridge")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, "AppData", "Local", "DevBridge")
		}
		return ""
	}
	if os.Geteuid() == 0 {
		return "/etc/devbridge"
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "devbridge")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "devbridge")
	}
	return ""
}

func migrateLegacyDevBridge(destCfgPath string) {
	if _, err := os.Stat(destCfgPath); err == nil {
		return
	}
	oldDir := legacyDataDir()
	if oldDir == "" {
		return
	}
	oldCfg := filepath.Join(oldDir, "config.json")
	raw, err := os.ReadFile(oldCfg)
	if err != nil || len(raw) == 0 {
		return
	}
	_ = os.MkdirAll(filepath.Dir(destCfgPath), 0700)
	_ = os.WriteFile(destCfgPath, raw, 0600)
	// Copy tunnels directory if present
	oldTunnels := filepath.Join(oldDir, "tunnels")
	if entries, rerr := os.ReadDir(oldTunnels); rerr == nil {
		newTunnels := filepath.Join(filepath.Dir(destCfgPath), "tunnels")
		_ = os.MkdirAll(newTunnels, 0700)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if b, berr := os.ReadFile(filepath.Join(oldTunnels, e.Name())); berr == nil {
				_ = os.WriteFile(filepath.Join(newTunnels, e.Name()), b, 0600)
			}
		}
	}
}

func Load(path string) (*Config, error) {
	cfg := Default()
	if path == "" {
		path = DefaultConfigPath()
	}
	migrateLegacyDevBridge(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, err
	}
	cfg.Normalize()
	return cfg, nil
}

func (c *Config) Normalize() {
	if strings.TrimSpace(c.DeviceName) == "" {
		if runtime.GOOS == "windows" {
			c.DeviceName = "laptop-windows"
		} else {
			c.DeviceName = "server-linux"
		}
	}
	if strings.TrimSpace(c.DeviceID) == "" {
		c.DeviceID = newShortID()
	}
	if strings.TrimSpace(c.ListenMCP) == "" {
		c.ListenMCP = DefaultListenMCP
	}
	if runtime.GOOS == "windows" && strings.TrimSpace(c.AdminAddr) == "" {
		c.AdminAddr = DefaultAdminAddr
	}
	if runtime.GOOS != "windows" && strings.TrimSpace(c.AdminSocket) == "" && strings.TrimSpace(c.AdminAddr) == "" {
		c.AdminSocket = DefaultSocketPath()
	}
	switch c.DefaultMode {
	case ModeSafe, ModeYolo, ModeAuto:
	default:
		if runtime.GOOS == "windows" {
			c.DefaultMode = ModeSafe
		} else {
			c.DefaultMode = ModeAuto
		}
	}
	switch c.Tunnel.Mode {
	case TunnelOff, TunnelTrial, TunnelFixed, TunnelShared:
	default:
		c.Tunnel.Mode = TunnelTrial
	}
	c.Tunnel.BasePath = NormalizeBasePath(c.Tunnel.BasePath)
	if strings.TrimSpace(c.Tunnel.TokenFile) == "" {
		c.Tunnel.TokenFile = DefaultTokenFilePath()
	}
	cleaned := make([]string, 0, len(c.AllowedRoots))
	for _, r := range c.AllowedRoots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if abs, err := filepath.Abs(r); err == nil {
			cleaned = append(cleaned, filepath.Clean(abs))
		}
	}
	c.AllowedRoots = cleaned
}

func (c *Config) IsTrustedClient(clientID string) bool {
	for _, id := range c.TrustedClients {
		if id == clientID && clientID != "" {
			return true
		}
	}
	return false
}

func (c *Config) AddTrustedClient(clientID string) bool {
	if clientID == "" || c.IsTrustedClient(clientID) {
		return false
	}
	c.TrustedClients = append(c.TrustedClients, clientID)
	return true
}

func Save(path string, cfg *Config) error {
	if path == "" {
		path = DefaultConfigPath()
	}
	cfg.Normalize()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) IsWithinAllowedRoots(target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("project path is empty")
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	canonTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(canonTarget)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("project path is not a directory")
	}
	if len(c.AllowedRoots) == 0 {
		return canonTarget, nil
	}
	for _, root := range c.AllowedRoots {
		canonRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			canonRoot = filepath.Clean(root)
		}
		rel, err := filepath.Rel(canonRoot, canonTarget)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..") {
			return canonTarget, nil
		}
	}
	return "", errors.New("project path is outside allowed_roots")
}

func sameFolderPath(a, b string) bool {
	a = filepath.Clean(strings.TrimSpace(a))
	b = filepath.Clean(strings.TrimSpace(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// EnsureAllowedRoot validates that target is an existing directory, canonicalizes it,
// adds it to AllowedRoots and RecentFolders (deduplicated), and returns the clean path.
func (c *Config) EnsureAllowedRoot(target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("folder project belum dipilih")
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("folder tidak ditemukan: %s", abs)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("path bukan folder: %s", abs)
	}
	canon, err := filepath.EvalSymlinks(abs)
	if err != nil {
		canon = filepath.Clean(abs)
	}
	found := false
	for _, r := range c.AllowedRoots {
		if sameFolderPath(r, canon) {
			found = true
			break
		}
	}
	if !found {
		c.AllowedRoots = append([]string{canon}, c.AllowedRoots...)
	}
	// Prepend to RecentFolders (dedup, cap 12)
	nextRecent := []string{canon}
	for _, r := range c.RecentFolders {
		if !sameFolderPath(r, canon) {
			nextRecent = append(nextRecent, r)
		}
		if len(nextRecent) >= 12 {
			break
		}
	}
	c.RecentFolders = nextRecent
	return canon, nil
}

func (c *Config) ToggleFavoriteFolder(target string) (bool, error) {
	canon, err := c.EnsureAllowedRoot(target)
	if err != nil {
		return false, err
	}
	var kept []string
	removed := false
	for _, f := range c.FavoriteFolders {
		if sameFolderPath(f, canon) {
			removed = true
			continue
		}
		kept = append(kept, f)
	}
	if removed {
		c.FavoriteFolders = kept
		return false, nil
	}
	c.FavoriteFolders = append([]string{canon}, kept...)
	return true, nil
}

func (c *Config) RemoveWorkspaceFolder(target string) {
	var nextFav []string
	for _, f := range c.FavoriteFolders {
		if !sameFolderPath(f, target) {
			nextFav = append(nextFav, f)
		}
	}
	c.FavoriteFolders = nextFav
	var nextRec []string
	for _, r := range c.RecentFolders {
		if !sameFolderPath(r, target) {
			nextRec = append(nextRec, r)
		}
	}
	c.RecentFolders = nextRec
}

// DoorSlug generates a safe lowercase slug from a folder name.
func DoorSlug(p string) string {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(filepath.Clean(p))))
	var b strings.Builder
	lastDash := false
	for _, r := range base {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if r == '-' || r == '_' || r == ' ' || r == '.' {
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	res := strings.Trim(b.String(), "-_")
	if res == "" {
		return "door"
	}
	return res
}

// SyncDoorsFromWorkspace seeds DefaultProject into Doors on upgrade if Doors is empty.
func (c *Config) SyncDoorsFromWorkspace() {
	if len(c.Doors) > 0 {
		return
	}
	if strings.TrimSpace(c.DefaultProject) != "" {
		if canon, err := c.EnsureAllowedRoot(c.DefaultProject); err == nil {
			c.Doors = append(c.Doors, DoorConfig{
				Name: DoorSlug(canon),
				Path: canon,
				Open: true,
			})
		}
	}
}

// EnsureDoor registers or updates a folder as a Door (default open=true) with a unique slug.
func (c *Config) EnsureDoor(target string, open bool) (DoorConfig, error) {
	canon, err := c.EnsureAllowedRoot(target)
	if err != nil {
		return DoorConfig{}, err
	}
	for i := range c.Doors {
		if sameFolderPath(c.Doors[i].Path, canon) {
			if open {
				c.Doors[i].Open = true
			}
			return c.Doors[i], nil
		}
	}
	base := DoorSlug(canon)
	slug := base
	used := map[string]bool{}
	for _, d := range c.Doors {
		used[strings.ToLower(d.Name)] = true
	}
	for idx := 2; used[strings.ToLower(slug)]; idx++ {
		slug = fmt.Sprintf("%s-%d", base, idx)
	}
	dc := DoorConfig{Name: slug, Path: canon, Open: open}
	c.Doors = append(c.Doors, dc)
	return dc, nil
}

// ToggleDoor flips the Open state of a door matched by path or slug name.
func (c *Config) ToggleDoor(pathOrName string) (DoorConfig, error) {
	key := strings.TrimSpace(pathOrName)
	for i := range c.Doors {
		if sameFolderPath(c.Doors[i].Path, key) || strings.EqualFold(c.Doors[i].Name, key) {
			c.Doors[i].Open = !c.Doors[i].Open
			return c.Doors[i], nil
		}
	}
	// If it's a workspace folder not yet registered as a Door, open it now.
	return c.EnsureDoor(key, true)
}

// RemoveDoor deletes a door matched by path or slug name.
func (c *Config) RemoveDoor(pathOrName string) {
	key := strings.TrimSpace(pathOrName)
	var kept []DoorConfig
	for _, d := range c.Doors {
		if sameFolderPath(d.Path, key) || strings.EqualFold(d.Name, key) {
			continue
		}
		kept = append(kept, d)
	}
	c.Doors = kept
}
