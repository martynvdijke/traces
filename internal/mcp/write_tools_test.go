package mcp

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

func mustCallOK(t *testing.T, fx *testFixture, token, tool string, args map[string]any) map[string]any {
	t.Helper()
	out, isErr, text := callTool(t, fx, token, tool, args)
	if isErr {
		t.Fatalf("%s(%v) unexpected tool error: %s", tool, args, text)
	}
	return out
}

func mustCallErr(t *testing.T, fx *testFixture, token, tool string, args map[string]any) string {
	t.Helper()
	_, isErr, text := callTool(t, fx, token, tool, args)
	if !isErr {
		t.Fatalf("%s(%v) expected tool error, got success", tool, args)
	}
	return text
}

func queryInt(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func queryString(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var s string
	if err := db.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return s
}

func TestMCP_CreateEvent(t *testing.T) {
	fx := newFixture(t)

	out := mustCallOK(t, fx, fx.aliceToken, "create_event", map[string]any{
		"title":       "Alice created",
		"description": "hello",
		"date":        "2026-07-04",
		"location":    "Utrecht",
		"tags":        "new, trip",
		"is_public":   false,
		"person_ids":  []int{1, 2, 2},
		"user_id":     int(fx.bobID),
		"latitude":    52.1,
		"longitude":   5.1,
	})
	id := num(out["id"])
	if id <= 0 {
		t.Fatalf("create_event id = %v", out["id"])
	}
	ev := out["event"].(map[string]any)
	if ev["title"] != "Alice created" || num(ev["id"]) != id {
		t.Errorf("create_event response event = %v", ev)
	}
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM timeline_events WHERE id=?", id); int64(owner) != fx.aliceID {
		t.Errorf("created owner = %d, want alice %d", owner, fx.aliceID)
	}
	var gotUserID int
	if err := fx.db.QueryRow("SELECT COALESCE(user_id,0) FROM timeline_events WHERE id=?", id).Scan(&gotUserID); err != nil || int64(gotUserID) != fx.aliceID {
		t.Errorf("owner forced to caller failed: user_id=%d err=%v", gotUserID, err)
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=?", id); n != 2 {
		t.Errorf("event_people count = %d, want 2 (deduped)", n)
	}
	if primary := queryInt(t, fx.db, "SELECT COALESCE(person_id,0) FROM timeline_events WHERE id=?", id); primary != 1 {
		t.Errorf("primary person_id = %d, want 1", primary)
	}

	// Created private event is visible to Alice and admin, not Bob.
	outAlice := mustCallOK(t, fx, fx.aliceToken, "list_events", map[string]any{"location": "Utrecht"})
	if !hasTitle(titles(t, outAlice), "Alice created") {
		t.Errorf("Alice should see her created event")
	}
	outBob := mustCallOK(t, fx, fx.bobToken, "list_events", map[string]any{"location": "Utrecht"})
	if hasTitle(titles(t, outBob), "Alice created") {
		t.Errorf("Bob should not see Alice's private created event")
	}
	outAdmin := mustCallOK(t, fx, fx.operatorToken, "list_events", map[string]any{"location": "Utrecht"})
	if !hasTitle(titles(t, outAdmin), "Alice created") {
		t.Errorf("admin should see Alice's created event")
	}

	// Sealed capsule: reveal_at validated and is_public forced false.
	sealed := mustCallOK(t, fx, fx.aliceToken, "create_event", map[string]any{
		"title":     "Alice capsule",
		"date":      "2026-07-05",
		"is_public": true,
		"reveal_at": "2999-01-01T00:00:00Z",
	})
	sealedID := num(sealed["id"])
	if pub := queryInt(t, fx.db, "SELECT COALESCE(is_public,0) FROM timeline_events WHERE id=?", sealedID); pub != 0 {
		t.Errorf("sealed capsule is_public = %d, want 0", pub)
	}
	if reveal := queryString(t, fx.db, "SELECT COALESCE(reveal_at,'') FROM timeline_events WHERE id=?", sealedID); reveal != "2999-01-01T00:00:00Z" {
		t.Errorf("reveal_at = %q", reveal)
	}

	// Create defaults date to today when omitted.
	noDate := mustCallOK(t, fx, fx.aliceToken, "create_event", map[string]any{"title": "No date"})
	if date := queryString(t, fx.db, "SELECT COALESCE(event_date,'') FROM timeline_events WHERE id=?", num(noDate["id"])); date != time.Now().Format("2006-01-02") {
		t.Errorf("default date = %q", date)
	}

	// Validation and bad args.
	cases := []map[string]any{
		{},
		{"title": ""},
		{"title": "   "},
		{"title": "bad date", "date": "2026-13-40"},
		{"title": "bad reveal", "reveal_at": "tomorrow"},
		{"title": "past reveal", "reveal_at": "2000-01-01T00:00:00Z"},
		{"title": "unknown", "nope": true},
		{"title": 123},
	}
	for _, args := range cases {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "create_event", args); !isErr {
			t.Errorf("create_event(%v) expected tool error", args)
		}
	}
}

