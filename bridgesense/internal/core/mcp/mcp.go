package mcp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"devbridge/internal/core/auth"
	"devbridge/internal/core/config"
	"devbridge/internal/core/devproc"
	"devbridge/internal/core/jail"
	"devbridge/internal/version"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

type SessionInfo struct {
	SessionID  string    `json:"session_id"`
	ClientName string    `json:"client_name"`
	Project    string    `json:"project"`
	BoundAt    time.Time `json:"bound_at"`
	LastActive time.Time `json:"last_active"`
	CallCount  int       `json:"call_count"`
}

const doorLeaseTTL = 30 * time.Minute

type DoorInfo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Open      bool   `json:"open"`
	InUse     bool   `json:"in_use"`
	Status    string `json:"status"` // "available" or "in_use" (never exposes lease_token)
	IsDefault bool   `json:"is_default,omitempty"`
}

type doorState struct {
	info           DoorInfo
	jail           *jail.Jail
	writeMu        sync.Mutex
	leaseToken     string
	leaseSessionID string
	leaseExpiresAt time.Time
}

func (ds *doorState) isLeasedNow(now time.Time) bool {
	return ds.leaseToken != "" && now.Before(ds.leaseExpiresAt)
}

func newLeaseToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "dl_" + hex.EncodeToString(b)
}

type sessionState struct {
	info SessionInfo
	jail *jail.Jail
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id,omitempty"`
	Result  any           `json:"result,omitempty"`
	Error   *jsonRPCError `json:"error,omitempty"`
}

type Handler struct {
	mu          sync.RWMutex
	sessions    map[string]*sessionState
	doors       map[string]*doorState
	authMgr     *auth.Manager
	devMgr      *devproc.Manager
	getMode     func() config.Mode
	isTrialMode func() bool
	onActivity  func(sessionID, tool, summary string)
}

func NewHandler(
	authMgr *auth.Manager,
	devMgr *devproc.Manager,
	getMode func() config.Mode,
	isTrialMode func() bool,
	onActivity func(sessionID, tool, summary string),
) *Handler {
	return &Handler{
		sessions:    make(map[string]*sessionState),
		doors:       make(map[string]*doorState),
		authMgr:     authMgr,
		devMgr:      devMgr,
		getMode:     getMode,
		isTrialMode: isTrialMode,
		onActivity:  onActivity,
	}
}

func (h *Handler) BindSession(sessionID, clientName, projectRoot string) error {
	j, err := jail.New(projectRoot)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	h.mu.Lock()
	h.sessions[sessionID] = &sessionState{
		info: SessionInfo{
			SessionID:  sessionID,
			ClientName: clientName,
			Project:    j.Root,
			BoundAt:    now,
			LastActive: now,
		},
		jail: j,
	}
	h.mu.Unlock()
	return nil
}

func (h *Handler) ListSessions() []SessionInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]SessionInfo, 0, len(h.sessions))
	for _, s := range h.sessions {
		out = append(out, s.info)
	}
	return out
}

