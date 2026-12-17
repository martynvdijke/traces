package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
)

func newMobileTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE,
			display_name TEXT DEFAULT '',
			email TEXT DEFAULT '',
			color TEXT DEFAULT '#7c3aed',
			avatar_url TEXT DEFAULT '',
			password_hash TEXT DEFAULT '',
			oidc_sub TEXT DEFAULT '',
			auth_method TEXT DEFAULT '',
			is_admin INTEGER DEFAULT 0,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NOT NULL,
			csrf TEXT DEFAULT ''
		)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	return db
}

func setupMobileService(t *testing.T) (*Service, *SessionStore, *sql.DB) {
	t.Helper()
	db := newMobileTestDB(t)
	sessions := NewSessionStore()
	sessions.SetDB(db)
	svc := New(Deps{DB: db, Sessions: sessions})
	_, err := db.Exec(`INSERT INTO users (id, username, display_name, email) VALUES (7, 'mobile', 'Mobile User', 'mobile@example.com')`)
	if err != nil {
		t.Fatal(err)
	}
	return svc, sessions, db
}

func mobileRouter(svc *Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/auth/oidc/login", svc.HandleOIDCLogin)
	r.GET("/api/auth/oidc/callback", svc.HandleOIDCCallback)
	r.POST("/api/auth/mobile/exchange", svc.HandleMobileAuthExchange)
	return r
}

func postExchange(r *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/mobile/exchange", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestMobileExchangeSuccessAndSingleUse(t *testing.T) {
	svc, sessions, db := setupMobileService(t)
	r := mobileRouter(svc)

	code, err := svc.createMobileAuthCode(7)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 43 {
		t.Fatalf("code length = %d, want 43 (32 bytes base64 raw url)", len(code))
	}
	var storedHash string
	if err := db.QueryRow("SELECT code_hash FROM mobile_auth_codes WHERE user_id = 7").Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if storedHash == code || storedHash != hashMobileAuthCode(code) {
		t.Fatal("raw code must not be stored; only its SHA-256 hex hash")
	}

	body, _ := json.Marshal(map[string]string{"code": code})
	w := postExchange(r, string(body))
	if w.Code != http.StatusOK {
		t.Fatalf("exchange status = %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Session == "" {
		t.Fatal("exchange response missing session")
	}
	var sessionCookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || sessionCookie.Value != resp.Session {
		t.Fatalf("session cookie = %+v, want value %q", sessionCookie, resp.Session)
	}
	if sessionCookie.MaxAge != int(DefaultSessionTTL/time.Second) {
		t.Errorf("session MaxAge = %d, want %d", sessionCookie.MaxAge, int(DefaultSessionTTL/time.Second))
	}
	if !sessionCookie.HttpOnly || sessionCookie.Path != "/" || sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("session cookie flags = %+v", sessionCookie)
	}
	info, ok := sessions.Get(resp.Session)
	if !ok || info.UserID != 7 {
		t.Fatalf("stored session = %+v ok=%v, want user 7", info, ok)
	}
	if info.ExpiresAt < time.Now().Add(DefaultSessionTTL-time.Minute).Unix() {
		t.Errorf("session expiry = %d, want ~90 days", info.ExpiresAt)
	}
	if csrf, ok := sessions.GetCSRF(resp.Session); !ok || csrf != oidcCSRFToken(resp.Session) {
		t.Errorf("csrf = %q ok=%v, want callback CSRF token", csrf, ok)
	}

	// Second exchange of the same code fails.
	replay := postExchange(r, string(body))
	if replay.Code != http.StatusBadRequest {
		t.Errorf("replay status = %d, want 400: %s", replay.Code, replay.Body.String())
	}
	if storedHash != hashMobileAuthCode(code) {
		t.Fatal("hash mismatch")
	}
}

