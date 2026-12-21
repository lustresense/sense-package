package auth

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	maxPendingInbox  = 5
	pendingTTL       = 5 * time.Minute
	rateLimitMaxReqs = 10
	rateLimitWindow  = 1 * time.Minute
)

type PendingAuth struct {
	ReqID         string    `json:"req_id"`
	PIN           string    `json:"pin"`
	ClientID      string    `json:"client_id"`
	ClientName    string    `json:"client_name"`
	RedirectURI   string    `json:"redirect_uri"`
	State         string    `json:"state"`
	CodeChallenge string    `json:"code_challenge"`
	Resource      string    `json:"resource"`
	Scope         string    `json:"scope"`
	CreatedAt     time.Time `json:"created_at"`
	Status        string    `json:"status"` // pending, approved, denied
	BoundProject  string    `json:"bound_project,omitempty"`
	AuthCode      string    `json:"-"`
	DenyReason    string    `json:"deny_reason,omitempty"`
}

type RegisteredClient struct {
	ClientID     string   `json:"client_id"`
	ClientName   string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
}

type TokenClaims struct {
	Sub       string `json:"sub"`
	Iss       string `json:"iss"`
	Aud       string `json:"aud"`
	Scope     string `json:"scope"`
	SessionID string `json:"sid"`
	Project   string `json:"prj"`
	Exp       int64  `json:"exp"`
	Iat       int64  `json:"iat"`
}

type authCodeEntry struct {
	Code          string
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Resource      string
	Scope         string
	Project       string
	SessionID     string
	ExpiresAt     time.Time
}

type refreshEntry struct {
	Token     string
	ClientID  string
	Resource  string
	Scope     string
	Project   string
	SessionID string
	ExpiresAt time.Time
}

type rateBucket struct {
	count int
	reset time.Time
}

type Manager struct {
	mu           sync.RWMutex
	signingKey   []byte
	clients      map[string]*RegisteredClient
	pending      map[string]*PendingAuth
	codes        map[string]*authCodeEntry
	refreshes    map[string]*refreshEntry
	rateLimits   map[string]*rateBucket
	getIssuer    func(r *http.Request) string
	isAutoAccept func(r *http.Request, clientID string) (bool, string)
	onInboxNew   func(p *PendingAuth)
	onApproved   func(p *PendingAuth, sessionID string)
}

func NewManager(
	getIssuer func(r *http.Request) string,
	isAutoAccept func(r *http.Request, clientID string) (bool, string),
	onInboxNew func(p *PendingAuth),
	onApproved func(p *PendingAuth, sessionID string),
) *Manager {
	m := &Manager{
		clients:      make(map[string]*RegisteredClient),
		pending:      make(map[string]*PendingAuth),
		codes:        make(map[string]*authCodeEntry),
		refreshes:    make(map[string]*refreshEntry),
		rateLimits:   make(map[string]*rateBucket),
		getIssuer:    getIssuer,
		isAutoAccept: isAutoAccept,
		onInboxNew:   onInboxNew,
		onApproved:   onApproved,
	}
	m.rotateKeyLocked()
	return m
}

func (m *Manager) rotateKeyLocked() {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	m.signingKey = key
}

func (m *Manager) allowRate(r *http.Request) bool {
	ip := clientIP(r)
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.rateLimits) > 256 {
		for k, b := range m.rateLimits {
			if now.After(b.reset) {
				delete(m.rateLimits, k)
			}
		}
	}
	b, ok := m.rateLimits[ip]
	if !ok || now.After(b.reset) {
		m.rateLimits[ip] = &rateBucket{count: 1, reset: now.Add(rateLimitWindow)}
		return true
	}
	if b.count >= rateLimitMaxReqs {
		return false
	}
	b.count++
	return true
}

func clientIP(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func (m *Manager) prunePendingLocked(now time.Time) {
	for id, p := range m.pending {
		if now.Sub(p.CreatedAt) > pendingTTL {
			delete(m.pending, id)
		}
	}
	for code, c := range m.codes {
		if now.After(c.ExpiresAt) {
			delete(m.codes, code)
		}
	}
	for rt, r := range m.refreshes {
		if now.After(r.ExpiresAt) {
			delete(m.refreshes, rt)
		}
	}
}

func (m *Manager) activePendingCountLocked() int {
	n := 0
	for _, p := range m.pending {
		if p.Status == "pending" {
			n++
		}
	}
	return n
}

// ValidateRedirectURI prevents open redirects and unsafe schemes (javascript:, data:, file:, arbitrary http://).
func ValidateRedirectURI(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return errors.New("invalid redirect_uri length")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return errors.New("redirect_uri must be an absolute URL")
	}
	if u.Fragment != "" {
		return errors.New("redirect_uri must not contain a fragment")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if scheme == "https" {
		return nil
	}
	if scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return nil
	}
	return errors.New("redirect_uri must use https:// or localhost loopback")
}

// KillAll revokes all in-RAM tokens, auth codes, refresh tokens, and pending approvals immediately.
func (m *Manager) KillAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rotateKeyLocked()
	m.codes = make(map[string]*authCodeEntry)
	m.refreshes = make(map[string]*refreshEntry)
	for _, p := range m.pending {
		if p.Status == "pending" {
			p.Status = "denied"
			p.DenyReason = "kill switch triggered"
		}
	}
}

func (m *Manager) ListPending() []*PendingAuth {
	m.mu.Lock()
	m.prunePendingLocked(time.Now().UTC())
	out := make([]*PendingAuth, 0)
	for _, p := range m.pending {
		if p.Status == "pending" {
			cp := *p
			out = append(out, &cp)
		}
	}
	m.mu.Unlock()
	return out
}

func (m *Manager) Approve(reqID, projectPath string) (string, error) {
	m.mu.Lock()
	m.prunePendingLocked(time.Now().UTC())
	p, ok := m.pending[reqID]
	if !ok {
		m.mu.Unlock()
		return "", errors.New("request not found or expired")
	}
	if p.Status != "pending" {
		m.mu.Unlock()
		return "", fmt.Errorf("request already %s", p.Status)
	}
	code := randomToken(24)
	sid := "ses_" + randomHex(6)
	p.Status = "approved"
	p.BoundProject = projectPath
	p.AuthCode = code
	m.codes[code] = &authCodeEntry{
		Code:          code,
		ClientID:      p.ClientID,
		RedirectURI:   p.RedirectURI,
		CodeChallenge: p.CodeChallenge,
		Resource:      p.Resource,
		Scope:         p.Scope,
		Project:       projectPath,
		SessionID:     sid,
		ExpiresAt:     time.Now().Add(5 * time.Minute),
	}
	cp := *p
	m.mu.Unlock()

	if m.onApproved != nil {
		m.onApproved(&cp, sid)
	}
	return sid, nil
}

func (m *Manager) Deny(reqID, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pending[reqID]
	if !ok {
		return errors.New("request not found")
	}
	if p.Status != "pending" {
		return fmt.Errorf("request already %s", p.Status)
	}
	p.Status = "denied"
	if reason == "" {
		reason = "access_denied"
	}
	p.DenyReason = reason
	return nil
}
