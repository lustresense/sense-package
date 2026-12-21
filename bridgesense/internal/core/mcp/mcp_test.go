package mcp

import (
	"crypto/sha256"
	"devbridge/internal/core/auth"
	"devbridge/internal/core/config"
	"devbridge/internal/core/devproc"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMCPToolsAndJail(t *testing.T) {
	proj := t.TempDir()
	authMgr := auth.NewManager(
		func(r *http.Request) string { return "https://test.trycloudflare.com" },
		func(r *http.Request, clientID string) (bool, string) { return true, proj },
		nil, nil,
	)
	devMgr := devproc.NewManager()
	defer devMgr.StopAll()

	h := NewHandler(authMgr, devMgr, func() config.Mode { return config.ModeYolo }, func() bool { return true }, nil)

	// Issue valid token via OAuth PKCE
	verifier := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authRec := httptest.NewRecorder()
	authMgr.HandleAuthorize(authRec, httptest.NewRequest(http.MethodGet,
		"/oauth/authorize?response_type=code&client_id=test&redirect_uri=https://gemini.google.com/cb&code_challenge="+challenge+"&code_challenge_method=S256", nil))
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	code := loc.Query().Get("code")

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {"https://gemini.google.com/cb"},
		"client_id":     {"test"},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	authMgr.HandleToken(tokRec, tokReq)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tok)

	callRPC := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Initialize
	rec := callRPC(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "BridgeSense") {
		t.Fatalf("initialize failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Write & read file inside project
	rec = callRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fs_write","arguments":{"path":"hello.txt","content":"halo devbridge"}}}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("fs_write failed: %s", rec.Body.String())
	}
	rec = callRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fs_read","arguments":{"path":"hello.txt"}}}`)
	if !strings.Contains(rec.Body.String(), "halo devbridge") {
		t.Fatalf("fs_read failed: %s", rec.Body.String())
	}

	// 3. Traversal blocked even in YOLO mode
	rec = callRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fs_read","arguments":{"path":"../etc/passwd"}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "sandbox violation") {
		t.Fatalf("expected sandbox violation, got: %s", rec.Body.String())
	}

	// 4. Sensitive host path blocked in cmd_run even in YOLO mode
	rec = callRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"cmd_run","arguments":{"command":"cat ~/.ssh/id_rsa"}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "sandbox violation") {
		t.Fatalf("expected sensitive path block, got: %s", rec.Body.String())
	}

	// 5. Trial mode rejects GET SSE cleanly with 405
	getReq := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	getReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on Trial SSE, got %d", getRec.Code)
	}
}

func TestIsAllowedOriginBlocksSpoofedLocalhost(t *testing.T) {
	blocked := []string{
		"http://localhost.evil.com",
		"http://127.0.0.1.attacker.io",
		"http://evil.com/localhost",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"null",
	}
	for _, o := range blocked {
		if isAllowedOrigin(o) {
			t.Errorf("expected spoofed/unsafe origin %q to be BLOCKED", o)
		}
	}
	allowed := []string{
		"https://gemini.google.com",
		"http://localhost:3000",
		"http://127.0.0.1:44570",
		"http://[::1]:8080",
	}
	for _, o := range allowed {
		if !isAllowedOrigin(o) {
			t.Errorf("expected valid origin %q to be ALLOWED", o)
		}
	}
}

