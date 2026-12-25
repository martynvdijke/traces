package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"traces/internal/auth"
	"traces/internal/events"
	"traces/internal/models"
)

// optionalInt distinguishes an omitted JSON field from an explicit null or 0.
type optionalInt struct {
	Set   bool
	Value *int
}

func (o *optionalInt) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var v int
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

// optionalFloat distinguishes an omitted JSON field from an explicit null.
type optionalFloat struct {
	Set   bool
	Value *float64
}

func (o *optionalFloat) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

func nullableIntSchema(desc string) map[string]any {
	return map[string]any{
		"type":        []any{"integer", "null"},
		"minimum":     1,
		"description": desc,
	}
}

func nullableNumberSchema(desc string) map[string]any {
	return map[string]any{
		"type":        []any{"number", "null"},
		"description": desc,
	}
}

func eventWriteProps() map[string]any {
	return map[string]any{
		"title":         map[string]any{"type": "string", "minLength": 1, "description": "Event title (required on create)."},
		"description":   map[string]any{"type": "string", "description": "Event description."},
		"date":          map[string]any{"type": "string", "description": "Event date YYYY-MM-DD (defaults to today on create)."},
		"location":      map[string]any{"type": "string", "description": "Event location."},
		"media_type":    map[string]any{"type": "string", "description": "Media type (for example image, video, audio, boardgame)."},
		"media_url":     map[string]any{"type": "string", "description": "Media URL."},
		"thumbnail":     map[string]any{"type": "string", "description": "Thumbnail URL."},
		"media_caption": map[string]any{"type": "string", "description": "Media caption."},
		"tags":          map[string]any{"type": "string", "description": "Comma-separated tags."},
		"sort_order":    map[string]any{"type": "integer", "description": "Sort order."},
		"is_public":     map[string]any{"type": "boolean", "description": "Whether the event is visible to other users."},
		"is_favorite":   map[string]any{"type": "boolean", "description": "Whether the event is a favorite."},
		"person_id":     nullableIntSchema("Primary linked person ID."),
		"person_ids": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "integer", "minimum": 1},
			"description": "Linked person IDs; replaces event_people when supplied.",
		},
		"people": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"id": map[string]any{"type": "integer", "minimum": 1}},
				"additionalProperties": true,
			},
			"description": "Linked people objects; replaces event_people when supplied.",
		},
		"latitude":     nullableNumberSchema("Latitude."),
		"longitude":    nullableNumberSchema("Longitude."),
		"recurring":    map[string]any{"type": "string", "description": "Recurrence rule (daily, weekly, monthly, yearly)."},
		"weather_data": map[string]any{"type": "string", "description": "Stored weather data."},
		"start_time":   map[string]any{"type": "string", "description": "Start time."},
		"end_time":     map[string]any{"type": "string", "description": "End time."},
		"reveal_at":    map[string]any{"type": "string", "description": "RFC3339 reveal timestamp in the future for a sealed time capsule; forces is_public false."},
	}
}

