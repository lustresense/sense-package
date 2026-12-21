package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/discovery"
	"github.com/lustresense/mcpsense/internal/gatekeeper"
	"github.com/lustresense/mcpsense/internal/logs"
	"github.com/lustresense/mcpsense/internal/processes"
	"github.com/lustresense/mcpsense/internal/proxy"
)

type PendingOAuth struct {
	ID            string
	Pin           string
	ClientID      string
	RedirectURI   string
	ExpiresInSecs int64
	MaxSecs       int64
}

type PendingCall struct {
	ID            string
	SourceMCP     string
	Kind          string
	Pin           string
	SessionID     string
	ToolName      string
	ArgsPreview   string
	ExpiresInSecs int64
	MaxSecs       int64
}

type SessionItem struct {
	SessionID        string
	Label            string
	Unlocked         bool
	ToolCalls        int
	TTLRemainingSecs int64
}

type OwnedMCP struct {
	ID               string
	Name             string
	Status           string
	PID              uint32
	RAMMB            float64
	UptimeSecs       int64
	Endpoint         string
	ApprovalMode     string
	HasCompanion     bool
	CompanionRunning bool
	Locked           bool
	AutoRestart      bool
	IsCustom         bool
	Command          string
	Args             []string
	Cwd              string
	HealthURL        string
	AutoStart        bool
	Sessions         []SessionItem
	Env              map[string]string
	DataDir          string
	DBPath           string
	EagerMode        bool
	Harnesses        map[string]*bool
}

type TunnelState struct {
	Running    bool
	PID        uint32
	UptimeSecs int64
	TunnelID   string
	ConfigPath string
	Rules      []gatekeeper.TunnelRule
}

type CalibrationState struct {
	LastRunSecs         int64
	LastAdded           []string
	LastRemoved         []string
	BrokenCount         int
	UnregisteredFolders []discovery.WatchCandidate
}

type LiveSnapshot struct {
	Locked          bool
	Autostart       bool
	SoundMuted      bool
	AutoFocusPin    bool
	BackupCount     int
	HiddenCount     int
	PendingOAuth    []PendingOAuth
	PendingCalls    []PendingCall
	Owned           []OwnedMCP
	External        []discovery.ExternalMcp
	WrapRules       []config.WrapRule
	ActiveWrapPorts map[string]uint16
	Tunnel          TunnelState
	Calibration     CalibrationState
	FigcraftLogs    []logs.LogEntry
	HarnLogs        []logs.LogEntry
	CustomLogs      map[string][]logs.LogEntry
	Audit           []logs.AuditEntry
}

func (s LiveSnapshot) PendingTotal() int {
	return len(s.PendingOAuth) + len(s.PendingCalls)
}

func (s LiveSnapshot) DriftCount() int {
	n := 0
	for _, m := range s.External {
		if !m.Hidden && m.Drift {
			n++
		}
	}
	return n
}

type restartBudget struct {
	times []time.Time
}

type proxyDecisionFile struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
}

type Backend struct {
	BaseDir string
	mu      sync.Mutex
	cfg     config.AppConfig
	logs    *logs.Store
	backups []discovery.BackupEntry

	calInit       bool
	calLastRun    int64
	knownIDs      map[string]bool
	lastAdded     []string
	lastRem       []string
	discCache     *discovery.ScanResult
	discCachedAt  time.Time
	autoCache     bool
	autoCachedAt  time.Time
	manualStopped map[string]bool
	restarts      map[string]*restartBudget

	proxyMgr *proxy.Manager
}

func New(baseDir string) *Backend {
	cfg := config.Load(baseDir)
	store := logs.NewStore(cfg.LogBufferSize)
	store.PushLog("figcraft-gatekeeper", "INFO", "MCPSense (Win32 + GDI+) attached to Gatekeeper")
	store.PushAudit("hub", "START", "mcpsense-gdi", "Pure Go + Win32/GDI+ console started (zero WebView2, zero GPU driver DLLs, zero CGO)")
	return &Backend{
		BaseDir:       baseDir,
		cfg:           cfg,
		logs:          store,
		knownIDs:      map[string]bool{},
		manualStopped: map[string]bool{},
		restarts:      map[string]*restartBudget{},
	}
}

func (b *Backend) Config() config.AppConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

func (b *Backend) ReloadConfig() config.AppConfig {
	cfg := config.Load(b.BaseDir)
	b.mu.Lock()
	b.cfg = cfg
	b.discCache = nil
	b.mu.Unlock()
	if b.proxyMgr != nil {
		_ = b.SyncWrapProxies()
	}
	return cfg
}

// EnableProxyManager activates the daemon-side loopback reverse-proxy manager.
// No HTTP listeners are opened unless a wrap rule is explicitly enabled.
func (b *Backend) EnableProxyManager(onPending func(count int)) {
	pm := proxy.New()
	pm.OnPending = func(count int) {
		b.writeProxyPendingFile()
		if onPending != nil {
			onPending(count)
		}
	}
	b.mu.Lock()
	b.proxyMgr = pm
	b.mu.Unlock()
	_ = b.SyncWrapProxies()
}

func (b *Backend) CloseProxyManager() {
	b.mu.Lock()
	pm := b.proxyMgr
	b.proxyMgr = nil
	b.mu.Unlock()
	if pm != nil {
		pm.Close()
		_ = os.Remove(b.proxyPendingPath())
	}
}

