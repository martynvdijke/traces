package auth

import (
	"testing"
	"time"
)

func TestSessionTTLFromEnv(t *testing.T) {
	t.Setenv("SESSION_TTL", "")
	if got := sessionTTLFromEnv(); got != DefaultSessionTTL {
		t.Errorf("unset SESSION_TTL = %v, want %v", got, DefaultSessionTTL)
	}
	if DefaultSessionTTL != 2160*time.Hour {
		t.Errorf("DefaultSessionTTL = %v, want 2160h", DefaultSessionTTL)
	}
	for _, raw := range []string{"nonsense", "-1h", "0s"} {
		t.Setenv("SESSION_TTL", raw)
		if got := sessionTTLFromEnv(); got != DefaultSessionTTL {
			t.Errorf("SESSION_TTL=%q = %v, want default %v", raw, got, DefaultSessionTTL)
		}
	}
	t.Setenv("SESSION_TTL", "72h")
	if got := sessionTTLFromEnv(); got != 72*time.Hour {
		t.Errorf("SESSION_TTL=72h = %v, want 72h", got)
	}
	store := NewSessionStore()
	if store.TTL() != 72*time.Hour {
		t.Errorf("store TTL = %v, want 72h", store.TTL())
	}
}

func TestSessionStoreSlidesInMemoryAndSQLite(t *testing.T) {
	db := newSessionDB(t)
	store := NewSessionStoreWithTTL(100 * time.Hour)
	store.SetDB(db)

	now := time.Now().Unix()
	// Remaining lifetime 10h < half of 100h: must slide to now + 100h.
	store.Set("sess-slide", SessionInfo{UserID: 7, ExpiresAt: now + 10*3600})

	info, ok := store.Get("sess-slide")
	if !ok {
		t.Fatal("session missing")
	}
	wantMin := now + 100*3600 - 5
	if info.ExpiresAt < wantMin {
		t.Errorf("in-memory expiry = %d, want about %d", info.ExpiresAt, now+100*3600)
	}
	var dbExpiry int64
	if err := db.QueryRow("SELECT expires_at FROM sessions WHERE id = 'sess-slide'").Scan(&dbExpiry); err != nil {
		t.Fatal(err)
	}
	if dbExpiry != info.ExpiresAt {
		t.Errorf("sqlite expiry = %d, want %d", dbExpiry, info.ExpiresAt)
	}

	// Fresh enough session (remaining 90h >= 50h) must not be extended.
	store.Set("sess-stable", SessionInfo{UserID: 7, ExpiresAt: now + 90*3600})
	stable, ok := store.Get("sess-stable")
	if !ok {
		t.Fatal("stable session missing")
	}
	if stable.ExpiresAt != now+90*3600 {
		t.Errorf("stable expiry changed to %d, want %d", stable.ExpiresAt, now+90*3600)
	}

	// Cache-miss read from SQLite must also slide and persist the new expiry.
	db.Exec(`INSERT INTO sessions (id, user_id, expires_at, csrf) VALUES ('sess-db', 9, ?, 'tok')`, now+5*3600)
	fresh := NewSessionStoreWithTTL(100 * time.Hour)
	fresh.SetDB(db)
	got, ok := fresh.Get("sess-db")
	if !ok {
		t.Fatal("db session missing")
	}
	if got.UserID != 9 || got.ExpiresAt < wantMin {
		t.Errorf("db fallback session = %+v, want user 9 and expiry about %d", got, now+100*3600)
	}
	if err := db.QueryRow("SELECT expires_at FROM sessions WHERE id = 'sess-db'").Scan(&dbExpiry); err != nil {
		t.Fatal(err)
	}
	if dbExpiry != got.ExpiresAt {
		t.Errorf("db fallback did not persist slide: sqlite=%d in-memory=%d", dbExpiry, got.ExpiresAt)
	}
}

func TestSessionStoreRejectsAndDeletesExpired(t *testing.T) {
	db := newSessionDB(t)
	store := NewSessionStoreWithTTL(time.Hour)
	store.SetDB(db)
	old := time.Now().Add(-time.Minute).Unix()
	store.Set("expired-mem", SessionInfo{UserID: 1, ExpiresAt: old})
	if _, ok := store.Get("expired-mem"); ok {
		t.Error("expired in-memory session should be invalid")
	}
	var count int
	db.QueryRow("SELECT COUNT(*) FROM sessions WHERE id = 'expired-mem'").Scan(&count)
	if count != 0 {
		t.Error("expired in-memory session row was not deleted")
	}

	db.Exec("INSERT INTO sessions (id, user_id, expires_at) VALUES ('expired-db', 1, ?)", old)
	fresh := NewSessionStoreWithTTL(time.Hour)
	fresh.SetDB(db)
	if _, ok := fresh.Get("expired-db"); ok {
		t.Error("expired persisted session should be invalid")
	}
	db.QueryRow("SELECT COUNT(*) FROM sessions WHERE id = 'expired-db'").Scan(&count)
	if count != 0 {
		t.Error("expired persisted session row was not deleted")
	}
}