func writeToolDefinitions() []map[string]any {
	createProps := eventWriteProps()
	createProps["user_id"] = map[string]any{"type": "integer", "description": "Ignored; the owner is always the authenticated user on create."}

	updateProps := eventWriteProps()
	updateProps["id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Timeline event ID to update."}
	updateProps["user_id"] = map[string]any{"type": "integer", "description": "Ignored; event ownership is preserved on update."}

	idSchema := map[string]any{"type": "integer", "minimum": 1, "description": "Record ID."}
	idsSchema := map[string]any{
		"type":        "array",
		"minItems":    1,
		"items":       map[string]any{"type": "integer", "minimum": 1},
		"description": "Record IDs.",
	}

	return []map[string]any{
		{
			"name":        "create_event",
			"description": "Create a timeline event owned by the authenticated identity. Supports multi-person links, capsule reveal_at validation and never publishes a sealed capsule. Returns the created event.",
			"inputSchema": inputSchema(createProps, "title"),
		},
		{
			"name":        "update_event",
			"description": "Update a timeline event owned by the authenticated user (or any event as administrator). Supplied fields replace existing values; supplied person fields replace event_people. Preserves ownership and enforces capsule and reveal_at rules.",
			"inputSchema": inputSchema(updateProps, "id"),
		},
		{
			"name":        "delete_event",
			"description": "Soft-delete a timeline event owned by the authenticated user (or any event as administrator). The event moves to trash and can be restored with restore_events.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "restore_events",
			"description": "Restore soft-deleted timeline events from trash. Only events owned by the authenticated user may be restored unless the caller is an administrator.",
			"inputSchema": inputSchema(map[string]any{"ids": idsSchema}, "ids"),
		},
		{
			"name":        "toggle_favorite",
			"description": "Toggle the favorite flag on a timeline event owned by the authenticated user (or any event as administrator).",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "batch_update_events",
			"description": "Apply delete, add_tags or set_person to multiple timeline events owned by the authenticated user (or any events as administrator). permanent_delete and set_user are intentionally not exposed.",
			"inputSchema": inputSchema(map[string]any{
				"ids":    idsSchema,
				"action": map[string]any{"type": "string", "enum": []string{"delete", "add_tags", "set_person"}, "description": "Batch action: delete, add_tags or set_person."},
				"tags":   map[string]any{"type": "string", "description": "Tags to append for add_tags."},
				"person_id": map[string]any{
					"type":        []any{"integer", "null"},
					"description": "Single person ID for set_person.",
				},
				"person_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "integer", "minimum": 1},
					"description": "Person IDs for set_person.",
				},
			}, "ids", "action"),
		},
		{
			"name":        "save_person",
			"description": "Create or update a global person profile. Omit id (or pass 0) to create; pass id to update supplied fields. Any authenticated identity may manage global people, matching the REST API.",
			"inputSchema": inputSchema(map[string]any{
				"id":         map[string]any{"type": "integer", "minimum": 0, "description": "Person ID (0 or omitted creates)."},
				"name":       map[string]any{"type": "string", "description": "Person name (required on create)."},
				"avatar_url": map[string]any{"type": "string", "description": "Avatar URL."},
				"bio":        map[string]any{"type": "string", "description": "Biography."},
				"birth_date": map[string]any{"type": "string", "description": "Birth date YYYY-MM-DD."},
				"color":      map[string]any{"type": "string", "description": "Display color."},
			}),
		},
		{
			"name":        "delete_person",
			"description": "Delete a global person and unlink it from events. Any authenticated identity may manage global people, matching the REST API.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "save_collection",
			"description": "Create or update a global event collection. Omit id (or pass 0) to create; pass id to update supplied fields.",
			"inputSchema": inputSchema(map[string]any{
				"id":          map[string]any{"type": "integer", "minimum": 0, "description": "Collection ID (0 or omitted creates)."},
				"name":        map[string]any{"type": "string", "description": "Collection name (required on create)."},
				"description": map[string]any{"type": "string", "description": "Collection description."},
				"color":       map[string]any{"type": "string", "description": "Collection color (defaults to the app color on create)."},
			}),
		},
		{
			"name":        "delete_collection",
			"description": "Delete a global event collection and its event links.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "add_event_to_collection",
			"description": "Add a visible timeline event to a global collection. Idempotent; hidden, deleted, sealed or another user's private events cannot be added.",
			"inputSchema": inputSchema(map[string]any{
				"collection_id": idSchema,
				"event_id":      map[string]any{"type": "integer", "minimum": 1, "description": "Timeline event ID."},
				"id":            map[string]any{"type": "integer", "minimum": 1, "description": "Alias for collection_id."},
			}, "event_id"),
		},
		{
			"name":        "remove_event_from_collection",
			"description": "Remove a timeline event from a global collection.",
			"inputSchema": inputSchema(map[string]any{
				"collection_id": idSchema,
				"event_id":      map[string]any{"type": "integer", "minimum": 1, "description": "Timeline event ID."},
				"id":            map[string]any{"type": "integer", "minimum": 1, "description": "Alias for collection_id."},
			}, "event_id"),
		},
		{
			"name":        "save_template",
			"description": "Create or update a global event template. New templates are owned by the authenticated identity; updates preserve ownership.",
			"inputSchema": inputSchema(map[string]any{
				"id":          map[string]any{"type": "integer", "minimum": 0, "description": "Template ID (0 or omitted creates)."},
				"title":       map[string]any{"type": "string", "description": "Template title (required on create)."},
				"description": map[string]any{"type": "string", "description": "Template description."},
				"tags":        map[string]any{"type": "string", "description": "Comma-separated tags."},
				"person_id":   nullableIntSchema("Default linked person ID."),
				"user_id":     map[string]any{"type": "integer", "description": "Ignored; templates are owned by the authenticated creator."},
				"location":    map[string]any{"type": "string", "description": "Default location."},
				"media_type":  map[string]any{"type": "string", "description": "Default media type."},
			}),
		},
		{
			"name":        "delete_template",
			"description": "Delete a global event template.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "apply_template",
			"description": "Create a timeline event from a template, owned by the authenticated identity. Date defaults to today.",
			"inputSchema": inputSchema(map[string]any{
				"template_id": map[string]any{"type": "integer", "minimum": 1, "description": "Template ID to apply."},
				"date":        map[string]any{"type": "string", "description": "Event date YYYY-MM-DD (defaults to today)."},
			}, "template_id"),
		},
		{
			"name":        "unseal_capsule",
			"description": "Open a sealed time capsule early. Only the owner or an administrator may unseal it; the event must currently be sealed.",
			"inputSchema": inputSchema(map[string]any{"id": idSchema}, "id"),
		},
		{
			"name":        "create_share_link",
			"description": "Create a short-lived public share token for visible events owned by the authenticated user (or any events as administrator). Defaults to 7 days.",
			"inputSchema": inputSchema(map[string]any{
				"event_ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "integer", "minimum": 1},
					"description": "Event IDs to share; each must be owned by the caller unless administrator.",
				},
				"year": map[string]any{"type": "string", "pattern": `^\d{4}$`, "description": "Optional year filter 1900-2100."},
				"days": map[string]any{"type": "integer", "minimum": 0, "description": "Days until expiry (default 7)."},
			}),
		},
	}
}

// gotify sends a notification when integrations are configured. Failures are
// logged by the integrations service and never fail the write.
func (s *Service) gotify(title, message string) {
	if s.integrations != nil {
		s.integrations.SendGotifyNotification(title, message)
	}
}

const eventSelectSQL = `SELECT e.id, e.title, e.description, e.event_date, e.location, e.media_type, e.media_url, e.thumbnail, e.media_caption, e.tags, e.sort_order, e.is_public, e.is_favorite, e.created_at, e.person_id, e.latitude, e.longitude, e.recurring, e.weather_data, e.user_id, e.event_start_time, e.event_end_time, e.reveal_at, e.revealed_at,
	p.id, p.name, p.avatar_url, p.bio, p.birth_date, p.color, p.created_at
	FROM timeline_events e LEFT JOIN persons p ON e.person_id = p.id`

func (s *Service) loadEvent(ctx context.Context, id int) (models.TimelineEvent, error) {
	rows, err := s.db.QueryContext(ctx, eventSelectSQL+" WHERE e.id = ?", id)
	if err != nil {
		return models.TimelineEvent{}, err
	}
	defer rows.Close()
	evs := events.ScanEvents(rows)
	if len(evs) == 0 {
		return models.TimelineEvent{}, sql.ErrNoRows
	}
	return evs[0], nil
}

func (s *Service) loadEventResponse(ctx context.Context, id int) (models.TimelineEvent, error) {
	ev, err := s.loadEvent(ctx, id)
	if err != nil {
		return ev, err
	}
	evs := []models.TimelineEvent{ev}
	events.AttachPeople(s.db, evs)
	return evs[0], nil
}