func (b *Backend) SyncWrapProxies() error {
	b.mu.Lock()
	pm := b.proxyMgr
	cfg := b.cfg
	b.mu.Unlock()
	if pm == nil {
		return nil
	}
	rules := make([]proxy.Rule, 0, len(cfg.WrapRules))
	for _, r := range cfg.WrapRules {
		rules = append(rules, proxy.Rule{
			ID:          r.ID,
			UpstreamURL: r.UpstreamURL,
			ListenPort:  r.ListenPort,
			Enabled:     r.Enabled,
		})
	}
	return pm.Sync(rules)
}

func (b *Backend) proxyPendingPath() string {
	return filepath.Join(b.BaseDir, "proxy-pending.json")
}

func (b *Backend) proxyDecisionsDir() string {
	return filepath.Join(b.BaseDir, "proxy-decisions")
}

func (b *Backend) writeProxyPendingFile() {
	b.mu.Lock()
	pm := b.proxyMgr
	b.mu.Unlock()
	if pm == nil {
		return
	}
	list := pm.Pending()
	if len(list) == 0 {
		_ = os.Remove(b.proxyPendingPath())
		return
	}
	raw, err := json.Marshal(list)
	if err == nil {
		_ = config.AtomicWriteWithBackup(b.proxyPendingPath(), raw)
	}
}

func (b *Backend) ProcessProxyDecisionFiles() {
	b.mu.Lock()
	pm := b.proxyMgr
	b.mu.Unlock()
	if pm == nil {
		return
	}
	b.writeProxyPendingFile()
	dir := b.proxyDecisionsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".json") {
			continue
		}
		p := filepath.Join(dir, ent.Name())
		raw, err := os.ReadFile(p)
		_ = os.Remove(p)
		if err != nil {
			continue
		}
		var d proxyDecisionFile
		if json.Unmarshal(raw, &d) == nil && d.ID != "" && d.Decision != "" {
			if err := pm.Decide(d.ID, d.Decision); err == nil {
				b.logs.PushAudit("proxy", "CALL_"+strings.ToUpper(d.Decision), d.ID, "Wrapped HTTP proxy request decided")
			}
		}
	}
	b.writeProxyPendingFile()
}