func (h *Handler) ClearSessions() {
	h.mu.Lock()
	h.sessions = make(map[string]*sessionState)
	h.mu.Unlock()
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Strict Origin validation (modern-web-guidance: validate-origins — never use substring matching)
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !isAllowedOrigin(origin) {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
	}

	claims, err := h.authMgr.VerifyBearer(r)
	if err != nil {
		h.authMgr.WriteUnauthorized(w, r)
		return
	}

	// Ensure session exists & is bound to claims.Project
	sess, err := h.ensureSession(claims)
	if err != nil {
		http.Error(w, "session jail error", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		h.mu.Lock()
		delete(h.sessions, claims.SessionID)
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return

	case http.MethodGet:
		if h.isTrialMode != nil && h.isTrialMode() {
			// Cloudflare Quick Tunnels do not support SSE
			http.Error(w, "SSE disabled on Trial Quick Tunnel (JSONResponse mode active)", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Mcp-Session-Id", claims.SessionID)
		if flusher, ok := w.(http.Flusher); ok {
			_, _ = fmt.Fprintf(w, ": connected %s\n\n", claims.SessionID)
			flusher.Flush()
		}
		<-r.Context().Done()
		return

	case http.MethodPost:
		var req jsonRPCRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024)).Decode(&req); err != nil {
			writeRPC(w, claims.SessionID, jsonRPCResponse{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32700, Message: "parse error"},
			})
			return
		}
		// Notifications have no ID
		if req.Method == "notifications/initialized" || (req.ID == nil && strings.HasPrefix(req.Method, "notifications/")) {
			w.Header().Set("Mcp-Session-Id", claims.SessionID)
			w.WriteHeader(http.StatusAccepted)
			return
		}

		resp := h.dispatch(r.Context(), sess, req)
		writeRPC(w, claims.SessionID, resp)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) ensureSession(claims *auth.TokenClaims) (*sessionState, error) {
	h.mu.RLock()
	sess, ok := h.sessions[claims.SessionID]
	h.mu.RUnlock()
	if ok {
		return sess, nil
	}
	if err := h.BindSession(claims.SessionID, claims.Sub, claims.Project); err != nil {
		return nil, err
	}
	h.mu.RLock()
	sess = h.sessions[claims.SessionID]
	h.mu.RUnlock()
	return sess, nil
}

func (h *Handler) dispatch(ctx context.Context, sess *sessionState, req jsonRPCRequest) jsonRPCResponse {
	switch req.Method {
	case "initialize":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2025-11-25",
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    version.AppName,
					"version": version.Version,
				},
			},
		}

	case "ping":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": toolDefinitions()},
		}

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCError{Code: -32602, Message: "invalid params"}}
		}
		h.mu.Lock()
		sess.info.LastActive = time.Now().UTC()
		sess.info.CallCount++
		h.mu.Unlock()

		text, isErr := h.callTool(ctx, sess, params.Name, params.Arguments)
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": text},
				},
				"isError": isErr,
			},
		}

	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (h *Handler) RebindSession(sessionID, newProject string) error {
	j, err := jail.New(newProject)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.sessions[sessionID]
	if !ok {
		return fmt.Errorf("sesi tidak ditemukan: %s", sessionID)
	}
	st.info.Project = j.Root
	st.jail = j
	return nil
}

func (h *Handler) RevokeSession(sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.sessions[sessionID]; !ok {
		return false
	}
	delete(h.sessions, sessionID)
	return true
}

// SyncDoors rebuilds the live set of open Door jails from config.Doors.
// Locked or removed doors are immediately revoked from MCP access.
func (h *Handler) SyncDoors(doors []config.DoorConfig) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UTC()
	next := make(map[string]*doorState, len(doors))
	for _, d := range doors {
		if !d.Open || strings.TrimSpace(d.Path) == "" {
			continue
		}
		j, err := jail.New(d.Path)
		if err != nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if name == "" {
			name = config.DoorSlug(j.Root)
		}
		ds := &doorState{
			info: DoorInfo{Name: name, Path: j.Root, Open: true, Status: "available"},
			jail: j,
		}
		// Preserve active lease if this same door remained open
		if prev, ok := h.doors[name]; ok && strings.EqualFold(prev.jail.Root, j.Root) && prev.isLeasedNow(now) {
			ds.leaseToken = prev.leaseToken
			ds.leaseSessionID = prev.leaseSessionID
			ds.leaseExpiresAt = prev.leaseExpiresAt
		}
		next[name] = ds
	}
	h.doors = next
}

// ListOpenDoors returns all currently open doors with live availability (never leaking lease tokens).
func (h *Handler) ListOpenDoors(defaultRoot string) []DoorInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	now := time.Now().UTC()
	out := make([]DoorInfo, 0, len(h.doors)+1)
	seenDef := false
	for _, ds := range h.doors {
		info := ds.info
		if ds.isLeasedNow(now) {
			info.InUse = true
			info.Status = "in_use"
		} else {
			info.InUse = false
			info.Status = "available"
		}
		if strings.EqualFold(info.Path, defaultRoot) {
			info.IsDefault = true
			seenDef = true
		}
		out = append(out, info)
	}
	if !seenDef && strings.TrimSpace(defaultRoot) != "" {
		out = append([]DoorInfo{{
			Name:      config.DoorSlug(defaultRoot),
			Path:      defaultRoot,
			Open:      true,
			Status:    "available",
			IsDefault: true,
		}}, out...)
	}
	return out
}

