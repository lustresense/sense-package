package ipc

import (
	"crypto/rand"
	"crypto/subtle"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/tunnel"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Controller interface {
	Snapshot() StatusSnapshot
	Calibrate() *calibrate.Report
	Approve(reqID, project string) (string, error)
	Deny(reqID, reason string) error
	SetMode(mode config.Mode) error
	UpdateSetup(req SetupConfigRequest) error
	SetTunnel(req TunnelRequest) error
	RestartTunnel() error
	AddWorkspaceFolder(path string, selectIt bool) error
	SelectWorkspaceFolder(path string) error
	ToggleFavoriteFolder(path string) (bool, error)
	ToggleDoor(path string) (config.DoorConfig, error)
	RemoveWorkspaceFolder(path string) error
	RebindSession(sessionID, project string) error
	RevokeSession(sessionID string) error
	WizardStartTrial() error
	WizardProvisionPath(req tunnel.PathRouteRequest) (*tunnel.PathRouteResult, error)
	WizardProvisionFixed(req tunnel.ProvisionRequest) error
	WizardCancel() error
	WizardInstallCloudflared() error
	KillAll()
	StopDev(name string) error
	Bus() *EventBus
}

type Server struct {
	ctrl     Controller
	token    string
	listener net.Listener
	httpSrv  *http.Server
	sockPath string
}

func NewServer(ctrl Controller) *Server {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return &Server{
		ctrl:  ctrl,
		token: hex.EncodeToString(b),
	}
}

func (s *Server) Start(cfg *config.Config) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-DevBridge-Admin", "1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("devbridge-admin"))
	})
	mux.HandleFunc("/v1/status", s.guard(s.handleStatus))
	mux.HandleFunc("/v1/calibrate", s.guard(s.handleCalibrate))
	mux.HandleFunc("/v1/inbox", s.guard(s.handleInbox))
	mux.HandleFunc("/v1/approve", s.guardPost(s.handleApprove))
	mux.HandleFunc("/v1/deny", s.guardPost(s.handleDeny))
	mux.HandleFunc("/v1/mode", s.guardPost(s.handleMode))
	mux.HandleFunc("/v1/setup/config", s.guard(s.handleUpdateSetup))
	mux.HandleFunc("/v1/tunnel", s.guardPost(s.handleTunnel))
	mux.HandleFunc("/v1/tunnel/restart", s.guardPost(s.handleRestartTunnel))
	mux.HandleFunc("/v1/workspace/add", s.guardPost(s.handleWorkspaceAdd))
	mux.HandleFunc("/v1/workspace/select", s.guardPost(s.handleWorkspaceSelect))
	mux.HandleFunc("/v1/workspace/favorite", s.guardPost(s.handleWorkspaceFavorite))
	mux.HandleFunc("/v1/doors/toggle", s.guardPost(s.handleDoorToggle))
	mux.HandleFunc("/v1/workspace/remove", s.guardPost(s.handleWorkspaceRemove))
	mux.HandleFunc("/v1/sessions/rebind", s.guardPost(s.handleSessionRebind))
	mux.HandleFunc("/v1/sessions/revoke", s.guardPost(s.handleSessionRevoke))
	mux.HandleFunc("/v1/wizard/start-trial", s.guard(s.handleWizardStartTrial))
	mux.HandleFunc("/v1/wizard/provision-path", s.guardPost(s.handleWizardProvisionPath))
	mux.HandleFunc("/v1/wizard/provision-fixed", s.guardPost(s.handleWizardProvisionFixed))
	mux.HandleFunc("/v1/wizard/cancel", s.guardPost(s.handleWizardCancel))
	mux.HandleFunc("/v1/wizard/install-cloudflared", s.guard(s.handleWizardInstallCF))
	mux.HandleFunc("/v1/kill", s.guardPost(s.handleKill))
	mux.HandleFunc("/v1/dev/stop", s.guardPost(s.handleStopDev))
	mux.HandleFunc("/v1/events", s.guard(s.handleEvents))

	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	if runtime.GOOS != "windows" && strings.TrimSpace(cfg.AdminSocket) != "" {
		sock := cfg.AdminSocket
		_ = os.MkdirAll(filepath.Dir(sock), 0700)
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return err
		}
		_ = os.Chmod(sock, 0600)
		s.listener = ln
		s.sockPath = sock
	} else {
		// Write .ipc_token atomically BEFORE binding TCP listener so UI never hits a boot race.
		tokPath := config.DefaultIPCTokenPath()
		if err := os.MkdirAll(filepath.Dir(tokPath), 0700); err == nil {
			tmpPath := tokPath + ".tmp"
			if err := os.WriteFile(tmpPath, []byte(s.token), 0600); err == nil {
				_ = os.Rename(tmpPath, tokPath)
			}
		}
		addr := cfg.AdminAddr
		if addr == "" {
			addr = config.DefaultAdminAddr
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		s.listener = ln
	}

	go func() {
		_ = s.httpSrv.Serve(s.listener)
	}()
	return nil
}