// nestedResult returns the entity fields at top level and again under key, so
// callers can read either shape consistently.
func nestedResult(key string, v any) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]any{}
	}
	inner := make(map[string]any, len(out))
	for k, val := range out {
		inner[k] = val
	}
	out[key] = inner
	return out
}

func replaceEventPeople(ctx context.Context, tx *sql.Tx, eventID int, ids []int) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM event_people WHERE event_id = ?", eventID); err != nil {
		if strings.Contains(err.Error(), "no such table: event_people") {
			return nil
		}
		return err
	}
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO event_people (event_id, person_id) VALUES (?, ?)", eventID, id); err != nil {
			if strings.Contains(err.Error(), "no such table: event_people") {
				return nil
			}
			return err
		}
	}
	return nil
}

func validateEventDate(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", raw); err != nil {
		return "", fmt.Errorf("date must be YYYY-MM-DD")
	}
	return raw, nil
}

func normalizeReveal(raw string) (string, error) {
	revealAt, err := models.ParseRevealAt(raw)
	if err != nil {
		return "", fmt.Errorf("reveal_at must be an RFC3339 timestamp")
	}
	if revealAt != "" && !models.IsSealed(revealAt, time.Now().UTC()) {
		return "", fmt.Errorf("reveal_at must be in the future")
	}
	return revealAt, nil
}

func (s *Service) ownsAllEvents(ctx context.Context, sc scope, ids []int) (bool, error) {
	if sc.isAdmin {
		return true, nil
	}
	if len(ids) == 0 {
		return false, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	args = append(args, sc.userID)
	var foreign int
	err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM timeline_events WHERE id IN ("+strings.Join(placeholders, ",")+") AND COALESCE(user_id, 0) <> ?",
		args...).Scan(&foreign)
	return err == nil && foreign == 0, err
}

func (s *Service) eventVisibleToScope(ctx context.Context, sc scope, id int) (int64, bool, error) {
	query := `SELECT COALESCE(e.user_id, 0), COALESCE(e.is_public, 0)
		FROM timeline_events e
		WHERE e.id = ? AND (e.deleted_at IS NULL OR e.deleted_at = '')` + models.RevealVisibleSQL("e")
	clause, clauseArgs := sc.clause("e")
	query += clause
	args := append([]any{id}, clauseArgs...)
	var ownerID int64
	var isPublic bool
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&ownerID, &isPublic)
	return ownerID, isPublic, err
}

type createEventArgs struct {
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	Date         string          `json:"date"`
	Location     string          `json:"location"`
	MediaType    string          `json:"media_type"`
	MediaURL     string          `json:"media_url"`
	Thumbnail    string          `json:"thumbnail"`
	MediaCaption string          `json:"media_caption"`
	Tags         string          `json:"tags"`
	SortOrder    int             `json:"sort_order"`
	IsPublic     bool            `json:"is_public"`
	IsFavorite   bool            `json:"is_favorite"`
	PersonID     *int            `json:"person_id"`
	PersonIDs    []int           `json:"person_ids"`
	People       []models.Person `json:"people"`
	Latitude     *float64        `json:"latitude"`
	Longitude    *float64        `json:"longitude"`
	Recurring    string          `json:"recurring"`
	WeatherData  string          `json:"weather_data"`
	StartTime    string          `json:"start_time"`
	EndTime      string          `json:"end_time"`
	RevealAt     string          `json:"reveal_at"`
	UserID       int             `json:"user_id"`
}

func (s *Service) toolCreateEvent(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args createEventArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Title) == "" {
		return nil, fmt.Errorf("title is required")
	}
	date, err := validateEventDate(args.Date)
	if err != nil {
		return nil, err
	}
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	revealAt, err := normalizeReveal(args.RevealAt)
	if err != nil {
		return nil, err
	}
	isPublic := args.IsPublic
	if revealAt != "" {
		isPublic = false
	}

	personIDs := events.EventPersonIDs(models.TimelineEvent{PersonID: args.PersonID, PersonIDs: args.PersonIDs, People: args.People})
	var primaryPerson *int
	if len(personIDs) > 0 {
		first := personIDs[0]
		primaryPerson = &first
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create event")
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO timeline_events
		(title, description, event_date, location, media_type, media_url, thumbnail, media_caption, tags, sort_order, is_public, is_favorite, person_id, latitude, longitude, recurring, weather_data, event_start_time, event_end_time, user_id, reveal_at, revealed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		args.Title, args.Description, date, args.Location, args.MediaType, args.MediaURL, args.Thumbnail, args.MediaCaption, args.Tags, args.SortOrder, isPublic, args.IsFavorite, primaryPerson, args.Latitude, args.Longitude, args.Recurring, args.WeatherData, args.StartTime, args.EndTime, sc.userID, revealAt, "")
	if err != nil {
		return nil, fmt.Errorf("failed to create event")
	}
	id, _ := res.LastInsertId()
	if err := replaceEventPeople(ctx, tx, int(id), personIDs); err != nil {
		return nil, fmt.Errorf("failed to save event people")
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to create event")
	}

	s.gotify(fmt.Sprintf("Event created: %s (%s)", args.Title, date), args.Description)
	ev, err := s.loadEventResponse(ctx, int(id))
	if err != nil {
		return nil, fmt.Errorf("failed to load created event")
	}
	return nestedResult("event", ev), nil
}

type updateEventArgs struct {
	ID           int              `json:"id"`
	Title        *string          `json:"title"`
	Description  *string          `json:"description"`
	Date         *string          `json:"date"`
	Location     *string          `json:"location"`
	MediaType    *string          `json:"media_type"`
	MediaURL     *string          `json:"media_url"`
	Thumbnail    *string          `json:"thumbnail"`
	MediaCaption *string          `json:"media_caption"`
	Tags         *string          `json:"tags"`
	SortOrder    *int             `json:"sort_order"`
	IsPublic     *bool            `json:"is_public"`
	IsFavorite   *bool            `json:"is_favorite"`
	PersonID     optionalInt      `json:"person_id"`
	PersonIDs    *[]int           `json:"person_ids"`
	People       *[]models.Person `json:"people"`
	Latitude     optionalFloat    `json:"latitude"`
	Longitude    optionalFloat    `json:"longitude"`
	Recurring    *string          `json:"recurring"`
	WeatherData  *string          `json:"weather_data"`
	StartTime    *string          `json:"start_time"`
	EndTime      *string          `json:"end_time"`
	RevealAt     *string          `json:"reveal_at"`
	UserID       *int             `json:"user_id"`
}

