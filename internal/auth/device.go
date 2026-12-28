package auth

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traces/internal/audit"
	"traces/internal/httpx"
)

const (
	// DeviceCodeTTL is how long a device pairing request stays pending.
	DeviceCodeTTL = 600 * time.Second
	// DevicePollInterval is the minimum number of seconds between polls.
	DevicePollInterval = 2
	// DeviceUserCodeLen is the number of characters shown on the device.
	DeviceUserCodeLen = 6
	// deviceCodeCleanupRetention keeps recently expired/terminal rows long
	// enough to report expired_token/invalid_grant instead of a bare unknown.
	deviceCodeCleanupRetention = 24 * time.Hour
)

const (
	// DeviceUserCodeAlphabet excludes visually ambiguous I, O, 0 and 1.
	DeviceUserCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

const (
	deviceStartPerHour     = 10
	deviceStartBurstPerMin = 5
	devicePollPerMin       = 60
	deviceApproveFailures  = 10
	deviceApproveWindow    = 15 * time.Minute
)

var (
	errDeviceInvalid = errors.New("device authorization invalid")
	errDeviceExpired = errors.New("device authorization expired")
	errDeviceDenied  = errors.New("device authorization denied")
	errDevicePending = errors.New("device authorization pending")
)

// DeviceStart is the public payload returned by POST /auth/device/start.
type DeviceStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceAuthorizationInfo is the browser-facing view of a pairing request.
type DeviceAuthorizationInfo struct {
	UserCode   string
	DeviceName string
	IP         string
	CreatedAt  int64
	ExpiresAt  int64
	State      string // pending, approved, denied, expired, invalid
}

// DeviceUser is the account summary returned to the device after approval.
type DeviceUser struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Role     string `json:"role"`
}

func hashDeviceSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// NormalizeDeviceUserCode uppercases and strips spaces, dashes and
// underscores, then validates that the result is 6 characters from the
// unambiguous alphabet.
func NormalizeDeviceUserCode(raw string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch r {
		case ' ', '-', '_':
			continue
		}
		b.WriteRune(r)
	}
	code := b.String()
	if len(code) != DeviceUserCodeLen {
		return "", false
	}
	for _, r := range code {
		if !strings.ContainsRune(DeviceUserCodeAlphabet, r) {
			return "", false
		}
	}
	return code, true
}