func (s *Server) Close() {
	if s.httpSrv != nil {
		_ = s.httpSrv.Close()
	}
	if s.sockPath != "" {
		_ = os.Remove(s.sockPath)
	}
}

func (s *Server) guardPost(next http.HandlerFunc) http.HandlerFunc {
	return s.guard(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	})
}

func (s *Server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Block browser cross-origin / DNS-rebinding attempts on local Admin IPC
		if r.Header.Get("Origin") != "" {
			http.Error(w, "forbidden cross-origin ipc", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if s.sockPath == "" {
			got := r.Header.Get("X-DevBridge-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
				http.Error(w, "unauthorized ipc", http.StatusUnauthorized)
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ctrl.Snapshot())
}

func (s *Server) handleCalibrate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ctrl.Calibrate())
}

func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ctrl.Snapshot().Pending)
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	var req ApproveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sid, err := s.ctrl.Approve(req.ReqID, req.Project)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"session_id": sid})
}

func (s *Server) handleDeny(w http.ResponseWriter, r *http.Request) {
	var req DenyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.ctrl.Deny(req.ReqID, req.Reason); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "denied"})
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	var req ModeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.ctrl.SetMode(req.Mode); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"mode": string(req.Mode)})
}

func (s *Server) handleUpdateSetup(w http.ResponseWriter, r *http.Request) {
	var req SetupConfigRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.ctrl.UpdateSetup(req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (s *Server) handleTunnel(w http.ResponseWriter, r *http.Request) {
	var req TunnelRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.ctrl.SetTunnel(req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleWizardStartTrial(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.WizardStartTrial(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "trial_started"})
}

func (s *Server) handleWizardProvisionPath(w http.ResponseWriter, r *http.Request) {
	var req tunnel.PathRouteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, err := s.ctrl.WizardProvisionPath(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleWizardProvisionFixed(w http.ResponseWriter, r *http.Request) {
	var req tunnel.ProvisionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.ctrl.WizardProvisionFixed(req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "provisioning"})
}

func (s *Server) handleWizardCancel(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.WizardCancel(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "canceled"})
}

func (s *Server) handleWizardInstallCF(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.WizardInstallCloudflared(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "installing"})
}

func (s *Server) handleKill(w http.ResponseWriter, r *http.Request) {
	s.ctrl.KillAll()
	writeJSON(w, http.StatusOK, map[string]string{"status": "killed"})
}

func (s *Server) handleStopDev(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.ctrl.StopDev(req.Name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, ok := w.(http.Flusher)
	ch, unsub := s.ctrl.Bus().Subscribe()
	defer unsub()

	enc := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if err := enc.Encode(ev); err != nil {
				return
			}
			if ok {
				flusher.Flush()
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleRestartTunnel(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.RestartTunnel(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restarted"})
}

func (s *Server) handleWorkspaceAdd(w http.ResponseWriter, r *http.Request) {
	var req WorkspaceFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.ctrl.AddWorkspaceFolder(req.Path, req.Select); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWorkspaceSelect(w http.ResponseWriter, r *http.Request) {
	var req WorkspaceFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.ctrl.SelectWorkspaceFolder(req.Path); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWorkspaceFavorite(w http.ResponseWriter, r *http.Request) {
	var req WorkspaceFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	pinned, err := s.ctrl.ToggleFavoriteFolder(req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "favorite": pinned})
}

func (s *Server) handleWorkspaceRemove(w http.ResponseWriter, r *http.Request) {
	var req WorkspaceFolderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.ctrl.RemoveWorkspaceFolder(req.Path); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSessionRebind(w http.ResponseWriter, r *http.Request) {
	var req SessionActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.ctrl.RebindSession(req.SessionID, req.Project); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSessionRevoke(w http.ResponseWriter, r *http.Request) {
	var req SessionActionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.ctrl.RevokeSession(req.SessionID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDoorToggle(w http.ResponseWriter, r *http.Request) {
	var req WorkspaceFolderRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	dc, err := s.ctrl.ToggleDoor(req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, dc)
}
