// Package audit implements the append-only audit trail for account and
// mutating operations. It stores safe, redacted metadata only; secrets,
// passwords, tokens, cookies and raw request bodies are never persisted.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Entry is one immutable audit record.
type Entry struct {
	ID            int64          `json:"id"`
	CreatedAt     string         `json:"created_at"`
	ActorType     string         `json:"actor_type"`
	ActorID       string         `json:"actor_id"`
	ActorUsername string         `json:"actor_username"`
	ActorRole     string         `json:"actor_role"`
	AuthMethod    string         `json:"auth_method"`
	IP            string         `json:"ip"`
	UserAgent     string         `json:"user_agent"`
	Action        string         `json:"action"`
	EntityType    string         `json:"entity_type"`
	EntityID      string         `json:"entity_id"`
	Summary       string         `json:"summary"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	Outcome       string         `json:"outcome"`
	HTTPStatus    int            `json:"http_status"`
}

// Filter selects audit entries for List. Blank fields are ignored.
type Filter struct {
	Actor      string
	Action     string
	EntityType string
	EntityID   string
	IP         string
	Outcome    string
	From       string
	To         string
	Limit      int
	Offset     int
}

const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeDenied  = "denied"
)

const timestampLayout = "2006-01-02T15:04:05.000Z"

const createTableSQL = `CREATE TABLE IF NOT EXISTS audit_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at TEXT NOT NULL DEFAULT '',
	actor_type TEXT NOT NULL DEFAULT '',
	actor_id TEXT NOT NULL DEFAULT '',
	actor_username TEXT NOT NULL DEFAULT '',
	actor_role TEXT NOT NULL DEFAULT '',
	auth_method TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL DEFAULT '',
	entity_type TEXT NOT NULL DEFAULT '',
	entity_id TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	metadata TEXT NOT NULL DEFAULT '',
	outcome TEXT NOT NULL DEFAULT '',
	http_status INTEGER NOT NULL DEFAULT 0
)`

// SchemaStatements is the full idempotent audit schema (table + indexes).
var SchemaStatements = []string{
	createTableSQL,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_created_at ON audit_log(created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_actor ON audit_log(actor_username, actor_id)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_action ON audit_log(action)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_entity ON audit_log(entity_type, entity_id)`,
	`CREATE INDEX IF NOT EXISTS idx_audit_log_ip ON audit_log(ip)`,
}

var ensured sync.Map // map[*sql.DB]bool

// Ensure creates the audit table and indexes if they are missing.
func Ensure(db *sql.DB) error {
	if db == nil {
		return errors.New("audit: nil database")
	}
	if _, ok := ensured.Load(db); ok {
		return nil
	}
	for _, stmt := range SchemaStatements {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	ensured.Store(db, true)
	return nil
}

// Meta is a convenience wrapper to build safe metadata maps inline.
func Meta(kv ...any) map[string]any {
	m := make(map[string]any, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			continue
		}
		m[k] = kv[i+1]
	}
	return m
}

func isSensitiveKey(k string) bool {
	lk := strings.ToLower(k)
	for _, s := range []string{
		"password", "passwd", "secret", "token", "hash", "api_key", "apikey",
		"authorization", "cookie", "service_account", "private_key", "csrf",
		"credential", "session", "bearer", "webhook", "client_secret",
	} {
		if strings.Contains(lk, s) {
			return true
		}
	}
	return false
}

// sanitizeMap returns a deep copy of v with sensitive keys redacted.
func sanitizeMap(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				out[k] = "[redacted]"
				continue
			}
			out[k] = sanitizeMap(val)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				out[k] = "[redacted]"
				continue
			}
			out[k] = val
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = sanitizeMap(val)
		}
		return out
	case []string:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = val
		}
		return out
	case string:
		return truncate(x, 4000)
	default:
		return v
	}
}

func encodeMetadata(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(sanitizeMap(m))
	if err != nil {
		return ""
	}
	return truncate(string(b), 8000)
}

func decodeMetadata(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	// Trim on a rune boundary where possible.
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max])
}

// Normalize fills defaults and derives outcome/content lengths. It never
// invents secrets: callers pass allow-listed metadata only, and metadata is
// sanitized again on encode.
func Normalize(e Entry) Entry {
	if e.CreatedAt == "" {
		e.CreatedAt = time.Now().UTC().Format(timestampLayout)
	}
	if e.ActorType == "" {
		if e.ActorID == "" && e.ActorUsername == "" {
			e.ActorType = "anonymous"
		} else {
			e.ActorType = "user"
		}
	}
	if e.ActorRole == "" && e.ActorType == "admin" {
		e.ActorRole = "admin"
	}
	if e.AuthMethod == "" {
		e.AuthMethod = "none"
	}
	if e.Outcome == "" {
		switch {
		case e.HTTPStatus >= 500:
			e.Outcome = OutcomeFailure
		case e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusForbidden:
			e.Outcome = OutcomeDenied
		case e.HTTPStatus >= 400:
			e.Outcome = OutcomeFailure
		default:
			e.Outcome = OutcomeSuccess
		}
	}
	if e.Outcome == OutcomeDenied && e.HTTPStatus == 0 {
		e.HTTPStatus = http.StatusForbidden
	}
	e.CreatedAt = truncate(e.CreatedAt, 40)
	e.ActorType = truncate(e.ActorType, 40)
	e.ActorID = truncate(e.ActorID, 80)
	e.ActorUsername = truncate(e.ActorUsername, 200)
	e.ActorRole = truncate(e.ActorRole, 60)
	e.AuthMethod = truncate(e.AuthMethod, 60)
	e.IP = truncate(e.IP, 100)
	e.UserAgent = truncate(e.UserAgent, 256)
	e.Action = truncate(e.Action, 160)
	e.EntityType = truncate(e.EntityType, 80)
	e.EntityID = truncate(e.EntityID, 120)
	e.Summary = truncate(e.Summary, 500)
	e.Outcome = truncate(e.Outcome, 20)
	return e
}