func (s *Service) toolUpdateEvent(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args updateEventArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	ev, err := s.loadEvent(ctx, args.ID)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("event not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load event")
	}
	if !sc.isAdmin && int64(ev.UserID) != sc.userID {
		return nil, fmt.Errorf("you may only edit your own events")
	}

	if args.Title != nil {
		if strings.TrimSpace(*args.Title) == "" {
			return nil, fmt.Errorf("title must not be empty")
		}
		ev.Title = *args.Title
	}
	if args.Description != nil {
		ev.Description = *args.Description
	}
	if args.Date != nil {
		date, err := validateEventDate(*args.Date)
		if err != nil {
			return nil, err
		}
		if date == "" {
			date = time.Now().Format("2006-01-02")
		}
		ev.Date = date
	}
	if args.Location != nil {
		ev.Location = *args.Location
	}
	if args.MediaType != nil {
		ev.MediaType = *args.MediaType
	}
	if args.MediaURL != nil {
		ev.MediaURL = *args.MediaURL
	}
	if args.Thumbnail != nil {
		ev.Thumbnail = *args.Thumbnail
	}
	if args.MediaCaption != nil {
		ev.MediaCaption = *args.MediaCaption
	}
	if args.Tags != nil {
		ev.Tags = *args.Tags
	}
	if args.SortOrder != nil {
		ev.SortOrder = *args.SortOrder
	}
	if args.IsPublic != nil {
		ev.IsPublic = *args.IsPublic
	}
	if args.IsFavorite != nil {
		ev.IsFavorite = *args.IsFavorite
	}
	if args.Latitude.Set {
		if args.Latitude.Value == nil {
			ev.Latitude = nil
		} else {
			v := *args.Latitude.Value
			ev.Latitude = &v
		}
	}
	if args.Longitude.Set {
		if args.Longitude.Value == nil {
			ev.Longitude = nil
		} else {
			v := *args.Longitude.Value
			ev.Longitude = &v
		}
	}
	if args.Recurring != nil {
		ev.Recurring = *args.Recurring
	}
	if args.WeatherData != nil {
		ev.WeatherData = *args.WeatherData
	}
	if args.StartTime != nil {
		ev.StartTime = *args.StartTime
	}
	if args.EndTime != nil {
		ev.EndTime = *args.EndTime
	}
	if args.RevealAt != nil {
		revealAt, err := normalizeReveal(*args.RevealAt)
		if err != nil {
			return nil, err
		}
		oldReveal, oldRevealed := ev.RevealAt, ev.RevealedAt
		switch {
		case revealAt != "":
			ev.RevealedAt = ""
		case oldReveal != "" && oldRevealed == "":
			ev.RevealedAt = models.FormatRevealAt(time.Now())
		default:
			ev.RevealedAt = oldRevealed
		}
		ev.RevealAt = revealAt
	}
	if ev.RevealAt != "" {
		ev.IsPublic = false
	}

	personGiven := args.PersonIDs != nil || args.PersonID.Set || args.People != nil
	var newPersonIDs []int
	if personGiven {
		tmp := models.TimelineEvent{}
		if args.PersonIDs != nil {
			tmp.PersonIDs = *args.PersonIDs
		}
		if args.PersonID.Set && args.PersonID.Value != nil {
			tmp.PersonID = args.PersonID.Value
		}
		if args.People != nil {
			tmp.People = *args.People
		}
		newPersonIDs = events.EventPersonIDs(tmp)
		if len(newPersonIDs) > 0 {
			first := newPersonIDs[0]
			ev.PersonID = &first
		} else {
			ev.PersonID = nil
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to update event")
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `UPDATE timeline_events SET
		title=?, description=?, event_date=?, location=?, media_type=?, media_url=?, thumbnail=?, media_caption=?, tags=?, sort_order=?, is_public=?, is_favorite=?, person_id=?, latitude=?, longitude=?, recurring=?, weather_data=?, event_start_time=?, event_end_time=?, user_id=?, reveal_at=?, revealed_at=?
		WHERE id=?`,
		ev.Title, ev.Description, ev.Date, ev.Location, ev.MediaType, ev.MediaURL, ev.Thumbnail, ev.MediaCaption, ev.Tags, ev.SortOrder, ev.IsPublic, ev.IsFavorite, ev.PersonID, ev.Latitude, ev.Longitude, ev.Recurring, ev.WeatherData, ev.StartTime, ev.EndTime, ev.UserID, ev.RevealAt, ev.RevealedAt, ev.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to update event")
	}
	if personGiven {
		if err := replaceEventPeople(ctx, tx, ev.ID, newPersonIDs); err != nil {
			return nil, fmt.Errorf("failed to save event people")
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to update event")
	}

	s.gotify(fmt.Sprintf("Event updated: %s (%s)", ev.Title, ev.Date), ev.Description)
	updated, err := s.loadEventResponse(ctx, ev.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load updated event")
	}
	return nestedResult("event", updated), nil
}

func (s *Service) toolDeleteEvent(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	var title string
	var ownerID int64
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(title,''), COALESCE(user_id,0) FROM timeline_events WHERE id = ?", args.ID).Scan(&title, &ownerID)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("event not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load event")
	}
	if !sc.isAdmin && ownerID != sc.userID {
		return nil, fmt.Errorf("you may only delete your own events")
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE timeline_events SET deleted_at=datetime('now') WHERE id=?", args.ID); err != nil {
		return nil, fmt.Errorf("failed to delete event")
	}
	s.gotify(fmt.Sprintf("Event deleted: %s", title), "")
	return map[string]any{"status": "ok", "id": args.ID}, nil
}

