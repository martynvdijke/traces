package auth

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

func TestLoginUsesConfiguredSessionTTL(t *testing.T) {
	t.Setenv("SESSION_TTL", "72h")
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Exec(`CREATE TABLE admin_users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, password TEXT)`)
	db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, display_name TEXT DEFAULT '', email TEXT DEFAULT '', color TEXT DEFAULT '', password_hash TEXT DEFAULT '', is_admin INTEGER DEFAULT 0)`)
	hash, _ := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	db.Exec(`INSERT INTO admin_users (username, password) VALUES ('admin', ?)`, string(hash))
	db.Exec(`INSERT INTO users (id, username, password_hash) VALUES (5, 'alice', ?)`, string(hash))

	sessions := NewSessionStore()
	sessions.SetDB(db)
	svc := New(Deps{DB: db, Sessions: sessions})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/login", svc.HandleLogin)

	for _, tc := range []struct{ user, pass string }{
		{"admin", "password123"},
		{"alice", "password123"},
	} {
		w := httptest.NewRecorder()
		body := `{"username":"` + tc.user + `","password":"` + tc.pass + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s login status = %d body=%s", tc.user, w.Code, w.Body.String())
		}
		var ck *http.Cookie
		for _, c := range w.Result().Cookies() {
			if c.Name == "session" {
				ck = c
			}
		}
		if ck == nil {
			t.Fatalf("%s login set no session cookie", tc.user)
		}
		if ck.MaxAge != int((72*time.Hour)/time.Second) {
			t.Errorf("%s cookie MaxAge = %d, want %d", tc.user, ck.MaxAge, int((72*time.Hour)/time.Second))
		}
		info, ok := sessions.Get(ck.Value)
		if !ok {
			t.Fatalf("%s session not stored", tc.user)
		}
		if info.ExpiresAt < time.Now().Add(72*time.Hour-time.Minute).Unix() {
			t.Errorf("%s session expiry = %d, want ~72h", tc.user, info.ExpiresAt)
		}
	}

	// Setup path (no admin users yet) must use the same TTL.
	setupDB, _ := sql.Open("sqlite3", ":memory:")
	defer setupDB.Close()
	setupDB.Exec(`CREATE TABLE admin_users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, password TEXT)`)
	setupDB.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, display_name TEXT DEFAULT '', email TEXT DEFAULT '', color TEXT DEFAULT '')`)
	setupSessions := NewSessionStore()
	setupSvc := New(Deps{DB: setupDB, Sessions: setupSessions})
	r2 := gin.New()
	r2.POST("/api/login", setupSvc.HandleLogin)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"admin","password":"password123","setup":true}`))
	req.Header.Set("Content-Type", "application/json")
	r2.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("setup status = %d body=%s", w.Code, w.Body.String())
	}
	var ck *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" {
			ck = c
		}
	}
	if ck == nil || ck.MaxAge != int((72*time.Hour)/time.Second) {
		t.Fatalf("setup session cookie = %+v", ck)
	}
	var resp map[string]string
	json.Unmarshal(w.Body.Bytes(), &resp)
}