func TestMCP_UpdateEvent(t *testing.T) {
	fx := newFixture(t)

	// Alice updates her own private event and replaces event_people.
	out := mustCallOK(t, fx, fx.aliceToken, "update_event", map[string]any{
		"id":         fx.alicePrivate,
		"title":      "Alice updated",
		"tags":       "updated",
		"person_ids": []int{2},
		"user_id":    int(fx.bobID),
	})
	if out["title"] != "Alice updated" || num(out["id"]) != fx.alicePrivate {
		t.Errorf("update response = %v", out)
	}
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM timeline_events WHERE id=?", fx.alicePrivate); int64(owner) != fx.aliceID {
		t.Errorf("update changed owner to %d, want %d", owner, fx.aliceID)
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=? AND person_id=1", fx.alicePrivate); n != 0 {
		t.Errorf("old person link was not replaced")
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=? AND person_id=2", fx.alicePrivate); n != 1 {
		t.Errorf("new person link missing")
	}
	if loc := queryString(t, fx.db, "SELECT COALESCE(location,'') FROM timeline_events WHERE id=?", fx.alicePrivate); loc != "Amsterdam" {
		t.Errorf("omitted field location changed to %q", loc)
	}

	// Non-owner cannot update even a public event; nothing changes.
	if text := mustCallErr(t, fx, fx.bobToken, "update_event", map[string]any{"id": fx.alicePublic, "title": "Hijacked"}); !strings.Contains(text, "own events") {
		t.Errorf("bob update error = %q", text)
	}
	if title := queryString(t, fx.db, "SELECT COALESCE(title,'') FROM timeline_events WHERE id=?", fx.alicePublic); title != "Alice public trip" {
		t.Errorf("bob changed alice public event title to %q", title)
	}

	// Admin can update any event and ownership is preserved.
	mustCallOK(t, fx, fx.operatorToken, "update_event", map[string]any{"id": fx.bobPrivate, "title": "Admin edited"})
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM timeline_events WHERE id=?", fx.bobPrivate); int64(owner) != fx.bobID {
		t.Errorf("admin update changed owner to %d, want bob %d", owner, fx.bobID)
	}

	// Sealing forces public false; clearing opens capsule.
	mustCallOK(t, fx, fx.aliceToken, "update_event", map[string]any{
		"id":         fx.alicePrivate,
		"is_public":  true,
		"reveal_at":  "2999-01-01T00:00:00Z",
		"person_ids": []int{},
	})
	if pub := queryInt(t, fx.db, "SELECT COALESCE(is_public,0) FROM timeline_events WHERE id=?", fx.alicePrivate); pub != 0 {
		t.Errorf("sealed update is_public = %d, want 0", pub)
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=?", fx.alicePrivate); n != 0 {
		t.Errorf("empty person_ids did not clear people: %d", n)
	}
	mustCallOK(t, fx, fx.aliceToken, "update_event", map[string]any{"id": fx.alicePrivate, "reveal_at": ""})
	if reveal := queryString(t, fx.db, "SELECT COALESCE(reveal_at,'') FROM timeline_events WHERE id=?", fx.alicePrivate); reveal != "" {
		t.Errorf("reveal_at not cleared: %q", reveal)
	}
	if revealed := queryString(t, fx.db, "SELECT COALESCE(revealed_at,'') FROM timeline_events WHERE id=?", fx.alicePrivate); revealed == "" {
		t.Errorf("clearing reveal_at should set revealed_at")
	}

	// Validation / ownership / existence errors.
	for _, tc := range []struct {
		token string
		args  map[string]any
	}{
		{fx.aliceToken, map[string]any{}},
		{fx.aliceToken, map[string]any{"id": 0}},
		{fx.aliceToken, map[string]any{"id": 999999, "title": "Missing"}},
		{fx.aliceToken, map[string]any{"id": fx.alicePrivate, "title": ""}},
		{fx.aliceToken, map[string]any{"id": fx.alicePrivate, "date": "bad"}},
		{fx.aliceToken, map[string]any{"id": fx.alicePrivate, "reveal_at": "nope"}},
		{fx.aliceToken, map[string]any{"id": fx.alicePrivate, "reveal_at": "2000-01-01T00:00:00Z"}},
		{fx.aliceToken, map[string]any{"id": fx.alicePrivate, "bogus": true}},
	} {
		if _, isErr, _ := callTool(t, fx, tc.token, "update_event", tc.args); !isErr {
			t.Errorf("update_event(%v) expected tool error", tc.args)
		}
	}
}

