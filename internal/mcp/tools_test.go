package mcp

import (
	"strings"
	"testing"
	"time"
)

func TestMCP_ListSearchAndPrivacy(t *testing.T) {
	fx := newFixture(t)

	// Alice sees her own private event plus all public events, never Bob's
	// private event, a sealed capsule, or a deleted event.
	out, isErr, text := callTool(t, fx, fx.aliceToken, "list_events", map[string]any{})
	if isErr {
		t.Fatalf("alice list_events error: %s", text)
	}
	got := titles(t, out)
	wantAlice := []string{"Alice secret", "Alice public trip", "Bob public trip"}
	if len(got) != len(wantAlice) {
		t.Fatalf("alice list_events = %v, want %v", got, wantAlice)
	}
	for i := range wantAlice {
		if got[i] != wantAlice[i] {
			t.Errorf("alice list_events[%d] = %q, want %q", i, got[i], wantAlice[i])
		}
	}
	if num(out["count"]) != 3 {
		t.Errorf("alice count = %v, want 3", out["count"])
	}
	for _, hidden := range []string{"Bob secret", "Future capsule", "Deleted memory"} {
		if hasTitle(got, hidden) {
			t.Errorf("privacy leak: alice saw %q", hidden)
		}
	}

	// Bob symmetrically never sees Alice's private event.
	out, isErr, text = callTool(t, fx, fx.bobToken, "list_events", map[string]any{})
	if isErr {
		t.Fatalf("bob list_events error: %s", text)
	}
	got = titles(t, out)
	wantBob := []string{"Alice public trip", "Bob secret", "Bob public trip"}
	if len(got) != len(wantBob) {
		t.Fatalf("bob list_events = %v, want %v", got, wantBob)
	}
	for i := range wantBob {
		if got[i] != wantBob[i] {
			t.Errorf("bob list_events[%d] = %q, want %q", i, got[i], wantBob[i])
		}
	}

	// Operator env token and admin-bound token have admin scope across users,
	// but sealed/deleted events remain hidden.
	wantAdmin := []string{"Alice secret", "Alice public trip", "Bob secret", "Bob public trip"}
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"operator env token", fx.operatorToken},
		{"admin per-user token", fx.adminToken},
	} {
		out, isErr, text = callTool(t, fx, tc.token, "list_events", map[string]any{})
		if isErr {
			t.Fatalf("%s list_events error: %s", tc.name, text)
		}
		got = titles(t, out)
		if len(got) != len(wantAdmin) {
			t.Fatalf("%s list_events = %v, want %v", tc.name, got, wantAdmin)
		}
		for _, hidden := range []string{"Future capsule", "Deleted memory"} {
			if hasTitle(got, hidden) {
				t.Errorf("%s saw hidden event %q", tc.name, hidden)
			}
		}
	}

	// search_events respects the same scope.
	search := func(token, q string) []string {
		t.Helper()
		out, isErr, text := callTool(t, fx, token, "search_events", map[string]any{"query": q})
		if isErr {
			t.Fatalf("search_events(%q) error: %s", q, text)
		}
		return titles(t, out)
	}
	if got := search(fx.aliceToken, "secret"); len(got) != 1 || got[0] != "Alice secret" {
		t.Errorf("alice search secret = %v, want [Alice secret]", got)
	}
	if got := search(fx.bobToken, "secret"); len(got) != 1 || got[0] != "Bob secret" {
		t.Errorf("bob search secret = %v, want [Bob secret]", got)
	}
	if got := search(fx.operatorToken, "secret"); len(got) != 2 {
		t.Errorf("operator search secret = %v, want 2 events", got)
	}
	if got := search(fx.aliceToken, "trip"); len(got) != 2 {
		t.Errorf("alice search trip = %v, want 2", got)
	}
	if got := search(fx.aliceToken, "Alice"); len(got) != 2 {
		t.Errorf("alice search Alice = %v, want 2", got)
	}
	for _, args := range []map[string]any{
		{},
		{"query": ""},
		{"query": "   "},
		{"query": strings.Repeat("x", 201)},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "search_events", args); !isErr {
			t.Errorf("search_events(%v) expected tool error", args)
		}
	}

	// Filters: tag, person, media_type, location, year, month, date range.
	list := func(token string, args map[string]any) []string {
		t.Helper()
		out, isErr, text := callTool(t, fx, token, "list_events", args)
		if isErr {
			t.Fatalf("list_events(%v) error: %s", args, text)
		}
		return titles(t, out)
	}
	if got := list(fx.aliceToken, map[string]any{"tag": "travel"}); len(got) != 2 {
		t.Errorf("tag travel as alice = %v, want 2", got)
	}
	if got := list(fx.aliceToken, map[string]any{"tag": "secret"}); len(got) != 1 || got[0] != "Alice secret" {
		t.Errorf("tag secret as alice = %v, want [Alice secret]", got)
	}
	if got := list(fx.aliceToken, map[string]any{"tag": "bob"}); len(got) != 0 {
		t.Errorf("tag bob as alice = %v, want none (Bob secret is private)", got)
	}
	if got := list(fx.aliceToken, map[string]any{"person": "Alice"}); len(got) != 1 || got[0] != "Alice secret" {
		t.Errorf("person Alice as alice = %v", got)
	}
	if got := list(fx.aliceToken, map[string]any{"person": "Bob"}); len(got) != 0 {
		t.Errorf("person Bob as alice = %v, want none", got)
	}
	if got := list(fx.operatorToken, map[string]any{"person_id": 2}); len(got) != 1 || got[0] != "Bob secret" {
		t.Errorf("operator person_id=2 = %v, want [Bob secret]", got)
	}
	if got := list(fx.aliceToken, map[string]any{"media_type": "image"}); len(got) != 2 {
		t.Errorf("image as alice = %v, want 2", got)
	}
	if got := list(fx.aliceToken, map[string]any{"media_type": "video"}); len(got) != 1 || got[0] != "Alice public trip" {
		t.Errorf("video as alice = %v", got)
	}
	if got := list(fx.aliceToken, map[string]any{"location": "Rome"}); len(got) != 1 || got[0] != "Bob public trip" {
		t.Errorf("location Rome as alice = %v", got)
	}
	if got := list(fx.aliceToken, map[string]any{"year": "2026"}); len(got) != 3 {
		t.Errorf("year 2026 as alice = %v, want 3", got)
	}
	if got := list(fx.aliceToken, map[string]any{"month": "01"}); len(got) != 1 || got[0] != "Alice secret" {
		t.Errorf("month 01 as alice = %v", got)
	}
	if got := list(fx.aliceToken, map[string]any{"month": "1"}); len(got) != 1 || got[0] != "Alice secret" {
		t.Errorf("month 1 as alice = %v", got)
	}
	if got := list(fx.aliceToken, map[string]any{"date_from": "2026-02-01", "date_to": "2026-03-31"}); len(got) != 1 || got[0] != "Alice public trip" {
		t.Errorf("date range as alice = %v, want [Alice public trip]", got)
	}
	if got := list(fx.operatorToken, map[string]any{"date_from": "2026-02-01", "date_to": "2026-03-31"}); len(got) != 2 {
		t.Errorf("date range as operator = %v, want 2", got)
	}
	if got := list(fx.aliceToken, map[string]any{"sort": "desc"}); got[0] != "Bob public trip" {
		t.Errorf("sort desc as alice first = %q", got[0])
	}

	// Clamped limit/offset and echoed pagination.
	out, isErr, text = callTool(t, fx, fx.aliceToken, "list_events", map[string]any{"limit": 1, "offset": 1})
	if isErr {
		t.Fatalf("pagination error: %s", text)
	}
	if num(out["limit"]) != 1 || num(out["offset"]) != 1 {
		t.Errorf("pagination echo = limit %v offset %v", out["limit"], out["offset"])
	}
	if got := titles(t, out); len(got) != 1 || got[0] != "Alice public trip" {
		t.Errorf("pagination page = %v", got)
	}
	out, _, _ = callTool(t, fx, fx.aliceToken, "list_events", map[string]any{"limit": 9999})
	if num(out["limit"]) != maxListLimit {
		t.Errorf("limit was not clamped: %v", out["limit"])
	}
	out, _, _ = callTool(t, fx, fx.aliceToken, "list_events", map[string]any{"limit": -1, "offset": -5})
	if num(out["limit"]) != defaultListLimit || num(out["offset"]) != 0 {
		t.Errorf("negative pagination not clamped: limit=%v offset=%v", out["limit"], out["offset"])
	}

	// Malformed filter inputs are tool errors.
	for _, args := range []map[string]any{
		{"year": "abc"},
		{"year": "1800"},
		{"month": "13"},
		{"month": "x"},
		{"date_from": "2026-13-01"},
		{"date_to": "05-01-2026"},
		{"date_from": "2026-05-01", "date_to": "2026-01-01"},
		{"sort": "sideways"},
		{"person_id": -1},
		{"limit": "10"},
		{"bogus": true},
	} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "list_events", args); !isErr {
			t.Errorf("list_events(%v) expected tool error", args)
		}
	}

	// get_event enforces visibility and does not reveal hidden event details.
	out, isErr, text = callTool(t, fx, fx.aliceToken, "get_event", map[string]any{"id": fx.alicePrivate})
	if isErr {
		t.Fatalf("alice get own private event error: %s", text)
	}
	ev := out["event"].(map[string]any)
	if ev["title"] != "Alice secret" {
		t.Errorf("get_event title = %v", ev["title"])
	}
	people := mapSlice(t, ev["people"])
	if len(people) != 1 || people[0]["name"] != "Alice" {
		t.Errorf("get_event people = %v", people)
	}
	if _, isErr, text := callTool(t, fx, fx.aliceToken, "get_event", map[string]any{"id": fx.bobPrivate}); !isErr || !strings.Contains(text, "event not found") || strings.Contains(text, "Bob secret") {
		t.Errorf("alice get bob private: isErr=%v text=%q", isErr, text)
	}
	if out, isErr, text := callTool(t, fx, fx.bobToken, "get_event", map[string]any{"id": fx.bobPrivate}); isErr || out["event"].(map[string]any)["title"] != "Bob secret" {
		t.Errorf("bob get own private: isErr=%v text=%q", isErr, text)
	}
	if out, isErr, text := callTool(t, fx, fx.operatorToken, "get_event", map[string]any{"id": fx.bobPrivate}); isErr || out["event"].(map[string]any)["title"] != "Bob secret" {
		t.Errorf("operator get bob private: isErr=%v text=%q", isErr, text)
	}
	if _, isErr, text := callTool(t, fx, fx.operatorToken, "get_event", map[string]any{"id": fx.sealed}); !isErr || !strings.Contains(text, "event not found") {
		t.Errorf("sealed event should be not found: isErr=%v text=%q", isErr, text)
	}
	if _, isErr, text := callTool(t, fx, fx.aliceToken, "get_event", map[string]any{"id": fx.deleted}); !isErr || !strings.Contains(text, "event not found") {
		t.Errorf("deleted event should be not found: isErr=%v text=%q", isErr, text)
	}
	if out, isErr, text := callTool(t, fx, fx.aliceToken, "get_event", map[string]any{"id": fx.bobPublic}); isErr || out["event"].(map[string]any)["title"] != "Bob public trip" {
		t.Errorf("alice get public bob event: isErr=%v text=%q", isErr, text)
	}
	for _, args := range []map[string]any{{}, {"id": 0}, {"id": -1}, {"id": "1"}, {"id": 1, "extra": true}} {
		if _, isErr, _ := callTool(t, fx, fx.aliceToken, "get_event", args); !isErr {
			t.Errorf("get_event(%v) expected tool error", args)
		}
	}

	// year_stats aggregates only visible events.
	statsFor := func(token string) map[string]any {
		t.Helper()
		out, isErr, text := callTool(t, fx, token, "year_stats", map[string]any{"year": "2026"})
		if isErr {
			t.Fatalf("year_stats error: %s", text)
		}
		return out
	}
	aliceStats := statsFor(fx.aliceToken)
	if num(aliceStats["total"]) != 3 || num(aliceStats["persons"]) != 1 || num(aliceStats["locations"]) != 3 ||
		num(aliceStats["with_location"]) != 3 || num(aliceStats["with_geo"]) != 1 || num(aliceStats["with_media"]) != 1 {
		t.Errorf("alice year_stats = %+v", aliceStats)
	}
	aliceMonths := aliceStats["by_month"].(map[string]any)
	if len(aliceMonths) != 3 || num(aliceMonths["01"]) != 1 || num(aliceMonths["02"]) != 1 || num(aliceMonths["04"]) != 1 {
		t.Errorf("alice by_month = %v", aliceMonths)
	}
	if _, ok := aliceMonths["03"]; ok {
		t.Errorf("alice by_month leaked Bob's private March event: %v", aliceMonths)
	}
	if _, ok := aliceMonths["05"]; ok {
		t.Errorf("alice by_month included sealed capsule: %v", aliceMonths)
	}
	aliceMedia := aliceStats["by_media"].(map[string]any)
	if num(aliceMedia["image"]) != 2 || num(aliceMedia["video"]) != 1 {
		t.Errorf("alice by_media = %v", aliceMedia)
	}
	bobStats := statsFor(fx.bobToken)
	if num(bobStats["total"]) != 3 || num(bobStats["persons"]) != 1 || num(bobStats["with_geo"]) != 0 || num(bobStats["with_media"]) != 0 {
		t.Errorf("bob year_stats = %+v", bobStats)
	}
	bobMonths := bobStats["by_month"].(map[string]any)
	if len(bobMonths) != 3 || num(bobMonths["02"]) != 1 || num(bobMonths["03"]) != 1 || num(bobMonths["04"]) != 1 {
		t.Errorf("bob by_month = %v", bobMonths)
	}
	opStats := statsFor(fx.operatorToken)
	if num(opStats["total"]) != 4 || num(opStats["persons"]) != 2 || num(opStats["locations"]) != 4 || num(opStats["with_geo"]) != 1 || num(opStats["with_media"]) != 1 {
		t.Errorf("operator year_stats = %+v", opStats)
	}
	if len(opStats["by_month"].(map[string]any)) != 4 {
		t.Errorf("operator by_month = %v", opStats["by_month"])
	}
	if byYear := opStats["by_year"].(map[string]any); num(byYear["2026"]) != 4 {
		t.Errorf("operator by_year = %v", byYear)
	}
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "year_stats", map[string]any{"year": "bad"}); !isErr {
		t.Error("year_stats invalid year should be a tool error")
	}
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "year_stats", map[string]any{"month": "01"}); !isErr {
		t.Error("year_stats unknown argument should be a tool error")
	}
	if time.Now().Year() == 2026 {
		out, isErr, text := callTool(t, fx, fx.aliceToken, "year_stats", map[string]any{})
		if isErr || num(out["total"]) != 3 {
			t.Errorf("year_stats default year: isErr=%v total=%v text=%s", isErr, out["total"], text)
		}
	}

	// tag_frequency strips private events from the counts.
	tagsFor := func(token string, args map[string]any) (map[string]int, map[string]any) {
		t.Helper()
		a := map[string]any{"year": "2026"}
		for k, v := range args {
			a[k] = v
		}
		out, isErr, text := callTool(t, fx, token, "tag_frequency", a)
		if isErr {
			t.Fatalf("tag_frequency error: %s", text)
		}
		counts := map[string]int{}
		for _, tag := range mapSlice(t, out["tags"]) {
			counts[tag["name"].(string)] = num(tag["count"])
		}
		return counts, out
	}
	aliceTags, aliceTagOut := tagsFor(fx.aliceToken, nil)
	wantAliceTags := map[string]int{"travel": 2, "secret": 1, "home": 1, "public": 1}
	if len(aliceTags) != len(wantAliceTags) {
		t.Errorf("alice tags = %v, want %v", aliceTags, wantAliceTags)
	}
	for name, count := range wantAliceTags {
		if aliceTags[name] != count {
			t.Errorf("alice tag %q = %d, want %d", name, aliceTags[name], count)
		}
	}
	if _, ok := aliceTags["bob"]; ok {
		t.Errorf("alice tags leaked Bob's private tag: %v", aliceTags)
	}
	if num(aliceTagOut["total_tags"]) != 4 {
		t.Errorf("alice total_tags = %v", aliceTagOut["total_tags"])
	}
	opTags, _ := tagsFor(fx.operatorToken, nil)
	if opTags["secret"] != 2 || opTags["bob"] != 1 || opTags["travel"] != 2 {
		t.Errorf("operator tags = %v", opTags)
	}
	if _, ok := opTags["future"]; ok {
		t.Errorf("operator tags included sealed capsule tag: %v", opTags)
	}
	if _, ok := opTags["gone"]; ok {
		t.Errorf("operator tags included deleted event tag: %v", opTags)
	}
	limitedTags, limitedOut := tagsFor(fx.aliceToken, map[string]any{"limit": 1})
	if len(limitedTags) != 1 || num(limitedOut["count"]) != 1 || num(limitedOut["total_tags"]) != 4 {
		t.Errorf("tag_frequency limit: tags=%v out=%+v", limitedTags, limitedOut)
	}
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "tag_frequency", map[string]any{"year": "20"}); !isErr {
		t.Error("tag_frequency invalid year should be a tool error")
	}

	// list_persons only lists people tied to visible events.
	personsFor := func(token string, args map[string]any) ([]string, map[string]any) {
		t.Helper()
		out, isErr, text := callTool(t, fx, token, "list_persons", args)
		if isErr {
			t.Fatalf("list_persons error: %s", text)
		}
		names := make([]string, 0)
		for _, p := range mapSlice(t, out["persons"]) {
			names = append(names, p["name"].(string))
		}
		return names, out
	}
	if names, _ := personsFor(fx.aliceToken, nil); len(names) != 1 || names[0] != "Alice" {
		t.Errorf("alice persons = %v, want [Alice]", names)
	}
	if names, _ := personsFor(fx.bobToken, nil); len(names) != 1 || names[0] != "Bob" {
		t.Errorf("bob persons = %v, want [Bob]", names)
	}
	if names, _ := personsFor(fx.operatorToken, nil); len(names) != 2 || names[0] != "Alice" || names[1] != "Bob" {
		t.Errorf("operator persons = %v, want [Alice Bob]", names)
	}
	if names, _ := personsFor(fx.aliceToken, map[string]any{"q": "ali"}); len(names) != 1 {
		t.Errorf("alice persons q=ali = %v", names)
	}
	if names, _ := personsFor(fx.aliceToken, map[string]any{"q": "bob"}); len(names) != 0 {
		t.Errorf("alice persons q=bob = %v, want none", names)
	}
	if names, out := personsFor(fx.operatorToken, map[string]any{"limit": 1}); len(names) != 1 || num(out["limit"]) != 1 {
		t.Errorf("operator persons limit=1 = %v %+v", names, out)
	}
	if names, _ := personsFor(fx.operatorToken, map[string]any{"limit": 1, "offset": 1}); len(names) != 1 || names[0] != "Bob" {
		t.Errorf("operator persons offset=1 = %v", names)
	}
	if _, isErr, _ := callTool(t, fx, fx.aliceToken, "list_persons", map[string]any{"limit": "x"}); !isErr {
		t.Error("list_persons invalid limit should be a tool error")
	}

	// No response may expose bearer tokens, share tokens or password fields.
	secrets := []string{fx.aliceToken, fx.bobToken, fx.adminToken, fx.operatorToken, "share-secret-token-xyz", "password"}
	rawCalls := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "list_events", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "search_events", "arguments": map[string]any{"query": "bob"}}},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "get_event", "arguments": map[string]any{"id": fx.bobPrivate}}},
		{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "list_persons", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "year_stats", "arguments": map[string]any{"year": "2026"}}},
		{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "tag_frequency", "arguments": map[string]any{"year": "2026"}}},
	}
	for _, payload := range rawCalls {
		b, err := jsonMarshal(payload)
		if err != nil {
			t.Fatalf("marshal raw call: %v", err)
		}
		w := postRaw(t, fx.router, fx.aliceToken, b)
		body := w.Body.String()
		for _, secret := range secrets {
			if strings.Contains(body, secret) {
				t.Errorf("response leaked secret %q: %s", secret, body)
			}
		}
	}
}
