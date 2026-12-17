package auth

import (
	"database/sql"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultSessionTTL is the sliding lifetime of a successfully authenticated
// session when SESSION_TTL is not configured (90 days).
const DefaultSessionTTL = 90 * 24 * time.Hour

// sessionTTLFromEnv reads SESSION_TTL as a Go duration. Unset, invalid and
// non-positive values fall back to DefaultSessionTTL.
func sessionTTLFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SESSION_TTL"))
	if raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return DefaultSessionTTL
}

// SessionInfo carries the identity and expiry of an authenticated session.
// UserID 0 means the admin (legacy behaviour); any other value is a users.id.
type SessionInfo struct {
	UserID    int64
	ExpiresAt int64
}

// SessionStore encapsulates session + CSRF state. It keeps a hot in-memory
// cache but, when a database is attached, persists every session so logins
// survive a restart. Sessions slide forward on access: when less than half of
// the configured TTL remains, the expiry is extended to now + TTL.
type SessionStore struct {
	mu       sync.RWMutex
	sessions map[string]SessionInfo
	csrf     map[string]string
	db       *sql.DB
	ttl      time.Duration
}

func NewSessionStore() *SessionStore {
	return NewSessionStoreWithTTL(sessionTTLFromEnv())
}

// NewSessionStoreWithTTL creates a store with an explicit session lifetime.
// Non-positive durations fall back to DefaultSessionTTL.
func NewSessionStoreWithTTL(ttl time.Duration) *SessionStore {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return &SessionStore{
		sessions: make(map[string]SessionInfo),
		csrf:     make(map[string]string),
		ttl:      ttl,
	}
}

// TTL returns the configured sliding session lifetime.
func (s *SessionStore) TTL() time.Duration {
	s.mu.RLock()
	ttl := s.ttl
	s.mu.RUnlock()
	if ttl <= 0 {
		return DefaultSessionTTL
	}
	return ttl
}

// SetTTL overrides the sliding session lifetime (used by tests).
func (s *SessionStore) SetTTL(ttl time.Duration) {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	s.mu.Lock()
	s.ttl = ttl
	s.mu.Unlock()
}

// SetDB attaches persistent storage. Sessions are written through and lazily
// read back on a cache miss.
func (s *SessionStore) SetDB(db *sql.DB) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db = db
}

// shouldSlide reports whether a valid session has less than half its lifetime
// remaining and should be extended.
func shouldSlide(expiresAt, now int64, ttl time.Duration) bool {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return time.Duration(expiresAt-now)*time.Second < ttl/2
}

func (s *SessionStore) Get(sessionID string) (SessionInfo, bool) {
	now := time.Now().Unix()

	s.mu.Lock()
	if v, ok := s.sessions[sessionID]; ok {
		db := s.db
		if now > v.ExpiresAt {
			delete(s.sessions, sessionID)
			delete(s.csrf, sessionID)
			s.mu.Unlock()
			if db != nil {
				_, _ = db.Exec("DELETE FROM sessions WHERE id = ?", sessionID)
			}
			return SessionInfo{}, false
		}
		ttl := s.ttl
		if shouldSlide(v.ExpiresAt, now, ttl) {
			if ttl <= 0 {
				ttl = DefaultSessionTTL
			}
			v.ExpiresAt = now + int64(ttl/time.Second)
			s.sessions[sessionID] = v
			s.mu.Unlock()
			if db != nil {
				_, _ = db.Exec("UPDATE sessions SET expires_at = ? WHERE id = ?", v.ExpiresAt, sessionID)
			}
			return v, true
		}
		s.mu.Unlock()
		return v, true
	}
	db := s.db
	ttl := s.ttl
	s.mu.Unlock()

	if db == nil {
		return SessionInfo{}, false
	}
	var info SessionInfo
	var csrf string
	err := db.QueryRow("SELECT user_id, expires_at, COALESCE(csrf, '') FROM sessions WHERE id = ?", sessionID).Scan(&info.UserID, &info.ExpiresAt, &csrf)
	if err != nil {
		return SessionInfo{}, false
	}
	if now > info.ExpiresAt {
		_, _ = db.Exec("DELETE FROM sessions WHERE id = ?", sessionID)
		return SessionInfo{}, false
	}
	if shouldSlide(info.ExpiresAt, now, ttl) {
		if ttl <= 0 {
			ttl = DefaultSessionTTL
		}
		info.ExpiresAt = now + int64(ttl/time.Second)
		_, _ = db.Exec("UPDATE sessions SET expires_at = ? WHERE id = ?", info.ExpiresAt, sessionID)
	}
	s.mu.Lock()
	s.sessions[sessionID] = info
	s.csrf[sessionID] = csrf
	s.mu.Unlock()
	return info, true
}