func TestMCP_DeleteRestoreAndFavorite(t *testing.T) {
	fx := newFixture(t)

	// Non-owner cannot delete.
	if text := mustCallErr(t, fx, fx.bobToken, "delete_event", map[string]any{"id": fx.alicePrivate}); !strings.Contains(text, "own events") {
		t.Errorf("bob delete error = %q", text)
	}
	if deleted := queryString(t, fx.db, "SELECT COALESCE(deleted_at,'') FROM timeline_events WHERE id=?", fx.alicePrivate); deleted != "" {
		t.Errorf("unauthorized delete changed deleted_at to %q", deleted)
	}
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "delete_event", map[string]any{}); !isErr {
		t.Error("delete_event missing id expected error")
	}
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "delete_event", map[string]any{"id": 999999}); !isErr {
		t.Error("delete_event nonexistent expected error")
	}

	// Owner soft-deletes, then restores.
	mustCallOK(t, fx, fx.aliceToken, "delete_event", map[string]any{"id": fx.alicePrivate})
	if deleted := queryString(t, fx.db, "SELECT COALESCE(deleted_at,'') FROM timeline_events WHERE id=?", fx.alicePrivate); deleted == "" {
		t.Error("delete_event did not set deleted_at")
	}
	out := mustCallOK(t, fx, fx.aliceToken, "list_events", map[string]any{})
	if hasTitle(titles(t, out), "Alice secret") {
		t.Error("deleted event still listed")
	}
	mustCallOK(t, fx, fx.aliceToken, "restore_events", map[string]any{"ids": []int{fx.alicePrivate}})
	if deleted := queryString(t, fx.db, "SELECT COALESCE(deleted_at,'') FROM timeline_events WHERE id=?", fx.alicePrivate); deleted != "" {
		t.Errorf("restore_events left deleted_at=%q", deleted)
	}

	// Non-owner cannot restore another's deleted event; admin can.
	if text := mustCallErr(t, fx, fx.bobToken, "restore_events", map[string]any{"ids": []int{fx.deleted}}); !strings.Contains(text, "own events") {
		t.Errorf("bob restore error = %q", text)
	}
	if deleted := queryString(t, fx.db, "SELECT COALESCE(deleted_at,'') FROM timeline_events WHERE id=?", fx.deleted); deleted == "" {
		t.Error("unauthorized restore changed the event")
	}
	mustCallOK(t, fx, fx.operatorToken, "restore_events", map[string]any{"ids": []int{fx.deleted}})
	if deleted := queryString(t, fx.db, "SELECT COALESCE(deleted_at,'') FROM timeline_events WHERE id=?", fx.deleted); deleted != "" {
		t.Errorf("admin restore left deleted_at=%q", deleted)
	}
	for _, args := range []map[string]any{{}, {"ids": []int{}}, {"ids": []int{0}}, {"ids": "x"}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "restore_events", args); !isErr {
			t.Errorf("restore_events(%v) expected error", args)
		}
	}

	// Toggle favorite enforces ownership.
	if text := mustCallErr(t, fx, fx.bobToken, "toggle_favorite", map[string]any{"id": fx.alicePublic}); !strings.Contains(text, "own events") {
		t.Errorf("bob toggle error = %q", text)
	}
	if fav := queryInt(t, fx.db, "SELECT COALESCE(is_favorite,0) FROM timeline_events WHERE id=?", fx.alicePublic); fav != 0 {
		t.Errorf("unauthorized toggle changed favorite to %d", fav)
	}
	out = mustCallOK(t, fx, fx.aliceToken, "toggle_favorite", map[string]any{"id": fx.alicePublic})
	if out["is_favorite"] != true {
		t.Errorf("toggle_favorite first = %v", out)
	}
	out = mustCallOK(t, fx, fx.aliceToken, "toggle_favorite", map[string]any{"id": fx.alicePublic})
	if out["is_favorite"] != false {
		t.Errorf("toggle_favorite second = %v", out)
	}
	out = mustCallOK(t, fx, fx.operatorToken, "toggle_favorite", map[string]any{"id": fx.bobPrivate})
	if out["is_favorite"] != true {
		t.Errorf("admin toggle_favorite = %v", out)
	}
	for _, args := range []map[string]any{{}, {"id": 0}, {"id": 999999}, {"id": fx.alicePublic, "extra": 1}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "toggle_favorite", args); !isErr {
			t.Errorf("toggle_favorite(%v) expected error", args)
		}
	}
}