func (b *Backend) readPendingProxyReqs() []proxy.PendingReq {
	b.mu.Lock()
	pm := b.proxyMgr
	b.mu.Unlock()
	if pm != nil {
		return pm.Pending()
	}
	raw, err := os.ReadFile(b.proxyPendingPath())
	if err != nil {
		return nil
	}
	var out []proxy.PendingReq
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func strField(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

func boolField(m map[string]any, k string) bool {
	v, _ := m[k].(bool)
	return v
}

func int64Field(m map[string]any, k string) int64 {
	if f, ok := m[k].(float64); ok {
		return int64(f)
	}
	return 0
}

func (b *Backend) invalidateDiscoveryCache() {
	b.mu.Lock()
	b.discCache = nil
	b.mu.Unlock()
}

// WatchPINs is a lightweight check for the headless background daemon.
// It queries Gatekeeper's loopback /api/state and active wrapped proxy PINs.
func (b *Backend) WatchPINs() (pending int, locked bool, autoFocus bool) {
	cfg := b.Config()
	autoFocus = cfg.AutoFocusPin
	gkState := gatekeeper.FetchState(cfg.Figcraft.AdminURL)
	if gkState != nil {
		locked = boolField(gkState, "locked")
		if arr, ok := gkState["pending_oauth"].([]any); ok {
			pending += len(arr)
		}
		if arr, ok := gkState["pending_calls"].([]any); ok {
			pending += len(arr)
		}
	}
	pending += len(b.readPendingProxyReqs())
	return pending, locked, autoFocus
}

func (b *Backend) cachedAutostart() bool {
	b.mu.Lock()
	if !b.autoCachedAt.IsZero() && time.Since(b.autoCachedAt) < 60*time.Second {
		v := b.autoCache
		b.mu.Unlock()
		return v
	}
	b.mu.Unlock()

	v := config.CheckAutostartEnabled()
	b.mu.Lock()
	b.autoCache = v
	b.autoCachedAt = time.Now()
	b.mu.Unlock()
	return v
}

func (b *Backend) cachedDiscovery(cfg config.AppConfig, force bool) (discovery.ScanResult, bool) {
	b.mu.Lock()
	if !force && b.discCache != nil && time.Since(b.discCachedAt) < 15*time.Second {
		res := *b.discCache
		b.mu.Unlock()
		return res, false
	}
	b.mu.Unlock()

	extraOwned := map[string]bool{}
	for _, c := range cfg.CustomOwned {
		extraOwned[c.ID] = true
	}
	hidden := map[string]bool{}
	for _, id := range cfg.HiddenExternal {
		hidden[id] = true
	}
	res := discovery.ScanHarnessesWithMeta(cfg.WatchFolders, extraOwned, hidden, cfg.ExternalMeta)
	b.mu.Lock()
	copyRes := res
	b.discCache = &copyRes
	b.discCachedAt = time.Now()
	b.mu.Unlock()
	return res, true
}

func (b *Backend) Snapshot(manualCal bool) LiveSnapshot {
	cfg := b.Config()
	procs := processes.TakeSnapshot()
	disc, scanned := b.cachedDiscovery(cfg, manualCal)
	gkState := gatekeeper.FetchState(cfg.Figcraft.AdminURL)
	gkAlive := gkState != nil || procs.FigCraftGatekeeper != nil

	curIDs := map[string]bool{}
	broken := 0
	hiddenCount := 0
	for _, m := range disc.External {
		curIDs[m.ID] = true
		if m.Hidden {
			hiddenCount++
		} else if m.Health == "unreachable" {
			broken++
		}
	}

	b.mu.Lock()
	var added, removed []string
	if b.calInit {
		for id := range curIDs {
			if !b.knownIDs[id] {
				added = append(added, id)
			}
		}
		for id := range b.knownIDs {
			if !curIDs[id] {
				removed = append(removed, id)
			}
		}
		sort.Strings(added)
		sort.Strings(removed)
	}
	b.calInit = true
	if scanned || manualCal {
		b.calLastRun = config.NowSecs()
	}
	b.knownIDs = curIDs
	if len(added) > 0 || len(removed) > 0 || manualCal {
		b.lastAdded = added
		b.lastRem = removed
	}
	lastAdded := append([]string(nil), b.lastAdded...)
	lastRem := append([]string(nil), b.lastRem...)
	lastRun := b.calLastRun
	bakCount := len(b.backups)
	pm := b.proxyMgr
	b.mu.Unlock()

	if len(added) > 0 {
		b.logs.PushAudit("calibrate", "CALIBRATE_ADDED", "watcher", "Detected new MCP(s): "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		b.logs.PushAudit("calibrate", "CALIBRATE_REMOVED", "watcher", "Removed MCP(s): "+strings.Join(removed, ", "))
	}
	if manualCal {
		b.logs.PushAudit("calibrate", "CALIBRATE_RUN", "manual",
			fmt.Sprintf("+%d -%d · %d down · %d new dir", len(added), len(removed), broken, len(disc.Candidates)))
	}

	fcEnv := gatekeeper.ReadAllowedEnv(cfg.Figcraft.EnvFile)
	defaultTimeout := int64(60)
	if v, err := strconv.ParseInt(fcEnv["APPROVAL_TIMEOUT_SECONDS"], 10, 64); err == nil && v > 0 {
		defaultTimeout = v
	}

	locked := false
	approvalMode := "per_chat"
	publicURL := ""
	var sessions []SessionItem
	var pendingOA []PendingOAuth
	var pendingCalls []PendingCall

	if gkState != nil {
		locked = boolField(gkState, "locked")
		if m := strField(gkState, "approval_mode"); m != "" {
			approvalMode = m
		}
		publicURL = strField(gkState, "public_url")
		if arr, ok := gkState["sessions"].([]any); ok {
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					sessions = append(sessions, SessionItem{
						SessionID:        strField(m, "session_id"),
						Label:            strField(m, "label"),
						Unlocked:         boolField(m, "unlocked"),
						ToolCalls:        int(int64Field(m, "tool_calls")),
						TTLRemainingSecs: int64Field(m, "ttl_remaining_secs"),
					})
				}
			}
		}
		if arr, ok := gkState["pending_oauth"].([]any); ok {
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					maxS := int64Field(m, "max_secs")
					if maxS <= 0 {
						maxS = defaultTimeout
					}
					exp := int64Field(m, "expires_in_secs")
					if exp <= 0 {
						exp = maxS
					}
					pendingOA = append(pendingOA, PendingOAuth{
						ID:            strField(m, "id"),
						Pin:           strField(m, "pin"),
						ClientID:      strField(m, "client_id"),
						RedirectURI:   strField(m, "redirect_uri"),
						ExpiresInSecs: exp,
						MaxSecs:       maxS,
					})
				}
			}
		}
		if arr, ok := gkState["pending_calls"].([]any); ok {
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					maxS := int64Field(m, "max_secs")
					if maxS <= 0 {
						maxS = defaultTimeout
					}
					exp := int64Field(m, "expires_in_secs")
					if exp <= 0 {
						exp = maxS
					}
					pendingCalls = append(pendingCalls, PendingCall{
						ID:            strField(m, "id"),
						SourceMCP:     "figcraft-gatekeeper",
						Kind:          strField(m, "kind"),
						Pin:           strField(m, "pin"),
						SessionID:     strField(m, "session_id"),
						ToolName:      strField(m, "tool_name"),
						ArgsPreview:   strField(m, "args_preview"),
						ExpiresInSecs: exp,
						MaxSecs:       maxS,
					})
				}
			}
		}
	}

	// Merge pending requests from any wrapped loopback HTTP proxies
	for _, pr := range b.readPendingProxyReqs() {
		pendingCalls = append(pendingCalls, PendingCall{
			ID:            pr.ID,
			SourceMCP:     pr.SourceMCP,
			Kind:          "proxy_wrap",
			Pin:           pr.Pin,
			SessionID:     pr.Method + " " + pr.Path,
			ToolName:      "Wrapped HTTP: " + pr.SourceMCP,
			ArgsPreview:   pr.ArgsPreview,
			ExpiresInSecs: pr.ExpiresInSecs,
			MaxSecs:       pr.MaxSecs,
		})
	}

	tunnelID, rules := gatekeeper.ParseTunnelRules(cfg.Figcraft, cfg.Port, gkAlive)

	fcStatus := "running"
	if !gkAlive {
		fcStatus = "stopped"
	} else if locked {
		fcStatus = "locked"
	}
	var fcPID uint32
	var fcRAM float64
	var fcUp int64
	if procs.FigCraftGatekeeper != nil {
		fcPID = procs.FigCraftGatekeeper.PID
		fcRAM = procs.FigCraftGatekeeper.RAMMB
		fcUp = procs.FigCraftGatekeeper.UptimeSecs
	}
	fcEndpoint := fmt.Sprintf("http://127.0.0.1:%d", cfg.Figcraft.LocalPort)
	if publicURL != "" {
		fcEndpoint = strings.TrimRight(publicURL, "/") + "/mcp"
	}

	harnStatus := "stopped"
	var harnPID uint32
	var harnRAM float64
	var harnUp int64
	if procs.HarnMCP != nil {
		harnStatus = "running"
		harnPID = procs.HarnMCP.PID
		harnRAM = procs.HarnMCP.RAMMB
		harnUp = procs.HarnMCP.UptimeSecs
	} else if procs.HarnApp != nil {
		harnStatus = "running"
		harnPID = procs.HarnApp.PID
		harnRAM = procs.HarnApp.RAMMB
	}

	harnPresent := procs.HarnMCP != nil || procs.HarnApp != nil || len(disc.OwnedHarnesses["harn"]) > 0
	if !harnPresent {
		for _, p := range []string{cfg.Harn.ExePath, cfg.Harn.CompanionExe} {
			if strings.TrimSpace(p) == "" {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				harnPresent = true
				break
			}
			if _, err := exec.LookPath(p); err == nil {
				harnPresent = true
				break
			}
		}
	}

	owned := []OwnedMCP{
		{
			ID:           "figcraft-gatekeeper",
			Name:         "FigCraft Gatekeeper",
			Status:       fcStatus,
			PID:          fcPID,
			RAMMB:        fcRAM,
			UptimeSecs:   fcUp,
			Endpoint:     fcEndpoint,
			ApprovalMode: approvalMode,
			Locked:       locked,
			AutoRestart:  cfg.Figcraft.AutoRestart,
			Sessions:     sessions,
			Env:          fcEnv,
		},
	}
	if harnPresent {
		owned = append(owned, OwnedMCP{
			ID:               "harn",
			Name:             "HARN Memory MCP",
			Status:           harnStatus,
			PID:              harnPID,
			RAMMB:            harnRAM,
			UptimeSecs:       harnUp,
			Endpoint:         cfg.Harn.ExePath + " mcp",
			HasCompanion:     true,
			CompanionRunning: procs.HarnApp != nil,
			AutoRestart:      cfg.Harn.AutoRestart,
			DataDir:          cfg.Harn.DataDir,
			DBPath:           config.FormatFileSize(cfg.Harn.DBPath),
			EagerMode:        disc.HarnEager,
			Harnesses:        disc.OwnedHarnesses["harn"],
		})
	}

	customLogs := map[string][]logs.LogEntry{}
	for _, c := range cfg.CustomOwned {
		st := "stopped"
		var pid uint32
		var ram float64
		var up int64
		if info := processes.CustomStats(c.ID); info != nil {
			st = "running"
			pid = info.PID
			ram = info.RAMMB
			up = info.UptimeSecs
		}
		ep := strings.TrimSpace(c.Command + " " + strings.Join(c.Args, " "))
		if c.HealthURL != "" {
			ep = c.HealthURL
		}
		owned = append(owned, OwnedMCP{
			ID:          c.ID,
			Name:        c.Name,
			Status:      st,
			PID:         pid,
			RAMMB:       ram,
			UptimeSecs:  up,
			Endpoint:    ep,
			AutoRestart: c.AutoRestart,
			IsCustom:    true,
			Command:     c.Command,
			Args:        append([]string(nil), c.Args...),
			Cwd:         c.Cwd,
			HealthURL:   c.HealthURL,
			AutoStart:   c.AutoStart,
			Harnesses:   disc.OwnedHarnesses[c.ID],
		})
		customLogs[c.ID] = b.logs.GetLogs(c.ID)
	}

	var cfPID uint32
	var cfUp int64
	if procs.Cloudflared != nil {
		cfPID = procs.Cloudflared.PID
		cfUp = procs.Cloudflared.UptimeSecs
	}

	activePorts := map[string]uint16{}
	if pm != nil {
		activePorts = pm.ActivePorts()
	} else {
		for _, r := range cfg.WrapRules {
			if r.Enabled {
				activePorts[r.ID] = r.ListenPort
			}
		}
	}

	off := b.logs.GetOffsets("figcraft-gatekeeper")
	fcLogs := logs.TailLinesAfter(cfg.Figcraft.LogOut, off.Out, 60, "INFO")
	fcLogs = append(fcLogs, logs.TailLinesAfter(cfg.Figcraft.LogErr, off.Err, 30, "WARN")...)
	fcLogs = append(fcLogs, b.logs.GetLogs("figcraft-gatekeeper")...)

	return LiveSnapshot{
		Locked:          locked,
		Autostart:       b.cachedAutostart(),
		SoundMuted:      cfg.SoundMuted,
		AutoFocusPin:    cfg.AutoFocusPin,
		BackupCount:     bakCount,
		HiddenCount:     hiddenCount,
		PendingOAuth:    pendingOA,
		PendingCalls:    pendingCalls,
		Owned:           owned,
		External:        disc.External,
		WrapRules:       append([]config.WrapRule(nil), cfg.WrapRules...),
		ActiveWrapPorts: activePorts,
		Tunnel: TunnelState{
			Running:    procs.Cloudflared != nil,
			PID:        cfPID,
			UptimeSecs: cfUp,
			TunnelID:   tunnelID,
			ConfigPath: cfg.Figcraft.TunnelConfig,
			Rules:      rules,
		},
		Calibration: CalibrationState{
			LastRunSecs:         lastRun,
			LastAdded:           lastAdded,
			LastRemoved:         lastRem,
			BrokenCount:         broken,
			UnregisteredFolders: disc.Candidates,
		},
		FigcraftLogs: fcLogs,
		HarnLogs:     b.logs.GetLogs("harn"),
		CustomLogs:   customLogs,
		Audit:        b.logs.GetAudit(),
	}
}