func (s *SessionStore) Set(sessionID string, info SessionInfo) {
	s.mu.Lock()
	s.sessions[sessionID] = info
	db := s.db
	csrf := s.csrf[sessionID]
	s.mu.Unlock()
	if db == nil {
		return
	}
	_, _ = db.Exec(`INSERT INTO sessions (id, user_id, expires_at, csrf) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET user_id=excluded.user_id, expires_at=excluded.expires_at`,
		sessionID, info.UserID, info.ExpiresAt, csrf)
}

func (s *SessionStore) Delete(sessionID string) {
	s.mu.Lock()
	delete(s.sessions, sessionID)
	delete(s.csrf, sessionID)
	db := s.db
	s.mu.Unlock()
	if db != nil {
		_, _ = db.Exec("DELETE FROM sessions WHERE id = ?", sessionID)
	}
}

func (s *SessionStore) DeleteWithCSRF(sessionID string) {
	s.Delete(sessionID)
}

// DeleteForUser revokes every session belonging to userID, both in the hot
// cache and in persistent storage.
func (s *SessionStore) DeleteForUser(userID int64) {
	s.mu.Lock()
	for id, info := range s.sessions {
		if info.UserID == userID {
			delete(s.sessions, id)
			delete(s.csrf, id)
		}
	}
	db := s.db
	s.mu.Unlock()
	if db != nil {
		_, _ = db.Exec("DELETE FROM sessions WHERE user_id = ?", userID)
	}
}

func (s *SessionStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

func (s *SessionStore) All() map[string]SessionInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := make(map[string]SessionInfo, len(s.sessions))
	for k, v := range s.sessions {
		cp[k] = v
	}
	return cp
}

func (s *SessionStore) GetCSRF(sessionID string) (string, bool) {
	s.mu.RLock()
	v, ok := s.csrf[sessionID]
	db := s.db
	s.mu.RUnlock()
	if ok {
		return v, true
	}
	if db == nil {
		return "", false
	}
	var csrf string
	err := db.QueryRow("SELECT COALESCE(csrf, '') FROM sessions WHERE id = ?", sessionID).Scan(&csrf)
	if err != nil || csrf == "" {
		return "", false
	}
	s.mu.Lock()
	s.csrf[sessionID] = csrf
	s.mu.Unlock()
	return csrf, true
}

func (s *SessionStore) SetCSRF(sessionID, token string) {
	s.mu.Lock()
	s.csrf[sessionID] = token
	info, exists := s.sessions[sessionID]
	db := s.db
	s.mu.Unlock()
	if db == nil {
		return
	}
	if exists {
		_, _ = db.Exec(`INSERT INTO sessions (id, user_id, expires_at, csrf) VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET csrf=excluded.csrf`,
			sessionID, info.UserID, info.ExpiresAt, token)
		return
	}
	// A CSRF token may be requested before the session row was written (for
	// example when upgrading from the in-memory-only store). Keep it in the
	// cache; Set will persist it with the session.
}

func (s *SessionStore) DeleteCSRF(sessionID string) {
	s.mu.Lock()
	delete(s.csrf, sessionID)
	db := s.db
	s.mu.Unlock()
	if db != nil {
		_, _ = db.Exec("UPDATE sessions SET csrf = '' WHERE id = ?", sessionID)
	}
}

// Put is a test seam: directly set session + optional CSRF.
func (s *SessionStore) Put(sessionID string, info SessionInfo) {
	s.Set(sessionID, info)
}

// CleanupExpired removes expired sessions + associated CSRF tokens.
func (s *SessionStore) CleanupExpired(now int64) {
	s.mu.Lock()
	for k, v := range s.sessions {
		if now > v.ExpiresAt {
			delete(s.sessions, k)
			delete(s.csrf, k)
		}
	}
	db := s.db
	s.mu.Unlock()
	if db != nil {
		_, _ = db.Exec("DELETE FROM sessions WHERE expires_at < ?", now)
	}
}

func (s *SessionStore) Clear() {
	s.mu.Lock()
	s.sessions = make(map[string]SessionInfo)
	s.csrf = make(map[string]string)
	db := s.db
	s.mu.Unlock()
	if db != nil {
		_, _ = db.Exec("DELETE FROM sessions")
	}
}