// Record appends one audit entry. It is best-effort: failures are logged and
// never break the calling request.
func Record(ctx context.Context, db *sql.DB, e Entry) error {
	if db == nil {
		return errors.New("audit: nil database")
	}
	if err := Ensure(db); err != nil {
		log.Printf("[audit] ensure schema failed: %v", err)
		return err
	}
	e = Normalize(e)
	meta := encodeMetadata(e.Metadata)
	_, err := db.ExecContext(ctx, `INSERT INTO audit_log
		(created_at, actor_type, actor_id, actor_username, actor_role, auth_method, ip, user_agent, action, entity_type, entity_id, summary, metadata, outcome, http_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.CreatedAt, e.ActorType, e.ActorID, e.ActorUsername, e.ActorRole, e.AuthMethod,
		e.IP, e.UserAgent, e.Action, e.EntityType, e.EntityID, e.Summary, meta, e.Outcome, e.HTTPStatus)
	if err != nil {
		log.Printf("[audit] insert failed: %v", err)
		return err
	}
	return nil
}

// List returns entries newest-first plus the total number of matching rows.
func List(ctx context.Context, db *sql.DB, f Filter) ([]Entry, int, error) {
	entries := make([]Entry, 0)
	if db == nil {
		return entries, 0, errors.New("audit: nil database")
	}
	if err := Ensure(db); err != nil {
		return entries, 0, err
	}

	var where []string
	var args []any
	if v := strings.TrimSpace(f.Actor); v != "" {
		like := "%" + escapeLike(v) + "%"
		where = append(where, `(actor_username LIKE ? ESCAPE '\' OR actor_id LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	if v := strings.TrimSpace(f.Action); v != "" {
		where = append(where, `action LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(v)+"%")
	}
	if v := strings.TrimSpace(f.EntityType); v != "" {
		where = append(where, `entity_type = ?`)
		args = append(args, v)
	}
	if v := strings.TrimSpace(f.EntityID); v != "" {
		where = append(where, `entity_id = ?`)
		args = append(args, v)
	}
	if v := strings.TrimSpace(f.IP); v != "" {
		where = append(where, `ip LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(v)+"%")
	}
	if v := strings.TrimSpace(f.Outcome); v != "" {
		where = append(where, `outcome = ?`)
		args = append(args, v)
	}
	if v := strings.TrimSpace(f.From); v != "" {
		if len(v) == 10 {
			v += "T00:00:00.000Z"
		}
		where = append(where, `created_at >= ?`)
		args = append(args, v)
	}
	if v := strings.TrimSpace(f.To); v != "" {
		if len(v) == 10 {
			v += "T23:59:59.999Z"
		}
		where = append(where, `created_at <= ?`)
		args = append(args, v)
	}

	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log`+clause, args...).Scan(&total); err != nil {
		return entries, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	query := `SELECT id, created_at, actor_type, actor_id, actor_username, actor_role, auth_method, ip, user_agent, action, entity_type, entity_id, summary, metadata, outcome, http_status
		FROM audit_log` + clause + ` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`
	qargs := append(append([]any{}, args...), limit, offset)
	rows, err := db.QueryContext(ctx, query, qargs...)
	if err != nil {
		return entries, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		var meta string
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.ActorType, &e.ActorID, &e.ActorUsername, &e.ActorRole, &e.AuthMethod, &e.IP, &e.UserAgent, &e.Action, &e.EntityType, &e.EntityID, &e.Summary, &meta, &e.Outcome, &e.HTTPStatus); err != nil {
			return entries, 0, err
		}
		e.Metadata = decodeMetadata(meta)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return entries, 0, err
	}
	return entries, total, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// FilterFromRequest parses the admin query API filters from a Gin context.
func FilterFromRequest(c *gin.Context) Filter {
	limit := 50
	if v, err := strconv.Atoi(c.Query("limit")); err == nil && v > 0 {
		limit = v
	}
	if limit > 500 {
		limit = 500
	}
	offset := 0
	if v, err := strconv.Atoi(c.Query("offset")); err == nil && v >= 0 {
		offset = v
	}
	return Filter{
		Actor:      c.Query("actor"),
		Action:     c.Query("action"),
		EntityType: c.Query("entity_type"),
		EntityID:   c.Query("entity_id"),
		IP:         c.Query("ip"),
		Outcome:    c.Query("status"),
		From:       c.Query("from"),
		To:         c.Query("to"),
		Limit:      limit,
		Offset:     offset,
	}
}

// HandleList is the admin-only query endpoint: GET /api/audit.
func HandleList(db *sql.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		f := FilterFromRequest(c)
		entries, total, err := List(c.Request.Context(), db, f)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to query audit log"})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"entries": entries,
			"total":   total,
			"limit":   f.Limit,
			"offset":  f.Offset,
		})
	}
}
