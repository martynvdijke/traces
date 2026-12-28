package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"

	"traces/internal/audit"
	"traces/internal/httpx"
	"traces/internal/integrations"
	"traces/internal/logging"
	"traces/internal/models"
)

// CurrentUser is the resolved identity of the logged-in account.
// ID 0 is the admin; any other value is a users.id from a family login.
type CurrentUser struct {
	ID      int64
	Name    string
	Color   string
	IsAdmin bool
}

const (
	CtxKeyUserID      = "current_user_id"
	CtxKeyUserName    = "current_user_name"
	CtxKeyUserColor   = "current_user_color"
	CtxKeyUserIsAdmin = "current_user_is_admin"
)

// GetCurrentUser returns the identity resolved by AuthMiddlewareGin.
func GetCurrentUser(c *gin.Context) CurrentUser {
	id, _ := c.Get(CtxKeyUserID)
	uid, _ := id.(int64)
	name, _ := c.Get(CtxKeyUserName)
	uname, _ := name.(string)
	color, _ := c.Get(CtxKeyUserColor)
	ucolor, _ := color.(string)
	admin, _ := c.Get(CtxKeyUserIsAdmin)
	isAdmin, _ := admin.(bool)
	return CurrentUser{ID: uid, Name: uname, Color: ucolor, IsAdmin: isAdmin}
}

// IsAdmin reports whether the request identity has administrative rights.
// The legacy admin session (UserID 0) is always an administrator.
func IsAdmin(c *gin.Context) bool {
	return GetCurrentUser(c).IsAdmin
}

// IsAdminDB resolves admin status for a user id outside a request context.
func IsAdminDB(db *sql.DB, userID int64) bool {
	if userID == 0 {
		return true
	}
	var isAdmin int
	if err := db.QueryRow("SELECT COALESCE(is_admin, 0) FROM users WHERE id = ?", userID).Scan(&isAdmin); err != nil {
		return false
	}
	return isAdmin == 1
}

func GenerateSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// loginKeyBlocked reports whether a key has exceeded the failure budget.
func (s *Service) loginKeyBlocked(key string, now int64) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	a, ok := s.loginAttempts[key]
	if !ok {
		return false
	}
	if now-a.first > int64(loginWindow.Seconds()) {
		delete(s.loginAttempts, key)
		return false
	}
	return a.count >= loginMaxFailures
}

func (s *Service) recordLoginFailure(key string, now int64) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	a, ok := s.loginAttempts[key]
	if !ok || now-a.first > int64(loginWindow.Seconds()) {
		s.loginAttempts[key] = &loginAttempt{count: 1, first: now}
		return
	}
	a.count++
}

func (s *Service) clearLoginFailures(keys ...string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	for _, k := range keys {
		delete(s.loginAttempts, k)
	}
}

// ResetLoginLimiter clears throttling state (test seam).
func (s *Service) ResetLoginLimiter() {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	s.loginAttempts = make(map[string]*loginAttempt)
}

// clientIsSecure decides whether the session cookie should be Secure.
func clientIsSecure(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	if os.Getenv("COOKIE_SECURE") == "true" {
		return true
	}
	proto := c.GetHeader("X-Forwarded-Proto")
	return strings.EqualFold(proto, "https")
}

