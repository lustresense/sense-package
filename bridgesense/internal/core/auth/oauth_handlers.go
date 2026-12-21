package auth

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (m *Manager) issuer(r *http.Request) string {
	if m.getIssuer != nil {
		if iss := strings.TrimSuffix(m.getIssuer(r), "/"); iss != "" {
			return iss
		}
	}
	scheme := "https"
	if r.TLS == nil && strings.HasPrefix(r.Host, "127.0.0.1") {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// HandleProtectedResourceMetadata serves RFC 9728 metadata.
func (m *Manager) HandleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	setDiscoveryCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	iss := m.issuer(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 iss + "/mcp",
		"authorization_servers":    []string{iss},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp:tools"},
	})
}

// HandleAuthorizationServerMetadata serves RFC 8414 metadata.
func (m *Manager) HandleAuthorizationServerMetadata(w http.ResponseWriter, r *http.Request) {
	setDiscoveryCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	iss := m.issuer(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         iss,
		"authorization_endpoint":                         iss + "/oauth/authorize",
		"token_endpoint":                                 iss + "/oauth/token",
		"registration_endpoint":                          iss + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               []string{"mcp:tools"},
		"authorization_response_iss_parameter_supported": true,
	})
}

// HandleRegister implements RFC 7591 Dynamic Client Registration for public MCP clients.
func (m *Manager) HandleRegister(w http.ResponseWriter, r *http.Request) {
	setDiscoveryCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !m.allowRate(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limit_exceeded"})
		return
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata"})
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri"})
		return
	}
	for _, u := range req.RedirectURIs {
		if err := ValidateRedirectURI(u); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri", "error_description": err.Error()})
			return
		}
	}
	cid := "cli_" + randomHex(8)
	if strings.TrimSpace(req.ClientName) == "" {
		req.ClientName = "MCP Client"
	}
	rc := &RegisteredClient{
		ClientID:     cid,
		ClientName:   strings.TrimSpace(req.ClientName),
		RedirectURIs: req.RedirectURIs,
	}
	m.mu.Lock()
	m.clients[cid] = rc
	m.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  rc.ClientID,
		"client_name":                rc.ClientName,
		"redirect_uris":              rc.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}