func (s *Service) toolRestoreEvents(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		IDs []int `json:"ids"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if len(args.IDs) == 0 {
		return nil, fmt.Errorf("ids is required and must not be empty")
	}
	for _, id := range args.IDs {
		if id <= 0 {
			return nil, fmt.Errorf("event ids must be positive")
		}
	}
	ok, err := s.ownsAllEvents(ctx, sc, args.IDs)
	if err != nil {
		return nil, fmt.Errorf("failed to verify event ownership")
	}
	if !ok {
		return nil, fmt.Errorf("you may only restore your own events")
	}
	placeholders := make([]string, len(args.IDs))
	sqlArgs := make([]any, len(args.IDs))
	for i, id := range args.IDs {
		placeholders[i] = "?"
		sqlArgs[i] = id
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE timeline_events SET deleted_at='' WHERE id IN ("+strings.Join(placeholders, ",")+")", sqlArgs...); err != nil {
		return nil, fmt.Errorf("failed to restore events")
	}
	return map[string]any{"status": "ok", "restored": len(args.IDs)}, nil
}

func (s *Service) toolToggleFavorite(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	var current bool
	var ownerID int64
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(is_favorite,0), COALESCE(user_id,0) FROM timeline_events WHERE id = ?", args.ID).Scan(&current, &ownerID)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("event not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load event")
	}
	if !sc.isAdmin && ownerID != sc.userID {
		return nil, fmt.Errorf("you may only favorite your own events")
	}
	next := !current
	if _, err := s.db.ExecContext(ctx, "UPDATE timeline_events SET is_favorite=? WHERE id=?", next, args.ID); err != nil {
		return nil, fmt.Errorf("failed to update favorite")
	}
	return map[string]any{"status": "ok", "id": args.ID, "is_favorite": next}, nil
}

func (s *Service) toolBatchUpdateEvents(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		IDs       []int  `json:"ids"`
		Action    string `json:"action"`
		Tags      string `json:"tags"`
		PersonID  *int   `json:"person_id"`
		PersonIDs []int  `json:"person_ids"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if len(args.IDs) == 0 {
		return nil, fmt.Errorf("ids is required and must not be empty")
	}
	for _, id := range args.IDs {
		if id <= 0 {
			return nil, fmt.Errorf("event ids must be positive")
		}
	}
	switch args.Action {
	case "delete", "add_tags", "set_person":
	case "permanent_delete", "set_user":
		return nil, fmt.Errorf("action %q is not supported via MCP", args.Action)
	default:
		return nil, fmt.Errorf("unknown action")
	}
	ok, err := s.ownsAllEvents(ctx, sc, args.IDs)
	if err != nil {
		return nil, fmt.Errorf("failed to verify event ownership")
	}
	if !ok {
		return nil, fmt.Errorf("you may only modify your own events")
	}
	placeholders := make([]string, len(args.IDs))
	sqlArgs := make([]any, len(args.IDs))
	for i, id := range args.IDs {
		placeholders[i] = "?"
		sqlArgs[i] = id
	}
	inClause := strings.Join(placeholders, ",")

	switch args.Action {
	case "delete":
		if _, err := s.db.ExecContext(ctx, "UPDATE timeline_events SET deleted_at=datetime('now') WHERE id IN ("+inClause+")", sqlArgs...); err != nil {
			return nil, fmt.Errorf("failed to delete events")
		}
		return map[string]any{"status": "ok", "deleted": len(args.IDs)}, nil

	case "add_tags":
		for _, id := range args.IDs {
			var existing string
			if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(tags,'') FROM timeline_events WHERE id=?", id).Scan(&existing); err != nil {
				continue
			}
			newTags := existing
			if args.Tags != "" {
				if existing != "" {
					newTags = existing + ", " + args.Tags
				} else {
					newTags = args.Tags
				}
			}
			if _, err := s.db.ExecContext(ctx, "UPDATE timeline_events SET tags=? WHERE id=?", newTags, id); err != nil {
				return nil, fmt.Errorf("failed to update tags")
			}
		}
		return map[string]any{"status": "ok", "updated": len(args.IDs)}, nil

	case "set_person":
		personIDs := make([]int, 0, len(args.PersonIDs)+1)
		seen := map[int]bool{}
		for _, id := range args.PersonIDs {
			if id > 0 && !seen[id] {
				seen[id] = true
				personIDs = append(personIDs, id)
			}
		}
		if len(personIDs) == 0 && args.PersonID != nil && *args.PersonID > 0 {
			personIDs = append(personIDs, *args.PersonID)
		}
		if len(personIDs) == 0 {
			return nil, fmt.Errorf("person_id or person_ids required")
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to update events")
		}
		defer tx.Rollback()
		updateArgs := make([]any, 0, len(args.IDs)+1)
		updateArgs = append(updateArgs, personIDs[0])
		for _, id := range args.IDs {
			updateArgs = append(updateArgs, id)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE timeline_events SET person_id=? WHERE id IN ("+inClause+")", updateArgs...); err != nil {
			return nil, fmt.Errorf("failed to update events")
		}
		for _, id := range args.IDs {
			if err := replaceEventPeople(ctx, tx, id, personIDs); err != nil {
				return nil, fmt.Errorf("failed to update event people")
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to update events")
		}
		return map[string]any{"status": "ok", "updated": len(args.IDs)}, nil
	}
	return nil, fmt.Errorf("unknown action")
}

type savePersonArgs struct {
	ID        int     `json:"id"`
	Name      *string `json:"name"`
	AvatarURL *string `json:"avatar_url"`
	Bio       *string `json:"bio"`
	BirthDate *string `json:"birth_date"`
	Color     *string `json:"color"`
}