func generateDeviceUserCode() (string, error) {
	max := big.NewInt(int64(len(DeviceUserCodeAlphabet)))
	var b strings.Builder
	for i := 0; i < DeviceUserCodeLen; i++ {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(DeviceUserCodeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func generateDeviceCode() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// ensureDeviceAuthTable creates the pairing table on first use so fresh,
// migrated and minimal test databases all work.
func (s *Service) ensureDeviceAuthTable() error {
	if s == nil || s.db == nil {
		return errors.New("database unavailable")
	}
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS device_authorizations (
		device_code_hash TEXT PRIMARY KEY,
		user_code_hash TEXT NOT NULL UNIQUE,
		device_name TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		user_id INTEGER NULL,
		approved_at INTEGER NULL,
		denied_at INTEGER NULL,
		consumed_at INTEGER NULL
	)`); err != nil {
		return err
	}
	_, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_device_authorizations_expires_at ON device_authorizations(expires_at)`)
	return err
}

// cleanupDeviceAuthorizations removes long-expired and old terminal rows.
// Rows are retained for 24h after expiry so polling can still report
// expired_token and the approval page can show a meaningful state.
func (s *Service) cleanupDeviceAuthorizations(now int64) {
	if s == nil || s.db == nil {
		return
	}
	cutoff := now - int64(deviceCodeCleanupRetention/time.Second)
	_, _ = s.db.Exec(`DELETE FROM device_authorizations
		WHERE expires_at < ? OR (created_at < ? AND (consumed_at IS NOT NULL OR denied_at IS NOT NULL))`, cutoff, cutoff)
}

func trimRateHits(hits []int64, cutoff int64) []int64 {
	n := 0
	for _, ts := range hits {
		if ts > cutoff {
			hits[n] = ts
			n++
		}
	}
	return hits[:n]
}

func (s *Service) deviceStartAllowed(ip string, now int64) bool {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.deviceStarts == nil {
		s.deviceStarts = make(map[string][]int64)
	}
	hourKey := "h:" + ip
	minKey := "m:" + ip
	hourHits := trimRateHits(s.deviceStarts[hourKey], now-int64((time.Hour)/time.Second))
	minHits := trimRateHits(s.deviceStarts[minKey], now-60)
	if len(hourHits) >= deviceStartPerHour || len(minHits) >= deviceStartBurstPerMin {
		s.deviceStarts[hourKey] = hourHits
		s.deviceStarts[minKey] = minHits
		return false
	}
	s.deviceStarts[hourKey] = append(hourHits, now)
	s.deviceStarts[minKey] = append(minHits, now)
	return true
}

func (s *Service) devicePollAllowed(ip string, now int64) bool {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.devicePolls == nil {
		s.devicePolls = make(map[string][]int64)
	}
	hits := trimRateHits(s.devicePolls[ip], now-60)
	if len(hits) >= devicePollPerMin {
		s.devicePolls[ip] = hits
		return false
	}
	s.devicePolls[ip] = append(hits, now)
	return true
}

func (s *Service) deviceApproveBlocked(key string, now int64) bool {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.deviceApproveFails == nil {
		return false
	}
	hits := trimRateHits(s.deviceApproveFails[key], now-int64(deviceApproveWindow/time.Second))
	s.deviceApproveFails[key] = hits
	return len(hits) >= deviceApproveFailures
}

func (s *Service) recordDeviceApproveFailure(key string, now int64) {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.deviceApproveFails == nil {
		s.deviceApproveFails = make(map[string][]int64)
	}
	hits := trimRateHits(s.deviceApproveFails[key], now-int64(deviceApproveWindow/time.Second))
	s.deviceApproveFails[key] = append(hits, now)
}

func (s *Service) clearDeviceApproveFailures(key string) {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	delete(s.deviceApproveFails, key)
}

func (s *Service) devicePollTooFast(deviceHash string, now int64) bool {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.deviceLastPoll == nil {
		s.deviceLastPoll = make(map[string]int64)
	}
	if last, ok := s.deviceLastPoll[deviceHash]; ok && now-last < DevicePollInterval {
		s.deviceLastPoll[deviceHash] = now
		return true
	}
	s.deviceLastPoll[deviceHash] = now
	return false
}

// rawRequestIP returns the client address used for rate limiting and the
// approval-page audit line. Gin's ClientIP honours the configured proxy
// headers and falls back to the peer address when none are present.
func rawRequestIP(c *gin.Context) string {
	if ip := strings.TrimSpace(c.ClientIP()); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(c.Request.RemoteAddr)
}

func firstForwardedValue(c *gin.Context, header string) string {
	raw := c.GetHeader(header)
	if raw == "" {
		return ""
	}
	part := strings.TrimSpace(strings.Split(raw, ",")[0])
	return part
}

// deviceBaseURL derives the instance origin from the request, honouring the
// reverse proxy's forwarded scheme/host.
func deviceBaseURL(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if proto := strings.ToLower(firstForwardedValue(c, "X-Forwarded-Proto")); proto == "http" || proto == "https" {
		scheme = proto
	}
	host := firstForwardedValue(c, "X-Forwarded-Host")
	if host == "" {
		host = c.Request.Host
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

func (s *Service) startDeviceAuthorization(baseURL, ip, deviceName string) (*DeviceStart, error) {
	if err := s.ensureDeviceAuthTable(); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	s.cleanupDeviceAuthorizations(now)

	deviceCode, err := generateDeviceCode()
	if err != nil {
		return nil, err
	}
	deviceHash := hashDeviceSecret(deviceCode)
	expiresAt := now + int64(DeviceCodeTTL/time.Second)

	var userCode string
	var inserted bool
	for attempt := 0; attempt < 3; attempt++ {
		code, err := generateDeviceUserCode()
		if err != nil {
			return nil, err
		}
		userCode = code
		_, err = s.db.Exec(`INSERT INTO device_authorizations
			(device_code_hash, user_code_hash, device_name, ip, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			deviceHash, hashDeviceSecret(code), truncateRunes(deviceName, 200), truncateRunes(ip, 100), now, expiresAt)
		if err == nil {
			inserted = true
			break
		}
		if !strings.Contains(strings.ToUpper(err.Error()), "UNIQUE") {
			return nil, err
		}
	}
	if !inserted {
		return nil, errors.New("could not allocate a unique device code")
	}

	verificationURI := strings.TrimRight(baseURL, "/") + "/auth/device"
	return &DeviceStart{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?code=" + url.QueryEscape(userCode),
		ExpiresIn:               int(DeviceCodeTTL / time.Second),
		Interval:                DevicePollInterval,
	}, nil
}

// HandleDeviceStart handles POST /auth/device/start. Public JSON endpoint.
func (s *Service) HandleDeviceStart(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	now := time.Now().Unix()
	ip := rawRequestIP(c)
	if !s.deviceStartAllowed(ip, now) {
		c.Header("Retry-After", "60")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limit_exceeded", "error_description": "Too many device login requests"})
		s.audit(c, audit.Entry{
			ActorType: "device", AuthMethod: "device", Action: "auth.device.start", EntityType: "device",
			Summary: "device pairing start rate limited", Metadata: audit.Meta("reason", "rate_limited"),
			Outcome: audit.OutcomeDenied,
		})
		return
	}

	var input struct {
		DeviceName string `json:"device_name"`
	}
	if c.Request.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<16))
		if err := dec.Decode(&input); err != nil && !errors.Is(err, io.EOF) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request", "error_description": "Invalid JSON body"})
			return
		}
	}
	deviceName := strings.TrimSpace(input.DeviceName)
	if deviceName == "" {
		deviceName = strings.TrimSpace(c.GetHeader("User-Agent"))
	}
	if deviceName == "" {
		deviceName = c.Request.Host
	}

	start, err := s.startDeviceAuthorization(deviceBaseURL(c), ip, deviceName)
	if err != nil {
		httpx.ServerError(c, err)
		s.audit(c, audit.Entry{
			ActorType: "device", ActorUsername: deviceName, AuthMethod: "device", Action: "auth.device.start",
			EntityType: "device", Summary: "device pairing start failed for '" + deviceName + "'",
			Metadata: audit.Meta("device_name", deviceName, "reason", "store_failed"),
			Outcome:  audit.OutcomeFailure,
		})
		return
	}
	c.JSON(http.StatusOK, start)
	s.audit(c, audit.Entry{
		ActorType: "device", ActorUsername: deviceName, AuthMethod: "device", Action: "auth.device.start",
		EntityType: "device", Summary: "device '" + deviceName + "' requested pairing",
		Metadata: audit.Meta("device_name", deviceName, "expires_in", start.ExpiresIn),
		Outcome:  audit.OutcomeSuccess,
	})
}

type deviceAuthRow struct {
	userID     sql.NullInt64
	approvedAt sql.NullInt64
	deniedAt   sql.NullInt64
	consumedAt sql.NullInt64
	expiresAt  int64
	deviceName string
	ip         string
	createdAt  int64
}

func (s *Service) loadDeviceRowByHash(column, hash string) (*deviceAuthRow, error) {
	if column != "device_code_hash" && column != "user_code_hash" {
		return nil, errors.New("invalid column")
	}
	var row deviceAuthRow
	err := s.db.QueryRow(`SELECT user_id, approved_at, denied_at, consumed_at, expires_at, device_name, ip, created_at
		FROM device_authorizations WHERE `+column+` = ?`, hash).
		Scan(&row.userID, &row.approvedAt, &row.deniedAt, &row.consumedAt, &row.expiresAt, &row.deviceName, &row.ip, &row.createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *deviceAuthRow) state(now int64) string {
	if r == nil {
		return "invalid"
	}
	if r.consumedAt.Valid {
		return "consumed"
	}
	if r.expiresAt <= now {
		return "expired"
	}
	if r.deniedAt.Valid {
		return "denied"
	}
	if r.approvedAt.Valid && r.userID.Valid {
		return "approved"
	}
	return "pending"
}

// HandleDevicePoll handles POST /auth/device/poll. Public JSON endpoint.
func (s *Service) HandleDevicePoll(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	now := time.Now().Unix()
	ip := rawRequestIP(c)
	if !s.devicePollAllowed(ip, now) {
		c.Header("Retry-After", "60")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "rate_limit_exceeded", "error_description": "Too many poll requests"})
		s.audit(c, audit.Entry{
			ActorType: "device", AuthMethod: "device", Action: "auth.device.poll.failure", EntityType: "device",
			Summary: "device pairing poll rate limited", Metadata: audit.Meta("reason", "rate_limited"),
			Outcome: audit.OutcomeDenied,
		})
		return
	}

	var input struct {
		DeviceCode string `json:"device_code"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || strings.TrimSpace(input.DeviceCode) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant", "error_description": "Unknown device code"})
		return
	}
	if err := s.ensureDeviceAuthTable(); err != nil {
		httpx.ServerError(c, err)
		return
	}
	s.cleanupDeviceAuthorizations(now)

	hash := hashDeviceSecret(strings.TrimSpace(input.DeviceCode))
	row, err := s.loadDeviceRowByHash("device_code_hash", hash)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if row == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant", "error_description": "Unknown or expired device code"})
		s.audit(c, audit.Entry{
			ActorType: "device", AuthMethod: "device", Action: "auth.device.poll.failure", EntityType: "device",
			Summary: "device pairing poll with unknown code", Metadata: audit.Meta("reason", "unknown_code"),
			Outcome: audit.OutcomeFailure,
		})
		return
	}

	switch row.state(now) {
	case "consumed":
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
		s.audit(c, audit.Entry{ActorType: "device", AuthMethod: "device", Action: "auth.device.poll.failure", EntityType: "device", Summary: "device pairing poll with consumed code", Metadata: audit.Meta("device_name", row.deviceName, "reason", "consumed"), Outcome: audit.OutcomeFailure})
		return
	case "expired":
		c.JSON(http.StatusBadRequest, gin.H{"error": "expired_token"})
		s.audit(c, audit.Entry{ActorType: "device", AuthMethod: "device", Action: "auth.device.poll.failure", EntityType: "device", Summary: "device pairing poll with expired code", Metadata: audit.Meta("device_name", row.deviceName, "reason", "expired"), Outcome: audit.OutcomeFailure})
		return
	case "denied":
		c.JSON(http.StatusBadRequest, gin.H{"error": "access_denied"})
		s.audit(c, audit.Entry{ActorType: "device", AuthMethod: "device", Action: "auth.device.poll.failure", EntityType: "device", Summary: "device pairing poll denied by account holder", Metadata: audit.Meta("device_name", row.deviceName, "reason", "denied"), Outcome: audit.OutcomeDenied})
		return
	case "pending":
		if s.devicePollTooFast(hash, now) {
			c.Header("Retry-After", "5")
			c.JSON(http.StatusBadRequest, gin.H{"error": "slow_down", "error_description": "Polling too frequently"})
			return
		}
		c.Header("Retry-After", "2")
		c.JSON(http.StatusBadRequest, gin.H{"error": "authorization_pending", "error_description": "Waiting for approval"})
		return
	case "approved":
		// Continue to the atomic consume below.
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
		return
	}

	res, err := s.db.Exec(`UPDATE device_authorizations SET consumed_at = ?
		WHERE device_code_hash = ? AND user_id IS NOT NULL AND approved_at IS NOT NULL
		  AND denied_at IS NULL AND consumed_at IS NULL AND expires_at > ?`, now, hash, now)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	affected, err := res.RowsAffected()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if affected != 1 {
		// Consuming failed because another request changed the row; inspect it
		// to return the most accurate OAuth-style error.
		fresh, loadErr := s.loadDeviceRowByHash("device_code_hash", hash)
		if loadErr != nil {
			httpx.ServerError(c, loadErr)
			return
		}
		if fresh == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
			return
		}
		switch fresh.state(time.Now().Unix()) {
		case "consumed":
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
		case "expired":
			c.JSON(http.StatusBadRequest, gin.H{"error": "expired_token"})
		case "denied":
			c.JSON(http.StatusBadRequest, gin.H{"error": "access_denied"})
		case "pending":
			c.Header("Retry-After", "2")
			c.JSON(http.StatusBadRequest, gin.H{"error": "authorization_pending", "error_description": "Waiting for approval"})
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
		}
		return
	}

	userID := row.userID.Int64
	user, ok := s.lookupDeviceUser(userID)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "access_denied"})
		return
	}
	if s.sessions == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create session"})
		return
	}
	sessionID, err := GenerateSessionID()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	csrf := oidcCSRFToken(sessionID)
	s.sessions.Set(sessionID, SessionInfo{UserID: userID, ExpiresAt: s.sessionExpiry()})
	s.sessions.SetCSRF(sessionID, csrf)
	s.setSessionCookie(c, sessionID, s.sessionMaxAge())

	c.JSON(http.StatusOK, gin.H{
		"session":     sessionID,
		"token":       sessionID,
		"token_type":  "Cookie",
		"cookie_name": "session",
		"csrf":        csrf,
		"expires_in":  s.sessionMaxAge(),
		"user":        user,
	})
	actorType := "user"
	if user.Role == "admin" {
		actorType = "admin"
	}
	s.audit(c, audit.Entry{
		ActorType: actorType, ActorID: strconv.FormatInt(user.ID, 10), ActorUsername: user.Name, ActorRole: user.Role,
		AuthMethod: "device", Action: "auth.device.login", EntityType: "device",
		Summary:  user.Name + " signed in via device pairing (" + row.deviceName + ")",
		Metadata: audit.Meta("device_name", row.deviceName, "username", user.Username, "role", user.Role),
		Outcome:  audit.OutcomeSuccess,
	})
}