func TestMCP_BatchUpdateEvents(t *testing.T) {
	fx := newFixture(t)

	// Excluded actions and unknown actions fail.
	for _, action := range []string{"permanent_delete", "set_user", "nonsense"} {
		if _, isErr, _ := callTool(t, fx, fx.operatorToken, "batch_update_events", map[string]any{
			"ids": []int{fx.bobPrivate}, "action": action, "user_id": 1,
		}); !isErr {
			t.Errorf("batch action %q expected error", action)
		}
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM timeline_events WHERE id=?", fx.bobPrivate); n != 1 {
		t.Errorf("excluded permanent_delete removed the row")
	}
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM timeline_events WHERE id=?", fx.bobPrivate); int64(owner) != fx.bobID {
		t.Errorf("excluded set_user changed owner to %d", owner)
	}

	// Non-owner batch fails atomically.
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "batch_update_events", map[string]any{
		"ids": []int{fx.alicePrivate, fx.bobPrivate}, "action": "add_tags", "tags": "x",
	}); !isErr {
		t.Error("batch on foreign event should fail")
	}
	if tags := queryString(t, fx.db, "SELECT COALESCE(tags,'') FROM timeline_events WHERE id=?", fx.alicePrivate); tags != "home,secret" {
		t.Errorf("unauthorized batch changed tags to %q", tags)
	}

	// add_tags appends for the owner.
	mustCallOK(t, fx, fx.aliceToken, "batch_update_events", map[string]any{
		"ids": []int{fx.alicePrivate, fx.alicePublic}, "action": "add_tags", "tags": "batch",
	})
	if tags := queryString(t, fx.db, "SELECT COALESCE(tags,'') FROM timeline_events WHERE id=?", fx.alicePrivate); tags != "home,secret, batch" {
		t.Errorf("batch add_tags = %q", tags)
	}

	// set_person requires a person and replaces event_people.
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "batch_update_events", map[string]any{
		"ids": []int{fx.alicePrivate}, "action": "set_person",
	}); !isErr {
		t.Error("set_person without person expected error")
	}
	mustCallOK(t, fx, fx.aliceToken, "batch_update_events", map[string]any{
		"ids": []int{fx.alicePrivate, fx.alicePublic}, "action": "set_person", "person_ids": []int{2},
	})
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=? AND person_id=2", fx.alicePrivate); n != 1 {
		t.Error("batch set_person did not link person 2")
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=? AND person_id=1", fx.alicePrivate); n != 0 {
		t.Error("batch set_person did not replace person 1")
	}

	// Admin can delete across owners; soft delete only.
	mustCallOK(t, fx, fx.operatorToken, "batch_update_events", map[string]any{
		"ids": []int{fx.bobPrivate, fx.bobPublic}, "action": "delete",
	})
	if deleted := queryString(t, fx.db, "SELECT COALESCE(deleted_at,'') FROM timeline_events WHERE id=?", fx.bobPrivate); deleted == "" {
		t.Error("admin batch delete did not soft-delete")
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM timeline_events WHERE id IN (?,?)", fx.bobPrivate, fx.bobPublic); n != 2 {
		t.Errorf("batch delete physically removed rows: %d remain", n)
	}

	// Validation.
	for _, args := range []map[string]any{
		{},
		{"ids": []int{}, "action": "delete"},
		{"ids": []int{0}, "action": "delete"},
		{"ids": []int{1}, "action": ""},
		{"ids": []int{1}, "action": "delete", "bogus": true},
	} {
		if _, isErr, _ := callTool(t, fx, fx.operatorToken, "batch_update_events", args); !isErr {
			t.Errorf("batch_update_events(%v) expected error", args)
		}
	}
}

