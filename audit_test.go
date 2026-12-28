package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"

	"traces/internal/audit"
	"traces/internal/database"
	"traces/internal/httpx"
	"traces/internal/mcp"
	"traces/internal/models"
)

func auditTestDB(t *testing.T) *sql.DB {
	t.Helper()
	testDB := newTestDB(t)
	testDB.SetMaxOpenConns(1)
	if err := database.Migrate(testDB); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return testDB
}

func auditRouter(t *testing.T, testDB *sql.DB) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	if err := r.SetTrustedProxies([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	r.Use(audit.RequestMiddleware(testDB))
	r.POST("/api/login", authSvc.HandleLogin)
	r.POST("/api/logout", authSvc.HandleLogout)

	g := r.Group("/api")
	g.Use(authSvc.AuthMiddlewareGin(), authSvc.CSRFMiddleware())
	g.GET("/csrf-token", authSvc.GetCSRFToken)
	g.POST("/events", eventsSvc.SaveEvent)
	g.DELETE("/events", eventsSvc.DeleteEvent)
	g.POST("/email/config", authSvc.RequireAdmin(), integrationsSvc.SaveEmailConfig)
	g.POST("/fallback", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	g.GET("/audit", authSvc.RequireAdmin(), audit.HandleList(testDB))
	return r
}

func seedUsers(t *testing.T, db *sql.DB) {
	t.Helper()
	adminHash, err := bcrypt.GenerateFromPassword([]byte("admin-secret-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO admin_users (username, password) VALUES (?, ?)", "auditadmin", string(adminHash)); err != nil {
		t.Fatal(err)
	}
	familyHash, err := bcrypt.GenerateFromPassword([]byte("family-secret-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users (username, display_name, email, color, password_hash, is_admin) VALUES (?, ?, ?, ?, ?, 0)",
		"family", "Family User", "family@example.com", models.DefaultColor, string(familyHash)); err != nil {
		t.Fatal(err)
	}
}

func loginRequest(t *testing.T, router http.Handler, username, password, ip string) (*httptest.ResponseRecorder, string, string) {
	t.Helper()
	body := fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "audit-test-agent")
	if ip != "" {
		req.RemoteAddr = ip + ":4567"
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var cookie, csrf string
	for _, ck := range w.Result().Cookies() {
		if ck.Name == "session" && ck.Value != "" {
			cookie = "session=" + ck.Value
			if tok, ok := authSessions.GetCSRF(ck.Value); ok {
				csrf = tok
			}
		}
	}
	return w, cookie, csrf
}

func authedJSON(t *testing.T, router http.Handler, method, target, cookie, csrf, body, ip string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "audit-test-agent")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if ip != "" {
		req.RemoteAddr = ip + ":4567"
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func listAudit(t *testing.T, db *sql.DB, f audit.Filter) ([]audit.Entry, int) {
	t.Helper()
	if f.Limit == 0 {
		f.Limit = 200
	}
	entries, total, err := audit.List(t.Context(), db, f)
	if err != nil {
		t.Fatalf("audit.List: %v", err)
	}
	return entries, total
}

func TestAuditMigrationCreatesTableAndVersion(t *testing.T) {
	// Fresh database: Migrate creates the table, indexes and advances version.
	testDB := auditTestDB(t)
	var version int
	if err := testDB.QueryRow("SELECT MAX(version) FROM schema_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != models.CurrentSchemaVersion {
		t.Fatalf("schema version = %d, want %d", version, models.CurrentSchemaVersion)
	}
	if models.CurrentSchemaVersion < 32 {
		t.Fatalf("CurrentSchemaVersion = %d, want at least 32", models.CurrentSchemaVersion)
	}
	var cols int
	if err := testDB.QueryRow("SELECT COUNT(*) FROM pragma_table_info('audit_log') WHERE name IN ('actor_type','actor_id','actor_username','actor_role','auth_method','ip','user_agent','action','entity_type','entity_id','summary','metadata','outcome','http_status')").Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != 14 {
		t.Fatalf("audit_log columns = %d, want 14", cols)
	}
	for _, idx := range []string{"idx_audit_log_created_at", "idx_audit_log_actor", "idx_audit_log_action", "idx_audit_log_entity", "idx_audit_log_ip"} {
		var n int
		if err := testDB.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", idx).Scan(&n); err != nil || n != 1 {
			t.Errorf("expected index %s, found %d (err=%v)", idx, n, err)
		}
	}
	// CreateTables must stay idempotent on a fresh schema.
	database.CreateTables(testDB)

	// Version 31 -> 32 step creates the audit table on an existing database.
	raw, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	if _, err := raw.Exec(`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO schema_version (version) VALUES (31)`); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigration(raw, 31); err != nil {
		t.Fatalf("RunMigration(31): %v", err)
	}
	var tableCount int
	if err := raw.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='audit_log'").Scan(&tableCount); err != nil || tableCount != 1 {
		t.Fatalf("audit_log missing after migration 31->32 (count=%d err=%v)", tableCount, err)
	}
}

func TestAuditLoginSuccessAndFailure(t *testing.T) {
	testDB := auditTestDB(t)
	seedUsers(t, testDB)
	router := auditRouter(t, testDB)

	// Failed login: attempted username recorded, password never stored.
	w, _, _ := loginRequest(t, router, "auditadmin", "wrong-password-123", "203.0.113.10")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("failed login status = %d, want 401", w.Code)
	}
	entries, _ := listAudit(t, testDB, audit.Filter{Action: "auth.login.failure", Limit: 10})
	if len(entries) != 1 {
		t.Fatalf("login failure entries = %d, want 1", len(entries))
	}
	fail := entries[0]
	if fail.ActorUsername != "auditadmin" || fail.Outcome != audit.OutcomeFailure || fail.IP != "203.0.113.10" {
		t.Errorf("unexpected failure entry: %+v", fail)
	}
	if fail.AuthMethod != "password" || fail.EntityType != "user" || fail.UserAgent != "audit-test-agent" {
		t.Errorf("unexpected failure audit fields: %+v", fail)
	}
	if strings.Contains(fail.Summary, "wrong-password-123") {
		t.Errorf("password leaked in summary: %q", fail.Summary)
	}

	// Successful login.
	w, cookie, _ := loginRequest(t, router, "auditadmin", "admin-secret-pw", "203.0.113.11")
	if w.Code != http.StatusOK || cookie == "" {
		t.Fatalf("login failed: status=%d cookie=%q body=%s", w.Code, cookie, w.Body.String())
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "auth.login.success", Limit: 10})
	if len(entries) != 1 {
		t.Fatalf("login success entries = %d, want 1", len(entries))
	}
	ok := entries[0]
	if ok.ActorUsername != "auditadmin" || ok.ActorRole != "admin" || ok.ActorID != "0" || ok.Outcome != audit.OutcomeSuccess {
		t.Errorf("unexpected login success entry: %+v", ok)
	}
	if ok.IP != "203.0.113.11" {
		t.Errorf("login success ip = %q", ok.IP)
	}

	// No raw password/session id may appear anywhere in the audit table.
	var leaked int
	testDB.QueryRow("SELECT COUNT(*) FROM audit_log WHERE metadata LIKE '%admin-secret-pw%' OR summary LIKE '%admin-secret-pw%' OR metadata LIKE '%wrong-password-123%'").Scan(&leaked)
	if leaked != 0 {
		t.Errorf("secret values leaked into audit_log (%d rows)", leaked)
	}
	rows, err := testDB.Query("SELECT metadata, summary FROM audit_log")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	sessionToken := strings.TrimPrefix(cookie, "session=")
	for rows.Next() {
		var meta, summary string
		if err := rows.Scan(&meta, &summary); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(meta, sessionToken) || strings.Contains(summary, sessionToken) {
			t.Errorf("session token leaked into audit row")
		}
	}
}

func TestAuditEventSaveDeleteAndFallback(t *testing.T) {
	testDB := auditTestDB(t)
	seedUsers(t, testDB)
	router := auditRouter(t, testDB)

	w, cookie, csrf := loginRequest(t, router, "auditadmin", "admin-secret-pw", "203.0.113.20")
	if w.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}
	if csrf == "" {
		// Fetch via endpoint if not cached on the response path.
		req := httptest.NewRequest(http.MethodGet, "/api/csrf-token", nil)
		req.Header.Set("Cookie", cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		csrf = out.Token
	}

	// Save event.
	body := `{"title":"Audit Event","description":"desc","date":"2026-04-02","location":"Home","media_type":"image","tags":"a,b","is_public":true}`
	w = authedJSON(t, router, http.MethodPost, "/api/events", cookie, csrf, body, "203.0.113.21")
	if w.Code != http.StatusOK {
		t.Fatalf("save event status = %d body=%s", w.Code, w.Body.String())
	}
	var saved models.TimelineEvent
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.ID == 0 {
		t.Fatalf("save event response: %s (err=%v)", w.Body.String(), err)
	}

	entries, _ := listAudit(t, testDB, audit.Filter{Action: "event.create", Limit: 10})
	if len(entries) != 1 {
		t.Fatalf("event.create entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.ActorUsername != "Admin" || e.ActorRole != "admin" || e.AuthMethod != "session" {
		t.Errorf("unexpected actor fields: %+v", e)
	}
	if e.IP != "203.0.113.21" || e.EntityType != "event" || e.EntityID != fmt.Sprintf("%d", saved.ID) {
		t.Errorf("unexpected entity/ip: %+v", e)
	}
	if e.Outcome != audit.OutcomeSuccess || e.Metadata["title"] != "Audit Event" || e.Metadata["date"] != "2026-04-02" {
		t.Errorf("unexpected metadata/outcome: %+v", e)
	}
	if e.Metadata["location"] != "Home" || e.Metadata["is_public"] != true {
		t.Errorf("metadata missing safe fields: %+v", e.Metadata)
	}

	// Explicit audit suppresses the generic fallback row for the same request.
	if fallback, _ := listAudit(t, testDB, audit.Filter{Action: "http.post./api/events", Limit: 10}); len(fallback) != 0 {
		t.Errorf("unexpected fallback row for explicitly audited request: %+v", fallback)
	}

	// Delete event.
	w = authedJSON(t, router, http.MethodDelete, fmt.Sprintf("/api/events?id=%d", saved.ID), cookie, csrf, "", "203.0.113.22")
	if w.Code != http.StatusOK {
		t.Fatalf("delete event status = %d body=%s", w.Code, w.Body.String())
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "event.delete", EntityType: "event", EntityID: fmt.Sprintf("%d", saved.ID)})
	if len(entries) != 1 {
		t.Fatalf("event.delete entries = %d, want 1", len(entries))
	}
	if entries[0].Metadata["title"] != "Audit Event" || entries[0].IP != "203.0.113.22" {
		t.Errorf("unexpected delete audit: %+v", entries[0])
	}

	// Authenticated route with no explicit audit gets the generic fallback.
	w = authedJSON(t, router, http.MethodPost, "/api/fallback", cookie, csrf, `{}`, "203.0.113.23")
	if w.Code != http.StatusOK {
		t.Fatalf("fallback route status = %d", w.Code)
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "http.post./api/fallback"})
	if len(entries) != 1 {
		t.Fatalf("fallback entries = %d, want 1", len(entries))
	}
	fb := entries[0]
	if fb.ActorUsername != "Admin" || fb.AuthMethod != "session" || fb.Outcome != audit.OutcomeSuccess || fb.HTTPStatus != 200 {
		t.Errorf("unexpected fallback entry: %+v", fb)
	}
	if fb.Metadata["route"] != "/api/fallback" || fb.Metadata["method"] != "POST" {
		t.Errorf("fallback metadata = %+v", fb.Metadata)
	}

	// Denied/unauthenticated mutating attempt is recorded via fallback.
	req := httptest.NewRequest(http.MethodPost, "/api/events", strings.NewReader(`{"title":"nope"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.24:9999"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", rec.Code)
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "http.post./api/events", Limit: 10})
	if len(entries) != 1 {
		t.Fatalf("denied fallback entries = %d, want 1: %+v", len(entries), entries)
	}
	if entries[0].Outcome != audit.OutcomeDenied || entries[0].HTTPStatus != 401 || entries[0].ActorType != "anonymous" || entries[0].IP != "203.0.113.24" {
		t.Errorf("unexpected denied fallback entry: %+v", entries[0])
	}
}

func TestAuditHTMXAndMCPWrites(t *testing.T) {
	testDB := auditTestDB(t)
	seedUsers(t, testDB)

	// Renderer is needed by the HTMX handlers.
	origRenderer := htmxRenderer
	renderer, err := httpx.NewRenderer()
	if err != nil {
		t.Fatalf("NewRenderer: %v", err)
	}
	htmxRenderer = renderer
	eventsSvc = newTestEventsSvc()
	t.Cleanup(func() {
		htmxRenderer = origRenderer
		eventsSvc = newTestEventsSvc()
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1"})
	r.Use(audit.RequestMiddleware(testDB))
	r.POST("/api/login", authSvc.HandleLogin)
	adminHTMX := r.Group("/api/admin")
	adminHTMX.Use(authSvc.AuthMiddlewareGin(), authSvc.CSRFMiddleware())
	eventsSvc.RegisterHTMXRoutes(adminHTMX)
	mcpSvc := mcp.New(testDB)
	r.POST("/api/mcp", mcpSvc.AuthMiddleware(), mcpSvc.Handle)

	w, cookie, csrf := loginRequest(t, r, "auditadmin", "admin-secret-pw", "203.0.113.30")
	if w.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}

	// HTMX create event (form-encoded).
	form := url.Values{"title": {"HTMX Audit Event"}, "date": {"2026-06-01"}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/events", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("User-Agent", "htmx-test-agent")
	req.RemoteAddr = "203.0.113.31:1234"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("htmx save status = %d body=%s", rec.Code, rec.Body.String())
	}
	var eventID int
	if err := testDB.QueryRow("SELECT id FROM timeline_events WHERE title = ?", "HTMX Audit Event").Scan(&eventID); err != nil {
		t.Fatalf("find htmx event: %v", err)
	}
	entries, _ := listAudit(t, testDB, audit.Filter{Action: "event.create", EntityType: "event", EntityID: fmt.Sprintf("%d", eventID)})
	if len(entries) != 1 {
		t.Fatalf("htmx event.create entries = %d, want 1", len(entries))
	}
	if entries[0].ActorUsername != "Admin" || entries[0].IP != "203.0.113.31" || entries[0].Metadata["channel"] != "htmx" {
		t.Errorf("unexpected htmx create audit: %+v", entries[0])
	}

	// HTMX delete event.
	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/admin/events/%d", eventID), nil)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.RemoteAddr = "203.0.113.32:1234"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("htmx delete status = %d", rec.Code)
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "event.delete", EntityType: "event", EntityID: fmt.Sprintf("%d", eventID)})
	if len(entries) != 1 || entries[0].Metadata["channel"] != "htmx" || entries[0].IP != "203.0.113.32" {
		t.Errorf("unexpected htmx delete audit: %+v", entries)
	}

	// MCP write tool with operator bearer token.
	t.Setenv("TRACES_MCP_TOKEN", "mcp-secret-token-value")
	mcpBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_event","arguments":{"title":"MCP Audit Event","date":"2026-07-04"}}}`
	req = httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(mcpBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer mcp-secret-token-value")
	req.Header.Set("User-Agent", "mcp-client/1.0")
	req.RemoteAddr = "203.0.113.33:4321"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("mcp status = %d body=%s", rec.Code, rec.Body.String())
	}
	var mcpEventID int
	if err := testDB.QueryRow("SELECT id FROM timeline_events WHERE title = ?", "MCP Audit Event").Scan(&mcpEventID); err != nil {
		t.Fatalf("find mcp event: %v", err)
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "mcp.create_event", Limit: 10})
	if len(entries) != 1 {
		t.Fatalf("mcp.create_event entries = %d, want 1", len(entries))
	}
	mcpEntry := entries[0]
	if mcpEntry.ActorType != "api_token" || mcpEntry.ActorUsername != "Operator" || mcpEntry.AuthMethod != "bearer" {
		t.Errorf("unexpected mcp actor: %+v", mcpEntry)
	}
	if mcpEntry.IP != "203.0.113.33" || mcpEntry.EntityType != "event" || mcpEntry.EntityID != fmt.Sprintf("%d", mcpEventID) {
		t.Errorf("unexpected mcp entity/ip: %+v", mcpEntry)
	}
	if mcpEntry.Metadata["tool"] != "create_event" || mcpEntry.Metadata["title"] != "MCP Audit Event" {
		t.Errorf("unexpected mcp metadata: %+v", mcpEntry.Metadata)
	}
	// No fallback duplicate for the MCP write call, and no token leaked.
	if fb, _ := listAudit(t, testDB, audit.Filter{Action: "http.post./api/mcp", Limit: 10}); len(fb) != 0 {
		t.Errorf("unexpected mcp fallback entry: %+v", fb)
	}
	var mcpLeak int
	testDB.QueryRow("SELECT COUNT(*) FROM audit_log WHERE summary LIKE '%mcp-secret-token-value%' OR metadata LIKE '%mcp-secret-token-value%'").Scan(&mcpLeak)
	if mcpLeak != 0 {
		t.Errorf("MCP bearer token leaked into audit")
	}

	// MCP failure is recorded as failure.
	mcpBody = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_event","arguments":{"id":999999}}}`
	req = httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(mcpBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer mcp-secret-token-value")
	req.RemoteAddr = "203.0.113.34:4321"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "mcp.delete_event", Limit: 10})
	if len(entries) != 1 || entries[0].Outcome != audit.OutcomeFailure || entries[0].IP != "203.0.113.34" {
		t.Errorf("unexpected mcp failure audit: %+v", entries)
	}
}