func (s *Service) lookupDeviceUser(userID int64) (DeviceUser, bool) {
	if userID == 0 {
		u := DeviceUser{ID: 0, Name: "Admin", Role: "admin"}
		var username string
		_ = s.db.QueryRow("SELECT username FROM admin_users ORDER BY id LIMIT 1").Scan(&username)
		u.Username = username
		return u, true
	}
	var username, displayName, email string
	var isAdmin int
	err := s.db.QueryRow(`SELECT COALESCE(username,''), COALESCE(display_name,''), COALESCE(email,''), COALESCE(is_admin,0)
		FROM users WHERE id = ?`, userID).Scan(&username, &displayName, &email, &isAdmin)
	if err != nil {
		// Minimal schemas may lack is_admin/email/display_name.
		err = s.db.QueryRow(`SELECT COALESCE(username,'') FROM users WHERE id = ?`, userID).Scan(&username)
		if err != nil {
			return DeviceUser{}, false
		}
		displayName, email, isAdmin = "", "", 0
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = username
	}
	role := "user"
	if isAdmin == 1 {
		role = "admin"
	}
	return DeviceUser{ID: userID, Name: name, Username: username, Email: email, Role: role}, true
}

// signedInDeviceApprover returns the session user for browser approval.
func (s *Service) signedInDeviceApprover(c *gin.Context) (CurrentUser, string, bool) {
	if s.sessions == nil {
		return CurrentUser{}, "", false
	}
	cookie, err := c.Cookie("session")
	if err != nil || cookie == "" {
		return CurrentUser{}, "", false
	}
	sess, ok := s.sessions.Get(cookie)
	if !ok || time.Now().Unix() > sess.ExpiresAt {
		return CurrentUser{}, "", false
	}
	if sess.UserID != 0 {
		var exists int
		if err := s.db.QueryRow("SELECT 1 FROM users WHERE id = ?", sess.UserID).Scan(&exists); err != nil {
			return CurrentUser{}, "", false
		}
	}
	return s.resolveSessionUser(sess.UserID), cookie, true
}