func TestMCP_Persons(t *testing.T) {
	fx := newFixture(t)

	// Any authenticated user may manage global people, matching REST.
	out := mustCallOK(t, fx, fx.bobToken, "save_person", map[string]any{
		"name": "Charlie", "bio": "friend", "color": "#abcdef",
	})
	pid := num(out["id"])
	if pid <= 0 {
		t.Fatalf("save_person id = %v", out["id"])
	}
	if p := out["person"].(map[string]any); p["name"] != "Charlie" {
		t.Errorf("save_person response = %v", out)
	}
	if name := queryString(t, fx.db, "SELECT COALESCE(name,'') FROM persons WHERE id=?", pid); name != "Charlie" {
		t.Errorf("person name = %q", name)
	}

	// Partial update keeps omitted fields.
	mustCallOK(t, fx, fx.aliceToken, "save_person", map[string]any{"id": pid, "bio": "updated"})
	if name := queryString(t, fx.db, "SELECT COALESCE(name,'') FROM persons WHERE id=?", pid); name != "Charlie" {
		t.Errorf("partial person update lost name: %q", name)
	}
	if bio := queryString(t, fx.db, "SELECT COALESCE(bio,'') FROM persons WHERE id=?", pid); bio != "updated" {
		t.Errorf("person bio = %q", bio)
	}

	// Link to an event then delete: links and person_id cleared.
	if _, err := fx.db.Exec("UPDATE timeline_events SET person_id=? WHERE id=?", pid, fx.alicePublic); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.db.Exec("INSERT INTO event_people (event_id, person_id) VALUES (?, ?)", fx.alicePublic, pid); err != nil {
		t.Fatal(err)
	}
	mustCallOK(t, fx, fx.bobToken, "delete_person", map[string]any{"id": pid})
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM persons WHERE id=?", pid); n != 0 {
		t.Errorf("delete_person left row")
	}
	if personID := queryInt(t, fx.db, "SELECT COALESCE(person_id,0) FROM timeline_events WHERE id=?", fx.alicePublic); personID != 0 {
		t.Errorf("delete_person left timeline person_id=%d", personID)
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE person_id=?", pid); n != 0 {
		t.Errorf("delete_person left event_people rows")
	}

	// Validation.
	for _, args := range []map[string]any{
		{},
		{"name": ""},
		{"id": 999999, "name": "Ghost"},
		{"name": "Bad", "unknown": true},
		{"id": -1, "name": "Bad"},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "save_person", args); !isErr {
			t.Errorf("save_person(%v) expected error", args)
		}
	}
	for _, args := range []map[string]any{{}, {"id": 0}, {"id": 999999}, {"id": "1"}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "delete_person", args); !isErr {
			t.Errorf("delete_person(%v) expected error", args)
		}
	}
}