func TestMultiDoorParallelAndLocking(t *testing.T) {
	doorA := t.TempDir()
	doorB := t.TempDir()
	authMgr := auth.NewManager(
		func(r *http.Request) string { return "https://test.trycloudflare.com" },
		func(r *http.Request, clientID string) (bool, string) { return true, doorA },
		nil, nil,
	)
	devMgr := devproc.NewManager()
	defer devMgr.StopAll()

	h := NewHandler(authMgr, devMgr, func() config.Mode { return config.ModeYolo }, func() bool { return false }, nil)
	h.SyncDoors([]config.DoorConfig{
		{Name: "pa-sketchbook", Path: doorA, Open: true},
		{Name: "sense-package", Path: doorB, Open: true},
	})

	verifier := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authRec := httptest.NewRecorder()
	authMgr.HandleAuthorize(authRec, httptest.NewRequest(http.MethodGet,
		"/oauth/authorize?response_type=code&client_id=gemini&redirect_uri=https://gemini.google.com/cb&code_challenge="+challenge+"&code_challenge_method=S256", nil))
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	code := loc.Query().Get("code")

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {"https://gemini.google.com/cb"},
		"client_id":     {"gemini"},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	authMgr.HandleToken(tokRec, tokReq)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tok)

	callRPC := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. doors_list shows both open doors
	rec := callRPC(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"doors_list","arguments":{}}}`)
	if !strings.Contains(rec.Body.String(), "pa-sketchbook") || !strings.Contains(rec.Body.String(), "sense-package") {
		t.Fatalf("doors_list missing doors: %s", rec.Body.String())
	}

	// 2. Write simultaneously to Door A (default) and Door B (door="sense-package") using SAME Gemini token!
	rec = callRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fs_write","arguments":{"path":"a.txt","content":"from-tab-1"}}}`)
	if strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("write door A failed: %s", rec.Body.String())
	}
	rec = callRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fs_write","arguments":{"door":"sense-package","path":"b.txt","content":"from-tab-2"}}}`)
	if strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("write door B failed: %s", rec.Body.String())
	}

	// 3. Verify isolation: a.txt is NOT in door B, b.txt IS in door B
	rec = callRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fs_read","arguments":{"door":"sense-package","path":"b.txt"}}}`)
	if !strings.Contains(rec.Body.String(), "from-tab-2") {
		t.Fatalf("read door B failed: %s", rec.Body.String())
	}
	rec = callRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fs_read","arguments":{"door":"sense-package","path":"a.txt"}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("expected door isolation between A and B, got: %s", rec.Body.String())
	}

	// 4. Lock Door B in real time -> immediate rejection while Door A stays open
	h.SyncDoors([]config.DoorConfig{
		{Name: "pa-sketchbook", Path: doorA, Open: true},
		{Name: "sense-package", Path: doorB, Open: false},
	})
	rec = callRPC(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"fs_read","arguments":{"door":"sense-package","path":"b.txt"}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "locked") {
		t.Fatalf("expected locked door error, got: %s", rec.Body.String())
	}
	rec = callRPC(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"fs_read","arguments":{"path":"a.txt"}}}`)
	if !strings.Contains(rec.Body.String(), "from-tab-1") {
		t.Fatalf("door A should remain unaffected when door B is locked: %s", rec.Body.String())
	}
}

func TestExclusiveDoorLeaseBlocksCrossSessionIntrusion(t *testing.T) {
	doorA := t.TempDir()
	authMgr := auth.NewManager(
		func(r *http.Request) string { return "https://test.trycloudflare.com" },
		func(r *http.Request, clientID string) (bool, string) { return true, doorA },
		nil, nil,
	)
	devMgr := devproc.NewManager()
	defer devMgr.StopAll()

	h := NewHandler(authMgr, devMgr, func() config.Mode { return config.ModeYolo }, func() bool { return false }, nil)
	h.SyncDoors([]config.DoorConfig{
		{Name: "pa-sketchbook", Path: doorA, Open: true},
	})

	verifier := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authRec := httptest.NewRecorder()
	authMgr.HandleAuthorize(authRec, httptest.NewRequest(http.MethodGet,
		"/oauth/authorize?response_type=code&client_id=gemini&redirect_uri=https://gemini.google.com/cb&code_challenge="+challenge+"&code_challenge_method=S256", nil))
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	code := loc.Query().Get("code")

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {"https://gemini.google.com/cb"},
		"client_id":     {"gemini"},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	authMgr.HandleToken(tokRec, tokReq)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tok)

	callRPC := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Tab 1 claims exclusive lease on pa-sketchbook
	rec := callRPC(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"door_claim","arguments":{"door":"pa-sketchbook"}}}`)
	if strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("Tab 1 door_claim failed: %s", rec.Body.String())
	}
	var rpcResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &rpcResp)
	var claimOut struct {
		LeaseToken string `json:"lease_token"`
	}
	_ = json.Unmarshal([]byte(rpcResp.Result.Content[0].Text), &claimOut)
	if !strings.HasPrefix(claimOut.LeaseToken, "dl_") {
		t.Fatalf("expected dl_ lease token, got %q", claimOut.LeaseToken)
	}

	// 2. Tab 2 tries to access pa-sketchbook WITHOUT lease_token -> MUST BE BLOCKED (fail-closed)
	rec = callRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fs_write","arguments":{"door":"pa-sketchbook","path":"intruder.txt","content":"hack"}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "exclusively locked") {
		t.Fatalf("Tab 2 without lease_token should be blocked, got: %s", rec.Body.String())
	}

	// 3. Tab 2 tries to auto-claim when NO other doors are open -> MUST BE BLOCKED
	rec = callRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"door_claim","arguments":{}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "occupied") {
		t.Fatalf("Tab 2 auto-claim with no free door should fail-closed, got: %s", rec.Body.String())
	}

	// 4. doors_list must show in_use=true and MUST NEVER leak lease_token
	rec = callRPC(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"doors_list","arguments":{}}}`)
	if !strings.Contains(rec.Body.String(), "in_use") || strings.Contains(rec.Body.String(), claimOut.LeaseToken) {
		t.Fatalf("doors_list leaked token or missed in_use: %s", rec.Body.String())
	}

	// 5. Tab 1 WITH valid lease_token succeeds cleanly
	rec = callRPC(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fs_write","arguments":{"door":"pa-sketchbook","lease_token":"` + claimOut.LeaseToken + `","path":"safe.txt","content":"owner-ok"}}}`)
	if strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("Tab 1 with valid lease_token failed: %s", rec.Body.String())
	}

	// 6. Tab 2 cannot release Tab 1's lease with wrong token
	rec = callRPC(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"door_release","arguments":{"door":"pa-sketchbook","lease_token":"dl_wrong"}}}`)
	if !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("Tab 2 should not be able to release Tab 1 lease")
	}

	// 7. Tab 1 releases lease -> now free again
	rec = callRPC(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"door_release","arguments":{"door":"pa-sketchbook","lease_token":"` + claimOut.LeaseToken + `"}}}`)
	if strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("Tab 1 release failed: %s", rec.Body.String())
	}
}
