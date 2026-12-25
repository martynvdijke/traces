package mcp

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"

	"traces/internal/database"
)

type testFixture struct {
	db            *sql.DB
	router        *gin.Engine
	aliceID       int64
	bobID         int64
	aliceToken    string
	bobToken      string
	adminToken    string
	operatorToken string
	alicePrivate  int
	alicePublic   int
	bobPrivate    int
	bobPublic     int
	sealed        int
	deleted       int
}

func newFixture(t *testing.T) *testFixture {
	t.Helper()
	// Use the real database package so migrations, triggers and tables match
	// production.
	dbfile := filepath.Join(t.TempDir(), "traces-test.db")
	rawDB, err := database.Init(database.Config{DBPath: dbfile, MediaPath: t.TempDir()})
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })
	if err := database.Migrate(rawDB); err != nil {
		t.Fatalf("migrate db: %v", err)
	}

	// The default seeded user is the operator/admin identity.
	if _, err := rawDB.Exec(`UPDATE users SET is_admin = 1 WHERE id = 1`); err != nil {
		t.Fatalf("mark default admin: %v", err)
	}

	res, err := rawDB.Exec(`INSERT INTO users (username, display_name, is_admin) VALUES ('alice', 'Alice', 0)`)
	if err != nil {
		t.Fatalf("insert alice: %v", err)
	}
	aliceID, _ := res.LastInsertId()
	res, err = rawDB.Exec(`INSERT INTO users (username, display_name, is_admin) VALUES ('bob', 'Bob', 0)`)
	if err != nil {
		t.Fatalf("insert bob: %v", err)
	}
	bobID, _ := res.LastInsertId()

	fx := &testFixture{
		db:            rawDB,
		aliceID:       aliceID,
		bobID:         bobID,
		aliceToken:    "alice-token-123",
		bobToken:      "bob-token-456",
		adminToken:    "admin-token-789",
		operatorToken: "operator-token-000",
	}
	t.Setenv("TRACES_MCP_TOKEN", fx.operatorToken)

	// Per-user hashed tokens.
	for _, tok := range []struct {
		userID int64
		raw    string
	}{{1, fx.adminToken}, {aliceID, fx.aliceToken}, {bobID, fx.bobToken}} {
		if _, err := rawDB.Exec(`INSERT INTO api_tokens (user_id, name, token_hash) VALUES (?, 'test', ?)`, tok.userID, hashToken(tok.raw)); err != nil {
			t.Fatalf("insert token: %v", err)
		}
	}

	// Persons: Alice's person is linked only to her private event; Bob's only
	// to his private event, so person visibility can be tested.
	res, err = rawDB.Exec(`INSERT INTO persons (name, color) VALUES ('Alice', '#111111')`)
	if err != nil {
		t.Fatalf("insert alice person: %v", err)
	}
	alicePerson, _ := res.LastInsertId()
	res, err = rawDB.Exec(`INSERT INTO persons (name, color) VALUES ('Bob', '#222222')`)
	if err != nil {
		t.Fatalf("insert bob person: %v", err)
	}
	bobPerson, _ := res.LastInsertId()

	insertEvent := func(title, desc, date, location, tags, mediaType, mediaURL string, isPublic int, userID int64, lat, lng any, revealAt, deletedAt string) int {
		t.Helper()
		res, err := rawDB.Exec(`INSERT INTO timeline_events
			(title, description, event_date, location, tags, media_type, media_url, is_public, user_id, latitude, longitude, reveal_at, deleted_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			title, desc, date, location, tags, mediaType, mediaURL, isPublic, userID, lat, lng, revealAt, deletedAt)
		if err != nil {
			t.Fatalf("insert event %s: %v", title, err)
		}
		id, _ := res.LastInsertId()
		return int(id)
	}

	fx.alicePrivate = insertEvent("Alice secret", "private alice note", "2026-01-15", "Amsterdam", "home,secret", "image", "/media/a.jpg", 0, aliceID, 52.37, 4.89, "", "")
	fx.alicePublic = insertEvent("Alice public trip", "public alice note", "2026-02-10", "Paris", "travel", "video", "", 1, aliceID, nil, nil, "", "")
	fx.bobPrivate = insertEvent("Bob secret", "private bob note", "2026-03-05", "Berlin", "secret,bob", "image", "", 0, bobID, nil, nil, "", "")
	fx.bobPublic = insertEvent("Bob public trip", "public bob note", "2026-04-01", "Rome", "travel,public", "image", "", 1, bobID, nil, nil, "", "")
	fx.sealed = insertEvent("Future capsule", "sealed note", "2026-05-01", "Amsterdam", "future", "image", "", 1, aliceID, nil, nil, "2999-01-01T00:00:00Z", "")
	fx.deleted = insertEvent("Deleted memory", "deleted note", "2026-06-01", "Madrid", "gone", "image", "", 1, aliceID, nil, nil, "", "2026-06-02 00:00:00")

	if _, err := rawDB.Exec(`INSERT INTO event_people (event_id, person_id) VALUES (?, ?)`, fx.alicePrivate, alicePerson); err != nil {
		t.Fatalf("link alice person: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO event_people (event_id, person_id) VALUES (?, ?)`, fx.bobPrivate, bobPerson); err != nil {
		t.Fatalf("link bob person: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO share_tokens (token, event_ids, year, expires_at) VALUES ('share-secret-token-xyz', '1,2', '2026', '2999-01-01')`); err != nil {
		t.Fatalf("insert share token: %v", err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	svc := New(rawDB)
	router.Any("/api/mcp", svc.AuthMiddleware(), svc.Handle)
	fx.router = router
	return fx
}

type envelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) envelope {
	t.Helper()
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("invalid JSON-RPC envelope (%q): %v", w.Body.String(), err)
	}
	return env
}

func postRaw(t *testing.T, router http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func postRPC(t *testing.T, router http.Handler, token, method string, params any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		payload["params"] = params
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	return postRaw(t, router, token, string(b))
}

func callTool(t *testing.T, fx *testFixture, token, name string, args any) (map[string]any, bool, string) {
	t.Helper()
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	w := postRPC(t, fx.router, token, "tools/call", params)
	if w.Code != http.StatusOK {
		t.Fatalf("tool %s: expected 200, got %d: %s", name, w.Code, w.Body.String())
	}
	env := decodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("tool %s: unexpected RPC error %+v", name, env.Error)
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatalf("tool %s: invalid result: %v", name, err)
	}
	text := ""
	if len(result.Content) > 0 {
		text = result.Content[0].Text
	}
	// The text content must always be valid JSON mirroring structuredContent
	// for successful tool calls.
	if !result.IsError && text != "" {
		var mirrored map[string]any
		if err := json.Unmarshal([]byte(text), &mirrored); err != nil {
			t.Fatalf("tool %s: text content is not JSON: %v", name, err)
		}
	}
	return result.StructuredContent, result.IsError, text
}

func mapSlice(t *testing.T, v any) []map[string]any {
	t.Helper()
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("expected array, got %T", v)
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("expected object item, got %T", item)
		}
		out = append(out, m)
	}
	return out
}

