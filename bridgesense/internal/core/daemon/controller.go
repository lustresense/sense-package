package daemon

import (
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/tunnel"
	"devbridge/internal/version"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (d *Daemon) Bus() *ipc.EventBus {
	return d.bus
}

func (d *Daemon) Snapshot() ipc.StatusSnapshot {
	d.mu.RLock()
	mode := d.mode
	lockLeft := 0
	if mode == config.ModeYolo && d.cfg.YoloIdleLockMinutes > 0 {
		rem := time.Duration(d.cfg.YoloIdleLockMinutes)*time.Minute - time.Since(d.lastActivity)
		if rem > 0 {
			lockLeft = int(rem.Seconds())
		}
	}
	cfg := *d.cfg
	cal := d.calReport
	d.mu.RUnlock()

	return ipc.StatusSnapshot{
		Version:         version.Version,
		DeviceName:      cfg.DeviceName,
		Mode:            mode,
		AutoAccept:      cfg.AutoAccept,
		YoloLockSecLeft: lockLeft,
		ListenMCP:       cfg.ListenMCP,
		DefaultProject:  cfg.DefaultProject,
		AllowedRoots:    cfg.AllowedRoots,
		FavoriteFolders: cfg.FavoriteFolders,
		RecentFolders:   cfg.RecentFolders,
		Doors:           cfg.Doors,
		Tunnel:          d.tunnelSup.Status(),
		Wizard:          d.wiz.Status(),
		FixedHostname:   cfg.Tunnel.FixedHostname,
		BasePath:        cfg.Tunnel.BasePath,
		Calibrate:       cal,
		Pending:         d.authMgr.ListPending(),
		Sessions:        d.mcpHnd.ListSessions(),
		DevServers:      d.devMgr.List(),
		RecentLogs:      d.bus.RecentLogs(),
	}
}

func (d *Daemon) Approve(reqID, project string) (string, error) {
	d.mu.Lock()
	if strings.TrimSpace(project) == "" {
		project = d.cfg.DefaultProject
	}
	canon, err := d.cfg.EnsureAllowedRoot(project)
	if err != nil {
		d.mu.Unlock()
		return "", err
	}
	d.cfg.DefaultProject = canon
	_, _ = d.cfg.EnsureDoor(canon, true)
	cfgCopy := *d.cfg
	d.mu.Unlock()
	d.mcpHnd.SyncDoors(cfgCopy.Doors)
	_ = config.Save(d.cfgPath, &cfgCopy)
	code, err := d.authMgr.Approve(reqID, canon)
	if err == nil {
		d.bus.Publish("inbox.approved", map[string]any{"req_id": reqID, "project": canon}, "diizinkan -> "+canon)
	}
	return code, err
}

func (d *Daemon) AddWorkspaceFolder(path string, selectIt bool) error {
	d.mu.Lock()
	canon, err := d.cfg.EnsureAllowedRoot(path)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	if selectIt || strings.TrimSpace(d.cfg.DefaultProject) == "" {
		d.cfg.DefaultProject = canon
	}
	dc, _ := d.cfg.EnsureDoor(canon, true)
	cfgCopy := *d.cfg
	d.mu.Unlock()
	d.mcpHnd.SyncDoors(cfgCopy.Doors)
	if err := config.Save(d.cfgPath, &cfgCopy); err != nil {
		return err
	}
	d.bus.Publish("workspace.updated", map[string]any{"path": canon, "door": dc.Name}, "pintu dibuka ["+dc.Name+"]: "+canon)
	return nil
}

func (d *Daemon) SelectWorkspaceFolder(path string) error {
	return d.AddWorkspaceFolder(path, true)
}

func (d *Daemon) ToggleFavoriteFolder(path string) (bool, error) {
	d.mu.Lock()
	pinned, err := d.cfg.ToggleFavoriteFolder(path)
	if err != nil {
		d.mu.Unlock()
		return false, err
	}
	cfgCopy := *d.cfg
	d.mu.Unlock()
	if err := config.Save(d.cfgPath, &cfgCopy); err != nil {
		return false, err
	}
	d.bus.Publish("workspace.updated", map[string]any{"path": path, "favorite": pinned}, "")
	return pinned, nil
}

func (d *Daemon) ToggleDoor(path string) (config.DoorConfig, error) {
	d.mu.Lock()
	dc, err := d.cfg.ToggleDoor(path)
	if err != nil {
		d.mu.Unlock()
		return config.DoorConfig{}, err
	}
	cfgCopy := *d.cfg
	d.mu.Unlock()
	d.mcpHnd.SyncDoors(cfgCopy.Doors)
	if err := config.Save(d.cfgPath, &cfgCopy); err != nil {
		return dc, err
	}
	stateTxt := "DIKUNCI"
	if dc.Open {
		stateTxt = "DIBUKA"
	}
	d.bus.Publish("door.toggled", map[string]any{"door": dc.Name, "open": dc.Open}, fmt.Sprintf("pintu [%s] %s", dc.Name, stateTxt))
	return dc, nil
}

func (d *Daemon) RemoveWorkspaceFolder(path string) error {
	d.mu.Lock()
	d.cfg.RemoveWorkspaceFolder(path)
	d.cfg.RemoveDoor(path)
	cfgCopy := *d.cfg
	d.mu.Unlock()
	d.mcpHnd.SyncDoors(cfgCopy.Doors)
	if err := config.Save(d.cfgPath, &cfgCopy); err != nil {
		return err
	}
	d.bus.Publish("workspace.updated", map[string]any{"path": path, "removed": true}, "pintu dihapus: "+path)
	return nil
}

func (d *Daemon) RebindSession(sessionID, project string) error {
	d.mu.Lock()
	canon, err := d.cfg.EnsureAllowedRoot(project)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	cfgCopy := *d.cfg
	d.mu.Unlock()
	_ = config.Save(d.cfgPath, &cfgCopy)
	if err := d.mcpHnd.RebindSession(sessionID, canon); err != nil {
		return err
	}
	d.bus.Publish("session.rebound", map[string]any{"session_id": sessionID, "project": canon}, "sesi dipindah ke "+canon)
	return nil
}

func (d *Daemon) RevokeSession(sessionID string) error {
	d.mcpHnd.RevokeSession(sessionID)
	d.bus.Publish("session.revoked", map[string]any{"session_id": sessionID}, "sesi diputus: "+sessionID)
	return nil
}

func (d *Daemon) Deny(reqID, reason string) error {
	if err := d.authMgr.Deny(reqID, reason); err != nil {
		return err
	}
	d.bus.Publish("inbox.denied", map[string]any{"req_id": reqID, "reason": reason}, "denied request "+reqID)
	return nil
}

func (d *Daemon) SetMode(mode config.Mode) error {
	switch mode {
	case config.ModeSafe, config.ModeYolo, config.ModeAuto:
	default:
		return errors.New("invalid mode: must be safe, yolo, or auto")
	}
	d.mu.Lock()
	d.mode = mode
	d.lastActivity = time.Now()
	d.mu.Unlock()
	d.bus.Publish("mode.changed", map[string]any{"mode": string(mode)}, "mode switched to "+strings.ToUpper(string(mode)))
	return nil
}

func (d *Daemon) UpdateSetup(req ipc.SetupConfigRequest) error {
	d.mu.Lock()
	if strings.TrimSpace(req.DefaultProject) != "" {
		d.cfg.DefaultProject = strings.TrimSpace(req.DefaultProject)
		found := false
		for _, r := range d.cfg.AllowedRoots {
			if r == d.cfg.DefaultProject {
				found = true
				break
			}
		}
		if !found {
			d.cfg.AllowedRoots = append([]string{d.cfg.DefaultProject}, d.cfg.AllowedRoots...)
		}
	}
	if len(req.AllowedRoots) > 0 {
		d.cfg.AllowedRoots = req.AllowedRoots
	}
	if req.DefaultMode != "" {
		d.cfg.DefaultMode = req.DefaultMode
		d.mode = req.DefaultMode
	}
	if strings.TrimSpace(req.ListenMCP) != "" {
		d.cfg.ListenMCP = strings.TrimSpace(req.ListenMCP)
	}
	cfgCopy := *d.cfg
	d.mu.Unlock()

	if err := config.Save(d.cfgPath, &cfgCopy); err != nil {
		return err
	}
	d.bus.Publish("setup.updated", map[string]any{"default_project": cfgCopy.DefaultProject, "mode": string(cfgCopy.DefaultMode)}, "konfigurasi setup diperbarui")
	go d.Calibrate()
	return nil
}

func (d *Daemon) SetTunnel(req ipc.TunnelRequest) error {
	switch req.Mode {
	case config.TunnelOff, config.TunnelTrial, config.TunnelFixed, config.TunnelShared:
	default:
		return errors.New("invalid tunnel mode: must be off, trial, fixed, or shared")
	}
	d.mu.Lock()
	d.cfg.Tunnel.Mode = req.Mode
	if strings.TrimSpace(req.FixedHostname) != "" {
		d.cfg.Tunnel.FixedHostname = strings.TrimSpace(req.FixedHostname)
	}
	if req.BasePath != "" || req.Mode == config.TunnelTrial || req.Mode == config.TunnelOff {
		d.cfg.Tunnel.BasePath = config.NormalizeBasePath(req.BasePath)
	}
	if strings.TrimSpace(req.Token) != "" {
		d.cfg.Tunnel.ConfigFile = ""
	}
	tokenFile := d.cfg.Tunnel.TokenFile
	tCfg := d.cfg.Tunnel
	cfgCopy := *d.cfg
	d.mu.Unlock()

	if strings.TrimSpace(req.Token) != "" {
		if err := config.SaveTunnelToken(tokenFile, req.Token); err != nil {
			return fmt.Errorf("failed to store tunnel token: %w", err)
		}
	}
	_ = config.Save(d.cfgPath, &cfgCopy)
	err := d.tunnelSup.Configure(tCfg)
	go d.Calibrate()
	return err
}

func (d *Daemon) WizardStartTrial() error {
	d.wiz.Cancel()
	return d.SetTunnel(ipc.TunnelRequest{Mode: config.TunnelTrial, BasePath: ""})
}

func (d *Daemon) WizardProvisionPath(req tunnel.PathRouteRequest) (*tunnel.PathRouteResult, error) {
	d.wiz.Cancel()
	cfBin, _ := d.tunnelSup.FindBinary()
	d.mu.RLock()
	listenMCP := d.cfg.ListenMCP
	cal := d.calReport
	d.mu.RUnlock()

	cfCfgPath := strings.TrimSpace(req.ConfigPath)
	if cfCfgPath == "" && cal != nil {
		if mapped, ok := cal.DomainConfigs[strings.ToLower(strings.TrimSpace(req.Hostname))]; ok && mapped != "" {
			cfCfgPath = mapped
		} else {
			cfCfgPath = cal.ExistingConfigPath
		}
	}

	res, err := tunnel.ApplyPathRoute(cfBin, cfCfgPath, req.Hostname, req.BasePath, listenMCP)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.cfg.Tunnel.Mode = config.TunnelShared
	d.cfg.Tunnel.FixedHostname = res.Hostname
	d.cfg.Tunnel.BasePath = res.BasePath
	d.cfg.Tunnel.SharedConfigFile = res.ConfigPath
	tCfg := d.cfg.Tunnel
	savedCfg := *d.cfg
	d.mu.Unlock()

	if err := config.Save(d.cfgPath, &savedCfg); err != nil {
		return res, err
	}
	if err := d.tunnelSup.Configure(tCfg); err != nil {
		return res, err
	}
	d.bus.Publish("wizard.path_ready", map[string]any{
		"mcp_url": res.MCPURL,
		"mode":    res.Mode,
	}, "shared path siap: "+res.MCPURL)
	go d.Calibrate()
	return res, nil
}

func (d *Daemon) WizardProvisionFixed(req tunnel.ProvisionRequest) error {
	bin, err := d.tunnelSup.FindBinary()
	if err != nil {
		return err
	}
	d.mu.RLock()
	cfgCopy := *d.cfg
	d.mu.RUnlock()

	return d.wiz.ProvisionFixed(bin, &cfgCopy, req, func(res tunnel.ProvisionResult) error {
		d.mu.Lock()
		oldShared := d.cfg.Tunnel.SharedConfigFile
		d.cfg.Tunnel.Mode = config.TunnelFixed
		d.cfg.Tunnel.FixedHostname = res.Hostname
		d.cfg.Tunnel.BasePath = ""
		d.cfg.Tunnel.SharedConfigFile = ""
		if oldShared != "" {
			_, _ = tunnel.RemovePathRoute(oldShared)
		}
		d.cfg.Tunnel.TunnelID = res.TunnelID
		d.cfg.Tunnel.TunnelName = res.TunnelName
		d.cfg.Tunnel.ConfigFile = res.ConfigFile
		tCfg := d.cfg.Tunnel
		savedCfg := *d.cfg
		d.mu.Unlock()

		_ = config.Save(d.cfgPath, &savedCfg)
		err := d.tunnelSup.Configure(tCfg)
		go d.Calibrate()
		return err
	})
}

func (d *Daemon) WizardCancel() error {
	d.wiz.Cancel()
	return nil
}

func (d *Daemon) WizardInstallCloudflared() error {
	return d.wiz.InstallCloudflared(func(binPath string) {
		d.mu.Lock()
		d.cfg.Tunnel.CloudflaredPath = binPath
		savedCfg := *d.cfg
		d.mu.Unlock()
		_ = config.Save(d.cfgPath, &savedCfg)
		d.Calibrate()
	})
}

func (d *Daemon) KillAll() {
	d.authMgr.KillAll()
	d.mcpHnd.ClearSessions()
	d.devMgr.StopAll()
	d.mu.Lock()
	if d.mode == config.ModeYolo {
		d.mode = config.ModeSafe
	}
	d.mu.Unlock()
	d.bus.Publish("kill.triggered", nil, "KILL SWITCH: revoked all tokens & stopped dev servers")
}

func (d *Daemon) StopDev(name string) error {
	if err := d.devMgr.Stop(name); err != nil {
		return err
	}
	d.bus.Publish("dev.stopped", map[string]any{"name": name}, "stopped dev server "+name)
	return nil
}

func (d *Daemon) RestartTunnel() error {
	if err := d.tunnelSup.Restart(); err != nil {
		return err
	}
	d.bus.Publish("tunnel.restarted", map[string]any{
		"mode": string(d.tunnelSup.Status().Mode),
	}, "tunnel berhasil di-restart")
	go d.Calibrate()
	return nil
}