func TestMCP_Collections(t *testing.T) {
	fx := newFixture(t)

	out := mustCallOK(t, fx, fx.aliceToken, "save_collection", map[string]any{
		"name": "Trips", "description": "all trips",
	})
	colID := num(out["id"])
	if colID <= 0 {
		t.Fatalf("save_collection id = %v", out["id"])
	}
	if color := queryString(t, fx.db, "SELECT COALESCE(color,'') FROM collections WHERE id=?", colID); color != "#7c3aed" {
		t.Errorf("default collection color = %q", color)
	}

	// Partial update.
	mustCallOK(t, fx, fx.bobToken, "save_collection", map[string]any{"id": colID, "color": "#ff0000"})
	if name := queryString(t, fx.db, "SELECT COALESCE(name,'') FROM collections WHERE id=?", colID); name != "Trips" {
		t.Errorf("partial collection update lost name: %q", name)
	}

	// Add own event and idempotency.
	mustCallOK(t, fx, fx.aliceToken, "add_event_to_collection", map[string]any{"collection_id": colID, "event_id": fx.alicePrivate})
	mustCallOK(t, fx, fx.aliceToken, "add_event_to_collection", map[string]any{"collection_id": colID, "event_id": fx.alicePrivate})
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM collection_events WHERE collection_id=? AND event_id=?", colID, fx.alicePrivate); n != 1 {
		t.Errorf("collection link count = %d, want 1", n)
	}

	// Alice cannot add Bob's private event; it stays unlinked.
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "add_event_to_collection", map[string]any{"collection_id": colID, "event_id": fx.bobPrivate}); !isErr {
		t.Error("alice adding bob private event should fail")
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM collection_events WHERE collection_id=? AND event_id=?", colID, fx.bobPrivate); n != 0 {
		t.Error("bob private event was linked by alice")
	}
	// Admin may add it through the same collection.
	mustCallOK(t, fx, fx.operatorToken, "add_event_to_collection", map[string]any{"collection_id": colID, "event_id": fx.bobPrivate})

	// Remove link.
	mustCallOK(t, fx, fx.aliceToken, "remove_event_from_collection", map[string]any{"collection_id": colID, "event_id": fx.alicePrivate})
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM collection_events WHERE collection_id=? AND event_id=?", colID, fx.alicePrivate); n != 0 {
		t.Errorf("remove_event_from_collection left link")
	}

	// Delete clears links.
	mustCallOK(t, fx, fx.aliceToken, "delete_collection", map[string]any{"id": colID})
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM collections WHERE id=?", colID); n != 0 {
		t.Error("collection not deleted")
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM collection_events WHERE collection_id=?", colID); n != 0 {
		t.Error("collection links not deleted")
	}

	// Validation.
	for _, args := range []map[string]any{
		{}, {"name": ""}, {"id": 999999, "name": "Ghost"}, {"name": "Bad", "bogus": true},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "save_collection", args); !isErr {
			t.Errorf("save_collection(%v) expected error", args)
		}
	}
	for _, args := range []map[string]any{{}, {"id": 0}, {"id": 999999}, {"id": "1"}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "delete_collection", args); !isErr {
			t.Errorf("delete_collection(%v) expected error", args)
		}
	}
	for _, args := range []map[string]any{
		{},
		{"collection_id": 999999, "event_id": 1},
		{"collection_id": 1, "event_id": 999999},
		{"collection_id": 0, "event_id": 1},
		{"collection_id": 1, "event_id": 0},
		{"collection_id": "x", "event_id": 1},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "add_event_to_collection", args); !isErr {
			// For collection_id=1 if it existed this would be an error for missing event; fixture has no collection 1 unless created. We deleted ours.
			t.Errorf("add_event_to_collection(%v) expected error", args)
		}
	}
}

