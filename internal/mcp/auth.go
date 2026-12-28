package mcp

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"traces/internal/audit"
	"traces/internal/auth"
	"traces/internal/models"
)

// mcpTokenEnv is the operator bearer token configured for machine access.
// When set, it authenticates with admin scope across all users.
const mcpTokenEnv = "TRACES_MCP_TOKEN"

// hashToken returns the hex SHA-256 digest stored in api_tokens.token_hash.
// Plaintext tokens are never persisted.
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// tokenEqual compares two secrets in constant time, including their lengths.
func tokenEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// bearerToken extracts a Bearer credential from the Authorization header.
// Cookies and query parameters are deliberately ignored.
func bearerToken(c *gin.Context) string {
	h := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(h) < len("Bearer ") || !strings.EqualFold(h[:len("Bearer ")], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(h[len("Bearer "):])
}

func abortUnauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", "Bearer")
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(http.StatusUnauthorized, rpcResponse{
		JSONRPC: "2.0",
		ID:      rpcNullID,
		Error:   &rpcError{Code: -32001, Message: "unauthorized"},
	})
}

func (s *Service) setIdentity(c *gin.Context, userID int64, name string, isAdmin bool) {
	c.Set(auth.CtxKeyUserID, userID)
	c.Set(auth.CtxKeyUserName, name)
	c.Set(auth.CtxKeyUserColor, models.DefaultColor)
	c.Set(auth.CtxKeyUserIsAdmin, isAdmin)
}

// operatorUserID maps the operator token to a real user row for
// ownership-sensitive queries, falling back to the legacy admin id 0.
func (s *Service) operatorUserID() int64 {
	var id int64
	if err := s.db.QueryRow("SELECT id FROM users ORDER BY id ASC LIMIT 1").Scan(&id); err == nil {
		return id
	}
	return 0
}

// lookupToken resolves a hashed per-user token to its owner. Unknown, revoked
// and expired tokens all fail uniformly.
func (s *Service) lookupToken(raw string) (int64, bool) {
	h := hashToken(raw)
	var id, userID int64
	err := s.db.QueryRow(`SELECT id, user_id FROM api_tokens
		WHERE token_hash = ?
		  AND COALESCE(revoked_at, '') = ''
		  AND (COALESCE(expires_at, '') = '' OR datetime(expires_at) > datetime('now'))`, h).Scan(&id, &userID)
	if err != nil {
		return 0, false
	}
	_, _ = s.db.Exec("UPDATE api_tokens SET last_used_at = datetime('now') WHERE id = ?", id)
	return userID, true
}

// AuthMiddleware guards POST /api/mcp with bearer credentials only. Non-POST
// methods pass through so the handler can answer 405 with Allow: POST without
// requiring a token. Cookies, sessions, CSRF and OIDC redirects are not used.
func (s *Service) AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost {
			c.Next()
			return
		}
		raw := bearerToken(c)
		if raw == "" {
			abortUnauthorized(c)
			return
		}
		if env := strings.TrimSpace(os.Getenv(mcpTokenEnv)); env != "" && tokenEqual(raw, env) {
			s.setIdentity(c, s.operatorUserID(), "Operator", true)
			c.Set(audit.CtxKeyActorType, "api_token")
			c.Set(audit.CtxKeyAuthMethod, "bearer")
			c.Next()
			return
		}
		if userID, ok := s.lookupToken(raw); ok {
			s.setIdentity(c, userID, fmt.Sprintf("User %d", userID), auth.IsAdminDB(s.db, userID))
			c.Set(audit.CtxKeyActorType, "user")
			c.Set(audit.CtxKeyAuthMethod, "api_token")
			c.Next()
			return
		}
		abortUnauthorized(c)
	}
}
