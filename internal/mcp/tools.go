package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"traces/internal/events"
	"traces/internal/models"
)

const (
	defaultListLimit = 50
	maxListLimit     = 200
	maxListOffset    = 100000
)

func clampLimit(n int) int {
	if n <= 0 {
		return defaultListLimit
	}
	if n > maxListLimit {
		return maxListLimit
	}
	return n
}

func clampOffset(n int) int {
	if n < 0 {
		return 0
	}
	if n > maxListOffset {
		return maxListOffset
	}
	return n
}

func eventFilterProps() map[string]any {
	return map[string]any{
		"year":       map[string]any{"type": "string", "pattern": `^\d{4}$`, "description": "Filter by event year (1900-2100)."},
		"month":      map[string]any{"type": "string", "description": "Filter by month 1-12 (01-12 accepted)."},
		"date_from":  map[string]any{"type": "string", "description": "Inclusive event date lower bound, YYYY-MM-DD."},
		"date_to":    map[string]any{"type": "string", "description": "Inclusive event date upper bound, YYYY-MM-DD."},
		"tag":        map[string]any{"type": "string", "description": "Filter by a tag substring."},
		"person":     map[string]any{"type": "string", "description": "Filter by person name substring (primary or linked people)."},
		"person_id":  map[string]any{"type": "integer", "minimum": 1, "description": "Filter by a specific person ID."},
		"media_type": map[string]any{"type": "string", "description": "Filter by media type (for example image, video, audio, boardgame)."},
		"location":   map[string]any{"type": "string", "description": "Filter by location substring."},
		"sort":       map[string]any{"type": "string", "enum": []string{"asc", "desc"}, "description": "Sort by event date (default asc)."},
		"limit":      limitSchema(),
		"offset":     offsetSchema(),
	}
}

func toolDefinitions() []map[string]any {
	searchProps := eventFilterProps()
	searchProps["query"] = map[string]any{
		"type":        "string",
		"minLength":   1,
		"maxLength":   200,
		"description": "Text to search in title, description, location and person name.",
	}
	readTools := []map[string]any{
		{
			"name":        "list_events",
			"description": "List timeline events visible to the authenticated identity. Own private events and public events are included; another user's private events and sealed capsules are never returned. Supports year, month, date range, tag, person, media type, location, sort, limit and offset filters.",
			"inputSchema": inputSchema(eventFilterProps()),
		},
		{
			"name":        "search_events",
			"description": "Search visible timeline events by text in title, description, location or person name, with optional date, tag, person, media type and location filters plus limit and offset.",
			"inputSchema": inputSchema(searchProps, "query"),
		},
		{
			"name":        "get_event",
			"description": "Get one visible timeline event by ID, including its linked people. Hidden, sealed, deleted or another user's private events are reported as not found.",
			"inputSchema": inputSchema(map[string]any{
				"id": map[string]any{"type": "integer", "minimum": 1, "description": "Timeline event ID."},
			}, "id"),
		},
		{
			"name":        "year_stats",
			"description": "Aggregate statistics for visible events in a year: total, distinct locations, distinct people, media/geo/location counts, counts by month and media type, and visible event counts by recent year. Defaults to the current year.",
			"inputSchema": inputSchema(map[string]any{
				"year": map[string]any{"type": "string", "pattern": `^\d{4}$`, "description": "Year between 1900 and 2100 (default current year)."},
			}),
		},
		{
			"name":        "tag_frequency",
			"description": "Count tags across visible events for a year, sorted by frequency descending. Defaults to the current year.",
			"inputSchema": inputSchema(map[string]any{
				"year":  map[string]any{"type": "string", "pattern": `^\d{4}$`, "description": "Year between 1900 and 2100 (default current year)."},
				"limit": limitSchema(),
			}),
		},
		{
			"name":        "list_persons",
			"description": "List people associated with visible events, with their profiles and visible event counts. Supports a name substring query plus limit and offset.",
			"inputSchema": inputSchema(map[string]any{
				"q":      map[string]any{"type": "string", "description": "Optional case-insensitive name substring filter."},
				"limit":  limitSchema(),
				"offset": offsetSchema(),
			}),
		},
	}
	return append(readTools, writeToolDefinitions()...)
}

func toolExists(name string) bool {
	for _, t := range toolDefinitions() {
		if t["name"] == name {
			return true
		}
	}
	return false
}