func TestMCP_Templates(t *testing.T) {
	fx := newFixture(t)

	out := mustCallOK(t, fx, fx.aliceToken, "save_template", map[string]any{
		"title": "Trip template", "description": "desc", "tags": "trip", "person_id": 1, "user_id": int(fx.bobID),
	})
	tid := num(out["id"])
	if tid <= 0 {
		t.Fatalf("save_template id = %v", out["id"])
	}
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM event_templates WHERE id=?", tid); int64(owner) != fx.aliceID {
		t.Errorf("template owner = %d, want alice %d", owner, fx.aliceID)
	}

	// Update preserves owner and omitted fields.
	mustCallOK(t, fx, fx.bobToken, "save_template", map[string]any{"id": tid, "location": "Delft"})
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM event_templates WHERE id=?", tid); int64(owner) != fx.aliceID {
		t.Errorf("template update changed owner to %d", owner)
	}
	if title := queryString(t, fx.db, "SELECT COALESCE(title,'') FROM event_templates WHERE id=?", tid); title != "Trip template" {
		t.Errorf("template partial update lost title: %q", title)
	}

	// Apply as Bob: event owned by Bob, person linked, date explicit.
	applied := mustCallOK(t, fx, fx.bobToken, "apply_template", map[string]any{
		"template_id": tid, "date": "2026-08-08",
	})
	eid := num(applied["id"])
	if eid <= 0 {
		t.Fatalf("apply_template id = %v", applied["id"])
	}
	if owner := queryInt(t, fx.db, "SELECT COALESCE(user_id,0) FROM timeline_events WHERE id=?", eid); int64(owner) != fx.bobID {
		t.Errorf("applied event owner = %d, want bob %d", owner, fx.bobID)
	}
	if date := queryString(t, fx.db, "SELECT COALESCE(event_date,'') FROM timeline_events WHERE id=?", eid); date != "2026-08-08" {
		t.Errorf("applied event date = %q", date)
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_people WHERE event_id=? AND person_id=1", eid); n != 1 {
		t.Errorf("applied event person link missing")
	}

	// Apply defaults date to today.
	appliedDefault := mustCallOK(t, fx, fx.aliceToken, "apply_template", map[string]any{"template_id": tid})
	if date := queryString(t, fx.db, "SELECT COALESCE(event_date,'') FROM timeline_events WHERE id=?", num(appliedDefault["id"])); date != time.Now().Format("2006-01-02") {
		t.Errorf("apply_template default date = %q", date)
	}

	// Delete.
	mustCallOK(t, fx, fx.aliceToken, "delete_template", map[string]any{"id": tid})
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM event_templates WHERE id=?", tid); n != 0 {
		t.Error("template not deleted")
	}

	// Validation.
	for _, args := range []map[string]any{
		{}, {"title": ""}, {"id": 999999, "title": "Ghost"}, {"title": "Bad", "bogus": true},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "save_template", args); !isErr {
			t.Errorf("save_template(%v) expected error", args)
		}
	}
	for _, args := range []map[string]any{{}, {"id": 0}, {"id": 999999}, {"id": "1"}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "delete_template", args); !isErr {
			t.Errorf("delete_template(%v) expected error", args)
		}
	}
	for _, args := range []map[string]any{
		{}, {"template_id": 0}, {"template_id": 999999}, {"template_id": tid},
		{"template_id": tid, "date": "bad"}, {"template_id": tid, "bogus": true},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "apply_template", args); !isErr {
			t.Errorf("apply_template(%v) expected error", args)
		}
	}
}

func TestMCP_UnsealCapsule(t *testing.T) {
	fx := newFixture(t)

	// Non-owner cannot unseal; capsule stays sealed.
	if text := mustCallErr(t, fx, fx.bobToken, "unseal_capsule", map[string]any{"id": fx.sealed}); !strings.Contains(text, "own capsules") {
		t.Errorf("bob unseal error = %q", text)
	}
	if reveal := queryString(t, fx.db, "SELECT COALESCE(reveal_at,'') FROM timeline_events WHERE id=?", fx.sealed); reveal == "" {
		t.Error("unauthorized unseal cleared reveal_at")
	}
	// Non-sealed event errors.
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "unseal_capsule", map[string]any{"id": fx.alicePrivate}); !isErr {
		t.Error("unseal on non-sealed event expected error")
	}
	// Owner unseals.
	out := mustCallOK(t, fx, fx.aliceToken, "unseal_capsule", map[string]any{"id": fx.sealed})
	if out["title"] != "Future capsule" || out["revealed_at"] == "" {
		t.Errorf("unseal response = %v", out)
	}
	if reveal := queryString(t, fx.db, "SELECT COALESCE(reveal_at,'') FROM timeline_events WHERE id=?", fx.sealed); reveal != "" {
		t.Errorf("unsealed reveal_at = %q", reveal)
	}
	// Now visible through read tool.
	out = mustCallOK(t, fx, fx.aliceToken, "get_event", map[string]any{"id": fx.sealed})
	if out["event"].(map[string]any)["title"] != "Future capsule" {
		t.Errorf("unsealed capsule not readable: %v", out)
	}
	// Admin can unseal another user's sealed capsule.
	sealed2 := mustCallOK(t, fx, fx.bobToken, "create_event", map[string]any{
		"title": "Bob capsule", "reveal_at": "2999-01-01T00:00:00Z",
	})
	mustCallOK(t, fx, fx.operatorToken, "unseal_capsule", map[string]any{"id": num(sealed2["id"])})

	// Validation.
	for _, args := range []map[string]any{{}, {"id": 0}, {"id": 999999}, {"id": "1"}, {"id": fx.sealed, "bogus": true}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "unseal_capsule", args); !isErr {
			t.Errorf("unseal_capsule(%v) expected error", args)
		}
	}
}

