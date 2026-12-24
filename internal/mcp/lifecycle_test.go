package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestMCP_TokenLifecycleAndScoping(t *testing.T) {
	fx := newFixture(t)

	// Revoked and expired tokens are rejected uniformly with 401.
	if _, err := fx.db.Exec(`INSERT INTO api_tokens (user_id, name, token_hash, revoked_at) VALUES (?, 'revoked', ?, datetime('now'))`, fx.bobID, hashToken("revoked-token")); err != nil {
		t.Fatalf("insert revoked token: %v", err)
	}
	if _, err := fx.db.Exec(`INSERT INTO api_tokens (user_id, name, token_hash, expires_at) VALUES (?, 'expired', ?, '2000-01-01 00:00:00')`, fx.bobID, hashToken("expired-token")); err != nil {
		t.Fatalf("insert expired token: %v", err)
	}
	for _, token := range []string{"revoked-token", "expired-token", "unknown-token"} {
		w := postRaw(t, fx.router, token, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("token %q: expected 401, got %d", token, w.Code)
		}
	}

	// A token with a future expiry authenticates as its owner and updates
	// last_used_at.
	future := "future-token"
	if _, err := fx.db.Exec(`INSERT INTO api_tokens (user_id, name, token_hash, expires_at) VALUES (?, 'future', ?, '2999-01-01 00:00:00')`, fx.bobID, hashToken(future)); err != nil {
		t.Fatalf("insert future token: %v", err)
	}
	out, isErr, text := callTool(t, fx, future, "list_events", map[string]any{})
	if isErr {
		t.Fatalf("future token list_events error: %s", text)
	}
	got := titles(t, out)
	if len(got) != 3 || !hasTitle(got, "Bob secret") || hasTitle(got, "Alice secret") {
		t.Errorf("future token scope = %v, want Bob's visible events only", got)
	}
	var lastUsed string
	if err := fx.db.QueryRow(`SELECT COALESCE(last_used_at, '') FROM api_tokens WHERE token_hash = ?`, hashToken(future)).Scan(&lastUsed); err != nil {
		t.Fatalf("read last_used_at: %v", err)
	}
	if lastUsed == "" {
		t.Error("expected last_used_at to be recorded for a used token")
	}

	// Malformed Authorization headers do not authenticate.
	for _, authHeader := range []string{"", "Bearer", "Bearer   ", "Basic abc", "bearer"} {
		req := newPostRequest(authHeader, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		w := serve(fx, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q: expected 401, got %d", authHeader, w.Code)
		}
	}

	// Lowercase scheme is still accepted per RFC 6750.
	req := newPostRequest("bearer "+fx.operatorToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if w := serve(fx, req); w.Code != http.StatusOK {
		t.Errorf("lowercase bearer scheme: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// When TRACES_MCP_TOKEN is unset, the env path is inactive and only
	// hashed per-user tokens authenticate.
	t.Setenv("TRACES_MCP_TOKEN", "")
	if w := postRaw(t, fx.router, fx.operatorToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Errorf("operator token with env unset: expected 401, got %d", w.Code)
	}
	if w := postRaw(t, fx.router, fx.aliceToken, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusOK {
		t.Errorf("per-user token with env unset: expected 200, got %d", w.Code)
	}
}

func newPostRequest(authorization, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return req
}

func serve(fx *testFixture, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	fx.router.ServeHTTP(rec, req)
	return rec
}