func (s *Service) setSessionCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     "session",
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   clientIsSecure(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// sessionTTL returns the configured sliding session lifetime. The SessionStore
// holds the configured TTL; a service without a store falls back to the env
// default (used by minimal tests).
func (s *Service) sessionTTL() time.Duration {
	if s.sessions != nil {
		return s.sessions.TTL()
	}
	return sessionTTLFromEnv()
}

// sessionExpiry returns the unix timestamp for a freshly created session.
func (s *Service) sessionExpiry() int64 {
	return time.Now().Add(s.sessionTTL()).Unix()
}

// sessionMaxAge returns the session cookie Max-Age in seconds.
func (s *Service) sessionMaxAge() int {
	return int(s.sessionTTL() / time.Second)
}

type Deps struct {
	DB           *sql.DB
	Log          *logging.LogService
	Renderer     *httpx.Renderer
	Sessions     *SessionStore
	Integrations *integrations.Service
	PublicMode   func() bool
	MediaPath    func() string
}

type Service struct {
	db           *sql.DB
	log          *logging.LogService
	renderer     *httpx.Renderer
	sessions     *SessionStore
	integrations *integrations.Service
	publicMode   func() bool
	mediaPath    func() string
	sendEmail    func(cfg models.EmailConfig, to, subject, body string) error

	oidcCfg      oidcConfig
	oidcMu       sync.Mutex
	oidcProvider *oidc.Provider
	oidcVerifier *oidc.IDTokenVerifier
	oidcOAuth2   *oauth2.Config

	loginMu       sync.Mutex
	loginAttempts map[string]*loginAttempt

	deviceMu           sync.Mutex
	deviceStarts       map[string][]int64
	devicePolls        map[string][]int64
	deviceApproveFails map[string][]int64
	deviceLastPoll     map[string]int64
}

const (
	loginMaxFailures = 10
	loginWindow      = 15 * time.Minute
)

type loginAttempt struct {
	count int
	first int64
}

func New(d Deps) *Service {
	return &Service{
		db:            d.DB,
		sendEmail:     integrations.SendEmail,
		log:           d.Log,
		renderer:      d.Renderer,
		sessions:      d.Sessions,
		integrations:  d.Integrations,
		publicMode:    d.PublicMode,
		mediaPath:     d.MediaPath,
		loginAttempts: make(map[string]*loginAttempt),
	}
}

// SessionsStore exposes the underlying store for tests.
func (s *Service) SessionsStore() *SessionStore { return s.sessions }

func (s *Service) resolveSessionUser(userID int64) CurrentUser {
	if userID != 0 {
		var name, color string
		var isAdmin int
		err := s.db.QueryRow("SELECT COALESCE(NULLIF(display_name,''), username), COALESCE(color, ?), COALESCE(is_admin, 0) FROM users WHERE id = ?", models.DefaultColor, userID).Scan(&name, &color, &isAdmin)
		if err != nil {
			// Pre-migration databases (or minimal test schemas) may not have
			// the is_admin column yet. Resolve the identity without it and
			// treat the account as non-admin.
			isAdmin = 0
			err = s.db.QueryRow("SELECT COALESCE(NULLIF(display_name,''), username), COALESCE(color, ?) FROM users WHERE id = ?", models.DefaultColor, userID).Scan(&name, &color)
		}
		if err == nil {
			return CurrentUser{ID: userID, Name: name, Color: color, IsAdmin: isAdmin == 1}
		}
	}
	return CurrentUser{ID: 0, Name: "Admin", Color: models.DefaultColor, IsAdmin: true}
}

func (s *Service) AuthMiddlewareGin() gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, err := c.Cookie("session")
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			return
		}
		sess, ok := s.sessions.Get(cookie)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Session expired"})
			return
		}
		if time.Now().Unix() > sess.ExpiresAt {
			s.sessions.DeleteWithCSRF(cookie)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Session expired"})
			return
		}
		cu := s.resolveSessionUser(sess.UserID)
		c.Set(CtxKeyUserID, cu.ID)
		c.Set(CtxKeyUserName, cu.Name)
		c.Set(CtxKeyUserColor, cu.Color)
		c.Set(CtxKeyUserIsAdmin, cu.IsAdmin)
		c.Set(audit.CtxKeyAuthMethod, "session")
		c.Set("session_id", cookie)
		c.Next()
	}
}

// RequireAdmin must be installed after AuthMiddlewareGin. It rejects
// authenticated users without administrative rights.
func (s *Service) RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !IsAdmin(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Administrator access required"})
			return
		}
		c.Next()
	}
}

func (s *Service) CSRFMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == "GET" || c.Request.Method == "HEAD" {
			c.Next()
			return
		}
		token := c.GetHeader("X-CSRF-Token")
		if token == "" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "CSRF token required"})
			return
		}
		cookie, _ := c.Cookie("session")
		stored, ok := s.sessions.GetCSRF(cookie)
		if !ok || token != stored {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Invalid CSRF token"})
			return
		}
		c.Next()
	}
}

func (s *Service) GetCSRFToken(c *gin.Context) {
	cookie, _ := c.Cookie("session")
	if cookie == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Not authenticated"})
		return
	}
	token, ok := s.sessions.GetCSRF(cookie)
	if !ok {
		token = fmt.Sprintf("%x", sha256.Sum256([]byte(cookie+"-csrf")))
		s.sessions.SetCSRF(cookie, token)
	}
	c.JSON(http.StatusOK, gin.H{"token": token})
}

// auditEntry returns a request-enriched audit entry helper for auth flows.
func (s *Service) audit(c *gin.Context, e audit.Entry) {
	audit.Log(c, s.db, e)
}

