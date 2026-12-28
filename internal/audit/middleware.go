package audit

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// Gin context keys shared with the auth middleware. They are string literals
// (matching internal/auth) so this package has no import cycle with auth.
const (
	CtxKeyUserID      = "current_user_id"
	CtxKeyUserName    = "current_user_name"
	CtxKeyUserIsAdmin = "current_user_is_admin"
	CtxKeyAuthMethod  = "auth_method"
	CtxKeyActorType   = "actor_type"

	ginKeyRequestInfo = "audit_request_info"
)

type ctxKeyType string

const ctxKeyRequestInfo ctxKeyType = "audit_request_info"

type requestInfo struct {
	mu sync.Mutex

	audited bool

	actorType     string
	actorID       string
	actorUsername string
	actorRole     string
	authMethod    string
	ip            string
	userAgent     string
}

func (r *requestInfo) markAudited() {
	r.mu.Lock()
	r.audited = true
	r.mu.Unlock()
}

func (r *requestInfo) wasAudited() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.audited
}

func (r *requestInfo) fillFromGin(c *gin.Context) {
	if r.actorType != "" || r.actorID != "" || r.actorUsername != "" {
		return
	}
	if id, ok := c.Get(CtxKeyUserID); ok {
		if uid, ok := id.(int64); ok {
			r.actorID = strconv.FormatInt(uid, 10)
			if uid == 0 {
				r.actorType = "admin"
				r.actorRole = "admin"
				r.actorUsername = "Admin"
			} else {
				r.actorType = "user"
				r.actorRole = "user"
			}
		}
	}
	if name, ok := c.Get(CtxKeyUserName); ok {
		if n, ok := name.(string); ok && n != "" {
			r.actorUsername = n
		}
	}
	if admin, ok := c.Get(CtxKeyUserIsAdmin); ok {
		if isAdmin, ok := admin.(bool); ok && isAdmin {
			r.actorRole = "admin"
			if r.actorType == "user" {
				r.actorType = "admin"
			}
		}
	}
	if at, ok := c.Get(CtxKeyActorType); ok {
		if v, ok := at.(string); ok && v != "" {
			r.actorType = v
		}
	}
	if am, ok := c.Get(CtxKeyAuthMethod); ok {
		if v, ok := am.(string); ok && v != "" {
			r.authMethod = v
		}
	}
	if r.actorType == "" {
		r.actorType = "anonymous"
	}
	if r.actorRole == "" && r.actorType == "admin" {
		r.actorRole = "admin"
	}
	if r.authMethod == "" {
		if r.actorType == "anonymous" {
			r.authMethod = "none"
		} else {
			r.authMethod = "session"
		}
	}
}

func requestInfoFrom(c *gin.Context) *requestInfo {
	if v, ok := c.Get(ginKeyRequestInfo); ok {
		if ri, ok := v.(*requestInfo); ok {
			return ri
		}
	}
	return nil
}

// requestInfoFromContext returns the request audit info stored by
// RequestMiddleware, if any.
func requestInfoFromContext(ctx context.Context) *requestInfo {
	if ctx == nil {
		return nil
	}
	if v, ok := ctx.Value(ctxKeyRequestInfo).(*requestInfo); ok {
		return v
	}
	return nil
}

// MarkAudited marks the current request as explicitly audited so the fallback
// middleware does not append a duplicate generic row.
func MarkAudited(c *gin.Context) {
	if ri := requestInfoFrom(c); ri != nil {
		ri.markAudited()
	}
}