// HandleAuthorize implements OAuth 2.1 Authorization with mandatory PKCE S256 and local/auto approval.
func (m *Manager) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	responseType := q.Get("response_type")
	codeChallenge := q.Get("code_challenge")
	challengeMethod := q.Get("code_challenge_method")
	state := q.Get("state")
	resource := q.Get("resource")
	scope := q.Get("scope")
	if scope == "" {
		scope = "mcp:tools"
	}

	if responseType != "code" || clientID == "" || redirectURI == "" {
		http.Error(w, "invalid_request: missing required oauth parameters", http.StatusBadRequest)
		return
	}
	if err := ValidateRedirectURI(redirectURI); err != nil {
		http.Error(w, "invalid_request: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Mandatory PKCE S256
	if codeChallenge == "" || challengeMethod != "S256" {
		http.Error(w, "invalid_request: PKCE S256 is required", http.StatusBadRequest)
		return
	}
	// Exact string match redirect_uri if client was registered via DCR
	m.mu.RLock()
	rc, registered := m.clients[clientID]
	m.mu.RUnlock()
	clientName := clientID
	if registered {
		clientName = rc.ClientName
		matched := false
		for _, u := range rc.RedirectURIs {
			if u == redirectURI {
				matched = true
				break
			}
		}
		if !matched {
			http.Error(w, "invalid_request: redirect_uri exact match failed", http.StatusBadRequest)
			return
		}
	}

	iss := m.issuer(r)
	if resource == "" {
		resource = iss + "/mcp"
	}

	// Check polling status if req_id already exists (exempt from new-request rate limit)
	if existingID := q.Get("req_id"); existingID != "" {
		m.mu.Lock()
		m.prunePendingLocked(time.Now().UTC())
		p, ok := m.pending[existingID]
		m.mu.Unlock()
		if !ok {
			http.Error(w, "request expired", http.StatusGone)
			return
		}
		if p.Status == "approved" {
			redirectWithCode(w, r, p.RedirectURI, p.AuthCode, p.State, iss)
			return
		}
		if p.Status == "denied" {
			redirectWithError(w, r, p.RedirectURI, "access_denied", p.State, iss)
			return
		}
		renderWaitingPage(w, iss, p)
		return
	}

	if !m.allowRate(r) {
		http.Error(w, "too many authorization requests; wait a minute", http.StatusTooManyRequests)
		return
	}

	reqID := "req_" + randomHex(6)
	p := &PendingAuth{
		ReqID:         reqID,
		PIN:           randomPIN(),
		ClientID:      clientID,
		ClientName:    clientName,
		RedirectURI:   redirectURI,
		State:         state,
		CodeChallenge: codeChallenge,
		Resource:      resource,
		Scope:         scope,
		CreatedAt:     time.Now().UTC(),
		Status:        "pending",
	}

	m.mu.Lock()
	m.prunePendingLocked(time.Now().UTC())
	if m.activePendingCountLocked() >= maxPendingInbox {
		m.mu.Unlock()
		http.Error(w, "approval inbox full; approve or deny pending requests in DevBridge", http.StatusTooManyRequests)
		return
	}
	m.pending[reqID] = p
	m.mu.Unlock()

	if m.onInboxNew != nil {
		cp := *p
		m.onInboxNew(&cp)
	}

	// Linux Server Trusted Auto-Accept mode: immediately approve & bind default_project ONLY if trusted
	if m.isAutoAccept != nil {
		if autoOK, defaultProj := m.isAutoAccept(r, clientID); autoOK && defaultProj != "" {
			if _, err := m.Approve(reqID, defaultProj); err == nil {
				m.mu.RLock()
				code := p.AuthCode
				m.mu.RUnlock()
				redirectWithCode(w, r, redirectURI, code, state, iss)
				return
			}
		}
	}

	// Render clean auto-refreshing waiting page while user approves in DevBridge UI/TUI
	renderWaitingPage(w, iss, p)
}

// HandleToken exchanges authorization_code (with PKCE S256 check) or rotates refresh_token.
func (m *Manager) HandleToken(w http.ResponseWriter, r *http.Request) {
	setDiscoveryCORS(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if r.Method != http.MethodOptions {
		if !m.allowRate(r) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "slow_down"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	grantType := r.FormValue("grant_type")
	iss := m.issuer(r)

	switch grantType {
	case "authorization_code":
		code := r.FormValue("code")
		verifier := r.FormValue("code_verifier")
		redirectURI := r.FormValue("redirect_uri")
		clientID := r.FormValue("client_id")
		resource := r.FormValue("resource")

		m.mu.Lock()
		entry, ok := m.codes[code]
		if ok {
			delete(m.codes, code) // single-use code
		}
		m.mu.Unlock()

		if !ok || time.Now().After(entry.ExpiresAt) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		if entry.RedirectURI != redirectURI || (clientID != "" && entry.ClientID != clientID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		if !verifyPKCES256(verifier, entry.CodeChallenge) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE verification failed"})
			return
		}
		if resource != "" && resource != entry.Resource {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_target"})
			return
		}

		accessTok, refreshTok, err := m.issueTokens(iss, entry.ClientID, entry.Resource, entry.Scope, entry.SessionID, entry.Project)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token":  accessTok,
			"token_type":    "Bearer",
			"expires_in":    900,
			"refresh_token": refreshTok,
			"scope":         entry.Scope,
		})

	case "refresh_token":
		rt := r.FormValue("refresh_token")
		m.mu.Lock()
		entry, ok := m.refreshes[rt]
		if ok {
			delete(m.refreshes, rt) // RFC 9700 refresh token rotation
		}
		m.mu.Unlock()
		if !ok || time.Now().After(entry.ExpiresAt) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		accessTok, newRT, err := m.issueTokens(iss, entry.ClientID, entry.Resource, entry.Scope, entry.SessionID, entry.Project)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token":  accessTok,
			"token_type":    "Bearer",
			"expires_in":    900,
			"refresh_token": newRT,
			"scope":         entry.Scope,
		})

	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}