func (b *Backend) KillAll(actor string) error {
	err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/kill", map[string]any{})
	b.mu.Lock()
	pm := b.proxyMgr
	b.mu.Unlock()
	if pm != nil {
		pm.LockAll()
		b.writeProxyPendingFile()
	}
	b.logs.PushAudit("hub", "KILL_SWITCH", actor, "Locked Gatekeeper, wrapped proxies & revoked sessions")
	return err
}

func (b *Backend) UnlockAll(actor string) error {
	if err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/unlock", map[string]any{}); err != nil {
		return err
	}
	b.logs.PushAudit("hub", "UNLOCK_ALL", actor, "Unlocked Gatekeeper")
	return nil
}

func (b *Backend) DecideOAuth(id string, allow bool) error {
	if err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/oauth/decide", map[string]any{"id": id, "allow": allow}); err != nil {
		return err
	}
	ev := "OAUTH_DENY"
	if allow {
		ev = "OAUTH_ALLOW"
	}
	b.logs.PushAudit("figcraft-gatekeeper", ev, "local-user", fmt.Sprintf("OAuth %s -> %v", id, allow))
	return nil
}

func (b *Backend) DecideCall(id, decision string) error {
	if strings.HasPrefix(id, "px_") {
		b.mu.Lock()
		pm := b.proxyMgr
		b.mu.Unlock()
		if pm != nil {
			if err := pm.Decide(id, decision); err != nil {
				return err
			}
			b.writeProxyPendingFile()
			return nil
		}
		dir := b.proxyDecisionsDir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		raw, _ := json.Marshal(proxyDecisionFile{ID: id, Decision: decision})
		return config.AtomicWriteWithBackup(filepath.Join(dir, id+".json"), raw)
	}
	if err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/call/decide", map[string]any{"id": id, "decision": decision}); err != nil {
		return err
	}
	ev := "CALL_ALLOW"
	if decision == "deny" {
		ev = "CALL_DENY"
	}
	b.logs.PushAudit("figcraft-gatekeeper", ev, "local-user", fmt.Sprintf("Call %s -> %s", id, decision))
	return nil
}