func TestMobileExchangeRejectsExpiredInactiveAndBadRequests(t *testing.T) {
	svc, sessions, db := setupMobileService(t)
	r := mobileRouter(svc)

	expiredCode := "expired-code"
	db.Exec(`INSERT INTO mobile_auth_codes (code_hash, user_id, created_at, expires_at)
		VALUES (?, 7, ?, ?)`, hashMobileAuthCode(expiredCode), time.Now().Add(-3*time.Minute).Unix(), time.Now().Add(-time.Minute).Unix())
	body, _ := json.Marshal(map[string]string{"code": expiredCode})
	if w := postExchange(r, string(body)); w.Code != http.StatusBadRequest {
		t.Errorf("expired code status = %d, want 400", w.Code)
	}

	orphanCode := "orphan-code"
	db.Exec(`INSERT INTO mobile_auth_codes (code_hash, user_id, created_at, expires_at)
		VALUES (?, 999, ?, ?)`, hashMobileAuthCode(orphanCode), time.Now().Unix(), time.Now().Add(time.Minute).Unix())
	body, _ = json.Marshal(map[string]string{"code": orphanCode})
	if w := postExchange(r, string(body)); w.Code != http.StatusForbidden {
		t.Errorf("inactive user status = %d, want 403", w.Code)
	}

	for _, bad := range []string{`{}`, `{"code":""}`, `{"code":"nope"}`, `not-json`} {
		if w := postExchange(r, bad); w.Code != http.StatusBadRequest {
			t.Errorf("bad request %q status = %d, want 400", bad, w.Code)
		}
	}
	if sessions.Count() != 0 {
		t.Errorf("failed exchanges created %d sessions", sessions.Count())
	}
}

func TestMobileExchangeConcurrentSingleUse(t *testing.T) {
	svc, sessions, _ := setupMobileService(t)
	r := mobileRouter(svc)
	code, err := svc.createMobileAuthCode(7)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": code})

	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := postExchange(r, string(body))
			if w.Code == http.StatusOK {
				mu.Lock()
				okCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if okCount != 1 {
		t.Errorf("successful concurrent exchanges = %d, want 1", okCount)
	}
	if sessions.Count() != 1 {
		t.Errorf("sessions created = %d, want 1", sessions.Count())
	}
}

// fakeOIDC is a minimal provider used to exercise the mobile callback.
type fakeOIDC struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	nonce  string
	mu     sync.Mutex
}

