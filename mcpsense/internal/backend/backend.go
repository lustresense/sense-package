package backend

import (
	"encoding/json"
	"fmt"
	"os"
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
	MatrixID         string
	Drift            bool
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

type CalibrationCheck struct {
	Category string
	Label    string
	Status   string // "ok", "warn", "err"
	Detail   string
}

type CalibrationReport struct {
	RunAtSecs             int64
	OKCount               int
	WarnCount             int
	ErrCount              int
	HarnConnected         int
	HarnInstalledClients  int
	HarnMissingClients    []string
	DriftCount            int
	BrokenExternalCount   int
	Checks                []CalibrationCheck
}

type CalibrationState struct {
	LastRunSecs         int64
	LastAdded           []string
	LastRemoved         []string
	BrokenCount         int
	UnregisteredFolders []discovery.WatchCandidate
	HarnessAudits       []discovery.HarnessAudit
	Report              CalibrationReport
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
	for _, m := range s.Owned {
		if m.Drift {
			n++
		}
	}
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
	lastCalReport CalibrationReport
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
	store.PushLog("harn", "INFO", "HARN Memory MCP registered in Owned tier")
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
			MatrixID:     "figcraft-gatekeeper",
			Drift:        computeHarnessDrift(disc.OwnedHarnesses["figcraft-gatekeeper"]),
			Harnesses:    disc.OwnedHarnesses["figcraft-gatekeeper"],
		},
		func() OwnedMCP {
			detectedExe, _, isHS := processes.FindHarnExe(cfg.Harn.ExePath, cfg.Harn.CompanionExe)
			hName := "HARN Memory MCP"
			hExe := cfg.Harn.ExePath
			if detectedExe != "" && (hExe == "" || hExe == "harn.exe" || isHS) {
				hExe = detectedExe
			}
			if isHS || strings.EqualFold(disc.HarnMatrixKey, "harnsense") {
				hName = "HarnSense Memory MCP"
			}
			mKey := disc.HarnMatrixKey
			if mKey == "" {
				if isHS {
					mKey = "harnsense"
				} else {
					mKey = "harn"
				}
			}
			hMap := disc.OwnedHarnesses[mKey]
			if hMap == nil {
				hMap = disc.OwnedHarnesses["harn"]
			}
			if hMap == nil {
				hMap = map[string]*bool{}
			}
			return OwnedMCP{
				ID:               "harn",
				Name:             hName,
				Status:           harnStatus,
				PID:              harnPID,
				RAMMB:            harnRAM,
				UptimeSecs:       harnUp,
				Endpoint:         filepath.Base(hExe) + " mcp",
				HasCompanion:     true,
				CompanionRunning: procs.HarnApp != nil,
				AutoRestart:      cfg.Harn.AutoRestart,
				DataDir:          cfg.Harn.DataDir,
				DBPath:           config.FormatFileSize(cfg.Harn.DBPath),
				EagerMode:        disc.HarnEager,
				MatrixID:         mKey,
				Drift:            computeHarnessDrift(hMap),
				Harnesses:        hMap,
			}
		}(),
	}

	if dbPresent, dbEndpoint, dbMode := detectDevBridge(procs.DevBridge != nil); dbPresent {
		dbStatus := "stopped"
		var dbPID uint32
		var dbRAM float64
		var dbUp int64
		if procs.DevBridge != nil {
			dbStatus = "running"
			dbPID = procs.DevBridge.PID
			dbRAM = procs.DevBridge.RAMMB
			dbUp = procs.DevBridge.UptimeSecs
		}
		owned = append(owned, OwnedMCP{
			ID:           "devbridge",
			Name:         "BridgeSense Remote MCP",
			Status:       dbStatus,
			PID:          dbPID,
			RAMMB:        dbRAM,
			UptimeSecs:   dbUp,
			Endpoint:     dbEndpoint,
			ApprovalMode: dbMode,
			MatrixID:     "bridgesense",
			Drift:        computeHarnessDrift(disc.OwnedHarnesses["bridgesense"]),
			Harnesses:    disc.OwnedHarnesses["bridgesense"],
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
			MatrixID:    c.ID,
			Drift:       computeHarnessDrift(disc.OwnedHarnesses[c.ID]),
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
			HarnessAudits:       disc.HarnessAudits,
			Report:              b.getLastCalReport(),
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
		_ = processes.StopByName("harnsense-app.exe")
		err = processes.StopByName("harn-app.exe")
	case "harn:restart":
		setManual(false)
		_ = processes.StopByName("harnsense-app.exe")
		_ = processes.StopByName("harn-app.exe")
		time.Sleep(350 * time.Millisecond)
		err = processes.StartHarnCompanion(cfg.Harn)
	case "devbridge:start":
		setManual(false)
		err = processes.StartDevBridge()
	case "devbridge:stop":
		setManual(true)
		err = processes.StopDevBridge()
	case "devbridge:restart":
		setManual(false)
		_ = processes.StopDevBridge()
		time.Sleep(350 * time.Millisecond)
		err = processes.StartDevBridge()
	case "devbridge:open-ui":
		err = processes.OpenDevBridgeUI()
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
	cfg := b.Config()
	hExe, _, _ := processes.FindHarnExe(cfg.Harn.ExePath, cfg.Harn.CompanionExe)
	if hExe == "" {
		hExe = cfg.Harn.ExePath
	}
	if hExe == "" {
		hExe = "harn.exe"
	}
	fallbacks := map[string]map[string]any{
		"harn": {
			"command": hExe,
			"args":    []string{"mcp"},
		},
		"harnsense": {
			"command": hExe,
			"args":    []string{"mcp"},
		},
	}
	for _, c := range cfg.CustomOwned {
		if c.Command != "" && c.Command != "(http)" {
			m := map[string]any{"command": c.Command}
			if len(c.Args) > 0 {
				m["args"] = c.Args
			}
			if c.Cwd != "" {
				m["cwd"] = c.Cwd
			}
			fallbacks[c.ID] = m
		}
	}
	n, bak, err := discovery.ApplyHarnessChangesWithFallbacks(changes, fallbacks)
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

func detectDevBridge(running bool) (bool, string, string) {
	exeFound := processes.FindDevBridgeExe() != ""
	cfgPath := ""
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		for _, folder := range []string{"BridgeSense", "DevBridge"} {
			cand := filepath.Join(localApp, folder, "config.json")
			if _, err := os.Stat(cand); err == nil {
				cfgPath = cand
				break
			}
		}
	}
	if !running && !exeFound && cfgPath == "" {
		return false, "", ""
	}
	endpoint := "http://127.0.0.1:44570/mcp"
	mode := "safe"
	if cfgPath != "" {
		if raw, err := os.ReadFile(cfgPath); err == nil {
			var dc struct {
				ListenMCP   string `json:"listen_mcp"`
				DefaultMode string `json:"default_mode"`
				Tunnel      struct {
					Mode          string `json:"mode"`
					FixedHostname string `json:"fixed_hostname"`
					BasePath      string `json:"base_path"`
				} `json:"tunnel"`
			}
			if json.Unmarshal(raw, &dc) == nil {
				if strings.TrimSpace(dc.DefaultMode) != "" {
					mode = strings.ToLower(strings.TrimSpace(dc.DefaultMode))
				}
				if strings.TrimSpace(dc.ListenMCP) != "" {
					endpoint = "http://" + strings.TrimSpace(dc.ListenMCP) + "/mcp"
				}
				host := strings.TrimSpace(dc.Tunnel.FixedHostname)
				if host != "" {
					switch strings.ToLower(strings.TrimSpace(dc.Tunnel.Mode)) {
					case "shared":
						bp := strings.TrimSpace(dc.Tunnel.BasePath)
						if bp == "" {
							bp = "/devbridge"
						}
						if !strings.HasPrefix(bp, "/") {
							bp = "/" + bp
						}
						bp = strings.TrimRight(bp, "/")
						endpoint = "https://" + host + bp + "/mcp"
					case "fixed":
						endpoint = "https://" + host + "/mcp"
					}
				}
			}
		}
	}
	return true, endpoint, mode
}

func computeHarnessDrift(hMap map[string]*bool) bool {
	var sawTrue, sawFalse bool
	for _, v := range hMap {
		if v == nil {
			continue
		}
		if *v {
			sawTrue = true
		} else {
			sawFalse = true
		}
	}
	return sawTrue && sawFalse
}

func (b *Backend) getLastCalReport() CalibrationReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastCalReport
}

// RunCalibration performs a full proactive system audit across owned services,
// all 5 client harness configs, HARN/HarnSense connectivity, external MCP health,
// tunnel ingress safety, and unregistered watch folders.
func (b *Backend) RunCalibration() (LiveSnapshot, CalibrationReport) {
	cfg := b.Config()
	snap := b.Snapshot(true)

	rep := CalibrationReport{
		RunAtSecs:           config.NowSecs(),
		DriftCount:          snap.DriftCount(),
		BrokenExternalCount: snap.Calibration.BrokenCount,
	}
	addCheck := func(cat, label, status, detail string) {
		switch status {
		case "ok":
			rep.OKCount++
		case "warn":
			rep.WarnCount++
		default:
			rep.ErrCount++
		}
		rep.Checks = append(rep.Checks, CalibrationCheck{
			Category: cat,
			Label:    label,
			Status:   status,
			Detail:   detail,
		})
	}

	// 1. Owned Services & Binaries
	for _, m := range snap.Owned {
		switch m.ID {
		case "figcraft-gatekeeper":
			if m.Status == "running" {
				addCheck("Owned", "FigCraft Gatekeeper", "ok", fmt.Sprintf("Running (PID %d · %.1f MB · %s)", m.PID, m.RAMMB, m.ApprovalMode))
			} else if m.Status == "locked" {
				addCheck("Owned", "FigCraft Gatekeeper", "warn", "Running but LOCKED (click Unlock All when ready)")
			} else {
				addCheck("Owned", "FigCraft Gatekeeper", "warn", "Stopped (not running)")
			}
		case "harn":
			hExe, compExe, isHS := processes.FindHarnExe(cfg.Harn.ExePath, cfg.Harn.CompanionExe)
			brand := "HARN"
			if isHS {
				brand = "HarnSense"
			}
			if hExe == "" {
				addCheck("Owned", brand+" Binary", "err", "Executable not found in config, Registry, or PATH")
			} else if m.Status == "running" {
				compTxt := "app OFF"
				if m.CompanionRunning {
					compTxt = "app ON"
				}
				addCheck("Owned", brand+" Service", "ok", fmt.Sprintf("Running (PID %d · %s · %s)", m.PID, compTxt, filepath.Base(hExe)))
			} else if compExe != "" {
				addCheck("Owned", brand+" Service", "warn", fmt.Sprintf("Binary ready (%s) but companion app is stopped", filepath.Base(hExe)))
			} else {
				addCheck("Owned", brand+" Service", "ok", fmt.Sprintf("CLI binary ready (%s · stdio on-demand)", filepath.Base(hExe)))
			}
		case "devbridge":
			if m.Status == "running" {
				addCheck("Owned", "BridgeSense Remote MCP", "ok", fmt.Sprintf("Running (PID %d · %s · %s)", m.PID, m.ApprovalMode, m.Endpoint))
			} else {
				addCheck("Owned", "BridgeSense Remote MCP", "warn", "Installed but currently stopped")
			}
		}
	}

	// 2. Client Harness Configs & HARN Connectivity
	invalidHarnesses := 0
	for _, ha := range snap.Calibration.HarnessAudits {
		if !ha.Exists {
			continue
		}
		rep.HarnInstalledClients++
		if !ha.Valid {
			invalidHarnesses++
			addCheck("Harness", ha.Short+" config", "err", ha.ErrMsg)
			continue
		}
		if ha.HarnPresent && ha.HarnEnabled {
			rep.HarnConnected++
		} else if ha.HarnPresent && !ha.HarnEnabled {
			rep.HarnMissingClients = append(rep.HarnMissingClients, ha.Short+"(OFF)")
		} else {
			rep.HarnMissingClients = append(rep.HarnMissingClients, ha.Short)
		}
	}
	if rep.HarnInstalledClients == 0 {
		addCheck("Harness", "Client Configs", "warn", "No AI client harness configs found (agy/ide/cld/cur/omp)")
	} else if invalidHarnesses == 0 {
		addCheck("Harness", "Client Configs", "ok", fmt.Sprintf("%d/5 client configs valid & parsed", rep.HarnInstalledClients))
	}
	if rep.HarnInstalledClients > 0 {
		if len(rep.HarnMissingClients) == 0 {
			addCheck("HARN Sync", "HARN / HarnSense Matrix", "ok", fmt.Sprintf("Connected & ON in all %d installed client(s)", rep.HarnConnected))
		} else {
			addCheck("HARN Sync", "HARN / HarnSense Matrix", "warn", fmt.Sprintf("Active in %d/%d clients · missing/OFF: %s (use Matrix to sync)", rep.HarnConnected, rep.HarnInstalledClients, strings.Join(rep.HarnMissingClients, ", ")))
		}
	}

	// 3. External MCPs Health & Drift
	var brokenNames []string
	for _, e := range snap.External {
		if !e.Hidden && e.Health == "unreachable" {
			brokenNames = append(brokenNames, e.Name)
		}
	}
	if len(brokenNames) > 0 {
		addCheck("External", "Endpoint / Binary Health", "err", fmt.Sprintf("%d unreachable: %s", len(brokenNames), strings.Join(brokenNames, ", ")))
	} else {
		addCheck("External", "Endpoint / Binary Health", "ok", fmt.Sprintf("All %d external MCP(s) reachable", len(snap.External)))
	}
	if rep.DriftCount > 0 {
		addCheck("Matrix", "Client Drift", "warn", fmt.Sprintf("%d MCP(s) have ON/OFF mismatch across clients (open Matrix -> Sync)", rep.DriftCount))
	} else {
		addCheck("Matrix", "Client Drift", "ok", "Zero ON/OFF drift across clients")
	}

	// 4. Tunnel & Watch Folders
	if snap.Tunnel.Running {
		wideOrBlocked := 0
		for _, r := range snap.Tunnel.Rules {
			if r.Safety == "blocked_admin" || r.Safety == "warn_wide" {
				wideOrBlocked++
			}
		}
		if wideOrBlocked > 0 {
			addCheck("Tunnel", "cloudflared Ingress", "warn", fmt.Sprintf("Running (PID %d) but %d rule(s) flagged wide/admin", snap.Tunnel.PID, wideOrBlocked))
		} else {
			addCheck("Tunnel", "cloudflared Ingress", "ok", fmt.Sprintf("Connected (PID %d · %d path-locked rule(s))", snap.Tunnel.PID, len(snap.Tunnel.Rules)))
		}
	} else {
		addCheck("Tunnel", "cloudflared Daemon", "warn", "Tunnel daemon is stopped")
	}
	if len(snap.Calibration.UnregisteredFolders) > 0 {
		addCheck("Watch", "Unregistered MCP Folders", "warn", fmt.Sprintf("%d new MCP folder(s) ready to register in Overview", len(snap.Calibration.UnregisteredFolders)))
	}

	b.mu.Lock()
	b.lastCalReport = rep
	b.mu.Unlock()
	snap.Calibration.Report = rep

	b.logs.PushAudit("calibrate", "CALIBRATE_REPORT", "full-audit",
		fmt.Sprintf("%d OK · %d warn · %d err · HARN %d/%d clients · %d drift · %d down",
			rep.OKCount, rep.WarnCount, rep.ErrCount, rep.HarnConnected, rep.HarnInstalledClients, rep.DriftCount, rep.BrokenExternalCount))

	return snap, rep
}