// withCurrentUser fills actor snapshot fields from a resolved identity.
func withCurrentUser(e audit.Entry, cu CurrentUser, authMethod string) audit.Entry {
	e.ActorID = strconv.FormatInt(cu.ID, 10)
	e.ActorUsername = cu.Name
	e.ActorType = "user"
	if cu.ID == 0 {
		e.ActorType = "admin"
	}
	if cu.IsAdmin {
		e.ActorRole = "admin"
	} else {
		e.ActorRole = "user"
	}
	e.AuthMethod = authMethod
	return e
}

func loginFailureEntry(username, reason string) audit.Entry {
	if username == "" {
		username = "(blank)"
	}
	return audit.Entry{
		ActorType:     "anonymous",
		ActorUsername: username,
		AuthMethod:    "password",
		Action:        "auth.login.failure",
		EntityType:    "user",
		Summary:       "failed login for " + username + " (" + reason + ")",
		Metadata:      audit.Meta("username", username, "reason", reason),
		Outcome:       audit.OutcomeFailure,
	}
}

func (s *Service) HandleLogin(c *gin.Context) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Setup    bool   `json:"setup"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		s.audit(c, audit.Entry{
			ActorType: "anonymous", AuthMethod: "password", Action: "auth.login.failure",
			Summary: "malformed login request", Metadata: audit.Meta("reason", "invalid_request"),
			Outcome: audit.OutcomeFailure,
		})
		return
	}

	now := time.Now().Unix()
	ipKey := "ip:" + c.ClientIP()
	userKey := "user:" + strings.ToLower(input.Username)
	if s.loginKeyBlocked(ipKey, now) || s.loginKeyBlocked(userKey, now) {
		c.Header("Retry-After", strconv.Itoa(int(loginWindow.Seconds())))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "Too many login attempts. Try again later."})
		entry := loginFailureEntry(input.Username, "rate_limited")
		entry.Outcome = audit.OutcomeDenied
		s.audit(c, entry)
		return
	}
	fail := func() {
		s.recordLoginFailure(ipKey, now)
		s.recordLoginFailure(userKey, now)
	}

	var count int
	s.db.QueryRow("SELECT COUNT(*) FROM admin_users").Scan(&count)

	if input.Setup && count > 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "Setup already completed"})
		s.audit(c, audit.Entry{
			ActorType: "anonymous", ActorUsername: input.Username, AuthMethod: "password",
			Action: "auth.setup.failure", EntityType: "user",
			Summary:  "setup attempt after initial admin already exists",
			Metadata: audit.Meta("username", input.Username, "reason", "setup_already_completed"),
			Outcome:  audit.OutcomeDenied,
		})
		return
	}

	if count == 0 {
		setupFail := func(reason string) {
			s.audit(c, audit.Entry{
				ActorType: "anonymous", ActorUsername: input.Username, AuthMethod: "password",
				Action: "auth.setup.failure", EntityType: "user",
				Summary:  "admin setup failed for " + input.Username + " (" + reason + ")",
				Metadata: audit.Meta("username", input.Username, "reason", reason),
				Outcome:  audit.OutcomeFailure,
			})
		}
		if len(input.Password) < 8 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Password must be at least 8 characters"})
			setupFail("weak_password")
			return
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to hash password"})
			setupFail("hash_failed")
			return
		}
		_, dbErr := s.db.Exec("INSERT INTO admin_users (username, password) VALUES (?, ?)", input.Username, string(hashed))
		if dbErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create user"})
			setupFail("store_failed")
			return
		}
		s.db.Exec("INSERT OR IGNORE INTO users (id, username, display_name, email, color) VALUES (1, ?, ?, '', ?)", input.Username, input.Username, models.DefaultColor)
		sessionID, err := GenerateSessionID()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate session"})
			setupFail("session_failed")
			return
		}
		s.sessions.Set(sessionID, SessionInfo{UserID: 0, ExpiresAt: s.sessionExpiry()})
		s.sessions.SetCSRF(sessionID, fmt.Sprintf("%x", sha256.Sum256([]byte(sessionID+"-csrf"))))
		s.setSessionCookie(c, sessionID, s.sessionMaxAge())
		s.clearLoginFailures(ipKey, userKey)
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		s.audit(c, audit.Entry{
			ActorType: "admin", ActorID: "0", ActorUsername: input.Username, ActorRole: "admin",
			AuthMethod: "password", Action: "auth.setup.success", EntityType: "user", EntityID: "0",
			Summary:  "initial administrator " + input.Username + " created",
			Metadata: audit.Meta("username", input.Username, "role", "admin"),
			Outcome:  audit.OutcomeSuccess,
		})
		return
	}

	var adminID int
	var adminHash string
	err := s.db.QueryRow("SELECT id, password FROM admin_users WHERE username = ?", input.Username).Scan(&adminID, &adminHash)
	if err == nil {
		if bcryptErr := bcrypt.CompareHashAndPassword([]byte(adminHash), []byte(input.Password)); bcryptErr != nil {
			fail()
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid credentials"})
			s.audit(c, loginFailureEntry(input.Username, "invalid_credentials"))
			return
		}
		s.clearLoginFailures(ipKey, userKey)
		s.createSession(c, 0)
		s.audit(c, audit.Entry{
			ActorType: "admin", ActorID: "0", ActorUsername: input.Username, ActorRole: "admin",
			AuthMethod: "password", Action: "auth.login.success", EntityType: "user", EntityID: "0",
			Summary:  "administrator " + input.Username + " signed in",
			Metadata: audit.Meta("username", input.Username, "role", "admin"),
			Outcome:  audit.OutcomeSuccess,
		})
		return
	}

	var familyID int64
	var familyHash string
	famErr := s.db.QueryRow("SELECT id, COALESCE(password_hash, '') FROM users WHERE username = ?", input.Username).Scan(&familyID, &familyHash)
	if famErr != nil || familyHash == "" {
		fail()
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid credentials"})
		s.audit(c, loginFailureEntry(input.Username, "invalid_credentials"))
		return
	}
	if bcryptErr := bcrypt.CompareHashAndPassword([]byte(familyHash), []byte(input.Password)); bcryptErr != nil {
		fail()
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid credentials"})
		s.audit(c, loginFailureEntry(input.Username, "invalid_credentials"))
		return
	}
	s.clearLoginFailures(ipKey, userKey)
	s.createSession(c, familyID)
	var familyName string
	_ = s.db.QueryRow("SELECT COALESCE(NULLIF(display_name,''), username) FROM users WHERE id = ?", familyID).Scan(&familyName)
	if familyName == "" {
		familyName = input.Username
	}
	isAdmin := IsAdminDB(s.db, familyID)
	role := "user"
	if isAdmin {
		role = "admin"
	}
	s.audit(c, audit.Entry{
		ActorType: "user", ActorID: strconv.FormatInt(familyID, 10), ActorUsername: familyName, ActorRole: role,
		AuthMethod: "password", Action: "auth.login.success", EntityType: "user", EntityID: strconv.FormatInt(familyID, 10),
		Summary:  familyName + " signed in",
		Metadata: audit.Meta("username", input.Username, "role", role),
		Outcome:  audit.OutcomeSuccess,
	})
}

func (s *Service) createSession(c *gin.Context, userID int64) {
	sessionID, err := GenerateSessionID()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate session"})
		return
	}
	s.sessions.Set(sessionID, SessionInfo{UserID: userID, ExpiresAt: s.sessionExpiry()})
	s.sessions.SetCSRF(sessionID, fmt.Sprintf("%x", sha256.Sum256([]byte(sessionID+"-csrf"))))
	s.setSessionCookie(c, sessionID, s.sessionMaxAge())
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Service) HandleLogout(c *gin.Context) {
	var cu CurrentUser
	hadSession := false
	cookie, err := c.Cookie("session")
	if err == nil && cookie != "" {
		if sess, ok := s.sessions.Get(cookie); ok {
			cu = s.resolveSessionUser(sess.UserID)
			hadSession = true
		}
		s.sessions.Delete(cookie)
	}
	s.setSessionCookie(c, "", -1)
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	entry := audit.Entry{
		AuthMethod: "session", Action: "auth.logout", EntityType: "user",
		Metadata: audit.Meta("had_session", hadSession),
		Outcome:  audit.OutcomeSuccess,
	}
	if hadSession {
		entry = withCurrentUser(entry, cu, "session")
		entry.Summary = cu.Name + " signed out"
	} else {
		entry.ActorType = "anonymous"
		entry.Summary = "logout without an active session"
	}
	audit.Log(c, s.db, entry)
}

// User management handlers

func (s *Service) GetUsers(c *gin.Context) {
	rows, err := s.db.Query(`SELECT id, username, display_name, email, color, avatar_url, created_at,
		(SELECT COUNT(*) FROM timeline_events WHERE user_id = users.id AND (COALESCE(deleted_at,'') = '')` + models.RevealVisibleSQL("") + `) as event_count
		FROM users ORDER BY display_name ASC`)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	defer rows.Close()

	users := make([]models.User, 0)
	for rows.Next() {
		var u models.User
		err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Color, &u.AvatarURL, &u.CreatedAt, &u.EventCount)
		if err != nil {
			continue
		}
		users = append(users, u)
	}
	c.JSON(http.StatusOK, users)
}

func actorLabel(c *gin.Context) string {
	if cu := GetCurrentUser(c); cu.Name != "" {
		return cu.Name
	}
	return "admin"
}

func (s *Service) SaveUser(c *gin.Context) {
	var u models.User
	if err := c.ShouldBindJSON(&u); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		s.audit(c, audit.Entry{Action: "user.save.failure", EntityType: "user", Summary: actorLabel(c) + " sent an invalid user payload", Metadata: audit.Meta("reason", "invalid_request"), Outcome: audit.OutcomeFailure})
		return
	}
	var passwordHash string
	if u.Password != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to hash password"})
			s.audit(c, audit.Entry{Action: "user.save.failure", EntityType: "user", EntityID: strconv.Itoa(u.ID), Summary: actorLabel(c) + " failed to save user " + u.Username, Metadata: audit.Meta("reason", "hash_failed"), Outcome: audit.OutcomeFailure})
			return
		}
		passwordHash = string(hashed)
	}
	created := u.ID == 0
	if u.ID == 0 {
		var adminCount int
		s.db.QueryRow("SELECT COUNT(*) FROM admin_users WHERE username = ?", u.Username).Scan(&adminCount)
		if adminCount > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Username already taken"})
			s.audit(c, audit.Entry{Action: "user.create.failure", EntityType: "user", Summary: actorLabel(c) + " tried to create duplicate user " + u.Username, Metadata: audit.Meta("username", u.Username, "reason", "username_taken"), Outcome: audit.OutcomeFailure})
			return
		}
		var userCount int
		s.db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", u.Username).Scan(&userCount)
		if userCount > 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Username already taken"})
			s.audit(c, audit.Entry{Action: "user.create.failure", EntityType: "user", Summary: actorLabel(c) + " tried to create duplicate user " + u.Username, Metadata: audit.Meta("username", u.Username, "reason", "username_taken"), Outcome: audit.OutcomeFailure})
			return
		}
		result, err := s.db.Exec("INSERT INTO users (username, display_name, email, color, avatar_url, password_hash) VALUES (?, ?, ?, ?, ?, ?)",
			u.Username, u.DisplayName, u.Email, u.Color, u.AvatarURL, passwordHash)
		if err != nil {
			httpx.ServerError(c, err)
			s.audit(c, audit.Entry{Action: "user.create.failure", EntityType: "user", Summary: actorLabel(c) + " failed to create user " + u.Username, Metadata: audit.Meta("reason", "store_failed"), Outcome: audit.OutcomeFailure})
			return
		}
		id, _ := result.LastInsertId()
		u.ID = int(id)
	} else {
		if passwordHash != "" {
			_, err := s.db.Exec("UPDATE users SET username=?, display_name=?, email=?, color=?, avatar_url=?, password_hash=? WHERE id=?",
				u.Username, u.DisplayName, u.Email, u.Color, u.AvatarURL, passwordHash, u.ID)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
		} else {
			_, err := s.db.Exec("UPDATE users SET username=?, display_name=?, email=?, color=?, avatar_url=? WHERE id=?",
				u.Username, u.DisplayName, u.Email, u.Color, u.AvatarURL, u.ID)
			if err != nil {
				httpx.ServerError(c, err)
				return
			}
		}
	}
	u.Password = ""
	c.JSON(http.StatusOK, u)

	verb := "updated"
	action := "user.update"
	if created {
		verb = "created"
		action = "user.create"
	}
	fields := []string{"username", "display_name", "email", "color", "avatar_url"}
	meta := audit.Meta("username", u.Username, "display_name", u.DisplayName, "email", u.Email, "fields", fields, "login_changed", created || passwordHash != "")
	s.audit(c, audit.Entry{
		Action:     action,
		EntityType: "user",
		EntityID:   strconv.Itoa(u.ID),
		Summary:    fmt.Sprintf("%s %s user #%d (%s)", actorLabel(c), verb, u.ID, u.Username),
		Metadata:   meta,
		Outcome:    audit.OutcomeSuccess,
	})
}

func (s *Service) DeleteUser(c *gin.Context) {
	idStr := c.Query("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}
	var targetName string
	_ = s.db.QueryRow("SELECT COALESCE(NULLIF(display_name,''), username, '') FROM users WHERE id = ?", id).Scan(&targetName)
	if _, err := s.DeleteAccount(int64(id)); err != nil {
		s.writeDeleteError(c, err)
		outcome := audit.OutcomeFailure
		if errors.Is(err, ErrLastAdmin) || errors.Is(err, ErrLegacyAdmin) {
			outcome = audit.OutcomeDenied
		}
		s.audit(c, audit.Entry{
			Action: "user.delete", EntityType: "user", EntityID: strconv.Itoa(id),
			Summary:  fmt.Sprintf("%s failed to delete user #%d (%s): %v", actorLabel(c), id, targetName, err),
			Metadata: audit.Meta("username", targetName, "reason", err.Error()),
			Outcome:  outcome,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	s.audit(c, audit.Entry{
		Action: "user.delete", EntityType: "user", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted user #%d (%s)", actorLabel(c), id, targetName),
		Metadata: audit.Meta("username", targetName),
		Outcome:  audit.OutcomeSuccess,
	})
}

func (s *Service) GetUserEvents(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid user ID"})
		return
	}
	rows, err := s.db.Query(`SELECT e.id, e.title, e.description, e.event_date, e.location, e.media_type, e.media_url, e.thumbnail, e.media_caption, e.tags, e.sort_order, e.is_public, e.is_favorite, e.created_at, e.person_id, e.latitude, e.longitude, e.recurring, e.weather_data, e.user_id, e.event_start_time, e.event_end_time,
		p.id, p.name, p.avatar_url, p.bio, p.birth_date, p.color, p.created_at
		FROM timeline_events e LEFT JOIN persons p ON e.person_id = p.id WHERE (e.deleted_at IS NULL OR e.deleted_at = '')`+models.RevealVisibleSQL("e")+` AND e.user_id = ? ORDER BY e.event_date ASC`, id)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	defer rows.Close()
	evs := scanEventsWithPerson(rows)
	c.JSON(http.StatusOK, evs)
}

func scanEventsWithPerson(rows *sql.Rows) []models.TimelineEvent {
	evs := make([]models.TimelineEvent, 0)
	for rows.Next() {
		var e models.TimelineEvent
		var p models.Person
		var personID sql.NullInt64
		var lat, lng sql.NullFloat64
		var pID sql.NullInt64
		var pName, pAvatar, pBio, pBirth, pColor, pCreated sql.NullString
		var thumbnail, mediaCaption, mediaURL, tags, recurring, weatherData, startTime, endTime sql.NullString
		var isFav sql.NullBool
		err := rows.Scan(&e.ID, &e.Title, &e.Description, &e.Date, &e.Location, &e.MediaType, &mediaURL, &thumbnail, &mediaCaption, &tags, &e.SortOrder, &e.IsPublic, &isFav, &e.CreatedAt, &personID, &lat, &lng, &recurring, &weatherData, &e.UserID, &startTime, &endTime,
			&pID, &pName, &pAvatar, &pBio, &pBirth, &pColor, &pCreated)
		if err != nil {
			continue
		}
		e.IsFavorite = isFav.Bool
		e.MediaURL = mediaURL.String
		e.Thumbnail = thumbnail.String
		e.MediaCaption = mediaCaption.String
		e.Tags = tags.String
		e.Recurring = recurring.String
		e.WeatherData = weatherData.String
		e.StartTime = startTime.String
		e.EndTime = endTime.String
		if personID.Valid {
			pid := int(personID.Int64)
			e.PersonID = &pid
		}
		if lat.Valid {
			v := lat.Float64
			e.Latitude = &v
		}
		if lng.Valid {
			v := lng.Float64
			e.Longitude = &v
		}
		if pID.Valid {
			p.ID = int(pID.Int64)
			p.Name = pName.String
			p.AvatarURL = pAvatar.String
			p.Bio = pBio.String
			p.BirthDate = pBirth.String
			p.Color = pColor.String
			p.CreatedAt = pCreated.String
			e.Person = &p
		}
		evs = append(evs, e)
	}
	return evs
}