func newFakeOIDC(t *testing.T) *fakeOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeOIDC{key: key, server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))}
	f.server.Config.Handler = http.HandlerFunc(f.handle)
	t.Cleanup(f.server.Close)
	return f
}

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *fakeOIDC) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.server.URL,
			"authorization_endpoint":                f.server.URL + "/authorize",
			"token_endpoint":                        f.server.URL + "/token",
			"jwks_uri":                              f.server.URL + "/keys",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/keys":
		e := big.NewInt(int64(f.key.PublicKey.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256",
				"n": b64u(f.key.PublicKey.N.Bytes()), "e": b64u(e),
			}},
		})
	case "/token":
		_ = r.ParseForm()
		f.mu.Lock()
		nonce := f.nonce
		f.mu.Unlock()
		now := time.Now()
		claims := map[string]any{
			"iss":                f.server.URL,
			"sub":                "mobile-sub",
			"aud":                "traces-mobile",
			"exp":                now.Add(5 * time.Minute).Unix(),
			"iat":                now.Unix(),
			"nonce":              nonce,
			"email":              "mobile@example.com",
			"email_verified":     true,
			"name":               "Mobile User",
			"preferred_username": "mobile",
			"groups":             []string{"users"},
		}
		header := b64u([]byte(`{"alg":"RS256","typ":"JWT","kid":"test"}`))
		payload, _ := json.Marshal(claims)
		signingInput := header + "." + b64u(payload)
		sum := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access", "token_type": "Bearer", "expires_in": 300,
			"id_token": signingInput + "." + b64u(sig),
		})
	case "/authorize", "/logout":
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func TestOIDCMobileLoginSetsFlagAndCallbackRedirectsWithCode(t *testing.T) {
	svc, sessions, db := setupMobileService(t)
	fake := newFakeOIDC(t)
	svc.SetOIDCConfig(OIDCConfig{
		Enabled: true, IssuerURL: fake.server.URL, ClientID: "traces-mobile",
		ClientSecret: "secret", RedirectURL: "https://traces.example/api/auth/oidc/callback",
	})
	r := mobileRouter(svc)

	// Login with ?mobile=1 sets the short-lived HttpOnly flag cookie.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/login?mobile=1", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("login status = %d body=%s", w.Code, w.Body.String())
	}
	var mobileCookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "oidc_mobile" {
			mobileCookie = c
		}
	}
	if mobileCookie == nil || mobileCookie.Value != "1" || mobileCookie.MaxAge != 600 || !mobileCookie.HttpOnly || mobileCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("oidc_mobile cookie = %+v", mobileCookie)
	}

	// Callback with mobile cookie hands a one-time code to the app, clears the
	// temporary cookies, and does not create a browser session.
	nonce := "nonce-123"
	fake.mu.Lock()
	fake.nonce = nonce
	fake.mu.Unlock()
	cb := httptest.NewRecorder()
	cbReq := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?state=state-123&code=auth-code", nil)
	cbReq.AddCookie(&http.Cookie{Name: "oidc_state", Value: "state-123"})
	cbReq.AddCookie(&http.Cookie{Name: "oidc_nonce", Value: nonce})
	cbReq.AddCookie(&http.Cookie{Name: "oidc_verifier", Value: "verifier-123"})
	cbReq.AddCookie(&http.Cookie{Name: "oidc_mobile", Value: "1"})
	r.ServeHTTP(cb, cbReq)
	if cb.Code != http.StatusFound {
		t.Fatalf("callback status = %d body=%s", cb.Code, cb.Body.String())
	}
	loc, err := url.Parse(cb.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Scheme != "traces" || loc.Host != "auth" {
		t.Fatalf("callback redirect = %q, want traces://auth", cb.Header().Get("Location"))
	}
	handoff := loc.Query().Get("code")
	if handoff == "" || loc.Query().Get("error") != "" {
		t.Fatalf("callback redirect = %q, want code", cb.Header().Get("Location"))
	}
	if sessions.Count() != 0 {
		t.Error("mobile callback must not create a browser session")
	}
	cleared := map[string]bool{}
	for _, c := range cb.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	for _, name := range []string{"oidc_state", "oidc_nonce", "oidc_verifier", "oidc_mobile"} {
		if !cleared[name] {
			t.Errorf("callback did not clear %s", name)
		}
	}

	// Redeem the code for a normal session cookie.
	body, _ := json.Marshal(map[string]string{"code": handoff})
	ex := postExchange(r, string(body))
	if ex.Code != http.StatusOK {
		t.Fatalf("exchange status = %d body=%s", ex.Code, ex.Body.String())
	}
	var resp struct {
		Session string `json:"session"`
	}
	json.Unmarshal(ex.Body.Bytes(), &resp)
	if resp.Session == "" {
		t.Fatal("exchange returned no session")
	}
	var userID int64
	if err := db.QueryRow("SELECT id FROM users WHERE email = 'mobile@example.com'").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	info, ok := sessions.Get(resp.Session)
	if !ok || info.UserID != userID {
		t.Fatalf("session = %+v ok=%v, want user %d", info, ok, userID)
	}

	// Replaying the same handoff code fails.
	if replay := postExchange(r, string(body)); replay.Code != http.StatusBadRequest {
		t.Errorf("replay status = %d, want 400", replay.Code)
	}
}

func TestOIDCMobileCallbackErrorRedirectsAndClearsCookies(t *testing.T) {
	svc, _, _ := setupMobileService(t)
	svc.SetOIDCConfig(OIDCConfig{
		Enabled: true, IssuerURL: "https://idp.example.com", ClientID: "x",
		ClientSecret: "y", RedirectURL: "https://traces.example/api/auth/oidc/callback",
	})
	r := mobileRouter(svc)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback?state=wrong&code=abc", nil)
	req.AddCookie(&http.Cookie{Name: "oidc_state", Value: "right"})
	req.AddCookie(&http.Cookie{Name: "oidc_mobile", Value: "1"})
	r.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want 302", w.Code)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Scheme != "traces" || loc.Host != "auth" || loc.Query().Get("error") == "" {
		t.Fatalf("error redirect = %q err=%v", w.Header().Get("Location"), err)
	}
	cleared := false
	for _, c := range w.Result().Cookies() {
		if c.Name == "oidc_mobile" && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("mobile failure redirect did not clear oidc_mobile")
	}
}