func (b *Backend) LockSession(sid string) error {
	if err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/session/lock", map[string]any{"session_id": sid}); err != nil {
		return err
	}
	b.logs.PushAudit("figcraft-gatekeeper", "SESSION_LOCK", sid, "Locked session")
	return nil
}

func (b *Backend) RevokeSession(sid string) error {
	if err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/session/revoke", map[string]any{"session_id": sid}); err != nil {
		return err
	}
	b.logs.PushAudit("figcraft-gatekeeper", "SESSION_REVOKE", sid, "Revoked session")
	return nil
}

func (b *Backend) findCustom(id string) (config.CustomOwnedMCP, int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, c := range b.cfg.CustomOwned {
		if c.ID == id {
			return c, i, true
		}
	}
	return config.CustomOwnedMCP{}, -1, false
}

func (b *Backend) MCPAction(id, action string) error {
	cfg := b.Config()
	var err error
	setManual := func(stopped bool) {
		b.mu.Lock()
		b.manualStopped[id] = stopped
		b.mu.Unlock()
	}
	switch id + ":" + action {
	case "figcraft-gatekeeper:start":
		setManual(false)
		err = processes.StartFigCraftGatekeeper(cfg.Figcraft)
	case "figcraft-gatekeeper:stop":
		setManual(true)
		err = processes.StopByName("FigCraftGatekeeper.exe")
	case "figcraft-gatekeeper:restart":
		setManual(false)
		_ = processes.StopByName("FigCraftGatekeeper.exe")
		time.Sleep(350 * time.Millisecond)
		err = processes.StartFigCraftGatekeeper(cfg.Figcraft)
	case "figcraft-gatekeeper:lock":
		return b.KillAll("local-user")
	case "figcraft-gatekeeper:unlock":
		return b.UnlockAll("local-user")
	case "harn:start":
		setManual(false)
		err = processes.StartHarnCompanion(cfg.Harn)
	case "harn:stop":
		setManual(true)
		err = processes.StopByName("harn-app.exe")
	case "harn:restart":
		setManual(false)
		_ = processes.StopByName("harn-app.exe")
		time.Sleep(350 * time.Millisecond)
		err = processes.StartHarnCompanion(cfg.Harn)
	default:
		custom, _, ok := b.findCustom(id)
		if !ok {
			return fmt.Errorf("unsupported action: %s/%s", id, action)
		}
		switch action {
		case "start":
			setManual(false)
			_, err = processes.StartCustom(custom.ID, custom.Command, custom.Args, custom.Cwd)
		case "stop":
			setManual(true)
			err = processes.StopCustom(custom.ID)
		case "restart":
			setManual(false)
			_ = processes.StopCustom(custom.ID)
			time.Sleep(250 * time.Millisecond)
			_, err = processes.StartCustom(custom.ID, custom.Command, custom.Args, custom.Cwd)
		default:
			return fmt.Errorf("unsupported custom action: %s/%s", id, action)
		}
	}
	if err != nil {
		return err
	}
	b.logs.PushAudit(id, strings.ToUpper(action), "local-user", "Executed lifecycle action")
	b.logs.PushLog(id, "INFO", fmt.Sprintf("Action '%s' executed", action))
	return nil
}

