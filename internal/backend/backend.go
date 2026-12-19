package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/discovery"
	"github.com/lustresense/mcpsense/internal/gatekeeper"
	"github.com/lustresense/mcpsense/internal/logs"
	"github.com/lustresense/mcpsense/internal/processes"
)

type PendingOAuth struct {
	ID          string
	Pin         string
	ClientID    string
	RedirectURI string
}

type PendingCall struct {
	ID          string
	Kind        string
	Pin         string
	SessionID   string
	ToolName    string
	ArgsPreview string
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
	Locked       bool
	Autostart    bool
	SoundMuted   bool
	AutoFocusPin bool
	BackupCount  int
	PendingOAuth []PendingOAuth
	PendingCalls []PendingCall
	Owned        []OwnedMCP
	External     []discovery.ExternalMcp
	Tunnel       TunnelState
	Calibration  CalibrationState
	FigcraftLogs []logs.LogEntry
	HarnLogs     []logs.LogEntry
	Audit        []logs.AuditEntry
}

func (s LiveSnapshot) PendingTotal() int {
	return len(s.PendingOAuth) + len(s.PendingCalls)
}

func (s LiveSnapshot) DriftCount() int {
	n := 0
	for _, m := range s.External {
		if m.Drift {
			n++
		}
	}
	return n
}

type Backend struct {
	BaseDir string
	mu      sync.Mutex
	cfg     config.AppConfig
	logs    *logs.Store
	backups []discovery.BackupEntry

	calInit      bool
	calLastRun   int64
	knownIDs     map[string]bool
	lastAdded    []string
	lastRem      []string
	discCache    *discovery.ScanResult
	discCachedAt time.Time
	autoCache    bool
	autoCachedAt time.Time
}

func New(baseDir string) *Backend {
	cfg := config.Load(baseDir)
	store := logs.NewStore(cfg.LogBufferSize)
	store.PushLog("figcraft-gatekeeper", "INFO", "MCPSense (Win32 + GDI+) attached to Gatekeeper")
	store.PushLog("harn", "INFO", "HARN Memory MCP registered in Owned tier")
	store.PushAudit("hub", "START", "mcpsense-gdi", "Pure Go + Win32/GDI+ console started (zero WebView2, zero GPU driver DLLs, zero CGO)")
	return &Backend{
		BaseDir:  baseDir,
		cfg:      cfg,
		logs:     store,
		knownIDs: map[string]bool{},
	}
}

func (b *Backend) Config() config.AppConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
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