func num(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return -1
}

func titles(t *testing.T, out map[string]any) []string {
	t.Helper()
	evs := mapSlice(t, out["events"])
	outTitles := make([]string, 0, len(evs))
	for _, e := range evs {
		outTitles = append(outTitles, e["title"].(string))
	}
	return outTitles
}

func hasTitle(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func TestMCP_AuthAndTransport(t *testing.T) {
	fx := newFixture(t)

	// Non-POST methods return 405 + Allow: POST even without credentials.
	req := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	rec := httptest.NewRecorder()
	fx.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: expected 405, got %d", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != "POST" {
		t.Errorf("GET: Allow = %q, want POST", got)
	}
	if env := decodeEnvelope(t, rec); env.Error == nil || env.Error.Code != -32600 {
		t.Errorf("GET: expected JSON-RPC -32600, got %+v", env.Error)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch} {
		r := httptest.NewRequest(method, "/api/mcp", nil)
		w := httptest.NewRecorder()
		fx.router.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: expected 405, got %d", method, w.Code)
		}
	}

	// Missing/invalid bearer credentials return 401 JSON + WWW-Authenticate.
	body := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, tc := range []struct {
		name    string
		token   string
		cookie  string
		want401 bool
	}{
		{"missing", "", "", true},
		{"invalid", "wrong-token", "", true},
		{"session cookie only", "", "some-session-cookie", true},
		{"wrong bearer plus cookie", "wrong-token", "some-session-cookie", true},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.cookie != "" {
			r.Header.Set("Cookie", "session="+tc.cookie)
		}
		w := httptest.NewRecorder()
		fx.router.ServeHTTP(w, r)
		if tc.want401 {
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s: expected 401, got %d", tc.name, w.Code)
				continue
			}
			if got := w.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("%s: WWW-Authenticate = %q, want Bearer", tc.name, got)
			}
			if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Errorf("%s: expected JSON content type, got %q", tc.name, ct)
			}
			if env := decodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32001 {
				t.Errorf("%s: expected JSON-RPC -32001, got %+v", tc.name, env.Error)
			}
		}
	}

	// Non-JSON content type is rejected.
	r := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("Authorization", "Bearer "+fx.operatorToken)
	w := httptest.NewRecorder()
	fx.router.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: expected 415, got %d", w.Code)
	}

	// Protocol negotiation covers every supported revision and falls back.
	for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25", "1999-01-01"} {
		want := version
		if version == "1999-01-01" {
			want = "2025-11-25"
		}
		w := postRaw(t, fx.router, fx.operatorToken,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("initialize %s: expected 200, got %d: %s", version, w.Code, w.Body.String())
		}
		if got := w.Header().Get("MCP-Protocol-Version"); got != want {
			t.Errorf("initialize %s: MCP-Protocol-Version = %q, want %q", version, got, want)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("initialize %s: Cache-Control = %q, want no-store", version, got)
		}
		env := decodeEnvelope(t, w)
		if env.Error != nil {
			t.Fatalf("initialize %s RPC error: %+v", version, env.Error)
		}
		var init struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools map[string]any `json:"tools"`
			} `json:"capabilities"`
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal(env.Result, &init); err != nil {
			t.Fatalf("decode initialize: %v", err)
		}
		if init.ProtocolVersion != want {
			t.Errorf("initialize %s: result protocol = %q, want %q", version, init.ProtocolVersion, want)
		}
		if init.ServerInfo.Name != "traces" || init.ServerInfo.Version != "1.0.0" {
			t.Errorf("initialize %s: serverInfo = %+v", version, init.ServerInfo)
		}
		if init.Capabilities.Tools == nil || init.Capabilities.Tools["listChanged"] != false {
			t.Errorf("initialize %s: tools capability = %+v", version, init.Capabilities.Tools)
		}
		if init.Instructions == "" {
			t.Errorf("initialize %s: empty instructions", version)
		}
	}

	// Notifications receive 202 with an empty body.
	wn := postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if wn.Code != http.StatusAccepted {
		t.Errorf("notification: expected 202, got %d", wn.Code)
	}
	if wn.Body.Len() != 0 {
		t.Errorf("notification: expected empty body, got %q", wn.Body.String())
	}

	// Ping returns {} with protocol/cache headers.
	wp := postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if wp.Code != http.StatusOK {
		t.Fatalf("ping: expected 200, got %d", wp.Code)
	}
	penv := decodeEnvelope(t, wp)
	if penv.Error != nil || strings.TrimSpace(string(penv.Result)) != "{}" {
		t.Errorf("ping: result=%s error=%+v", penv.Result, penv.Error)
	}
	if wp.Header().Get("MCP-Protocol-Version") != "2025-11-25" {
		t.Errorf("ping: MCP-Protocol-Version = %q", wp.Header().Get("MCP-Protocol-Version"))
	}
	if wp.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("ping: Cache-Control = %q", wp.Header().Get("Cache-Control"))
	}

	// tools/list exposes the read tools plus the safe write tool set.
	wl := postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
	if wl.Code != http.StatusOK {
		t.Fatalf("tools/list: expected 200, got %d", wl.Code)
	}
	lenv := decodeEnvelope(t, wl)
	if lenv.Error != nil {
		t.Fatalf("tools/list RPC error: %+v", lenv.Error)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(lenv.Result, &list); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	wantTools := map[string]bool{
		"list_events": true, "search_events": true, "get_event": true,
		"year_stats": true, "tag_frequency": true, "list_persons": true,
		"create_event": true, "update_event": true, "delete_event": true,
		"restore_events": true, "toggle_favorite": true, "batch_update_events": true,
		"save_person": true, "delete_person": true,
		"save_collection": true, "delete_collection": true,
		"add_event_to_collection": true, "remove_event_from_collection": true,
		"save_template": true, "delete_template": true, "apply_template": true,
		"unseal_capsule": true, "create_share_link": true,
	}
	if len(list.Tools) != len(wantTools) {
		t.Errorf("tools/list returned %d tools, want %d", len(list.Tools), len(wantTools))
	}
	for _, tool := range list.Tools {
		if !wantTools[tool.Name] {
			t.Errorf("unexpected tool %q", tool.Name)
		}
		if tool.Description == "" {
			t.Errorf("tool %s has empty description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" || tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s has invalid schema: %+v", tool.Name, tool.InputSchema)
		}
	}
	if len(list.Tools) == len(wantTools) {
		for name := range wantTools {
			found := false
			for _, tool := range list.Tools {
				if tool.Name == name {
					found = true
				}
			}
			if !found {
				t.Errorf("tools/list missing %s", name)
			}
		}
	}

	// Malformed input handling.
	for _, tc := range []struct {
		name     string
		body     string
		wantCode int
		wantRPC  int
	}{
		{"malformed json", `{not-json`, http.StatusBadRequest, -32700},
		{"wrong version", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, http.StatusBadRequest, -32600},
		{"batch", `[]`, http.StatusBadRequest, -32600},
	} {
		w := postRaw(t, fx.router, fx.operatorToken, tc.body)
		if w.Code != tc.wantCode {
			t.Errorf("%s: expected %d, got %d", tc.name, tc.wantCode, w.Code)
		}
		if env := decodeEnvelope(t, w); env.Error == nil || env.Error.Code != tc.wantRPC {
			t.Errorf("%s: expected RPC %d, got %+v", tc.name, tc.wantRPC, env.Error)
		}
	}
	w = postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","id":5,"method":"does/not/exist"}`)
	if env := decodeEnvelope(t, w); w.Code != http.StatusOK || env.Error == nil || env.Error.Code != -32601 {
		t.Errorf("unknown method: code=%d error=%+v", w.Code, env.Error)
	}
	w = postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"nope"}}`)
	if env := decodeEnvelope(t, w); env.Error == nil || env.Error.Code != -32602 {
		t.Errorf("unknown tool: expected -32602, got %+v", env.Error)
	}
	w = postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_events","arguments":"bad"}}`)
	env := decodeEnvelope(t, w)
	if env.Error != nil {
		t.Fatalf("bad arguments should be a tool error, got RPC error %+v", env.Error)
	}
	var toolErr struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(env.Result, &toolErr); err != nil {
		t.Fatalf("decode tool error: %v", err)
	}
	if !toolErr.IsError || len(toolErr.Content) == 0 || !strings.Contains(toolErr.Content[0].Text, "invalid tool arguments") {
		t.Errorf("expected tool error for invalid arguments, got %+v", toolErr)
	}

	// Oversized bodies (> 4 MiB) return 413.
	big := `{"jsonrpc":"2.0","id":8,"method":"ping","pad":"` + strings.Repeat("a", 4<<20) + `"}`
	w = postRaw(t, fx.router, fx.operatorToken, big)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: expected 413, got %d", w.Code)
	}

	// Direct handler invocation without identity returns 401.
	gin.SetMode(gin.TestMode)
	direct := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(direct)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	New(fx.db).Handle(c)
	if direct.Code != http.StatusUnauthorized {
		t.Errorf("handler without identity: expected 401, got %d", direct.Code)
	}
}
