package daemon

import (
	"context"
	"devbridge/internal/core/auth"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/devproc"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/mcp"
	"devbridge/internal/core/tunnel"
	"devbridge/internal/version"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Daemon struct {
	mu           sync.RWMutex
	cfgPath      string
	cfg          *config.Config
	mode         config.Mode
	lastActivity time.Time
	calReport    *calibrate.Report

	bus       *ipc.EventBus
	devMgr    *devproc.Manager
	tunnelSup *tunnel.Supervisor
	wiz       *tunnel.Provisioner
	authMgr   *auth.Manager
	mcpHnd    *mcp.Handler
	ipcSrv    *ipc.Server
	httpSrv   *http.Server
	cancelBg  context.CancelFunc
}

func New(cfgPath string) (*Daemon, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	d := &Daemon{
		cfgPath:      cfgPath,
		cfg:          cfg,
		mode:         cfg.DefaultMode,
		lastActivity: time.Now(),
		bus:          ipc.NewEventBus(),
		devMgr:       devproc.NewManager(),
	}

	d.tunnelSup = tunnel.NewSupervisor(cfg.ListenMCP, cfg.Tunnel, func(evType string, data map[string]any) {
		msg := evType
		if u, ok := data["mcp_url"].(string); ok && u != "" {
			msg = "tunnel connected: " + u
		} else if e, ok := data["error"].(string); ok && e != "" {
			msg = "tunnel error: " + e
		}
		d.bus.Publish(evType, data, msg)
	})

	d.wiz = tunnel.NewProvisioner(func(evType string, data map[string]any) {
		msg := ""
		if m, ok := data["message"].(string); ok && m != "" {
			msg = "wizard: " + m
		}
		d.bus.Publish(evType, data, msg)
	})

	d.authMgr = auth.NewManager(
		func(r *http.Request) string {
			st := d.tunnelSup.Status()
			if st.PublicURL != "" {
				return st.PublicURL
			}
			d.mu.RLock()
			bp := config.NormalizeBasePath(d.cfg.Tunnel.BasePath)
			d.mu.RUnlock()
			if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" && r.Host != "" {
				return proto + "://" + r.Host + bp
			}
			return ""
		},
		func(r *http.Request, clientID string) (bool, string) {
			d.mu.RLock()
			auto := d.cfg.AutoAccept && d.mode == config.ModeAuto
			defProj := d.cfg.DefaultProject
			trusted := d.cfg.IsTrustedClient(clientID)
			d.mu.RUnlock()
			if !auto || defProj == "" {
				return false, ""
			}
			hasCFAccess := strings.TrimSpace(r.Header.Get("Cf-Access-Jwt-Assertion")) != ""
			isLoopback := isLoopbackRequest(r)
			if !hasCFAccess && !trusted && !isLoopback {
				return false, ""
			}
			canon, err := d.cfg.IsWithinAllowedRoots(defProj)
			if err != nil {
				return false, ""
			}
			return true, canon
		},
		func(p *auth.PendingAuth) {
			d.bus.Publish("inbox.new", map[string]any{
				"req_id": p.ReqID,
				"pin":    p.PIN,
				"client": p.ClientName,
			}, fmt.Sprintf("new pairing request %s (PIN %s) from %s", p.ReqID, p.PIN, p.ClientName))
		},
		func(p *auth.PendingAuth, sessionID string) {
			_ = d.mcpHnd.BindSession(sessionID, p.ClientName, p.BoundProject)
			d.mu.Lock()
			added := d.cfg.AddTrustedClient(p.ClientID)
			cfgCopy := *d.cfg
			d.mu.Unlock()
			if added {
				_ = config.Save(d.cfgPath, &cfgCopy)
			}
			d.bus.Publish("session.bound", map[string]any{
				"session_id": sessionID,
				"project":    p.BoundProject,
				"client":     p.ClientName,
			}, fmt.Sprintf("session %s bound to %s", sessionID, p.BoundProject))
		},
	)

	d.cfg.SyncDoorsFromWorkspace()
	d.mcpHnd = mcp.NewHandler(
		d.authMgr,
		d.devMgr,
		func() config.Mode {
			d.mu.RLock()
			defer d.mu.RUnlock()
			return d.mode
		},
		func() bool {
			return d.tunnelSup.Status().Mode == config.TunnelTrial
		},
		func(sessionID, tool, summary string) {
			d.mu.Lock()
			d.lastActivity = time.Now()
			d.mu.Unlock()
			d.bus.Publish("tool.called", map[string]any{
				"session_id": sessionID,
				"tool":       tool,
				"summary":    summary,
			}, fmt.Sprintf("[%s] %s: %s", sessionID, tool, summary))
		},
	)

	d.mcpHnd.SyncDoors(d.cfg.Doors)
	d.ipcSrv = ipc.NewServer(d)
	return d, nil
}

func isLoopbackRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("CF-Connecting-IP")) != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (d *Daemon) Start(ctx context.Context) error {
	// Always run preflight calibration BEFORE binding tunnel/ports
	rep := d.Calibrate()

	if err := d.ipcSrv.Start(d.cfg); err != nil {
		return fmt.Errorf("admin ipc start failed: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource", d.authMgr.HandleProtectedResourceMetadata)
	mux.HandleFunc("/.well-known/oauth-protected-resource/", d.authMgr.HandleProtectedResourceMetadata)
	mux.HandleFunc("/.well-known/oauth-authorization-server", d.authMgr.HandleAuthorizationServerMetadata)
	mux.HandleFunc("/.well-known/oauth-authorization-server/", d.authMgr.HandleAuthorizationServerMetadata)
	mux.HandleFunc("/oauth/register", d.authMgr.HandleRegister)
	mux.HandleFunc("/oauth/authorize", d.authMgr.HandleAuthorize)
	mux.HandleFunc("/oauth/token", d.authMgr.HandleToken)
	mux.Handle("/mcp", d.mcpHnd)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// Dynamic BasePath wrapper: transparently strips configured BasePath (e.g. /devbridge)
	// so Cloudflare's full-path forwarding (/devbridge/mcp, /devbridge/.well-known/*, /devbridge/oauth/*)
	// works immediately without restarting the daemon and without colliding with root services.
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.RLock()
		bp := config.NormalizeBasePath(d.cfg.Tunnel.BasePath)
		d.mu.RUnlock()
		if bp != "" && (r.URL.Path == bp || strings.HasPrefix(r.URL.Path, bp+"/")) {
			r2 := r.Clone(r.Context())
			trimmed := strings.TrimPrefix(r.URL.Path, bp)
			if trimmed == "" {
				trimmed = "/"
			}
			r2.URL.Path = trimmed
			mux.ServeHTTP(w, r2)
			return
		}
		mux.ServeHTTP(w, r)
	})

	ln, err := net.Listen("tcp", d.cfg.ListenMCP)
	if err != nil {
		d.ipcSrv.Close()
		return fmt.Errorf("mcp listen %s failed: %w", d.cfg.ListenMCP, err)
	}
	d.httpSrv = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		_ = d.httpSrv.Serve(ln)
	}()

	bgCtx, cancel := context.WithCancel(ctx)
	d.cancelBg = cancel
	go d.yoloAutoLockLoop(bgCtx)

	// Start tunnel automatically if SAFE/WARN (TunnelShared works even without spawning cloudflared)
	if rep.Verdict != calibrate.VerdictBlocked && (d.cfg.Tunnel.Mode == config.TunnelShared || rep.CloudflareState != calibrate.CFNotInstalled) {
		if err := d.tunnelSup.Start(); err != nil {
			d.bus.Publish("tunnel.error", map[string]any{"error": err.Error()}, "tunnel start warning: "+err.Error())
		}
	} else if d.cfg.Tunnel.Mode != config.TunnelOff {
		d.bus.Publish("calibrate.hold", map[string]any{
			"verdict": string(rep.Verdict),
			"cf":      string(rep.CloudflareState),
		}, "tunnel ditahan sampai calibrate aman: "+rep.Summary)
	}

	d.bus.Publish("daemon.started", map[string]any{
		"version":    version.Version,
		"listen_mcp": d.cfg.ListenMCP,
		"mode":       string(d.mode),
		"calibrate":  string(rep.Verdict),
	}, fmt.Sprintf("DevBridge v%s online on %s (mode: %s, calibrate: %s)", version.Version, d.cfg.ListenMCP, d.mode, rep.Verdict))

	return nil
}

func (d *Daemon) Stop() {
	if d.cancelBg != nil {
		d.cancelBg()
	}
	d.wiz.Cancel()
	d.tunnelSup.Stop()
	d.devMgr.StopAll()
	d.authMgr.KillAll()
	d.mcpHnd.ClearSessions()
	if d.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = d.httpSrv.Shutdown(ctx)
		cancel()
	}
	d.ipcSrv.Close()
}

func (d *Daemon) Calibrate() *calibrate.Report {
	d.mu.RLock()
	cfgCopy := *d.cfg
	cfgPath := d.cfgPath
	d.mu.RUnlock()

	rep := calibrate.Run(&cfgCopy, cfgPath)
	d.mu.Lock()
	d.calReport = rep
	d.mu.Unlock()

	d.bus.Publish("calibrate.completed", map[string]any{
		"verdict":          string(rep.Verdict),
		"cloudflare_state": string(rep.CloudflareState),
		"summary":          rep.Summary,
	}, fmt.Sprintf("calibrate [%s]: %s", rep.Verdict, rep.Summary))
	return rep
}

func (d *Daemon) yoloAutoLockLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.mu.Lock()
			mins := d.cfg.YoloIdleLockMinutes
			if d.mode == config.ModeYolo && mins > 0 {
				if time.Since(d.lastActivity) >= time.Duration(mins)*time.Minute {
					d.mode = config.ModeSafe
					d.mu.Unlock()
					d.bus.Publish("mode.autolocked", map[string]any{"mode": "safe"}, "YOLO idle timeout reached; locked back to SAFE")
					continue
				}
			}
			d.mu.Unlock()
		}
	}
}
