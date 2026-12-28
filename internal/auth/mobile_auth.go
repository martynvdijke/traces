package auth

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traces/internal/audit"
	"traces/internal/httpx"
)

const (
	// mobileAuthCodeTTL bounds how long the app has to redeem the one-time
	// handoff code after returning from the system browser.
	mobileAuthCodeTTL = 2 * time.Minute
	// mobileAuthCallbackURL is registered as a custom scheme in the Android app.
	mobileAuthCallbackURL = "traces://auth"
)

var (
	errMobileCodeInvalid  = errors.New("invalid mobile auth code")
	errMobileUserInactive = errors.New("inactive user")
)

func hashMobileAuthCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// ensureMobileAuthCodesTable creates the handoff-code table on first use so it
// works for fresh, migrated and minimal test databases alike.
func (s *Service) ensureMobileAuthCodesTable() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS mobile_auth_codes (
		code_hash TEXT PRIMARY KEY,
		user_id INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		used_at INTEGER
	)`)
	return err
}

// createMobileAuthCode issues a one-time code for userID. Only its SHA-256
// hash is persisted; the raw code is returned to the callback redirect.
func (s *Service) createMobileAuthCode(userID int64) (string, error) {
	if err := s.ensureMobileAuthCodesTable(); err != nil {
		return "", err
	}
	code, err := oidcRandomURLSafe(32)
	if err != nil {
		return "", err
	}
	now := time.Now().Unix()
	// Opportunistic cleanup; failure must not block a login.
	_, _ = s.db.Exec("DELETE FROM mobile_auth_codes WHERE expires_at < ?", now)
	_, err = s.db.Exec(`INSERT INTO mobile_auth_codes (code_hash, user_id, created_at, expires_at)
		VALUES (?, ?, ?, ?)`,
		hashMobileAuthCode(code), userID, now, now+int64(mobileAuthCodeTTL/time.Second))
	if err != nil {
		return "", err
	}
	return code, nil
}

// consumeMobileAuthCode atomically marks an unused, unexpired code as used and
// returns its user id. The conditional UPDATE makes redemption single-use even
// when two exchange requests race.
func (s *Service) consumeMobileAuthCode(code string) (int64, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return 0, errMobileCodeInvalid
	}
	if err := s.ensureMobileAuthCodesTable(); err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	hash := hashMobileAuthCode(code)
	res, err := s.db.Exec(`UPDATE mobile_auth_codes SET used_at = ?
		WHERE code_hash = ? AND used_at IS NULL AND expires_at > ?`, now, hash, now)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != 1 {
		return 0, errMobileCodeInvalid
	}
	var userID int64
	if err := s.db.QueryRow("SELECT user_id FROM mobile_auth_codes WHERE code_hash = ?", hash).Scan(&userID); err != nil {
		return 0, errMobileCodeInvalid
	}
	var exists int
	if err := s.db.QueryRow("SELECT 1 FROM users WHERE id = ?", userID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errMobileUserInactive
		}
		return 0, err
	}
	return userID, nil
}

// HandleMobileAuthExchange trades a one-time OIDC handoff code for a normal
// session. It is unauthenticated: possession of the code is proof of login.
func (s *Service) HandleMobileAuthExchange(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	exchangeFail := func(reason string, status int, outcome string) {
		s.audit(c, audit.Entry{
			ActorType: "device", AuthMethod: "oidc", Action: "auth.mobile.exchange.failure",
			EntityType: "user", Summary: "mobile sign-in exchange failed (" + reason + ")",
			Metadata: audit.Meta("reason", reason), Outcome: outcome,
		})
	}
	var input struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || strings.TrimSpace(input.Code) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Code required"})
		exchangeFail("missing_code", http.StatusBadRequest, audit.OutcomeFailure)
		return
	}
	userID, err := s.consumeMobileAuthCode(input.Code)
	if err != nil {
		switch {
		case errors.Is(err, errMobileUserInactive):
			c.JSON(http.StatusForbidden, gin.H{"error": "Account is not active"})
			exchangeFail("account_inactive", http.StatusForbidden, audit.OutcomeDenied)
		case errors.Is(err, errMobileCodeInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid or expired code"})
			exchangeFail("invalid_or_expired_code", http.StatusBadRequest, audit.OutcomeFailure)
		default:
			httpx.ServerError(c, err)
			exchangeFail("server_error", http.StatusInternalServerError, audit.OutcomeFailure)
		}
		return
	}
	if s.sessions == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create session"})
		exchangeFail("session_unavailable", http.StatusInternalServerError, audit.OutcomeFailure)
		return
	}
	sessionID, err := GenerateSessionID()
	if err != nil {
		httpx.ServerError(c, err)
		exchangeFail("session_failed", http.StatusInternalServerError, audit.OutcomeFailure)
		return
	}
	s.sessions.Set(sessionID, SessionInfo{UserID: userID, ExpiresAt: s.sessionExpiry()})
	s.sessions.SetCSRF(sessionID, oidcCSRFToken(sessionID))
	s.setSessionCookie(c, sessionID, s.sessionMaxAge())
	c.JSON(http.StatusOK, gin.H{"session": sessionID})

	var name, username string
	var isAdmin int
	_ = s.db.QueryRow("SELECT COALESCE(NULLIF(display_name,''), username, ''), COALESCE(username, ''), COALESCE(is_admin, 0) FROM users WHERE id = ?", userID).Scan(&name, &username, &isAdmin)
	role := "user"
	actorType := "user"
	if isAdmin == 1 {
		role = "admin"
		actorType = "admin"
	}
	s.audit(c, audit.Entry{
		ActorType: actorType, ActorID: strconv.FormatInt(userID, 10), ActorUsername: name, ActorRole: role,
		AuthMethod: "oidc", Action: "auth.mobile.exchange", EntityType: "user", EntityID: strconv.FormatInt(userID, 10),
		Summary:  name + " signed in via mobile OIDC handoff",
		Metadata: audit.Meta("username", username, "role", role, "flow", "mobile_exchange"),
		Outcome:  audit.OutcomeSuccess,
	})
}