func TestAuditAdminAPIAuthAndFilters(t *testing.T) {
	testDB := auditTestDB(t)
	seedUsers(t, testDB)
	router := auditRouter(t, testDB)

	// Seed entries directly with controlled timestamps.
	seed := []audit.Entry{
		{CreatedAt: "2026-01-01T10:00:00.000Z", ActorType: "user", ActorID: "2", ActorUsername: "alice", AuthMethod: "session", IP: "10.0.0.1", Action: "event.create", EntityType: "event", EntityID: "11", Summary: "alice created event #11", Outcome: audit.OutcomeSuccess, HTTPStatus: 200},
		{CreatedAt: "2026-01-02T10:00:00.000Z", ActorType: "user", ActorID: "2", ActorUsername: "alice", AuthMethod: "session", IP: "10.0.0.2", Action: "event.delete", EntityType: "event", EntityID: "11", Summary: "alice deleted event #11", Outcome: audit.OutcomeSuccess, HTTPStatus: 200},
		{CreatedAt: "2026-01-03T10:00:00.000Z", ActorType: "user", ActorID: "3", ActorUsername: "bob", AuthMethod: "session", IP: "10.0.0.3", Action: "auth.login.failure", EntityType: "user", EntityID: "", Summary: "bob failed login", Outcome: audit.OutcomeFailure, HTTPStatus: 401},
		{CreatedAt: "2026-01-04T10:00:00.000Z", ActorType: "user", ActorID: "2", ActorUsername: "alice", AuthMethod: "session", IP: "10.0.0.4", Action: "person.create", EntityType: "person", EntityID: "7", Summary: "alice created person #7", Outcome: audit.OutcomeSuccess, HTTPStatus: 200},
	}
	for _, e := range seed {
		if err := audit.Record(t.Context(), testDB, e); err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}

	// Unauthenticated -> 401.
	req := httptest.NewRequest(http.MethodGet, "/api/audit", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/audit status = %d, want 401", rec.Code)
	}

	// Non-admin family member -> 403.
	w, familyCookie, _ := loginRequest(t, router, "family", "family-secret-pw", "203.0.113.50")
	if w.Code != http.StatusOK || familyCookie == "" {
		t.Fatalf("family login failed: %d %s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/audit", nil)
	req.Header.Set("Cookie", familyCookie)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin /api/audit status = %d, want 403", rec.Code)
	}

	// Admin session.
	w, cookie, _ := loginRequest(t, router, "auditadmin", "admin-secret-pw", "203.0.113.51")
	if w.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d", w.Code)
	}

	getAudit := func(query string) (int, []audit.Entry, int) {
		req := httptest.NewRequest(http.MethodGet, "/api/audit?"+query, nil)
		req.Header.Set("Cookie", cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out struct {
			Entries []audit.Entry `json:"entries"`
			Total   int           `json:"total"`
		}
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode audit response: %v body=%s", err, rec.Body.String())
			}
		}
		return rec.Code, out.Entries, out.Total
	}

	code, all, total := getAudit("limit=2")
	if code != http.StatusOK {
		t.Fatalf("admin /api/audit status = %d", code)
	}
	if len(all) != 2 {
		t.Fatalf("limit=2 returned %d entries", len(all))
	}
	if total < 5 { // 4 seeded + at least the two logins above
		t.Errorf("total = %d, want >= 5", total)
	}
	// Newest first; page 2 continues.
	if all[0].ActorUsername == "" {
		t.Errorf("first entry missing actor: %+v", all[0])
	}
	_, page2, _ := getAudit("limit=2&offset=2")
	if len(page2) != 2 || page2[0].ID >= all[0].ID {
		t.Errorf("pagination ordering unexpected: page1=%+v page2=%+v", all, page2)
	}

	_, byActor, _ := getAudit("actor=alice")
	if len(byActor) != 3 {
		t.Errorf("actor=alice entries = %d, want 3", len(byActor))
	}
	for _, e := range byActor {
		if e.ActorUsername != "alice" {
			t.Errorf("actor filter leaked %q", e.ActorUsername)
		}
	}
	_, byAction, _ := getAudit("action=event.delete")
	if len(byAction) != 1 || byAction[0].EntityID != "11" {
		t.Errorf("action filter unexpected: %+v", byAction)
	}
	_, byEntity, _ := getAudit("entity_type=event&entity_id=11")
	if len(byEntity) < 2 {
		t.Errorf("entity filter entries = %d, want >= 2", len(byEntity))
	}
	for _, e := range byEntity {
		if e.EntityType != "event" || e.EntityID != "11" {
			t.Errorf("entity filter leaked %+v", e)
		}
	}
	_, byIP, _ := getAudit("ip=10.0.0.2")
	if len(byIP) != 1 || byIP[0].IP != "10.0.0.2" {
		t.Errorf("ip filter unexpected: %+v", byIP)
	}
	_, byStatus, _ := getAudit("status=failure")
	if len(byStatus) != 1 || byStatus[0].Outcome != audit.OutcomeFailure {
		t.Errorf("status filter unexpected: %+v", byStatus)
	}
	_, byDate, _ := getAudit("from=2026-01-02&to=2026-01-03")
	if len(byDate) != 2 {
		t.Errorf("date range entries = %d, want 2 (got %+v)", len(byDate), byDate)
	}
	// Oldest seeded entry is included in an explicit range.
	_, oldRange, _ := getAudit("from=2026-01-01&to=2026-01-01")
	if len(oldRange) != 1 || oldRange[0].Summary != "alice created event #11" {
		t.Errorf("single-day range unexpected: %+v", oldRange)
	}
}

