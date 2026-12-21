package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	pendingTTL          = 60 * time.Second
	sessionTTL          = 30 * time.Minute
	maxArgsBodyPeek     = 64 << 10
	maxArgsPreviewBytes = 256
	shutdownTimeout     = 2 * time.Second
)

// Rule configures a loopback-only PIN-gated reverse proxy listener for an external HTTP MCP.
type Rule struct {
	ID          string
	UpstreamURL string
	ListenPort  uint16
	Enabled     bool
}

// PendingReq describes a proxied MCP request awaiting user PIN approval.
type PendingReq struct {
	ID            string
	SourceMCP     string
	Pin           string
	Method        string
	Path          string
	ArgsPreview   string
	ExpiresInSecs int64
	MaxSecs       int64
}

type decisionResult int

const (
	decisionDeny decisionResult = iota
	decisionAllow
)

type pendingEntry struct {
	id          string
	sourceMCP   string
	pin         string
	method      string
	path        string
	argsPreview string
	createdAt   time.Time
	expiresAt   time.Time
	ch          chan decisionResult
	decided     bool
}

type activeListener struct {
	rule Rule
	ln   net.Listener
	srv  *http.Server
	rp   *httputil.ReverseProxy
}

type combinedReadCloser struct {
	io.Reader
	io.Closer
}

// Manager owns dynamic loopback-only PIN-gated reverse proxy listeners.
// Zero listeners are started until enabled rules are passed to Sync.
type Manager struct {
	mu        sync.Mutex
	listeners map[string]*activeListener
	unlocked  map[string]time.Time
	pending   map[string]*pendingEntry
	closed    bool

	OnPending func(count int)
}

// New creates a Manager with no active listeners.
func New() *Manager {
	return &Manager{
		listeners: make(map[string]*activeListener),
		unlocked:  make(map[string]time.Time),
		pending:   make(map[string]*pendingEntry),
	}
}

func validateUpstream(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid upstream URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("upstream URL must use http or https scheme: %s", raw)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("upstream URL missing host: %s", raw)
	}
	if u.User != nil {
		return nil, fmt.Errorf("upstream URL must not embed credentials")
	}
	return u, nil
}

func newReverseProxy(target *url.URL) *httputil.ReverseProxy {
	rp := httputil.NewSingleHostReverseProxy(target)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = target.Host
	}
	rp.Transport = &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	rp.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "MCPSense upstream proxy error", http.StatusBadGateway)
	}
	return rp
}

// Sync reconciles active loopback listeners with rules.
// Disabled or removed rules are stopped; invalid rules return an error without disturbing existing healthy listeners.
func (m *Manager) Sync(rules []Rule) error {
	desired := make(map[string]Rule)
	targets := make(map[string]*url.URL)
	seenPorts := make(map[uint16]string)

	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			return fmt.Errorf("enabled proxy rule has empty ID")
		}
		if _, dup := desired[id]; dup {
			return fmt.Errorf("duplicate enabled proxy rule ID: %s", id)
		}
		if r.ListenPort == 0 {
			return fmt.Errorf("proxy rule %s must use a non-zero listen port", id)
		}
		if prevID, dup := seenPorts[r.ListenPort]; dup {
			return fmt.Errorf("duplicate listen port %d for rules %s and %s", r.ListenPort, prevID, id)
		}
		target, err := validateUpstream(r.UpstreamURL)
		if err != nil {
			return fmt.Errorf("proxy rule %s: %w", id, err)
		}
		clean := Rule{
			ID:          id,
			UpstreamURL: strings.TrimSpace(r.UpstreamURL),
			ListenPort:  r.ListenPort,
			Enabled:     true,
		}
		desired[id] = clean
		targets[id] = target
		seenPorts[r.ListenPort] = id
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("proxy manager is closed")
	}

	var toStop []*activeListener
	removedIDs := make(map[string]bool)
	for id, al := range m.listeners {
		want, keep := desired[id]
		if !keep {
			toStop = append(toStop, al)
			delete(m.listeners, id)
			removedIDs[id] = true
			continue
		}
		if al.rule.ListenPort != want.ListenPort || al.rule.UpstreamURL != want.UpstreamURL {
			toStop = append(toStop, al)
			delete(m.listeners, id)
		}
	}
	if len(removedIDs) > 0 {
		for id := range removedIDs {
			delete(m.unlocked, id)
		}
		for pid, e := range m.pending {
			if removedIDs[e.sourceMCP] {
				resolvePendingLocked(e, decisionDeny)
				delete(m.pending, pid)
			}
		}
	}

	toStart := make([]Rule, 0, len(desired))
	for id, r := range desired {
		if _, running := m.listeners[id]; !running {
			toStart = append(toStart, r)
		}
	}
	m.mu.Unlock()

	for _, al := range toStop {
		stopListener(al)
	}

	sort.Slice(toStart, func(i, j int) bool {
		return toStart[i].ID < toStart[j].ID
	})

	var errs []error
	for _, r := range toStart {
		addr := fmt.Sprintf("127.0.0.1:%d", r.ListenPort)
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			errs = append(errs, fmt.Errorf("proxy rule %s listen %s: %w", r.ID, addr, err))
			continue
		}
		rp := newReverseProxy(targets[r.ID])
		srv := &http.Server{
			Handler:           m.makeHandler(r.ID, rp),
			ReadHeaderTimeout: 10 * time.Second,
		}
		al := &activeListener{
			rule: r,
			ln:   ln,
			srv:  srv,
			rp:   rp,
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			_ = ln.Close()
			return fmt.Errorf("proxy manager is closed")
		}
		m.listeners[r.ID] = al
		m.mu.Unlock()

		go func(l *activeListener) {
			_ = l.srv.Serve(l.ln)
		}(al)
	}

	return joinErrors(errs)
}