// WatchPINs is a zero-disk, zero-subprocess check for the headless background daemon.
// It only queries Gatekeeper's loopback /api/state to detect pending PIN approvals or lock state.
func (b *Backend) WatchPINs() (pending int, locked bool, autoFocus bool) {
	cfg := b.Config()
	autoFocus = cfg.AutoFocusPin
	gkState := gatekeeper.FetchState(cfg.Figcraft.AdminURL)
	if gkState == nil {
		return 0, false, autoFocus
	}
	locked = boolField(gkState, "locked")
	if arr, ok := gkState["pending_oauth"].([]any); ok {
		pending += len(arr)
	}
	if arr, ok := gkState["pending_calls"].([]any); ok {
		pending += len(arr)
	}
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

func (b *Backend) cachedDiscovery(watchFolders []string, force bool) (discovery.ScanResult, bool) {
	b.mu.Lock()
	if !force && b.discCache != nil && time.Since(b.discCachedAt) < 15*time.Second {
		res := *b.discCache
		b.mu.Unlock()
		return res, false
	}
	b.mu.Unlock()

	res := discovery.ScanHarnesses(watchFolders)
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
	disc, scanned := b.cachedDiscovery(cfg.WatchFolders, manualCal)
	gkState := gatekeeper.FetchState(cfg.Figcraft.AdminURL)
	gkAlive := gkState != nil || procs.FigCraftGatekeeper != nil

	// Auto-calibrate diff tracking
	curIDs := map[string]bool{}
	broken := 0
	for _, m := range disc.External {
		curIDs[m.ID] = true
		if m.Health == "unreachable" {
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
					pendingOA = append(pendingOA, PendingOAuth{
						ID:          strField(m, "id"),
						Pin:         strField(m, "pin"),
						ClientID:    strField(m, "client_id"),
						RedirectURI: strField(m, "redirect_uri"),
					})
				}
			}
		}
		if arr, ok := gkState["pending_calls"].([]any); ok {
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					pendingCalls = append(pendingCalls, PendingCall{
						ID:          strField(m, "id"),
						Kind:        strField(m, "kind"),
						Pin:         strField(m, "pin"),
						SessionID:   strField(m, "session_id"),
						ToolName:    strField(m, "tool_name"),
						ArgsPreview: strField(m, "args_preview"),
					})
				}
			}
		}
	}

	fcEnv := gatekeeper.ReadAllowedEnv(cfg.Figcraft.EnvFile)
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

	var cfPID uint32
	var cfUp int64
	if procs.Cloudflared != nil {
		cfPID = procs.Cloudflared.PID
		cfUp = procs.Cloudflared.UptimeSecs
	}

	off := b.logs.GetOffsets("figcraft-gatekeeper")
	fcLogs := logs.TailLinesAfter(cfg.Figcraft.LogOut, off.Out, 60, "INFO")
	fcLogs = append(fcLogs, logs.TailLinesAfter(cfg.Figcraft.LogErr, off.Err, 30, "WARN")...)
	fcLogs = append(fcLogs, b.logs.GetLogs("figcraft-gatekeeper")...)

	return LiveSnapshot{
		Locked:       locked,
		Autostart:    b.cachedAutostart(),
		SoundMuted:   cfg.SoundMuted,
		AutoFocusPin: cfg.AutoFocusPin,
		BackupCount:  bakCount,
		PendingOAuth: pendingOA,
		PendingCalls: pendingCalls,
		Owned: []OwnedMCP{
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
				Sessions:     sessions,
				Env:          fcEnv,
			},
			{
				ID:               "harn",
				Name:             "HARN Memory MCP",
				Status:           harnStatus,
				PID:              harnPID,
				RAMMB:            harnRAM,
				UptimeSecs:       harnUp,
				Endpoint:         cfg.Harn.ExePath + " mcp",
				HasCompanion:     true,
				CompanionRunning: procs.HarnApp != nil,
				DataDir:          cfg.Harn.DataDir,
				DBPath:           config.FormatFileSize(cfg.Harn.DBPath),
				EagerMode:        disc.HarnEager,
				Harnesses:        disc.OwnedHarnesses["harn"],
			},
		},
		External: disc.External,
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
		Audit:        b.logs.GetAudit(),
	}
}

func (b *Backend) KillAll(actor string) error {
	if err := gatekeeper.Post(b.Config().Figcraft.AdminURL, "/api/kill", map[string]any{}); err != nil {
		return err
	}
	b.logs.PushAudit("hub", "KILL_SWITCH", actor, "Locked Gatekeeper & revoked sessions")
	return nil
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

func (b *Backend) MCPAction(id, action string) error {
	cfg := b.Config()
	var err error
	switch id + ":" + action {
	case "figcraft-gatekeeper:start":
		err = processes.StartFigCraftGatekeeper(cfg.Figcraft)
	case "figcraft-gatekeeper:stop":
		err = processes.StopByName("FigCraftGatekeeper.exe")
	case "figcraft-gatekeeper:lock":
		return b.KillAll("local-user")
	case "figcraft-gatekeeper:unlock":
		return b.UnlockAll("local-user")
	case "harn:start":
		err = processes.StartHarnCompanion(cfg.Harn)
	case "harn:stop":
		err = processes.StopByName("harn-app.exe")
	default:
		return fmt.Errorf("unsupported action: %s/%s", id, action)
	}
	if err != nil {
		return err
	}
	b.logs.PushAudit(id, strings.ToUpper(action), "local-user", "Executed lifecycle action")
	b.logs.PushLog(id, "INFO", fmt.Sprintf("Action '%s' executed", action))
	return nil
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
	cfg := b.Config()
	if err := gatekeeper.WriteAllowedEnv(cfg.Figcraft.EnvFile, map[string]string{"APPROVAL_MODE": mode}, cfg.Port); err != nil {
		return err
	}
	_ = processes.StopByName("FigCraftGatekeeper.exe")
	time.Sleep(350 * time.Millisecond)
	if err := processes.StartFigCraftGatekeeper(cfg.Figcraft); err != nil {
		return err
	}
	b.logs.PushAudit("figcraft-gatekeeper", "CONFIG_EDIT", "local-user", "APPROVAL_MODE="+mode+" & restarted")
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