// CheckAutoRestart runs inside the daemon ticker with backoff (max 3 restarts per 5m).
func (b *Backend) CheckAutoRestart() {
	cfg := b.Config()
	procs := processes.TakeSnapshot()

	canRestart := func(id string) bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.manualStopped[id] {
			return false
		}
		rb := b.restarts[id]
		if rb == nil {
			rb = &restartBudget{}
			b.restarts[id] = rb
		}
		cutoff := time.Now().Add(-5 * time.Minute)
		kept := rb.times[:0]
		for _, t := range rb.times {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		rb.times = kept
		if len(rb.times) >= 3 {
			return false
		}
		rb.times = append(rb.times, time.Now())
		return true
	}

	if cfg.Figcraft.AutoRestart && procs.FigCraftGatekeeper == nil && canRestart("figcraft-gatekeeper") {
		if err := processes.StartFigCraftGatekeeper(cfg.Figcraft); err == nil {
			b.logs.PushAudit("figcraft-gatekeeper", "AUTO_RESTART", "watchdog", "Restarted crashed FigCraftGatekeeper")
		}
	}
	if cfg.Harn.AutoRestart && procs.HarnApp == nil && cfg.Harn.CompanionExe != "" && canRestart("harn") {
		if err := processes.StartHarnCompanion(cfg.Harn); err == nil {
			b.logs.PushAudit("harn", "AUTO_RESTART", "watchdog", "Restarted crashed harn-app")
		}
	}
	for _, c := range cfg.CustomOwned {
		if c.AutoRestart && processes.CustomStats(c.ID) == nil && canRestart(c.ID) {
			if _, err := processes.StartCustom(c.ID, c.Command, c.Args, c.Cwd); err == nil {
				b.logs.PushAudit(c.ID, "AUTO_RESTART", "watchdog", "Restarted crashed custom MCP")
			}
		}
	}
}

func (b *Backend) TunnelAction(action string) error {
	cfg := b.Config()
	pauseFlag := filepath.Join(b.BaseDir, "tunnel.paused")
	var err error
	switch action {
	case "start":
		_ = os.Remove(pauseFlag)
		err = processes.StartCloudflared(cfg.Figcraft)
	case "stop":
		_ = os.WriteFile(pauseFlag, []byte("paused by user\n"), 0o600)
		err = processes.StopByName("cloudflared.exe")
	case "reload":
		_ = os.Remove(pauseFlag)
		_ = processes.StopByName("cloudflared.exe")
		time.Sleep(350 * time.Millisecond)
		err = processes.StartCloudflared(cfg.Figcraft)
	default:
		return fmt.Errorf("unknown tunnel action: %s", action)
	}
	if err != nil {
		return err
	}
	b.logs.PushAudit("tunnel", strings.ToUpper(action), "local-user", "cloudflared action executed")
	return nil
}

func (b *Backend) AppendTunnelRule(host, pathRegex, svcURL string) error {
	cfg := b.Config()
	if err := gatekeeper.AppendTunnelIngressRule(cfg.Figcraft.TunnelConfig, host, pathRegex, svcURL, cfg.Figcraft.AdminPort, cfg.Port); err != nil {
		return err
	}
	b.logs.PushAudit("tunnel", "RULE_ADD", "local-user", fmt.Sprintf("%s %s -> %s", host, pathRegex, svcURL))
	return nil
}

func (b *Backend) ApplyMatrix(changes []discovery.HarnessChange) (int, error) {
	n, bak, err := discovery.ApplyHarnessChanges(changes)
	if err != nil {
		return 0, err
	}
	b.pushBackup(bak)
	b.invalidateDiscoveryCache()
	b.logs.PushAudit("hub", "HARNESS_SYNC", "local-user", fmt.Sprintf("Applied %d change(s) (.bak saved)", n))
	return n, nil
}

func (b *Backend) UndoMatrix() (int, error) {
	b.mu.Lock()
	if len(b.backups) == 0 {
		b.mu.Unlock()
		return 0, fmt.Errorf("no backup available")
	}
	bak := b.backups[0]
	b.backups = b.backups[1:]
	b.mu.Unlock()

	restored, err := discovery.RestoreBackup(bak)
	if err != nil {
		return 0, err
	}
	b.invalidateDiscoveryCache()
	b.logs.PushAudit("hub", "HARNESS_UNDO", "local-user", fmt.Sprintf("Restored %d file(s)", restored))
	return restored, nil
}

func (b *Backend) UninstallMCP(id string, deleteFolder bool) (int, string, error) {
	removed, deletedDir, bak, err := discovery.UninstallExternalMCP(id, deleteFolder, b.Config().WatchFolders)
	if err != nil {
		return 0, "", err
	}
	b.pushBackup(bak)
	b.invalidateDiscoveryCache()
	detail := fmt.Sprintf("Removed from %d client(s) (.bak saved)", removed)
	if deletedDir != "" {
		detail = fmt.Sprintf("Removed from %d client(s) & deleted %s", removed, deletedDir)
	}
	b.logs.PushAudit(id, "MCP_UNINSTALL", "local-user", detail)
	return removed, deletedDir, nil
}

func (b *Backend) SetApprovalMode(mode string) error {
	return b.SaveFigcraftEnv(map[string]string{"APPROVAL_MODE": mode})
}

func (b *Backend) SaveFigcraftEnv(updates map[string]string) error {
	cfg := b.Config()
	if err := gatekeeper.WriteAllowedEnv(cfg.Figcraft.EnvFile, updates, cfg.Port); err != nil {
		return err
	}
	_ = processes.StopByName("FigCraftGatekeeper.exe")
	time.Sleep(350 * time.Millisecond)
	if err := processes.StartFigCraftGatekeeper(cfg.Figcraft); err != nil {
		return err
	}
	keys := make([]string, 0, len(updates))
	for k := range updates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b.logs.PushAudit("figcraft-gatekeeper", "CONFIG_EDIT", "local-user", "Updated "+strings.Join(keys, ",")+" & restarted")
	return nil
}