func stopListener(al *activeListener) {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := al.srv.Shutdown(ctx); err != nil {
		_ = al.ln.Close()
	}
}

func randomPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%04d", n.Int64()), nil
}

func randomID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func sanitizePreview(raw string) string {
	var b strings.Builder
	b.Grow(minInt(len(raw), maxArgsPreviewBytes))
	prevSpace := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if b.Len()+utf8.RuneLen(r) > maxArgsPreviewBytes {
			break
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

func peekArgsPreview(r *http.Request) string {
	if r.Body != nil {
		origBody := r.Body
		peek, _ := io.ReadAll(io.LimitReader(origBody, maxArgsBodyPeek))
		r.Body = combinedReadCloser{
			Reader: io.MultiReader(bytes.NewReader(peek), origBody),
			Closer: origBody,
		}
		if len(bytes.TrimSpace(peek)) > 0 {
			return sanitizePreview(string(peek))
		}
	}
	if r.URL != nil && r.URL.RawQuery != "" {
		return sanitizePreview(r.URL.RawQuery)
	}
	return ""
}

func resolvePendingLocked(e *pendingEntry, res decisionResult) {
	if e.decided {
		return
	}
	e.decided = true
	select {
	case e.ch <- res:
	default:
	}
}

func (m *Manager) pruneExpiredLocked(now time.Time) {
	for id, e := range m.pending {
		if !now.Before(e.expiresAt) {
			resolvePendingLocked(e, decisionDeny)
			delete(m.pending, id)
		}
	}
}

func (m *Manager) removePending(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.pending[id]; ok {
		resolvePendingLocked(e, decisionDeny)
		delete(m.pending, id)
	}
}

func (m *Manager) isUnlockedLocked(sourceMCP string, now time.Time) bool {
	exp, ok := m.unlocked[sourceMCP]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(m.unlocked, sourceMCP)
		return false
	}
	return true
}

func (m *Manager) makeHandler(sourceMCP string, rp *httputil.ReverseProxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			http.Error(w, "MCPSense proxy closed", http.StatusForbidden)
			return
		}
		if m.isUnlockedLocked(sourceMCP, now) {
			m.mu.Unlock()
			rp.ServeHTTP(w, r)
			return
		}
		m.mu.Unlock()

		preview := peekArgsPreview(r)
		id, err := randomID()
		if err != nil {
			http.Error(w, "MCPSense failed to create approval request", http.StatusInternalServerError)
			return
		}
		pin, err := randomPIN()
		if err != nil {
			http.Error(w, "MCPSense failed to generate PIN", http.StatusInternalServerError)
			return
		}

		path := "/"
		if r.URL != nil && r.URL.Path != "" {
			path = r.URL.Path
		}
		now = time.Now()
		entry := &pendingEntry{
			id:          id,
			sourceMCP:   sourceMCP,
			pin:         pin,
			method:      r.Method,
			path:        path,
			argsPreview: preview,
			createdAt:   now,
			expiresAt:   now.Add(pendingTTL),
			ch:          make(chan decisionResult, 1),
		}

		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			http.Error(w, "MCPSense proxy closed", http.StatusForbidden)
			return
		}
		m.pruneExpiredLocked(now)
		if m.isUnlockedLocked(sourceMCP, now) {
			m.mu.Unlock()
			rp.ServeHTTP(w, r)
			return
		}
		m.pending[id] = entry
		count := len(m.pending)
		cb := m.OnPending
		m.mu.Unlock()

		if cb != nil {
			cb(count)
		}

		timer := time.NewTimer(pendingTTL)
		defer timer.Stop()

		var res decisionResult
		select {
		case res = <-entry.ch:
		case <-timer.C:
			m.removePending(id)
			http.Error(w, "MCPSense PIN approval timed out", http.StatusForbidden)
			return
		case <-r.Context().Done():
			m.removePending(id)
			return
		}
		if res != decisionAllow {
			http.Error(w, "MCPSense PIN approval denied", http.StatusForbidden)
			return
		}
		rp.ServeHTTP(w, r)
	})
}

