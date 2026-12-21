package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOAuthPKCEAndKillSwitch(t *testing.T) {
	proj := t.TempDir()
	mgr := NewManager(
		func(r *http.Request) string { return "https://laptop.example.com" },
		func(r *http.Request, clientID string) (bool, string) { return true, proj },
		nil,
		nil,
	)

	// 1. Reject unsafe redirect_uri schemes (open redirect / XSS guard)
	for _, bad := range []string{"javascript:alert(1)", "http://evil.com/cb", "data:text/html,hi"} {
		if err := ValidateRedirectURI(bad); err == nil {
			t.Fatalf("expected error for unsafe redirect_uri %q", bad)
		}
	}
	if err := ValidateRedirectURI("http://127.0.0.1:8080/cb"); err != nil {
		t.Fatalf("expected loopback redirect_uri to be allowed: %v", err)
	}

	// 2. Register client (DCR)
	regReq := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Gemini","redirect_uris":["https://gemini.google.com/callback"]}`))
	regRec := httptest.NewRecorder()
	mgr.HandleRegister(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", regRec.Code)
	}
	var regResp struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)

	// 3. Reject non-S256 PKCE
	badAuth := httptest.NewRequest(http.MethodGet, "/oauth/authorize?response_type=code&client_id="+regResp.ClientID+"&redirect_uri=https://gemini.google.com/callback&code_challenge=abc&code_challenge_method=plain", nil)
	badRec := httptest.NewRecorder()
	mgr.HandleAuthorize(badRec, badAuth)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for plain PKCE, got %d", badRec.Code)
	}

	// 4. Valid PKCE S256 + auto-accept
	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authURL := "/oauth/authorize?response_type=code&client_id=" + regResp.ClientID +
		"&redirect_uri=" + url.QueryEscape("https://gemini.google.com/callback") +
		"&code_challenge=" + challenge + "&code_challenge_method=S256&state=xyz"
	authRec := httptest.NewRecorder()
	mgr.HandleAuthorize(authRec, httptest.NewRequest(http.MethodGet, authURL, nil))
	if authRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", authRec.Code)
	}
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("iss") != "https://laptop.example.com" {
		t.Fatalf("missing code or iss in redirect: %s", loc.String())
	}

	// 5. Token exchange
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {"https://gemini.google.com/callback"},
		"client_id":     {regResp.ClientID},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	mgr.HandleToken(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("expected 200 token, got %d: %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokResp)

	// 6. Verify bearer works before Kill Switch
	checkReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	checkReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	claims, err := mgr.VerifyBearer(checkReq)
	if err != nil || claims.Project != proj {
		t.Fatalf("verify failed: err=%v claims=%+v", err, claims)
	}

	// 7. Kill Switch immediately invalidates token
	mgr.KillAll()
	if _, err := mgr.VerifyBearer(checkReq); err == nil {
		t.Fatalf("expected token to be rejected immediately after KillAll")
	}
}

func TestWaitingPagePreservesBasePath(t *testing.T) {
	rec := httptest.NewRecorder()
	p := &PendingAuth{
		ReqID:         "req-1",
		ClientID:      "cli-1",
		ClientName:    "Gemini Web",
		RedirectURI:   "https://gemini.google.com/cb",
		CodeChallenge: "abc123",
		State:         "st1",
		PIN:           "123456",
	}
	renderWaitingPage(rec, "https://app.example.com/devbridge", p)
	body := rec.Body.String()
	if !strings.Contains(body, `url=/devbridge/oauth/authorize?`) {
		t.Fatalf("expected waiting page refresh URL to include /devbridge prefix, got: %s", body)
	}
	if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected strict CSP and nosniff headers")
	}
}