func (h *Handler) findDoorLocked(key string) *doorState {
	if ds, ok := h.doors[key]; ok {
		return ds
	}
	for _, ds := range h.doors {
		if strings.EqualFold(ds.info.Name, key) || strings.EqualFold(config.DoorSlug(ds.info.Path), key) {
			return ds
		}
	}
	return nil
}

// ClaimDoor exclusively leases an open door and returns a 256-bit cryptographic lease_token.
// If the door is already leased by another chat/session (or locked/missing), it fails closed.
func (h *Handler) ClaimDoor(sess *sessionState, doorArg string) (string, DoorInfo, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UTC()
	key := strings.ToLower(strings.TrimSpace(doorArg))

	var ds *doorState
	if key != "" {
		ds = h.findDoorLocked(key)
		if ds == nil {
			return "", DoorInfo{}, fmt.Errorf("door %q is locked or does not exist — open a door in BridgeSense first", doorArg)
		}
		if ds.isLeasedNow(now) {
			return "", DoorInfo{}, fmt.Errorf("door %q is already in use by another active chat/session (exclusive lock) — open another door in BridgeSense", ds.info.Name)
		}
	} else {
		// Auto-pick the first available (unleased) open door; fail-closed if none available
		for _, cand := range h.doors {
			if !cand.isLeasedNow(now) {
				ds = cand
				break
			}
		}
		if ds == nil {
			return "", DoorInfo{}, fmt.Errorf("all open doors are currently occupied by other active sessions — click '+ Buka Pintu' in BridgeSense to open a new door")
		}
	}

	tok := newLeaseToken()
	ds.leaseToken = tok
	ds.leaseSessionID = sess.info.SessionID
	ds.leaseExpiresAt = now.Add(doorLeaseTTL)
	info := ds.info
	info.InUse = true
	info.Status = "in_use"
	return tok, info, nil
}

// ReleaseDoor releases an exclusive door lease using constant-time token verification.
func (h *Handler) ReleaseDoor(doorArg, leaseToken string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(doorArg))
	ds := h.findDoorLocked(key)
	if ds == nil {
		return fmt.Errorf("door %q not found", doorArg)
	}
	if ds.leaseToken == "" {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(ds.leaseToken), []byte(strings.TrimSpace(leaseToken))) != 1 {
		return fmt.Errorf("access denied: invalid lease_token for door %q", ds.info.Name)
	}
	ds.leaseToken = ""
	ds.leaseSessionID = ""
	ds.leaseExpiresAt = time.Time{}
	return nil
}

// resolveDoorJail enforces exclusive door lease isolation (fail-closed).
// If a door is leased, callers MUST provide the matching lease_token (constant-time compared).
func (h *Handler) resolveDoorJail(sess *sessionState, doorArg, leaseToken string) (*jail.Jail, *sync.Mutex, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UTC()
	key := strings.ToLower(strings.TrimSpace(doorArg))
	tok := strings.TrimSpace(leaseToken)

	var ds *doorState
	if key != "" {
		ds = h.findDoorLocked(key)
		if ds == nil {
			if strings.EqualFold(config.DoorSlug(sess.jail.Root), key) && len(h.doors) == 0 {
				return sess.jail, nil, key, nil
			}
			return nil, nil, "", fmt.Errorf("door %q is locked or not open in BridgeSense — open it in the BridgeSense app or call doors_list", doorArg)
		}
	} else {
		// Default door lookup: match sess.jail.Root in h.doors if registered
		for _, cand := range h.doors {
			if strings.EqualFold(cand.jail.Root, sess.jail.Root) {
				ds = cand
				break
			}
		}
		if ds == nil {
			return sess.jail, nil, config.DoorSlug(sess.jail.Root), nil
		}
	}

	if ds.isLeasedNow(now) {
		if tok == "" || subtle.ConstantTimeCompare([]byte(ds.leaseToken), []byte(tok)) != 1 {
			return nil, nil, "", fmt.Errorf("access denied: door %q is exclusively locked by another active chat/session — call door_claim on another available door or open a new door in BridgeSense", ds.info.Name)
		}
		// Refresh sliding lease TTL on valid owner call
		ds.leaseExpiresAt = now.Add(doorLeaseTTL)
	}
	return ds.jail, &ds.writeMu, ds.info.Name, nil
}