func (s *Service) callTool(ctx context.Context, sc scope, name string, rawArgs json.RawMessage) (any, error) {
	switch name {
	case "list_events":
		return s.toolListEvents(ctx, sc, rawArgs)
	case "search_events":
		return s.toolSearchEvents(ctx, sc, rawArgs)
	case "get_event":
		return s.toolGetEvent(ctx, sc, rawArgs)
	case "year_stats":
		return s.toolYearStats(ctx, sc, rawArgs)
	case "tag_frequency":
		return s.toolTagFrequency(ctx, sc, rawArgs)
	case "list_persons":
		return s.toolListPersons(ctx, sc, rawArgs)
	case "create_event":
		return s.toolCreateEvent(ctx, sc, rawArgs)
	case "update_event":
		return s.toolUpdateEvent(ctx, sc, rawArgs)
	case "delete_event":
		return s.toolDeleteEvent(ctx, sc, rawArgs)
	case "restore_events":
		return s.toolRestoreEvents(ctx, sc, rawArgs)
	case "toggle_favorite":
		return s.toolToggleFavorite(ctx, sc, rawArgs)
	case "batch_update_events":
		return s.toolBatchUpdateEvents(ctx, sc, rawArgs)
	case "save_person":
		return s.toolSavePerson(ctx, sc, rawArgs)
	case "delete_person":
		return s.toolDeletePerson(ctx, sc, rawArgs)
	case "save_collection":
		return s.toolSaveCollection(ctx, sc, rawArgs)
	case "delete_collection":
		return s.toolDeleteCollection(ctx, sc, rawArgs)
	case "add_event_to_collection":
		return s.toolAddEventToCollection(ctx, sc, rawArgs)
	case "remove_event_from_collection":
		return s.toolRemoveEventFromCollection(ctx, sc, rawArgs)
	case "save_template":
		return s.toolSaveTemplate(ctx, sc, rawArgs)
	case "delete_template":
		return s.toolDeleteTemplate(ctx, sc, rawArgs)
	case "apply_template":
		return s.toolApplyTemplate(ctx, sc, rawArgs)
	case "unseal_capsule":
		return s.toolUnsealCapsule(ctx, sc, rawArgs)
	case "create_share_link":
		return s.toolCreateShareLink(ctx, sc, rawArgs)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

type eventQueryArgs struct {
	Year      string `json:"year"`
	Month     string `json:"month"`
	DateFrom  string `json:"date_from"`
	DateTo    string `json:"date_to"`
	Tag       string `json:"tag"`
	Person    string `json:"person"`
	PersonID  int    `json:"person_id"`
	MediaType string `json:"media_type"`
	Location  string `json:"location"`
	Sort      string `json:"sort"`
	Limit     int    `json:"limit"`
	Offset    int    `json:"offset"`
}

func buildEventFilters(sc scope, a eventQueryArgs) (events.EventFilters, int, int, error) {
	f := events.EventFilters{
		Tag:       strings.TrimSpace(a.Tag),
		Person:    strings.TrimSpace(a.Person),
		MediaType: strings.TrimSpace(a.MediaType),
		Location:  strings.TrimSpace(a.Location),
	}
	year, err := normalizeYear(a.Year)
	if err != nil {
		return f, 0, 0, err
	}
	f.Year = year

	month := strings.TrimSpace(a.Month)
	if month != "" {
		n, err := strconv.Atoi(month)
		if err != nil || n < 1 || n > 12 {
			return f, 0, 0, fmt.Errorf("month must be between 1 and 12")
		}
		f.Month = fmt.Sprintf("%02d", n)
	}

	from, err := parseDateParam("date_from", a.DateFrom)
	if err != nil {
		return f, 0, 0, err
	}
	to, err := parseDateParam("date_to", a.DateTo)
	if err != nil {
		return f, 0, 0, err
	}
	if from != "" && to != "" && from > to {
		return f, 0, 0, fmt.Errorf("date_from must not be after date_to")
	}
	f.DateFrom = from
	f.DateTo = to

	if a.PersonID < 0 {
		return f, 0, 0, fmt.Errorf("person_id must be positive")
	}
	if a.PersonID > 0 {
		f.PersonID = strconv.Itoa(a.PersonID)
	}

	sortOrder := strings.ToLower(strings.TrimSpace(a.Sort))
	if sortOrder == "" {
		sortOrder = "asc"
	}
	if sortOrder != "asc" && sortOrder != "desc" {
		return f, 0, 0, fmt.Errorf("sort must be asc or desc")
	}
	f.Sort = sortOrder

	limit := clampLimit(a.Limit)
	offset := clampOffset(a.Offset)
	f.Limit = limit
	f.Skip = offset
	f.VisibilityUserID = sc.visibilityUserID()
	return f, limit, offset, nil
}

func (s *Service) runEventList(ctx context.Context, f events.EventFilters, limit, offset int, extra map[string]any) (any, error) {
	query, args := events.BuildEventQuery(f)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		log.Printf("mcp: list events: %v", err)
		return nil, fmt.Errorf("failed to query events")
	}
	defer rows.Close()
	evs := events.ScanEvents(rows)
	events.AttachPeople(s.db, evs)
	out := map[string]any{
		"events": evs,
		"count":  len(evs),
		"limit":  limit,
		"offset": offset,
	}
	for k, v := range extra {
		out[k] = v
	}
	return out, nil
}

func (s *Service) toolListEvents(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args eventQueryArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	filters, limit, offset, err := buildEventFilters(sc, args)
	if err != nil {
		return nil, err
	}
	return s.runEventList(ctx, filters, limit, offset, nil)
}

func (s *Service) toolSearchEvents(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		eventQueryArgs
		Query string `json:"query"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(args.Query)
	if q == "" {
		return nil, fmt.Errorf("query is required")
	}
	if len(q) > 200 {
		return nil, fmt.Errorf("query must be at most 200 characters")
	}
	filters, limit, offset, err := buildEventFilters(sc, args.eventQueryArgs)
	if err != nil {
		return nil, err
	}
	filters.Query = q
	return s.runEventList(ctx, filters, limit, offset, map[string]any{"query": q})
}

func (s *Service) toolGetEvent(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	query := events.BuildEventQueryPrefix()
	query, sqlArgs := events.AppendEventFilters(query, nil, events.EventFilters{VisibilityUserID: sc.visibilityUserID()})
	query += " AND e.id = ? ORDER BY e.id ASC LIMIT 1"
	sqlArgs = append(sqlArgs, args.ID)

	rows, err := s.db.QueryContext(ctx, query, sqlArgs...)
	if err != nil {
		log.Printf("mcp: get event: %v", err)
		return nil, fmt.Errorf("failed to query event")
	}
	defer rows.Close()
	evs := events.ScanEvents(rows)
	if len(evs) == 0 {
		return nil, fmt.Errorf("event not found")
	}
	events.AttachPeople(s.db, evs)
	return map[string]any{"event": evs[0]}, nil
}

func (s *Service) toolYearStats(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		Year string `json:"year"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	year, err := normalizeYear(args.Year)
	if err != nil {
		return nil, err
	}
	if year == "" {
		year = strconv.Itoa(time.Now().Year())
	}

	visSQL, visArgs := sc.clause("e")
	base := " FROM timeline_events e WHERE (e.deleted_at IS NULL OR e.deleted_at = '')" + models.RevealVisibleSQL("e") + visSQL
	withYear := func() []any {
		return append(append([]any{}, visArgs...), year)
	}

	var total, locations, persons, withLocation, withGeo, withMedia int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+base+" AND strftime('%Y', e.event_date) = ?", withYear()...).Scan(&total); err != nil {
		log.Printf("mcp: year_stats total: %v", err)
		return nil, fmt.Errorf("failed to query stats")
	}
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(DISTINCT e.location)"+base+" AND e.location != '' AND strftime('%Y', e.event_date) = ?", withYear()...).Scan(&locations)
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+base+" AND e.location != '' AND strftime('%Y', e.event_date) = ?", withYear()...).Scan(&withLocation)
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+base+" AND e.latitude IS NOT NULL AND e.longitude IS NOT NULL AND e.latitude != 0 AND e.longitude != 0 AND strftime('%Y', e.event_date) = ?", withYear()...).Scan(&withGeo)
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*)"+base+" AND COALESCE(e.media_url, '') != '' AND strftime('%Y', e.event_date) = ?", withYear()...).Scan(&withMedia)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT ep.person_id) FROM event_people ep
		JOIN timeline_events e ON e.id = ep.event_id
		WHERE (e.deleted_at IS NULL OR e.deleted_at = '')`+models.RevealVisibleSQL("e")+visSQL+`
		  AND strftime('%Y', e.event_date) = ?`, withYear()...).Scan(&persons)

	byMonth := make(map[string]int)
	if rows, err := s.db.QueryContext(ctx, "SELECT strftime('%m', e.event_date), COUNT(*)"+base+" AND strftime('%Y', e.event_date) = ? GROUP BY strftime('%m', e.event_date)", withYear()...); err == nil {
		for rows.Next() {
			var month string
			var count int
			if rows.Scan(&month, &count) == nil {
				byMonth[month] = count
			}
		}
		rows.Close()
	}

	byMedia := make(map[string]int)
	if rows, err := s.db.QueryContext(ctx, "SELECT COALESCE(e.media_type, ''), COUNT(*)"+base+" AND strftime('%Y', e.event_date) = ? GROUP BY COALESCE(e.media_type, '')", withYear()...); err == nil {
		for rows.Next() {
			var mediaType string
			var count int
			if rows.Scan(&mediaType, &count) == nil && mediaType != "" {
				byMedia[mediaType] = count
			}
		}
		rows.Close()
	}

	byYear := make(map[string]int)
	if rows, err := s.db.QueryContext(ctx, `SELECT strftime('%Y', e.event_date), COUNT(*)
		FROM timeline_events e
		WHERE (e.deleted_at IS NULL OR e.deleted_at = '')`+models.RevealVisibleSQL("e")+visSQL+`
		  AND COALESCE(e.event_date, '') != '' AND strftime('%Y', e.event_date) IS NOT NULL
		GROUP BY strftime('%Y', e.event_date)
		ORDER BY strftime('%Y', e.event_date) DESC LIMIT 5`, visArgs...); err == nil {
		for rows.Next() {
			var y string
			var count int
			if rows.Scan(&y, &count) == nil {
				byYear[y] = count
			}
		}
		rows.Close()
	}

	return map[string]any{
		"year":          year,
		"total":         total,
		"locations":     locations,
		"persons":       persons,
		"with_location": withLocation,
		"with_geo":      withGeo,
		"with_media":    withMedia,
		"by_month":      byMonth,
		"by_media":      byMedia,
		"by_year":       byYear,
	}, nil
}

func (s *Service) toolTagFrequency(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		Year  string `json:"year"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	year, err := normalizeYear(args.Year)
	if err != nil {
		return nil, err
	}
	if year == "" {
		year = strconv.Itoa(time.Now().Year())
	}
	limit := clampLimit(args.Limit)

	visSQL, visArgs := sc.clause("e")
	query := `SELECT e.tags FROM timeline_events e
		WHERE (e.deleted_at IS NULL OR e.deleted_at = '')` + models.RevealVisibleSQL("e") + visSQL + `
		  AND COALESCE(e.tags, '') != '' AND strftime('%Y', e.event_date) = ?`
	sqlArgs := append(append([]any{}, visArgs...), year)
	rows, err := s.db.QueryContext(ctx, query, sqlArgs...)
	if err != nil {
		log.Printf("mcp: tag_frequency: %v", err)
		return nil, fmt.Errorf("failed to query tags")
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var tags string
		if rows.Scan(&tags) != nil {
			continue
		}
		for _, tag := range strings.Split(tags, ",") {
			tag = strings.TrimSpace(tag)
			if tag != "" {
				counts[tag]++
			}
		}
	}
	out := make([]models.TagCount, 0, len(counts))
	for name, count := range counts {
		out = append(out, models.TagCount{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	totalDistinct := len(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return map[string]any{
		"year":       year,
		"tags":       out,
		"count":      len(out),
		"total_tags": totalDistinct,
	}, nil
}

func (s *Service) toolListPersons(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		Q      string `json:"q"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	limit := clampLimit(args.Limit)
	offset := clampOffset(args.Offset)
	q := strings.TrimSpace(args.Q)

	countVis, countArgs := sc.clause("e")
	existsVis, existsArgs := sc.clause("e")
	query := `SELECT p.id, p.name, p.avatar_url, p.bio, p.birth_date, p.color, p.created_at,
		(SELECT COUNT(DISTINCT ep.event_id) FROM event_people ep
		 JOIN timeline_events e ON e.id = ep.event_id
		 WHERE ep.person_id = p.id AND (e.deleted_at IS NULL OR e.deleted_at = '')` + models.RevealVisibleSQL("e") + countVis + `) as event_count
		FROM persons p`
	sqlArgs := append([]any{}, countArgs...)

	hasWhere := false
	if !sc.isAdmin {
		query += ` WHERE EXISTS (SELECT 1 FROM event_people ep2
			JOIN timeline_events e ON e.id = ep2.event_id
			WHERE ep2.person_id = p.id AND (e.deleted_at IS NULL OR e.deleted_at = '')` + models.RevealVisibleSQL("e") + existsVis + `)`
		sqlArgs = append(sqlArgs, existsArgs...)
		hasWhere = true
	}
	if q != "" {
		if hasWhere {
			query += " AND p.name LIKE ?"
		} else {
			query += " WHERE p.name LIKE ?"
		}
		sqlArgs = append(sqlArgs, "%"+q+"%")
	}
	query += " ORDER BY p.name COLLATE NOCASE ASC LIMIT ? OFFSET ?"
	sqlArgs = append(sqlArgs, limit, offset)

	rows, err := s.db.QueryContext(ctx, query, sqlArgs...)
	if err != nil {
		log.Printf("mcp: list_persons: %v", err)
		return nil, fmt.Errorf("failed to query persons")
	}
	defer rows.Close()

	persons := make([]models.Person, 0)
	for rows.Next() {
		var p models.Person
		if err := rows.Scan(&p.ID, &p.Name, &p.AvatarURL, &p.Bio, &p.BirthDate, &p.Color, &p.CreatedAt, &p.EventCount); err == nil {
			persons = append(persons, p)
		}
	}
	return map[string]any{
		"persons": persons,
		"count":   len(persons),
		"limit":   limit,
		"offset":  offset,
	}, nil
}
