package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (m *Manager) issueTokens(iss, sub, aud, scope, sessionID, project string) (string, string, error) {
	now := time.Now()
	claims := TokenClaims{
		Sub:       sub,
		Iss:       iss,
		Aud:       aud,
		Scope:     scope,
		SessionID: sessionID,
		Project:   project,
		Iat:       now.Unix(),
		Exp:       now.Add(15 * time.Minute).Unix(),
	}
	m.mu.Lock()
	key := make([]byte, len(m.signingKey))
	copy(key, m.signingKey)
	rt := randomToken(32)
	m.refreshes[rt] = &refreshEntry{
		Token:     rt,
		ClientID:  sub,
		Resource:  aud,
		Scope:     scope,
		Project:   project,
		SessionID: sessionID,
		ExpiresAt: now.Add(24 * time.Hour),
	}
	m.mu.Unlock()

	jwt, err := signHS256(claims, key)
	return jwt, rt, err
}

func (m *Manager) VerifyBearer(r *http.Request) (*TokenClaims, error) {
	hdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(hdr, "Bearer ") {
		return nil, errors.New("missing bearer token")
	}
	tok := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
	m.mu.RLock()
	key := make([]byte, len(m.signingKey))
	copy(key, m.signingKey)
	m.mu.RUnlock()

	claims, err := verifyHS256(tok, key)
	if err != nil {
		return nil, err
	}
	if time.Now().Unix() > claims.Exp {
		return nil, errors.New("token expired")
	}
	return claims, nil
}

func (m *Manager) WriteUnauthorized(w http.ResponseWriter, r *http.Request) {
	iss := m.issuer(r)
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource", scope="mcp:tools"`, iss))
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func signHS256(claims TokenClaims, key []byte) (string, error) {
	hdrJSON := `{"alg":"HS256","typ":"JWT"}`
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString([]byte(hdrJSON)) + "." + enc.EncodeToString(payloadJSON)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(unsigned))
	sig := enc.EncodeToString(mac.Sum(nil))
	return unsigned + "." + sig, nil
}

func verifyHS256(token string, key []byte) (*TokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed jwt")
	}
	unsigned := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(unsigned))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expectedSig), []byte(parts[2])) {
		return nil, errors.New("invalid jwt signature")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims TokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, err
	}
	return &claims, nil
}

func verifyPKCES256(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return hmac.Equal([]byte(computed), []byte(challenge))
}
