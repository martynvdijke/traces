package auth

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
)

func newDeviceTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE admin_users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE,
			password TEXT
		)`,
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

func setupDeviceService(t *testing.T) (*Service, *SessionStore, *sql.DB, *gin.Engine) {
	t.Helper()
	db := newDeviceTestDB(t)
	sessions := NewSessionStore()
	sessions.SetDB(db)
	svc := New(Deps{DB: db, Sessions: sessions})
	if _, err := db.Exec(`INSERT INTO users (id, username, display_name, email) VALUES (7, 'alex', 'Alex Family', 'alex@example.com')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, username, display_name, email, is_admin) VALUES (8, 'sam', 'Sam Family', 'sam@example.com', 1)`); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/auth/device/start", svc.HandleDeviceStart)
	r.POST("/auth/device/poll", svc.HandleDevicePoll)
	r.GET("/auth/device", svc.HandleDevicePage)
	r.POST("/auth/device/approve", svc.HandleDeviceApprove)
	r.POST("/auth/device/deny", svc.HandleDeviceDeny)
	return svc, sessions, db, r
}

func deviceStartRequest(t *testing.T, r http.Handler, deviceName string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"device_name":"` + deviceName + `"}`
	req := httptest.NewRequest(http.MethodPost, "/auth/device/start", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Host = "traces.example.com"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.RemoteAddr = "198.51.100.10:5555"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func startDevice(t *testing.T, r http.Handler, deviceName string) DeviceStart {
	t.Helper()
	w := deviceStartRequest(t, r, deviceName)
	if w.Code != http.StatusOK {
		t.Fatalf("start status = %d body=%s", w.Code, w.Body.String())
	}
	var start DeviceStart
	if err := json.Unmarshal(w.Body.Bytes(), &start); err != nil {
		t.Fatal(err)
	}
	return start
}

func devicePollRequest(t *testing.T, r http.Handler, deviceCode string, ip string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"device_code": deviceCode})
	req := httptest.NewRequest(http.MethodPost, "/auth/device/poll", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	if ip == "" {
		ip = "198.51.100.20"
	}
	req.RemoteAddr = ip + ":5555"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func signInApprover(sessions *SessionStore, sessionID string, userID int64) {
	sessions.Set(sessionID, SessionInfo{UserID: userID, ExpiresAt: time.Now().Add(DefaultSessionTTL).Unix()})
	sessions.SetCSRF(sessionID, oidcCSRFToken(sessionID))
}

func deviceFormRequest(t *testing.T, r http.Handler, path, sessionID, csrf, code string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{}
	form.Set("code", code)
	if csrf != "" {
		form.Set("csrf_token", csrf)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if sessionID != "" {
		req.Header.Set("Cookie", "session="+sessionID)
	}
	req.RemoteAddr = "198.51.100.30:5555"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func deviceGetRequest(t *testing.T, r http.Handler, target, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if sessionID != "" {
		req.Header.Set("Cookie", "session="+sessionID)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeError(t *testing.T, body []byte) string {
	t.Helper()
	var payload map[string]string
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode error body %q: %v", body, err)
	}
	return payload["error"]
}

func TestDeviceStartCreatesHashedRequest(t *testing.T) {
	_, _, db, r := setupDeviceService(t)
	w := deviceStartRequest(t, r, "Living Room TV")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", w.Header().Get("Cache-Control"))
	}
	var start DeviceStart
	if err := json.Unmarshal(w.Body.Bytes(), &start); err != nil {
		t.Fatal(err)
	}
	if len(start.UserCode) != 6 {
		t.Fatalf("user_code length = %d, want 6", len(start.UserCode))
	}
	for _, ch := range start.UserCode {
		if !strings.ContainsRune(DeviceUserCodeAlphabet, ch) {
			t.Fatalf("user_code %q has character outside alphabet", start.UserCode)
		}
	}
	if _, ok := NormalizeDeviceUserCode(start.UserCode); !ok {
		t.Fatalf("generated user_code %q is not valid", start.UserCode)
	}
	if len(start.DeviceCode) != 43 {
		t.Errorf("device_code length = %d, want 43", len(start.DeviceCode))
	}
	if start.VerificationURI != "https://traces.example.com/auth/device" {
		t.Errorf("verification_uri = %q", start.VerificationURI)
	}
	if start.VerificationURIComplete != start.VerificationURI+"?code="+start.UserCode {
		t.Errorf("verification_uri_complete = %q", start.VerificationURIComplete)
	}
	if start.ExpiresIn != 600 || start.Interval != 2 {
		t.Errorf("expires_in=%d interval=%d, want 600/2", start.ExpiresIn, start.Interval)
	}

	var deviceHash, userHash, deviceName, ip string
	var createdAt, expiresAt int64
	if err := db.QueryRow(`SELECT device_code_hash, user_code_hash, device_name, ip, created_at, expires_at
		FROM device_authorizations`).Scan(&deviceHash, &userHash, &deviceName, &ip, &createdAt, &expiresAt); err != nil {
		t.Fatal(err)
	}
	rawDevice := sha256.Sum256([]byte(start.DeviceCode))
	rawUser := sha256.Sum256([]byte(start.UserCode))
	if deviceHash != hex.EncodeToString(rawDevice[:]) {
		t.Error("device code not stored as SHA-256 hex")
	}
	if userHash != hex.EncodeToString(rawUser[:]) {
		t.Error("user code not stored as SHA-256 hex")
	}
	if deviceHash == start.DeviceCode || userHash == start.UserCode {
		t.Fatal("raw codes must not be stored")
	}
	if deviceName != "Living Room TV" || ip != "198.51.100.10" {
		t.Errorf("device_name=%q ip=%q", deviceName, ip)
	}
	if expiresAt-createdAt != 600 {
		t.Errorf("ttl = %d, want 600", expiresAt-createdAt)
	}
}

func TestDeviceNormalization(t *testing.T) {
	valid := map[string]string{
		"k7m4qx":     "K7M4QX",
		"k7m-4qx":    "K7M4QX",
		"k7m 4_qx":   "K7M4QX",
		"  K7M-4QX ": "K7M4QX",
	}
	for in, want := range valid {
		got, ok := NormalizeDeviceUserCode(in)
		if !ok || got != want {
			t.Errorf("NormalizeDeviceUserCode(%q) = %q,%v want %q,true", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "K7M4Q", "K7M4QX0", "I7M4QX", "O7M4QX", "K7M4QI", "K7M4QX!", "K7M4QXY"} {
		if got, ok := NormalizeDeviceUserCode(in); ok {
			t.Errorf("NormalizeDeviceUserCode(%q) = %q, want invalid", in, got)
		}
	}
}

func TestDevicePairingPendingApprovePollSingleUse(t *testing.T) {
	_, sessions, db, r := setupDeviceService(t)
	start := startDevice(t, r, "Living Room TV")
	signInApprover(sessions, "approver-session", 7)

	pending := devicePollRequest(t, r, start.DeviceCode, "198.51.100.20")
	if pending.Code != http.StatusBadRequest {
		t.Fatalf("pending poll status = %d body=%s", pending.Code, pending.Body.String())
	}
	if got := decodeError(t, pending.Body.Bytes()); got != "authorization_pending" {
		t.Errorf("pending error = %q", got)
	}
	if pending.Header().Get("Retry-After") != "2" {
		t.Errorf("pending Retry-After = %q, want 2", pending.Header().Get("Retry-After"))
	}

	tooFast := devicePollRequest(t, r, start.DeviceCode, "198.51.100.21")
	if tooFast.Code != http.StatusBadRequest || decodeError(t, tooFast.Body.Bytes()) != "slow_down" {
		t.Fatalf("fast poll status=%d body=%s", tooFast.Code, tooFast.Body.String())
	}
	if tooFast.Header().Get("Retry-After") != "5" {
		t.Errorf("slow_down Retry-After = %q, want 5", tooFast.Header().Get("Retry-After"))
	}

	page := deviceGetRequest(t, r, "/auth/device?code="+start.UserCode, "approver-session")
	if page.Code != http.StatusOK {
		t.Fatalf("page status = %d body=%s", page.Code, page.Body.String())
	}
	html := page.Body.String()
	for _, want := range []string{
		`action="/auth/device/approve"`, `action="/auth/device/deny"`,
		`name="code"`, `maxlength="9"`, `autocomplete="off"`, `placeholder="ABC123"`,
		`name="csrf_token"`, start.UserCode, "Living Room TV", "198.51.100.10",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("approval page missing %q", want)
		}
	}

	csrf := oidcCSRFToken("approver-session")
	// Lowercase, dash-grouped manual entry normalizes before lookup.
	formatted := strings.ToLower(start.UserCode[:3] + "-" + start.UserCode[3:])
	approve := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", csrf, formatted)
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approve status = %d body=%s", approve.Code, approve.Body.String())
	}

	// Repeat approval by the same user is idempotent; another user is rejected.
	again := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", csrf, start.UserCode)
	if again.Code != http.StatusSeeOther {
		t.Fatalf("repeat approve status = %d body=%s", again.Code, again.Body.String())
	}
	signInApprover(sessions, "other-session", 8)
	other := deviceFormRequest(t, r, "/auth/device/approve", "other-session", oidcCSRFToken("other-session"), start.UserCode)
	if other.Code != http.StatusBadRequest {
		t.Fatalf("other user approve status = %d, want 400", other.Code)
	}

	approved := devicePollRequest(t, r, start.DeviceCode, "198.51.100.22")
	if approved.Code != http.StatusOK {
		t.Fatalf("approved poll status = %d body=%s", approved.Code, approved.Body.String())
	}
	if approved.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("poll Cache-Control = %q", approved.Header().Get("Cache-Control"))
	}
	var resp struct {
		Session    string     `json:"session"`
		Token      string     `json:"token"`
		TokenType  string     `json:"token_type"`
		CookieName string     `json:"cookie_name"`
		CSRF       string     `json:"csrf"`
		ExpiresIn  int        `json:"expires_in"`
		User       DeviceUser `json:"user"`
	}
	if err := json.Unmarshal(approved.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Session == "" || resp.Token != resp.Session {
		t.Fatalf("session=%q token=%q", resp.Session, resp.Token)
	}
	if resp.TokenType != "Cookie" || resp.CookieName != "session" {
		t.Errorf("token_type=%q cookie_name=%q", resp.TokenType, resp.CookieName)
	}
	if resp.CSRF != oidcCSRFToken(resp.Session) {
		t.Errorf("csrf = %q, want session CSRF token", resp.CSRF)
	}
	if resp.ExpiresIn != int(DefaultSessionTTL/time.Second) {
		t.Errorf("expires_in = %d", resp.ExpiresIn)
	}
	if resp.User.ID != 7 || resp.User.Username != "alex" || resp.User.Name != "Alex Family" || resp.User.Role != "user" {
		t.Errorf("user = %+v", resp.User)
	}
	var cookie *http.Cookie
	for _, ck := range approved.Result().Cookies() {
		if ck.Name == "session" {
			cookie = ck
		}
	}
	if cookie == nil || cookie.Value != resp.Session || !cookie.HttpOnly || cookie.Path != "/" {
		t.Fatalf("session cookie = %+v", cookie)
	}
	info, ok := sessions.Get(resp.Session)
	if !ok || info.UserID != 7 {
		t.Fatalf("session store info=%+v ok=%v, want user 7", info, ok)
	}
	if info.ExpiresAt < time.Now().Add(DefaultSessionTTL-time.Minute).Unix() {
		t.Errorf("session expiry too short: %d", info.ExpiresAt)
	}
	if storedCSRF, ok := sessions.GetCSRF(resp.Session); !ok || storedCSRF != resp.CSRF {
		t.Errorf("stored csrf = %q ok=%v", storedCSRF, ok)
	}

	// Single use: the second poll is invalid_grant.
	replay := devicePollRequest(t, r, start.DeviceCode, "198.51.100.23")
	if replay.Code != http.StatusBadRequest || decodeError(t, replay.Body.Bytes()) != "invalid_grant" {
		t.Fatalf("replay status=%d body=%s", replay.Code, replay.Body.String())
	}

	// The approval page still shows success after consumption.
	donePage := deviceGetRequest(t, r, "/auth/device?code="+start.UserCode, "approver-session")
	if donePage.Code != http.StatusOK || !strings.Contains(donePage.Body.String(), "approved this device") {
		t.Errorf("approved page status=%d body=%s", donePage.Code, donePage.Body.String())
	}
	_ = db
}

func TestDeviceDeny(t *testing.T) {
	svc, sessions, _, r := setupDeviceService(t)
	start := startDevice(t, r, "Tablet")
	signInApprover(sessions, "approver-session", 7)
	_ = svc
	deny := deviceFormRequest(t, r, "/auth/device/deny", "approver-session", oidcCSRFToken("approver-session"), start.UserCode)
	if deny.Code != http.StatusSeeOther {
		t.Fatalf("deny status = %d body=%s", deny.Code, deny.Body.String())
	}
	poll := devicePollRequest(t, r, start.DeviceCode, "198.51.100.20")
	if poll.Code != http.StatusBadRequest || decodeError(t, poll.Body.Bytes()) != "access_denied" {
		t.Fatalf("denied poll status=%d body=%s", poll.Code, poll.Body.String())
	}
}

func TestDeviceExpiredAndUnknown(t *testing.T) {
	_, _, db, r := setupDeviceService(t)
	start := startDevice(t, r, "Tablet")
	if _, err := db.Exec("UPDATE device_authorizations SET expires_at = ?", time.Now().Unix()-1); err != nil {
		t.Fatal(err)
	}
	poll := devicePollRequest(t, r, start.DeviceCode, "198.51.100.20")
	if poll.Code != http.StatusBadRequest || decodeError(t, poll.Body.Bytes()) != "expired_token" {
		t.Fatalf("expired poll status=%d body=%s", poll.Code, poll.Body.String())
	}
	unknown := devicePollRequest(t, r, "not-a-real-device-code", "198.51.100.21")
	if unknown.Code != http.StatusBadRequest || decodeError(t, unknown.Body.Bytes()) != "invalid_grant" {
		t.Fatalf("unknown poll status=%d body=%s", unknown.Code, unknown.Body.String())
	}
}

func TestDeviceApprovalRequiresAuthCSRFAndValidCode(t *testing.T) {
	_, sessions, _, r := setupDeviceService(t)
	start := startDevice(t, r, "Tablet")

	redirect := deviceGetRequest(t, r, "/auth/device?code="+start.UserCode, "")
	if redirect.Code != http.StatusSeeOther {
		t.Fatalf("unauthenticated page status = %d, want 303", redirect.Code)
	}
	loc := redirect.Header().Get("Location")
	if !strings.HasPrefix(loc, "/login.html?next=") || !strings.Contains(loc, url.QueryEscape("/auth/device?code="+start.UserCode)) {
		t.Errorf("redirect Location = %q", loc)
	}

	unauth := deviceFormRequest(t, r, "/auth/device/approve", "", "", start.UserCode)
	if unauth.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated approve status = %d, want 401", unauth.Code)
	}
	unauthDeny := deviceFormRequest(t, r, "/auth/device/deny", "", "", start.UserCode)
	if unauthDeny.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated deny status = %d, want 401", unauthDeny.Code)
	}

	signInApprover(sessions, "approver-session", 7)
	noCSRF := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", "", start.UserCode)
	if noCSRF.Code != http.StatusForbidden {
		t.Errorf("missing CSRF status = %d, want 403", noCSRF.Code)
	}
	badCSRF := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", "wrong-token", start.UserCode)
	if badCSRF.Code != http.StatusForbidden {
		t.Errorf("bad CSRF status = %d, want 403", badCSRF.Code)
	}
	badCode := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", oidcCSRFToken("approver-session"), "ZZZZZZ")
	if badCode.Code != http.StatusBadRequest {
		t.Errorf("unknown code approve status = %d, want 400", badCode.Code)
	}
	malformed := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", oidcCSRFToken("approver-session"), "A0")
	if malformed.Code != http.StatusBadRequest {
		t.Errorf("malformed code approve status = %d, want 400", malformed.Code)
	}

	badPage := deviceGetRequest(t, r, "/auth/device?code=ZZZZZZ", "approver-session")
	if badPage.Code != http.StatusBadRequest || !strings.Contains(badPage.Body.String(), "not valid") {
		t.Errorf("invalid page status=%d body=%s", badPage.Code, badPage.Body.String())
	}
	noCodePage := deviceGetRequest(t, r, "/auth/device", "approver-session")
	if noCodePage.Code != http.StatusOK || !strings.Contains(noCodePage.Body.String(), `name="code"`) {
		t.Errorf("manual entry page status=%d body=%s", noCodePage.Code, noCodePage.Body.String())
	}
}

func TestDeviceDeletedApproverIsRejected(t *testing.T) {
	_, sessions, db, r := setupDeviceService(t)
	start := startDevice(t, r, "Tablet")
	signInApprover(sessions, "approver-session", 7)
	approve := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", oidcCSRFToken("approver-session"), start.UserCode)
	if approve.Code != http.StatusSeeOther {
		t.Fatalf("approve status = %d body=%s", approve.Code, approve.Body.String())
	}
	if _, err := db.Exec("DELETE FROM users WHERE id = 7"); err != nil {
		t.Fatal(err)
	}
	poll := devicePollRequest(t, r, start.DeviceCode, "198.51.100.20")
	if poll.Code != http.StatusBadRequest || decodeError(t, poll.Body.Bytes()) != "access_denied" {
		t.Fatalf("deleted approver poll status=%d body=%s", poll.Code, poll.Body.String())
	}
}

func TestDeviceStartRateLimitAndFailedApproveLimit(t *testing.T) {
	_, sessions, _, r := setupDeviceService(t)
	// Burst limit: 5 starts per minute from one IP.
	for i := 0; i < 5; i++ {
		w := deviceStartRequest(t, r, "Device")
		if w.Code != http.StatusOK {
			t.Fatalf("start %d status = %d body=%s", i, w.Code, w.Body.String())
		}
	}
	if w := deviceStartRequest(t, r, "Device"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("6th start status = %d, want 429", w.Code)
	}

	signInApprover(sessions, "approver-session", 7)
	csrf := oidcCSRFToken("approver-session")
	for i := 0; i < deviceApproveFailures; i++ {
		w := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", csrf, "ZZZZZZ")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("failed approve %d status = %d, want 400", i, w.Code)
		}
	}
	blocked := deviceFormRequest(t, r, "/auth/device/approve", "approver-session", csrf, "ZZZZZZ")
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked approve status = %d, want 429", blocked.Code)
	}
}