func (s *Service) deviceCSRFToken(sessionID string) string {
	if token, ok := s.sessions.GetCSRF(sessionID); ok && token != "" {
		return token
	}
	token := oidcCSRFToken(sessionID)
	s.sessions.SetCSRF(sessionID, token)
	return token
}

func constantTimeTokenEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

type devicePageData struct {
	State      string
	Code       string
	DeviceName string
	IP         string
	CreatedAt  string
	ExpiresAt  string
	Message    string
	CSRF       string
	User       string
}

var devicePageTemplate = template.Must(template.New("device").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>Approve device sign-in · TRACES</title>
<style>
:root { color-scheme: light dark; }
body { font-family: system-ui, -apple-system, Segoe UI, Roboto, sans-serif; margin: 0; background: #faf7f2; color: #1f1a17; }
main { max-width: 440px; margin: 48px auto; padding: 24px; background: #fff; border: 1px solid #e6ddd2; border-radius: 14px; box-shadow: 0 6px 24px rgba(0,0,0,.06); }
h1 { font-size: 1.4rem; margin-top: 0; }
p { line-height: 1.5; }
.muted { color: #6f6258; font-size: .92rem; }
.code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 2rem; letter-spacing: .18em; text-align: center; padding: 12px; background: #f4eee6; border-radius: 10px; }
label { display: block; font-weight: 600; margin-bottom: 6px; }
input[type=text] { width: 100%; box-sizing: border-box; padding: 12px; font-size: 1.2rem; letter-spacing: .12em; text-transform: uppercase; border: 1px solid #cfc3b5; border-radius: 8px; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
form { margin-top: 16px; }
button { width: 100%; padding: 12px 16px; border-radius: 8px; font-size: 1rem; font-weight: 600; cursor: pointer; border: 1px solid transparent; }
button.approve { background: #b5452b; color: #fff; }
button.deny { background: transparent; color: #6f2a1b; border-color: #b5452b; }
.warn { background: #fff4e5; border: 1px solid #f0c27a; padding: 12px; border-radius: 8px; font-size: .92rem; }
.error { background: #fdecea; border: 1px solid #e7a6a0; padding: 12px; border-radius: 8px; }
dl { display: grid; grid-template-columns: auto 1fr; gap: 4px 12px; font-size: .92rem; }
dt { color: #6f6258; }
dd { margin: 0; word-break: break-word; }
a { color: #b5452b; }
@media (prefers-color-scheme: dark) {
  body { background: #171310; color: #f4eee6; }
  main { background: #211b17; border-color: #3a2f27; }
  input[type=text] { background: #171310; color: #f4eee6; border-color: #4a3c32; }
  .code { background: #2c231d; }
  .muted, dt { color: #bfafa0; }
}
</style>
</head>
<body>
<main>
<h1>Approve device sign-in</h1>
{{if eq .State "pending"}}
  <p class="muted">A device is asking to sign in to TRACES as <strong>{{.User}}</strong>. Check the code matches the one shown on that device.</p>
  <div class="code">{{.Code}}</div>
  <dl>
    <dt>Device</dt><dd>{{.DeviceName}}</dd>
    {{if .IP}}<dt>Requested from</dt><dd>{{.IP}}</dd>{{end}}
    {{if .CreatedAt}}<dt>Started</dt><dd>{{.CreatedAt}}</dd>{{end}}
    {{if .ExpiresAt}}<dt>Expires</dt><dd>{{.ExpiresAt}}</dd>{{end}}
  </dl>
  <p class="warn">Only approve if you started this sign-in from your own device. Approving gives that device full access to your account.</p>
  <form method="post" action="/auth/device/approve">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <label for="approve-code">Sign-in code</label>
    <input id="approve-code" type="text" name="code" maxlength="9" autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="ABC123" value="{{.Code}}" required>
    <button class="approve" type="submit">Approve sign-in</button>
  </form>
  <form method="post" action="/auth/device/deny">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <label for="deny-code">Sign-in code</label>
    <input id="deny-code" type="text" name="code" maxlength="9" autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="ABC123" value="{{.Code}}" required>
    <button class="deny" type="submit">Deny</button>
  </form>
{{else if eq .State "approved"}}
  <p>You approved this device. Return to the device and continue; you can close this tab.</p>
  {{if .Code}}<div class="code">{{.Code}}</div>{{end}}
{{else if eq .State "denied"}}
  <p>This sign-in request was denied. The device will not be signed in.</p>
  <p class="muted">You can close this tab.</p>
{{else if eq .State "expired"}}
  <p class="error">This sign-in request has expired. Start again from the device to get a new code.</p>
{{else if eq .State "invalid"}}
  <p class="error">{{if .Message}}{{.Message}}{{else}}That sign-in code is not valid. Check the six characters shown on your device and try again.{{end}}</p>
  <form method="post" action="/auth/device/approve">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <label for="approve-code">Sign-in code</label>
    <input id="approve-code" type="text" name="code" maxlength="9" autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="ABC123" value="{{.Code}}" required>
    <button class="approve" type="submit">Approve sign-in</button>
  </form>
  <form method="post" action="/auth/device/deny">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <label for="deny-code">Sign-in code</label>
    <input id="deny-code" type="text" name="code" maxlength="9" autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="ABC123" value="{{.Code}}" required>
    <button class="deny" type="submit">Deny</button>
  </form>
{{else}}
  <p class="muted">Enter the six-character code shown on the device you want to sign in. Signed in as <strong>{{.User}}</strong>.</p>
  <form method="post" action="/auth/device/approve">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <label for="approve-code">Sign-in code</label>
    <input id="approve-code" type="text" name="code" maxlength="9" autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="ABC123" value="{{.Code}}" required>
    <button class="approve" type="submit">Approve sign-in</button>
  </form>
  <form method="post" action="/auth/device/deny">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <label for="deny-code">Sign-in code</label>
    <input id="deny-code" type="text" name="code" maxlength="9" autocomplete="off" autocapitalize="characters" spellcheck="false" placeholder="ABC123" value="{{.Code}}" required>
    <button class="deny" type="submit">Deny</button>
  </form>
{{end}}
<p class="muted"><a href="/admin.html">Back to TRACES</a></p>
</main>
</body>
</html>`))

func (s *Service) renderDevicePage(c *gin.Context, status int, data devicePageData) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	if err := devicePageTemplate.Execute(&buf, data); err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.Data(status, "text/html; charset=utf-8", buf.Bytes())
}

func formatDeviceTime(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04 UTC")
}

// HandleDevicePage handles GET /auth/device. It requires an existing signed-in
// browser session and shows manual code entry plus approval/denial forms.
func (s *Service) HandleDevicePage(c *gin.Context) {
	user, cookie, ok := s.signedInDeviceApprover(c)
	if !ok {
		next := c.Request.URL.RequestURI()
		c.Redirect(http.StatusSeeOther, "/login.html?next="+url.QueryEscape(next))
		return
	}

	data := devicePageData{CSRF: s.deviceCSRFToken(cookie), User: user.Name}
	rawCode := strings.TrimSpace(c.Query("code"))
	statusParam := strings.TrimSpace(c.Query("status"))

	if rawCode == "" {
		switch statusParam {
		case "approved":
			data.State = "approved"
		case "denied":
			data.State = "denied"
		case "expired":
			data.State = "expired"
		case "invalid":
			data.State = "invalid"
		default:
			data.State = "enter"
		}
		s.renderDevicePage(c, http.StatusOK, data)
		return
	}

	code, valid := NormalizeDeviceUserCode(rawCode)
	if !valid {
		data.State = "invalid"
		data.Code = truncateRunes(rawCode, 9)
		data.Message = "That sign-in code is not valid. Enter the six characters shown on your device."
		s.renderDevicePage(c, http.StatusBadRequest, data)
		return
	}
	data.Code = code
	if err := s.ensureDeviceAuthTable(); err != nil {
		httpx.ServerError(c, err)
		return
	}
	now := time.Now().Unix()
	s.cleanupDeviceAuthorizations(now)
	row, err := s.loadDeviceRowByHash("user_code_hash", hashDeviceSecret(code))
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if row == nil {
		data.State = "invalid"
		data.Message = "That sign-in code is not valid. Start again from the device and check the code."
		s.renderDevicePage(c, http.StatusBadRequest, data)
		return
	}
	data.DeviceName = row.deviceName
	if data.DeviceName == "" {
		data.DeviceName = "Unknown device"
	}
	data.IP = row.ip
	data.CreatedAt = formatDeviceTime(row.createdAt)
	data.ExpiresAt = formatDeviceTime(row.expiresAt)
	switch row.state(now) {
	case "approved", "consumed":
		data.State = "approved"
		s.renderDevicePage(c, http.StatusOK, data)
	case "denied":
		data.State = "denied"
		s.renderDevicePage(c, http.StatusOK, data)
	case "expired":
		data.State = "expired"
		s.renderDevicePage(c, http.StatusOK, data)
	default:
		data.State = "pending"
		s.renderDevicePage(c, http.StatusOK, data)
	}
}

func (s *Service) parseAndValidateDeviceForm(c *gin.Context, cookie string) (string, bool) {
	if err := c.Request.ParseForm(); err != nil {
		return "", false
	}
	token := c.PostForm("csrf_token")
	if token == "" {
		token = c.GetHeader("X-CSRF-Token")
	}
	stored := s.deviceCSRFToken(cookie)
	if token == "" || !constantTimeTokenEqual(token, stored) {
		return "", false
	}
	return strings.TrimSpace(c.PostForm("code")), true
}

// HandleDeviceApprove handles POST /auth/device/approve.
func (s *Service) HandleDeviceApprove(c *gin.Context) {
	user, cookie, ok := s.signedInDeviceApprover(c)
	if !ok {
		c.String(http.StatusUnauthorized, "Sign in required")
		s.audit(c, audit.Entry{
			ActorType: "anonymous", AuthMethod: "none", Action: "auth.device.approve.failure",
			EntityType: "device", Summary: "unauthenticated device approval attempt",
			Metadata: audit.Meta("reason", "not_signed_in"), Outcome: audit.OutcomeDenied,
		})
		return
	}
	rawCode, csrfOK := s.parseAndValidateDeviceForm(c, cookie)
	if !csrfOK {
		c.String(http.StatusForbidden, "Invalid CSRF token")
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.approve.failure", EntityType: "device",
			Summary:  user.Name + " failed device approval (invalid CSRF token)",
			Metadata: audit.Meta("reason", "invalid_csrf"), Outcome: audit.OutcomeDenied,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	now := time.Now().Unix()
	rateKey := fmt.Sprintf("u%d|%s", user.ID, rawRequestIP(c))
	if s.deviceApproveBlocked(rateKey, now) {
		c.Header("Retry-After", "900")
		data := devicePageData{State: "invalid", CSRF: s.deviceCSRFToken(cookie), User: user.Name, Message: "Too many failed approval attempts. Try again later."}
		s.renderDevicePage(c, http.StatusTooManyRequests, data)
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.approve.failure", EntityType: "device",
			Summary:  user.Name + " device approval rate limited",
			Metadata: audit.Meta("reason", "rate_limited"), Outcome: audit.OutcomeDenied,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	fail := func(state string, status int, message string) {
		s.recordDeviceApproveFailure(rateKey, now)
		data := devicePageData{State: state, Code: truncateRunes(rawCode, 9), CSRF: s.deviceCSRFToken(cookie), User: user.Name, Message: message}
		s.renderDevicePage(c, status, data)
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.approve.failure", EntityType: "device",
			Summary:  user.Name + " failed device approval (" + state + ")",
			Metadata: audit.Meta("reason", state, "detail", message), Outcome: audit.OutcomeFailure,
		}, user, "session")
		entry.HTTPStatus = status
		s.audit(c, entry)
	}
	code, valid := NormalizeDeviceUserCode(rawCode)
	if !valid {
		fail("invalid", http.StatusBadRequest, "That sign-in code is not valid. Enter the six characters shown on your device.")
		return
	}
	if err := s.ensureDeviceAuthTable(); err != nil {
		httpx.ServerError(c, err)
		return
	}
	s.cleanupDeviceAuthorizations(now)
	codeHash := hashDeviceSecret(code)
	res, err := s.db.Exec(`UPDATE device_authorizations SET user_id = ?, approved_at = ?
		WHERE user_code_hash = ? AND user_id IS NULL AND approved_at IS NULL
		  AND denied_at IS NULL AND consumed_at IS NULL AND expires_at > ?`, user.ID, now, codeHash, now)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	affected, err := res.RowsAffected()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if affected == 1 {
		s.clearDeviceApproveFailures(rateKey)
		c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=approved")
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.approve", EntityType: "device",
			Summary:  user.Name + " approved a device sign-in request",
			Metadata: audit.Meta("device_name", "unknown"), Outcome: audit.OutcomeSuccess,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	row, err := s.loadDeviceRowByHash("user_code_hash", codeHash)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if row == nil {
		fail("invalid", http.StatusBadRequest, "That sign-in code is not valid.")
		return
	}
	// Idempotent repeat approval by the same user while still valid.
	if row.userID.Valid && row.userID.Int64 == user.ID && row.approvedAt.Valid && !row.deniedAt.Valid {
		s.clearDeviceApproveFailures(rateKey)
		c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=approved")
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.approve", EntityType: "device",
			Summary:  user.Name + " re-confirmed an already approved device sign-in",
			Metadata: audit.Meta("device_name", row.deviceName, "repeat", true), Outcome: audit.OutcomeSuccess,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	switch row.state(now) {
	case "expired":
		fail("expired", http.StatusBadRequest, "This sign-in request has expired. Start again from the device.")
	case "consumed":
		fail("invalid", http.StatusBadRequest, "This sign-in request has already been used.")
	case "denied":
		fail("invalid", http.StatusBadRequest, "This sign-in request was denied.")
	case "approved":
		fail("invalid", http.StatusBadRequest, "This sign-in request was already approved by another account.")
	default:
		fail("invalid", http.StatusBadRequest, "This sign-in request is no longer valid.")
	}
}

// HandleDeviceDeny handles POST /auth/device/deny.
func (s *Service) HandleDeviceDeny(c *gin.Context) {
	user, cookie, ok := s.signedInDeviceApprover(c)
	if !ok {
		c.String(http.StatusUnauthorized, "Sign in required")
		s.audit(c, audit.Entry{
			ActorType: "anonymous", AuthMethod: "none", Action: "auth.device.deny.failure",
			EntityType: "device", Summary: "unauthenticated device deny attempt",
			Metadata: audit.Meta("reason", "not_signed_in"), Outcome: audit.OutcomeDenied,
		})
		return
	}
	rawCode, csrfOK := s.parseAndValidateDeviceForm(c, cookie)
	if !csrfOK {
		c.String(http.StatusForbidden, "Invalid CSRF token")
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.deny.failure", EntityType: "device",
			Summary:  user.Name + " failed device deny (invalid CSRF token)",
			Metadata: audit.Meta("reason", "invalid_csrf"), Outcome: audit.OutcomeDenied,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	code, valid := NormalizeDeviceUserCode(rawCode)
	if !valid {
		data := devicePageData{State: "invalid", Code: truncateRunes(rawCode, 9), CSRF: s.deviceCSRFToken(cookie), User: user.Name, Message: "That sign-in code is not valid."}
		s.renderDevicePage(c, http.StatusBadRequest, data)
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.deny.failure", EntityType: "device",
			Summary:  user.Name + " failed device deny (invalid code)",
			Metadata: audit.Meta("reason", "invalid_code"), Outcome: audit.OutcomeFailure,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	if err := s.ensureDeviceAuthTable(); err != nil {
		httpx.ServerError(c, err)
		return
	}
	now := time.Now().Unix()
	s.cleanupDeviceAuthorizations(now)
	codeHash := hashDeviceSecret(code)
	res, err := s.db.Exec(`UPDATE device_authorizations SET denied_at = ?
		WHERE user_code_hash = ? AND approved_at IS NULL AND consumed_at IS NULL AND denied_at IS NULL`, now, codeHash)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	affected, err := res.RowsAffected()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if affected == 0 {
		row, loadErr := s.loadDeviceRowByHash("user_code_hash", codeHash)
		if loadErr != nil {
			httpx.ServerError(c, loadErr)
			return
		}
		if row != nil && row.deniedAt.Valid && !row.approvedAt.Valid && !row.consumedAt.Valid {
			c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=denied")
			entry := withCurrentUser(audit.Entry{
				Action: "auth.device.deny", EntityType: "device",
				Summary:  user.Name + " re-confirmed denial of a device sign-in request",
				Metadata: audit.Meta("repeat", true), Outcome: audit.OutcomeSuccess,
			}, user, "session")
			s.audit(c, entry)
			return
		}
		data := devicePageData{State: "invalid", Code: code, CSRF: s.deviceCSRFToken(cookie), User: user.Name, Message: "This sign-in request can no longer be denied."}
		s.renderDevicePage(c, http.StatusBadRequest, data)
		entry := withCurrentUser(audit.Entry{
			Action: "auth.device.deny.failure", EntityType: "device",
			Summary:  user.Name + " could not deny device sign-in request",
			Metadata: audit.Meta("reason", "not_deniable"), Outcome: audit.OutcomeFailure,
		}, user, "session")
		s.audit(c, entry)
		return
	}
	c.Redirect(http.StatusSeeOther, "/auth/device?code="+url.QueryEscape(code)+"&status=denied")
	entry := withCurrentUser(audit.Entry{
		Action: "auth.device.deny", EntityType: "device",
		Summary:  user.Name + " denied a device sign-in request",
		Metadata: audit.Meta("device_name", "unknown"), Outcome: audit.OutcomeSuccess,
	}, user, "session")
	s.audit(c, entry)
}