func (b *Backend) SaveHarnConfig(dataDir string, eager, autoRestart bool) error {
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir != "" && config.IsDriveRoot(cleanDir) {
		return fmt.Errorf("data_dir cannot be a drive root (%s)", cleanDir)
	}
	if err := discovery.SetHarnEager(eager); err != nil {
		return err
	}
	b.mu.Lock()
	b.cfg.Harn.DataDir = cleanDir
	b.cfg.Harn.AutoRestart = autoRestart
	err := config.Save(b.BaseDir, b.cfg)
	b.discCache = nil
	b.mu.Unlock()
	if err != nil {
		return err
	}
	b.logs.PushAudit("harn", "CONFIG_EDIT", "local-user", fmt.Sprintf("data_dir=%s eager=%v auto_restart=%v", cleanDir, eager, autoRestart))
	return nil
}

func (b *Backend) ToggleAutoRestart(id string) (bool, error) {
	b.mu.Lock()
	var val bool
	switch id {
	case "figcraft-gatekeeper":
		b.cfg.Figcraft.AutoRestart = !b.cfg.Figcraft.AutoRestart
		val = b.cfg.Figcraft.AutoRestart
	case "harn":
		b.cfg.Harn.AutoRestart = !b.cfg.Harn.AutoRestart
		val = b.cfg.Harn.AutoRestart
	default:
		found := false
		for i := range b.cfg.CustomOwned {
			if b.cfg.CustomOwned[i].ID == id {
				b.cfg.CustomOwned[i].AutoRestart = !b.cfg.CustomOwned[i].AutoRestart
				val = b.cfg.CustomOwned[i].AutoRestart
				found = true
				break
			}
		}
		if !found {
			b.mu.Unlock()
			return false, fmt.Errorf("unknown owned MCP: %s", id)
		}
	}
	err := config.Save(b.BaseDir, b.cfg)
	b.mu.Unlock()
	if err != nil {
		return false, err
	}
	b.logs.PushAudit(id, "CONFIG_EDIT", "local-user", fmt.Sprintf("auto_restart=%v", val))
	return val, nil
}

func (b *Backend) SetAutostart(enable bool) error {
	exe := filepath.Join(b.BaseDir, "mcpsense.exe")
	if err := config.SetAutostartEnabled(enable, exe); err != nil {
		return err
	}
	b.mu.Lock()
	b.autoCache = enable
	b.autoCachedAt = time.Now()
	b.mu.Unlock()
	b.logs.PushAudit("hub", "AUTOSTART", "local-user", fmt.Sprintf("HKCU Run enabled=%v", enable))
	return nil
}

func (b *Backend) RegisterCustomOwned(spec config.CustomOwnedMCP, harnesses []string) error {
	spec.ID = strings.TrimSpace(spec.ID)
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Command = strings.TrimSpace(spec.Command)
	spec.Cwd = strings.TrimSpace(spec.Cwd)
	if spec.ID == "" || spec.Command == "" {
		return fmt.Errorf("ID and Command are required")
	}
	if spec.Name == "" {
		spec.Name = spec.ID
	}
	if discovery.IsOwned(spec.ID) {
		return fmt.Errorf("ID %q is reserved for a core owned service", spec.ID)
	}
	if spec.Cwd != "" && config.IsDriveRoot(spec.Cwd) {
		return fmt.Errorf("cwd cannot be a drive root (%s)", spec.Cwd)
	}
	if len(harnesses) > 0 {
		_, bak, err := discovery.RegisterMCPInHarnesses(spec.ID, spec.Command, spec.Args, spec.Cwd, harnesses)
		if err != nil {
			return err
		}
		b.pushBackup(bak)
	}
	b.mu.Lock()
	replaced := false
	for i := range b.cfg.CustomOwned {
		if b.cfg.CustomOwned[i].ID == spec.ID {
			b.cfg.CustomOwned[i] = spec
			replaced = true
			break
		}
	}
	if !replaced {
		b.cfg.CustomOwned = append(b.cfg.CustomOwned, spec)
	}
	err := config.Save(b.BaseDir, b.cfg)
	b.discCache = nil
	b.mu.Unlock()
	if err != nil {
		return err
	}
	b.logs.PushAudit(spec.ID, "MCP_REGISTER", "local-user", fmt.Sprintf("Registered local MCP (%d harness)", len(harnesses)))
	return nil
}

func (b *Backend) RemoveCustomOwned(id string, alsoHarnesses bool) error {
	_ = processes.StopCustom(id)
	if alsoHarnesses {
		if _, bak, err := discovery.RemoveCustomOwnedFromHarnesses(id); err == nil {
			b.pushBackup(bak)
		}
	}
	b.mu.Lock()
	next := b.cfg.CustomOwned[:0]
	for _, c := range b.cfg.CustomOwned {
		if c.ID != id {
			next = append(next, c)
		}
	}
	b.cfg.CustomOwned = next
	err := config.Save(b.BaseDir, b.cfg)
	b.discCache = nil
	b.mu.Unlock()
	if err != nil {
		return err
	}
	b.logs.PushAudit(id, "MCP_REMOVE", "local-user", fmt.Sprintf("Removed custom owned (harnesses=%v)", alsoHarnesses))
	return nil
}