func TestAuditRedaction(t *testing.T) {
	testDB := auditTestDB(t)
	seedUsers(t, testDB)
	router := auditRouter(t, testDB)

	// Direct record with sensitive keys and nested structures must redact.
	meta := audit.Meta(
		"password", "super-secret-password",
		"session_token", "tok-123",
		"api_key", "api-key-abc",
		"service_account_json", `{"private_key":"pem-secret"}`,
		"webhook_secret", "whsec-value",
		"nested", map[string]any{"authorization": "Bearer nested-secret", "safe": "visible"},
		"list", []any{map[string]any{"cookie": "session=abc", "note": "ok"}},
	)
	if err := audit.Record(t.Context(), testDB, audit.Entry{
		ActorType: "user", ActorUsername: "tester", Action: "test.redaction", EntityType: "test",
		Summary: "redaction test", Metadata: meta, Outcome: audit.OutcomeSuccess,
	}); err != nil {
		t.Fatal(err)
	}
	entries, _ := listAudit(t, testDB, audit.Filter{Action: "test.redaction"})
	if len(entries) != 1 {
		t.Fatalf("redaction entry count = %d", len(entries))
	}
	var rawMeta string
	if err := testDB.QueryRow("SELECT metadata FROM audit_log WHERE action = 'test.redaction'").Scan(&rawMeta); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"super-secret-password", "tok-123", "api-key-abc", "pem-secret", "whsec-value", "nested-secret", "session=abc"} {
		if strings.Contains(rawMeta, secret) || strings.Contains(entries[0].Summary, secret) {
			t.Errorf("secret %q leaked in audit metadata: %s", secret, rawMeta)
		}
	}
	if !strings.Contains(rawMeta, "visible") || !strings.Contains(rawMeta, "ok") {
		t.Errorf("safe nested metadata was lost: %s", rawMeta)
	}
	if entries[0].Metadata["password"] != "[redacted]" {
		t.Errorf("password key not redacted: %+v", entries[0].Metadata)
	}

	// Integration config save through the API never stores the SMTP password.
	w, cookie, csrf := loginRequest(t, router, "auditadmin", "admin-secret-pw", "203.0.113.60")
	if w.Code != http.StatusOK {
		t.Fatalf("login failed: %d", w.Code)
	}
	configBody := `{"smtp_host":"smtp.example.com","smtp_port":587,"smtp_user":"mailer","smtp_pass":"smtp-pass-very-secret","from_addr":"from@example.com","to_addr":"to@example.com"}`
	w = authedJSON(t, router, http.MethodPost, "/api/email/config", cookie, csrf, configBody, "203.0.113.61")
	if w.Code != http.StatusOK {
		t.Fatalf("email config save status = %d body=%s", w.Code, w.Body.String())
	}
	entries, _ = listAudit(t, testDB, audit.Filter{Action: "settings.email.save"})
	if len(entries) != 1 {
		t.Fatalf("settings.email.save entries = %d", len(entries))
	}
	if entries[0].EntityType != "settings" || entries[0].EntityID != "email" || entries[0].ActorUsername != "Admin" {
		t.Errorf("unexpected config audit entry: %+v", entries[0])
	}
	var raw string
	testDB.QueryRow("SELECT summary || ' ' || metadata FROM audit_log WHERE action = 'settings.email.save'").Scan(&raw)
	if strings.Contains(raw, "smtp-pass-very-secret") {
		t.Errorf("SMTP password leaked into audit: %s", raw)
	}
	// The application still persisted the actual password in email_settings.
	var stored string
	testDB.QueryRow("SELECT smtp_pass FROM email_settings WHERE id = 1").Scan(&stored)
	if stored != "smtp-pass-very-secret" {
		t.Errorf("email password not persisted as before: %q", stored)
	}
}