func TestMCP_CreateShareLink(t *testing.T) {
	fx := newFixture(t)

	out := mustCallOK(t, fx, fx.aliceToken, "create_share_link", map[string]any{
		"event_ids": []int{fx.alicePrivate, fx.alicePublic},
		"year":      "2026",
	})
	token, _ := out["token"].(string)
	if token == "" {
		t.Fatalf("create_share_link missing token: %v", out)
	}
	wantExpiry := time.Now().Add(7 * 24 * time.Hour).Format("2006-01-02")
	if out["expires"] != wantExpiry {
		t.Errorf("default expires = %v, want %s", out["expires"], wantExpiry)
	}
	var eventIDs, year, expires string
	if err := fx.db.QueryRow("SELECT event_ids, year, expires_at FROM share_tokens WHERE token=?", token).Scan(&eventIDs, &year, &expires); err != nil {
		t.Fatalf("share token row missing: %v", err)
	}
	if eventIDs != "1,2" || year != "2026" || expires != wantExpiry {
		t.Errorf("share row = %q %q %q", eventIDs, year, expires)
	}

	// Custom days and token uniqueness.
	out2 := mustCallOK(t, fx, fx.bobToken, "create_share_link", map[string]any{
		"event_ids": []int{fx.bobPublic}, "days": 3,
	})
	if out2["token"] == token || out2["token"] == "" {
		t.Errorf("share tokens not unique: %v", out2)
	}
	if out2["expires"] != time.Now().Add(3*24*time.Hour).Format("2006-01-02") {
		t.Errorf("custom expires = %v", out2["expires"])
	}

	// Non-owner cannot share another user's private event.
	if text := mustCallErr(t, fx, fx.aliceToken, "create_share_link", map[string]any{"event_ids": []int{fx.bobPrivate}}); !strings.Contains(text, "own events") {
		t.Errorf("alice share bob private error = %q", text)
	}
	if n := queryInt(t, fx.db, "SELECT COUNT(*) FROM share_tokens WHERE event_ids = ?", "3"); n != 0 {
		t.Errorf("unauthorized share created token rows: %d", n)
	}
	// Admin can share any visible event.
	mustCallOK(t, fx, fx.operatorToken, "create_share_link", map[string]any{"event_ids": []int{fx.bobPrivate}})

	// Validation.
	for _, args := range []map[string]any{
		{"days": -1},
		{"year": "20"},
		{"year": "1700"},
		{"event_ids": []int{0}},
		{"event_ids": []int{999999}},
		{"bogus": true},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "create_share_link", args); !isErr {
			t.Errorf("create_share_link(%v) expected error", args)
		}
	}

	// Created share token is not leaked by read tools.
	readOut := mustCallOK(t, fx, fx.aliceToken, "list_events", map[string]any{})
	if strings.Contains(strings.ToLower(jsonString(t, readOut)), strings.ToLower(token)) {
		t.Error("list_events leaked a share token")
	}
}

func jsonString(t *testing.T, v any) string {
	t.Helper()
	b, err := jsonMarshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestMCP_WriteArgsStrict(t *testing.T) {
	fx := newFixture(t)

	writeTools := []string{
		"create_event", "update_event", "delete_event", "restore_events",
		"toggle_favorite", "batch_update_events", "save_person", "delete_person",
		"save_collection", "delete_collection", "add_event_to_collection",
		"remove_event_from_collection", "save_template", "delete_template",
		"apply_template", "unseal_capsule", "create_share_link",
	}
	for _, tool := range writeTools {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, tool, "not-an-object"); !isErr {
			t.Errorf("%s with non-object args should return tool error", tool)
		}
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, tool, map[string]any{"unknown_field": true}); !isErr {
			t.Errorf("%s with unknown field should return tool error", tool)
		}
	}
}