func (s *Service) toolSavePerson(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args savePersonArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID < 0 {
		return nil, fmt.Errorf("id must not be negative")
	}
	var p models.Person
	if args.ID == 0 {
		if args.Name == nil || strings.TrimSpace(*args.Name) == "" {
			return nil, fmt.Errorf("name is required")
		}
		p.Name = *args.Name
		if args.AvatarURL != nil {
			p.AvatarURL = *args.AvatarURL
		}
		if args.Bio != nil {
			p.Bio = *args.Bio
		}
		if args.BirthDate != nil {
			p.BirthDate = *args.BirthDate
		}
		if args.Color != nil {
			p.Color = *args.Color
		}
		res, err := s.db.ExecContext(ctx, "INSERT INTO persons (name, avatar_url, bio, birth_date, color) VALUES (?, ?, ?, ?, ?)",
			p.Name, p.AvatarURL, p.Bio, p.BirthDate, p.Color)
		if err != nil {
			return nil, fmt.Errorf("failed to create person")
		}
		id, _ := res.LastInsertId()
		p.ID = int(id)
		_ = s.db.QueryRowContext(ctx, "SELECT COALESCE(created_at,'') FROM persons WHERE id=?", p.ID).Scan(&p.CreatedAt)
		s.gotify(fmt.Sprintf("Person created: %s", p.Name), p.Bio)
		return nestedResult("person", p), nil
	}
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(name,''), COALESCE(avatar_url,''), COALESCE(bio,''), COALESCE(birth_date,''), COALESCE(color,''), COALESCE(created_at,'') FROM persons WHERE id=?",
		args.ID).Scan(&p.Name, &p.AvatarURL, &p.Bio, &p.BirthDate, &p.Color, &p.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("person not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load person")
	}
	if args.Name != nil {
		if strings.TrimSpace(*args.Name) == "" {
			return nil, fmt.Errorf("name must not be empty")
		}
		p.Name = *args.Name
	}
	if args.AvatarURL != nil {
		p.AvatarURL = *args.AvatarURL
	}
	if args.Bio != nil {
		p.Bio = *args.Bio
	}
	if args.BirthDate != nil {
		p.BirthDate = *args.BirthDate
	}
	if args.Color != nil {
		p.Color = *args.Color
	}
	p.ID = args.ID
	if _, err := s.db.ExecContext(ctx, "UPDATE persons SET name=?, avatar_url=?, bio=?, birth_date=?, color=? WHERE id=?",
		p.Name, p.AvatarURL, p.Bio, p.BirthDate, p.Color, p.ID); err != nil {
		return nil, fmt.Errorf("failed to update person")
	}
	s.gotify(fmt.Sprintf("Person updated: %s", p.Name), p.Bio)
	return nestedResult("person", p), nil
}

func (s *Service) toolDeletePerson(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	var name string
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(name,'') FROM persons WHERE id=?", args.ID).Scan(&name)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("person not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load person")
	}
	_, _ = s.db.ExecContext(ctx, "UPDATE timeline_events SET person_id = NULL WHERE person_id = ?", args.ID)
	_, _ = s.db.ExecContext(ctx, "DELETE FROM event_people WHERE person_id=?", args.ID)
	if _, err := s.db.ExecContext(ctx, "DELETE FROM persons WHERE id=?", args.ID); err != nil {
		return nil, fmt.Errorf("failed to delete person")
	}
	s.gotify(fmt.Sprintf("Person deleted: %s", name), "")
	return map[string]any{"status": "ok", "id": args.ID}, nil
}