func (b *Backend) PromoteExternalToOwned(ext discovery.ExternalMcp) error {
	cmd := ext.Target
	var cwd string
	if ext.Transport == "http" {
		cmd = ""
	}
	spec := config.CustomOwnedMCP{
		ID:        ext.ID,
		Name:      ext.Name,
		Command:   cmd,
		Args:      append([]string(nil), ext.Args...),
		Cwd:       cwd,
		HealthURL: "",
	}
	if ext.Transport == "http" {
		spec.HealthURL = ext.Target
		spec.Command = "(http)"
	}
	return b.RegisterCustomOwned(spec, nil)
}

func (b *Backend) SetExternalHidden(id string, hidden bool) error {
	b.mu.Lock()
	var next []string
	for _, h := range b.cfg.HiddenExternal {
		if h != id {
			next = append(next, h)
		}
	}
	if hidden {
		next = append(next, id)
	}
	b.cfg.HiddenExternal = next
	err := config.Save(b.BaseDir, b.cfg)
	b.discCache = nil
	b.mu.Unlock()
	if err == nil {
		b.logs.PushAudit(id, "EXT_VISIBILITY", "local-user", fmt.Sprintf("hidden=%v", hidden))
	}
	return err
}

func (b *Backend) SetExternalMeta(id string, meta config.ExternalMeta) error {
	b.mu.Lock()
	if b.cfg.ExternalMeta == nil {
		b.cfg.ExternalMeta = map[string]config.ExternalMeta{}
	}
	b.cfg.ExternalMeta[id] = meta
	err := config.Save(b.BaseDir, b.cfg)
	b.discCache = nil
	b.mu.Unlock()
	if err == nil {
		b.logs.PushAudit(id, "EXT_META", "local-user", "Updated alias/category/risk metadata")
	}
	return err
}

func (b *Backend) UpdateExternalArgsEnv(id, harnessID string, args []string, nonSecretEnv map[string]string) error {
	bak, err := discovery.UpdateExternalEntry(id, harnessID, args, nonSecretEnv)
	if err != nil {
		return err
	}
	b.pushBackup(bak)
	b.invalidateDiscoveryCache()
	b.logs.PushAudit(id, "EXT_EDIT", "local-user", "Updated non-secret args/env (.bak saved)")
	return nil
}

func (b *Backend) SyncExternalFrom(id, sourceHarness string) (int, error) {
	var targets []string
	for _, d := range discovery.HarnessDefs {
		if d.ID != sourceHarness {
			targets = append(targets, d.ID)
		}
	}
	n, bak, err := discovery.SyncHarnessFrom(id, sourceHarness, targets)
	if err != nil {
		return 0, err
	}
	b.pushBackup(bak)
	b.invalidateDiscoveryCache()
	b.logs.PushAudit(id, "HARNESS_SYNC_FROM", "local-user", fmt.Sprintf("Synced %d harness(es) from %s", n, sourceHarness))
	return n, nil
}

func (b *Backend) GetExternalDiff(id string) []discovery.HarnessDiffRow {
	return discovery.GetHarnessDiff(id)
}

func (b *Backend) EnableWrapRule(rule config.WrapRule) error {
	if rule.ID == "" || rule.ListenPort == 0 || rule.UpstreamURL == "" {
		return fmt.Errorf("id, upstream_url, and listen_port are required")
	}
	rule.Enabled = true
	b.mu.Lock()
	replaced := false
	for i := range b.cfg.WrapRules {
		if b.cfg.WrapRules[i].ID == rule.ID {
			b.cfg.WrapRules[i] = rule
			replaced = true
			break
		}
	}
	if !replaced {
		b.cfg.WrapRules = append(b.cfg.WrapRules, rule)
	}
	err := config.Save(b.BaseDir, b.cfg)
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if b.proxyMgr != nil {
		if err := b.SyncWrapProxies(); err != nil {
			return err
		}
	}
	b.logs.PushAudit(rule.ID, "WRAP_ENABLE", "local-user", fmt.Sprintf("127.0.0.1:%d -> %s", rule.ListenPort, rule.UpstreamURL))
	return nil
}

func (b *Backend) DisableWrapRule(id string) error {
	b.mu.Lock()
	for i := range b.cfg.WrapRules {
		if b.cfg.WrapRules[i].ID == id {
			b.cfg.WrapRules[i].Enabled = false
		}
	}
	err := config.Save(b.BaseDir, b.cfg)
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if b.proxyMgr != nil {
		_ = b.SyncWrapProxies()
	}
	b.logs.PushAudit(id, "WRAP_DISABLE", "local-user", "Disabled loopback wrap proxy")
	return nil
}

func (b *Backend) ToggleSoundMuted() bool {
	b.mu.Lock()
	b.cfg.SoundMuted = !b.cfg.SoundMuted
	val := b.cfg.SoundMuted
	_ = config.Save(b.BaseDir, b.cfg)
	b.mu.Unlock()
	return val
}

func (b *Backend) ToggleAutoFocusPin() bool {
	b.mu.Lock()
	b.cfg.AutoFocusPin = !b.cfg.AutoFocusPin
	val := b.cfg.AutoFocusPin
	_ = config.Save(b.BaseDir, b.cfg)
	b.mu.Unlock()
	return val
}

func (b *Backend) ClearLogs(mcp string) {
	cfg := b.Config()
	if mcp == "figcraft-gatekeeper" {
		b.logs.ClearMCP(mcp, cfg.Figcraft.LogOut, cfg.Figcraft.LogErr)
	} else {
		b.logs.ClearMCP(mcp, "", "")
	}
}

func (b *Backend) pushBackup(bak discovery.BackupEntry) {
	b.mu.Lock()
	b.backups = append([]discovery.BackupEntry{bak}, b.backups...)
	if len(b.backups) > 5 {
		b.backups = b.backups[:5]
	}
	b.mu.Unlock()
}
