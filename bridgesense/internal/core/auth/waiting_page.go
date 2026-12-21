package auth

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"math/big"
	"net/http"
	"net/url"
	"strings"
)

func redirectWithCode(w http.ResponseWriter, r *http.Request, redirectURI, code, state, iss string) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	q := u.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", iss) // RFC 9207
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func redirectWithError(w http.ResponseWriter, r *http.Request, redirectURI, errCode, state, iss string) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, errCode, http.StatusForbidden)
		return
	}
	q := u.Query()
	q.Set("error", errCode)
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", iss)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// renderWaitingPage follows modern-web-guidance (semantic HTML5, light/dark color-scheme,
// zero JavaScript, strict CSP, accessible aria-live status) so approval works cleanly in any browser.
func renderWaitingPage(w http.ResponseWriter, iss string, p *PendingAuth) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	bp := ""
	if u, err := url.Parse(iss); err == nil {
		bp = strings.TrimRight(u.Path, "/")
	}
	nextURL := fmt.Sprintf("%s/oauth/authorize?client_id=%s&redirect_uri=%s&response_type=code&code_challenge=%s&code_challenge_method=S256&state=%s&req_id=%s",
		bp,
		url.QueryEscape(p.ClientID), url.QueryEscape(p.RedirectURI), url.QueryEscape(p.CodeChallenge), url.QueryEscape(p.State), url.QueryEscape(p.ReqID))
	fmt.Fprintf(w, `<!doctype html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="dark light">
<meta http-equiv="refresh" content="2;url=%s">
<title>DevBridge — Menunggu Persetujuan</title>
<style>
:root{color-scheme:dark light;--bg:#0b1120;--card:#111827;--border:#1f2937;--fg:#f1f5f9;--muted:#94a3b8;--accent:#38bdf8}
@media (prefers-color-scheme:light){:root{--bg:#f8fafc;--card:#ffffff;--border:#e2e8f0;--fg:#0f172a;--muted:#475569;--accent:#0284c7}}
*{box-sizing:border-box}
body{font-family:system-ui,-apple-system,Segoe UI,sans-serif;background:var(--bg);color:var(--fg);display:grid;place-items:center;min-height:100svh;margin:0;padding:1rem}
main{background:var(--card);border:1px solid var(--border);border-radius:16px;padding:2rem;max-width:420px;width:100%%;text-align:center}
h1{font-size:1.25rem;margin:0 0 .75rem;text-wrap:balance}
p{margin:.5rem 0;line-height:1.5;color:var(--muted)}
.pin{font-family:ui-monospace,Consolas,monospace;font-size:2.25rem;font-weight:700;letter-spacing:.35rem;color:var(--accent);margin:1.25rem 0}
.note{font-size:.8rem}
</style>
</head>
<body>
<main aria-live="polite">
<h1>Menunggu Persetujuan Lokal</h1>
<p>Buka <strong>DevBridge UI / TUI</strong> dan pilih folder proyek untuk menyetujui sesi <strong>%s</strong>.</p>
<div class="pin" aria-label="PIN Verifikasi">%s</div>
<p class="note">Halaman ini otomatis lanjut begitu disetujui (kedaluwarsa dalam 5 menit).</p>
</main>
</body>
</html>`,
		html.EscapeString(nextURL), html.EscapeString(p.ClientName), html.EscapeString(p.PIN))
}

func setDiscoveryCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomPIN() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(9000))
	return fmt.Sprintf("%04d", 1000+n.Int64())
}