type saveCollectionArgs struct {
	ID          int     `json:"id"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Color       *string `json:"color"`
}

func (s *Service) toolSaveCollection(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args saveCollectionArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID < 0 {
		return nil, fmt.Errorf("id must not be negative")
	}
	var col models.Collection
	if args.ID == 0 {
		if args.Name == nil || strings.TrimSpace(*args.Name) == "" {
			return nil, fmt.Errorf("name is required")
		}
		col.Name = *args.Name
		if args.Description != nil {
			col.Description = *args.Description
		}
		if args.Color != nil {
			col.Color = *args.Color
		}
		if col.Color == "" {
			col.Color = models.DefaultColor
		}
		res, err := s.db.ExecContext(ctx, "INSERT INTO collections (name, description, color) VALUES (?, ?, ?)", col.Name, col.Description, col.Color)
		if err != nil {
			return nil, fmt.Errorf("failed to create collection")
		}
		id, _ := res.LastInsertId()
		col.ID = int(id)
		col.CreatedAt = time.Now().Format(time.RFC3339)
		return nestedResult("collection", col), nil
	}
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(name,''), COALESCE(description,''), COALESCE(color,''), COALESCE(created_at,'') FROM collections WHERE id=?",
		args.ID).Scan(&col.Name, &col.Description, &col.Color, &col.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("collection not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load collection")
	}
	if args.Name != nil {
		if strings.TrimSpace(*args.Name) == "" {
			return nil, fmt.Errorf("name must not be empty")
		}
		col.Name = *args.Name
	}
	if args.Description != nil {
		col.Description = *args.Description
	}
	if args.Color != nil {
		col.Color = *args.Color
	}
	if col.Color == "" {
		col.Color = models.DefaultColor
	}
	col.ID = args.ID
	if _, err := s.db.ExecContext(ctx, "UPDATE collections SET name=?, description=?, color=? WHERE id=?", col.Name, col.Description, col.Color, col.ID); err != nil {
		return nil, fmt.Errorf("failed to update collection")
	}
	return nestedResult("collection", col), nil
}

func (s *Service) toolDeleteCollection(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM collections WHERE id=?", args.ID).Scan(&exists); err == sql.ErrNoRows {
		return nil, fmt.Errorf("collection not found")
	} else if err != nil {
		return nil, fmt.Errorf("failed to load collection")
	}
	_, _ = s.db.ExecContext(ctx, "DELETE FROM collection_events WHERE collection_id=?", args.ID)
	if _, err := s.db.ExecContext(ctx, "DELETE FROM collections WHERE id=?", args.ID); err != nil {
		return nil, fmt.Errorf("failed to delete collection")
	}
	return map[string]any{"status": "ok", "id": args.ID}, nil
}

type collectionEventArgs struct {
	CollectionID int `json:"collection_id"`
	ID           int `json:"id"`
	EventID      int `json:"event_id"`
}

func (s *Service) toolAddEventToCollection(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args collectionEventArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	colID := args.CollectionID
	if colID == 0 {
		colID = args.ID
	}
	if colID <= 0 {
		return nil, fmt.Errorf("collection_id is required and must be positive")
	}
	if args.EventID <= 0 {
		return nil, fmt.Errorf("event_id is required and must be positive")
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM collections WHERE id=?", colID).Scan(&exists); err == sql.ErrNoRows {
		return nil, fmt.Errorf("collection not found")
	} else if err != nil {
		return nil, fmt.Errorf("failed to load collection")
	}
	if _, _, err := s.eventVisibleToScope(ctx, sc, args.EventID); err == sql.ErrNoRows {
		return nil, fmt.Errorf("event not found")
	} else if err != nil {
		return nil, fmt.Errorf("failed to load event")
	}
	if _, err := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO collection_events (collection_id, event_id) VALUES (?, ?)", colID, args.EventID); err != nil {
		return nil, fmt.Errorf("failed to update collection")
	}
	return map[string]any{"status": "ok", "collection_id": colID, "event_id": args.EventID}, nil
}

func (s *Service) toolRemoveEventFromCollection(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args collectionEventArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	colID := args.CollectionID
	if colID == 0 {
		colID = args.ID
	}
	if colID <= 0 {
		return nil, fmt.Errorf("collection_id is required and must be positive")
	}
	if args.EventID <= 0 {
		return nil, fmt.Errorf("event_id is required and must be positive")
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM collections WHERE id=?", colID).Scan(&exists); err == sql.ErrNoRows {
		return nil, fmt.Errorf("collection not found")
	} else if err != nil {
		return nil, fmt.Errorf("failed to load collection")
	}
	if _, _, err := s.eventVisibleToScope(ctx, sc, args.EventID); err == sql.ErrNoRows {
		return nil, fmt.Errorf("event not found")
	} else if err != nil {
		return nil, fmt.Errorf("failed to load event")
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM collection_events WHERE collection_id=? AND event_id=?", colID, args.EventID); err != nil {
		return nil, fmt.Errorf("failed to update collection")
	}
	return map[string]any{"status": "ok", "collection_id": colID, "event_id": args.EventID}, nil
}

type saveTemplateArgs struct {
	ID          int         `json:"id"`
	Title       *string     `json:"title"`
	Description *string     `json:"description"`
	Tags        *string     `json:"tags"`
	PersonID    optionalInt `json:"person_id"`
	UserID      *int        `json:"user_id"`
	Location    *string     `json:"location"`
	MediaType   *string     `json:"media_type"`
}

func (s *Service) toolSaveTemplate(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args saveTemplateArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID < 0 {
		return nil, fmt.Errorf("id must not be negative")
	}
	var t models.EventTemplate
	if args.ID == 0 {
		if args.Title == nil || strings.TrimSpace(*args.Title) == "" {
			return nil, fmt.Errorf("title is required")
		}
		t.Title = *args.Title
		if args.Description != nil {
			t.Description = *args.Description
		}
		if args.Tags != nil {
			t.Tags = *args.Tags
		}
		if args.Location != nil {
			t.Location = *args.Location
		}
		if args.MediaType != nil {
			t.MediaType = *args.MediaType
		}
		pid := 0
		if args.PersonID.Set && args.PersonID.Value != nil && *args.PersonID.Value > 0 {
			pid = *args.PersonID.Value
		}
		t.UserID = int(sc.userID)
		res, err := s.db.ExecContext(ctx, "INSERT INTO event_templates (title, description, tags, person_id, user_id, location, media_type) VALUES (?, ?, ?, ?, ?, ?, ?)",
			t.Title, t.Description, t.Tags, pid, t.UserID, t.Location, t.MediaType)
		if err != nil {
			return nil, fmt.Errorf("failed to create template")
		}
		id, _ := res.LastInsertId()
		t.ID = int(id)
		if pid > 0 {
			p := pid
			t.PersonID = &p
		}
		_ = s.db.QueryRowContext(ctx, "SELECT COALESCE(created_at,'') FROM event_templates WHERE id=?", t.ID).Scan(&t.CreatedAt)
		return nestedResult("template", t), nil
	}
	var pid sql.NullInt64
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(title,''), COALESCE(description,''), COALESCE(tags,''), person_id, COALESCE(user_id,0), COALESCE(location,''), COALESCE(media_type,''), COALESCE(created_at,'') FROM event_templates WHERE id=?",
		args.ID).Scan(&t.Title, &t.Description, &t.Tags, &pid, &t.UserID, &t.Location, &t.MediaType, &t.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("template not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load template")
	}
	if pid.Valid && pid.Int64 > 0 {
		p := int(pid.Int64)
		t.PersonID = &p
	}
	if args.Title != nil {
		if strings.TrimSpace(*args.Title) == "" {
			return nil, fmt.Errorf("title must not be empty")
		}
		t.Title = *args.Title
	}
	if args.Description != nil {
		t.Description = *args.Description
	}
	if args.Tags != nil {
		t.Tags = *args.Tags
	}
	if args.Location != nil {
		t.Location = *args.Location
	}
	if args.MediaType != nil {
		t.MediaType = *args.MediaType
	}
	if args.PersonID.Set {
		if args.PersonID.Value == nil || *args.PersonID.Value <= 0 {
			t.PersonID = nil
		} else {
			p := *args.PersonID.Value
			t.PersonID = &p
		}
	}
	pID := 0
	if t.PersonID != nil {
		pID = *t.PersonID
	}
	t.ID = args.ID
	if _, err := s.db.ExecContext(ctx, "UPDATE event_templates SET title=?, description=?, tags=?, person_id=?, user_id=?, location=?, media_type=? WHERE id=?",
		t.Title, t.Description, t.Tags, pID, t.UserID, t.Location, t.MediaType, t.ID); err != nil {
		return nil, fmt.Errorf("failed to update template")
	}
	return nestedResult("template", t), nil
}

func (s *Service) toolDeleteTemplate(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM event_templates WHERE id=?", args.ID).Scan(&exists); err == sql.ErrNoRows {
		return nil, fmt.Errorf("template not found")
	} else if err != nil {
		return nil, fmt.Errorf("failed to load template")
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM event_templates WHERE id=?", args.ID); err != nil {
		return nil, fmt.Errorf("failed to delete template")
	}
	return map[string]any{"status": "ok", "id": args.ID}, nil
}

func (s *Service) toolApplyTemplate(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		TemplateID int    `json:"template_id"`
		Date       string `json:"date"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.TemplateID <= 0 {
		return nil, fmt.Errorf("template_id is required and must be positive")
	}
	date, err := validateEventDate(args.Date)
	if err != nil {
		return nil, err
	}
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	var t models.EventTemplate
	var pid sql.NullInt64
	err = s.db.QueryRowContext(ctx, "SELECT id, COALESCE(title,''), COALESCE(description,''), COALESCE(tags,''), person_id, COALESCE(user_id,0), COALESCE(location,''), COALESCE(media_type,'') FROM event_templates WHERE id=?",
		args.TemplateID).Scan(&t.ID, &t.Title, &t.Description, &t.Tags, &pid, &t.UserID, &t.Location, &t.MediaType)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("template not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load template")
	}
	if pid.Valid && pid.Int64 > 0 {
		p := int(pid.Int64)
		t.PersonID = &p
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to apply template")
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO timeline_events
		(title, description, event_date, location, media_type, tags, user_id, person_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Title, t.Description, date, t.Location, t.MediaType, t.Tags, sc.userID, t.PersonID)
	if err != nil {
		return nil, fmt.Errorf("failed to apply template")
	}
	id, _ := res.LastInsertId()
	if t.PersonID != nil && *t.PersonID > 0 {
		var peopleIDs []int
		peopleIDs = append(peopleIDs, *t.PersonID)
		if err := replaceEventPeople(ctx, tx, int(id), peopleIDs); err != nil {
			return nil, fmt.Errorf("failed to apply template")
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to apply template")
	}
	s.gotify(fmt.Sprintf("Event created from template: %s", t.Title), t.Description)
	ev, err := s.loadEventResponse(ctx, int(id))
	if err != nil {
		return nil, fmt.Errorf("failed to load created event")
	}
	return nestedResult("event", ev), nil
}

func (s *Service) toolUnsealCapsule(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		ID int `json:"id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ID <= 0 {
		return nil, fmt.Errorf("id is required and must be positive")
	}
	var title, revealAt string
	var ownerID int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(title,''), COALESCE(reveal_at,''), COALESCE(user_id,0)
		FROM timeline_events WHERE id = ? AND (deleted_at IS NULL OR deleted_at = '')`, args.ID).Scan(&title, &revealAt, &ownerID)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("event not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load capsule")
	}
	if !sc.isAdmin && ownerID != sc.userID {
		return nil, fmt.Errorf("you may only open your own capsules")
	}
	if revealAt == "" {
		return nil, fmt.Errorf("event is not a sealed capsule")
	}
	now := models.FormatRevealAt(time.Now())
	if _, err := s.db.ExecContext(ctx, `UPDATE timeline_events SET reveal_at = '', revealed_at = ? WHERE id = ?`, now, args.ID); err != nil {
		return nil, fmt.Errorf("failed to open capsule")
	}
	s.gotify("Time capsule opened: "+title, fmt.Sprintf("%q was opened early.", title))
	return map[string]any{"id": args.ID, "title": title, "revealed_at": now}, nil
}