func TestParseTrustedProxies(t *testing.T) {
	if got := parseTrustedProxies(""); len(got) == 0 || got[0] != "127.0.0.1" {
		t.Errorf("default proxies = %v", got)
	}
	if got := parseTrustedProxies("none"); got != nil {
		t.Errorf("none proxies = %v, want nil", got)
	}
	got := parseTrustedProxies(" 10.1.0.0/16, 192.168.1.5 ")
	if len(got) != 2 || got[0] != "10.1.0.0/16" || got[1] != "192.168.1.5" {
		t.Errorf("parsed proxies = %v", got)
	}
}

// TestAuditTrustedProxyIP verifies that XFF is only honoured from configured
// proxies and otherwise the peer address is recorded.
func TestAuditTrustedProxyIP(t *testing.T) {
	testDB := auditTestDB(t)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1"})
	r.Use(audit.RequestMiddleware(testDB))
	r.POST("/api/free", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })

	// Untrusted peer: XFF ignored.
	req := httptest.NewRequest(http.MethodPost, "/api/free", strings.NewReader(`{}`))
	req.RemoteAddr = "203.0.113.70:1111"
	req.Header.Set("X-Forwarded-For", "198.51.100.77")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	// Trusted loopback peer: XFF honoured.
	req = httptest.NewRequest(http.MethodPost, "/api/free", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:2222"
	req.Header.Set("X-Forwarded-For", "198.51.100.88")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	entries, _ := listAudit(t, testDB, audit.Filter{Action: "http.post./api/free"})
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	// Newest first.
	if entries[0].IP != "198.51.100.88" {
		t.Errorf("trusted proxy ip = %q, want 198.51.100.88", entries[0].IP)
	}
	if entries[1].IP != "203.0.113.70" {
		t.Errorf("untrusted peer ip = %q, want 203.0.113.70", entries[1].IP)
	}
}