// Pending returns active non-expired requests awaiting approval, auto-expiring stale ones.
func (m *Manager) Pending() []PendingReq {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	m.pruneExpiredLocked(now)
	entries := make([]*pendingEntry, 0, len(m.pending))
	for _, e := range m.pending {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].createdAt.Before(entries[j].createdAt)
	})
	maxSecs := int64(pendingTTL / time.Second)
	out := make([]PendingReq, 0, len(entries))
	for _, e := range entries {
		rem := int64(math.Ceil(e.expiresAt.Sub(now).Seconds()))
		if rem < 0 {
			rem = 0
		}
		out = append(out, PendingReq{
			ID:            e.id,
			SourceMCP:     e.sourceMCP,
			Pin:           e.pin,
			Method:        e.method,
			Path:          e.path,
			ArgsPreview:   e.argsPreview,
			ExpiresInSecs: rem,
			MaxSecs:       maxSecs,
		})
	}
	return out
}

// Decide resolves a pending request with "session" (30m MCP unlock), "once" (single request), or "deny" (403).
func (m *Manager) Decide(id, decision string) error {
	var res decisionResult
	switch decision {
	case "session", "once":
		res = decisionAllow
	case "deny":
		res = decisionDeny
	default:
		return fmt.Errorf("invalid proxy decision: %s", decision)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	m.pruneExpiredLocked(now)
	e, ok := m.pending[id]
	if !ok {
		return fmt.Errorf("pending request not found or expired: %s", id)
	}
	if decision == "session" {
		m.unlocked[e.sourceMCP] = now.Add(sessionTTL)
	}
	resolvePendingLocked(e, res)
	delete(m.pending, id)
	return nil
}

// LockAll clears all unlocked MCP sessions and denies every pending request.
func (m *Manager) LockAll() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.unlocked = make(map[string]time.Time)
	for id, e := range m.pending {
		resolvePendingLocked(e, decisionDeny)
		delete(m.pending, id)
	}
}

// ActivePorts returns a copy of currently bound rule IDs to loopback ports.
func (m *Manager) ActivePorts() map[string]uint16 {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make(map[string]uint16, len(m.listeners))
	for id, al := range m.listeners {
		out[id] = al.rule.ListenPort
	}
	return out
}

// Close denies all pending requests, clears sessions, and gracefully shuts down all listeners.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.unlocked = make(map[string]time.Time)
	for id, e := range m.pending {
		resolvePendingLocked(e, decisionDeny)
		delete(m.pending, id)
	}
	toStop := make([]*activeListener, 0, len(m.listeners))
	for id, al := range m.listeners {
		toStop = append(toStop, al)
		delete(m.listeners, id)
	}
	m.mu.Unlock()

	for _, al := range toStop {
		stopListener(al)
	}
}

func joinErrors(errs []error) error {
	var parts []string
	for _, e := range errs {
		if e != nil {
			parts = append(parts, e.Error())
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return errors.New(strings.Join(parts, "; "))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