func (s *Service) toolCreateShareLink(ctx context.Context, sc scope, raw json.RawMessage) (any, error) {
	var args struct {
		EventIDs []int  `json:"event_ids"`
		Year     string `json:"year"`
		Days     int    `json:"days"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Days < 0 {
		return nil, fmt.Errorf("days must not be negative")
	}
	if args.Days == 0 {
		args.Days = 7
	}
	year, err := normalizeYear(args.Year)
	if err != nil {
		return nil, err
	}
	for _, id := range args.EventIDs {
		if id <= 0 {
			return nil, fmt.Errorf("event_ids must be positive")
		}
		query := `SELECT COALESCE(e.user_id, 0)
			FROM timeline_events e
			WHERE e.id = ? AND (e.deleted_at IS NULL OR e.deleted_at = '')` + models.RevealVisibleSQL("e")
		var ownerID int64
		err := s.db.QueryRowContext(ctx, query, id).Scan(&ownerID)
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("event not found")
		}
		if err != nil {
			return nil, fmt.Errorf("failed to load event")
		}
		if !sc.isAdmin && ownerID != sc.userID {
			return nil, fmt.Errorf("you may only share your own events")
		}
	}
	token, err := auth.GenerateSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate token")
	}
	idParts := make([]string, len(args.EventIDs))
	for i, id := range args.EventIDs {
		idParts[i] = strconv.Itoa(id)
	}
	expires := time.Now().Add(time.Duration(args.Days) * 24 * time.Hour)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO share_tokens (token, event_ids, year, expires_at) VALUES (?, ?, ?, ?)`,
		token, strings.Join(idParts, ","), year, expires.Format("2006-01-02")); err != nil {
		return nil, fmt.Errorf("failed to create share link")
	}
	s.gotify("New share link created", fmt.Sprintf("Expires: %s", expires.Format("2006-01-02")))
	return map[string]any{"token": token, "expires": expires.Format("2006-01-02")}, nil
}