// ClientIP resolves the client IP using Gin's trusted-proxy-aware ClientIP and
// falls back to the raw remote host.
func ClientIP(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if ip := strings.TrimSpace(c.ClientIP()); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(c.Request.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(c.Request.RemoteAddr)
}

func userAgentFrom(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	return truncate(strings.TrimSpace(c.Request.UserAgent()), 256)
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// RequestMiddleware captures request context for explicit audit calls and
// appends a generic fallback entry for any mutating request that no handler
// explicitly audited. Install it on the router before routes are registered so
// it wraps auth middleware and handlers.
func RequestMiddleware(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ri := &requestInfo{
			ip:        ClientIP(c),
			userAgent: userAgentFrom(c),
		}
		c.Set(ginKeyRequestInfo, ri)
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxKeyRequestInfo, ri))

		c.Next()

		if !isMutatingMethod(c.Request.Method) {
			return
		}
		if ri.wasAudited() {
			return
		}
		ri.fillFromGin(c)

		status := c.Writer.Status()
		route := c.FullPath()
		if route == "" {
			route = c.Request.URL.Path
		}
		entry := Entry{
			ActorType:     ri.actorType,
			ActorID:       ri.actorID,
			ActorUsername: ri.actorUsername,
			ActorRole:     ri.actorRole,
			AuthMethod:    ri.authMethod,
			IP:            ri.ip,
			UserAgent:     ri.userAgent,
			Action:        "http." + strings.ToLower(c.Request.Method) + "." + route,
			EntityType:    "http_request",
			Summary:       summaryFor(ri.actorUsername, c.Request.Method+" "+route+" ("+strconv.Itoa(status)+")"),
			Metadata: Meta(
				"method", c.Request.Method,
				"route", route,
				"status", status,
			),
			HTTPStatus: status,
		}
		_ = Record(c.Request.Context(), db, entry)
	}
}

func summaryFor(actor, rest string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "anonymous"
	}
	return actor + " " + rest
}

// fillActorFromGin populates actor/auth/IP/UA fields on entry from the request
// and marks the request audited.
func fillActorFromGin(c *gin.Context, e *Entry) {
	ri := requestInfoFrom(c)
	if ri != nil {
		ri.markAudited()
		ri.mu.Lock()
		// Ensure identity is up to date even if an earlier explicit call filled
		// it from stale/empty gin keys.
		if ri.actorID == "" && ri.actorUsername == "" {
			ri.mu.Unlock()
			ri.fillFromGin(c)
			ri.mu.Lock()
		}
		if e.ActorType == "" {
			e.ActorType = ri.actorType
		}
		if e.ActorID == "" {
			e.ActorID = ri.actorID
		}
		if e.ActorUsername == "" {
			e.ActorUsername = ri.actorUsername
		}
		if e.ActorRole == "" {
			e.ActorRole = ri.actorRole
		}
		if e.AuthMethod == "" {
			e.AuthMethod = ri.authMethod
		}
		if e.IP == "" {
			e.IP = ri.ip
		}
		if e.UserAgent == "" {
			e.UserAgent = ri.userAgent
		}
		ri.mu.Unlock()
	}
	if e.IP == "" {
		e.IP = ClientIP(c)
	}
	if e.UserAgent == "" {
		e.UserAgent = userAgentFrom(c)
	}
	if e.HTTPStatus == 0 {
		e.HTTPStatus = c.Writer.Status()
	}
	// Fill any missing identity directly from the Gin keys (covers requests
	// where the middleware was not installed, e.g. focused handler tests).
	if e.ActorType == "" || e.ActorID == "" || e.ActorUsername == "" {
		var tmp requestInfo
		tmp.fillFromGin(c)
		if e.ActorType == "" {
			e.ActorType = tmp.actorType
		}
		if e.ActorID == "" {
			e.ActorID = tmp.actorID
		}
		if e.ActorUsername == "" {
			e.ActorUsername = tmp.actorUsername
		}
		if e.ActorRole == "" {
			e.ActorRole = tmp.actorRole
		}
		if e.AuthMethod == "" {
			e.AuthMethod = tmp.authMethod
		}
	}
	if e.ActorType == "" {
		e.ActorType = "anonymous"
	}
	if e.AuthMethod == "" {
		e.AuthMethod = "none"
	}
}

// Log records an explicit audit entry for the current request, enriching it
// with the resolved actor, auth method, IP, user agent and response status,
// and marking the request audited so the fallback middleware does not double
// log it. Failures are logged and never interrupt the handler.
func Log(c *gin.Context, db *sql.DB, e Entry) {
	if c == nil {
		return
	}
	fillActorFromGin(c, &e)
	if e.Outcome == "" {
		e.Outcome = outcomeForStatus(e.HTTPStatus)
	}
	if err := Record(c.Request.Context(), db, e); err != nil {
		// Record already logs; keep handlers moving.
		_ = err
	}
}

func outcomeForStatus(status int) string {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return OutcomeDenied
	case status >= 400:
		return OutcomeFailure
	default:
		return OutcomeSuccess
	}
}
