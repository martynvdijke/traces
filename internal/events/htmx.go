package events

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"traces/internal/audit"
	"traces/internal/httpx"
	"traces/internal/models"
)

func (s *Service) RegisterHTMXRoutes(group *gin.RouterGroup) {
	group.GET("/events", s.htmxListEvents)
	group.GET("/events/search", s.htmxSearchEvents)
	group.POST("/events", s.htmxSaveEvent)
	group.DELETE("/events/:id", s.htmxDeleteEvent)
	group.GET("/events/:id/edit", s.htmxEditEventForm)

	group.GET("/persons", s.htmxListPersons)
	group.POST("/persons", s.htmxSavePerson)
	group.DELETE("/persons/:id", s.htmxDeletePerson)
	group.GET("/persons/:id/events", s.htmxPersonEvents)

	group.GET("/tags", s.htmxListTags)
	group.DELETE("/tags/:name", s.htmxDeleteTag)
	group.GET("/tags/:name/rename", s.htmxRenameTag)

	group.GET("/collections", s.htmxListCollections)
	group.POST("/collections", s.htmxSaveCollection)
	group.DELETE("/collections/:id", s.htmxDeleteCollection)
	group.GET("/collections/:id/edit", s.htmxEditCollectionForm)

	group.GET("/templates", s.htmxListTemplates)
	group.POST("/templates", s.htmxSaveTemplate)
	group.DELETE("/templates/:id", s.htmxDeleteTemplate)
	group.GET("/templates/:id/edit", s.htmxEditTemplateForm)

	group.GET("/users", s.htmxListUsers)
	group.POST("/users", s.htmxSaveUser)
	group.DELETE("/users/:id", s.htmxDeleteUser)
	group.GET("/users/:id/edit", s.htmxEditUserForm)

	group.GET("/trash", s.htmxListTrash)
	group.POST("/trash/:id/restore", s.htmxRestoreEvent)
	group.DELETE("/trash/:id", s.htmxPermanentDelete)
	group.POST("/trash/empty", s.htmxEmptyTrash)
}

func (s *Service) getEventsQuery(year, month, q, personID, mediaType, tag, limit, skip string) ([]httpx.EventRow, error) {
	query := `SELECT e.id, e.title, e.event_date, e.location, e.media_type, COALESCE(e.media_url,''), e.is_favorite, e.person_id, COALESCE(e.tags,''), e.description, e.event_start_time, e.event_end_time, e.recurring, e.latitude, e.longitude,
		p.name, p.color
		FROM timeline_events e LEFT JOIN persons p ON e.person_id = p.id WHERE (e.deleted_at IS NULL OR e.deleted_at = '')` + models.RevealVisibleSQL("e")
	args := []any{}

	if year != "" {
		query += " AND strftime('%Y', e.event_date) = ?"
		args = append(args, year)
	}
	if month != "" {
		query += " AND strftime('%m', e.event_date) = ?"
		args = append(args, month)
	}
	if q != "" {
		query += " AND (e.title LIKE ? OR e.description LIKE ? OR e.location LIKE ? OR p.name LIKE ?)"
		qp := "%" + q + "%"
		args = append(args, qp, qp, qp, qp)
	}
	if personID != "" {
		query += " AND e.person_id = ?"
		args = append(args, personID)
	}
	if mediaType != "" {
		query += " AND e.media_type = ?"
		args = append(args, mediaType)
	}
	if tag != "" {
		query += " AND e.tags LIKE ?"
		args = append(args, "%"+tag+"%")
	}

	query += " ORDER BY e.event_date ASC"

	if limit != "" {
		l, err := strconv.Atoi(limit)
		if err == nil && l > 0 {
			query += " LIMIT ?"
			args = append(args, l)
			if skip != "" {
				s, err := strconv.Atoi(skip)
				if err == nil && s > 0 {
					query += " OFFSET ?"
					args = append(args, s)
				}
			}
		}
	}

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []httpx.EventRow
	for rows.Next() {
		var e httpx.EventRow
		var personID sql.NullInt64
		var personName, personColor sql.NullString
		var lat, lng sql.NullFloat64
		var desc, startTime, endTime, recurring sql.NullString
		err := rows.Scan(&e.ID, &e.Title, &e.Date, &e.Location, &e.MediaType, &e.MediaURL, &e.IsFavorite, &personID, &e.Tags, &desc, &startTime, &endTime, &recurring, &lat, &lng, &personName, &personColor)
		if err != nil {
			continue
		}
		if personID.Valid {
			e.PersonID = int(personID.Int64)
		}
		if personName.Valid {
			e.PersonName = personName.String
		}
		if personColor.Valid {
			e.PersonColor = personColor.String
		}
		if desc.Valid {
			e.Description = desc.String
		}
		if startTime.Valid {
			e.StartTime = startTime.String
		}
		if endTime.Valid {
			e.EndTime = endTime.String
		}
		if recurring.Valid {
			e.Recurring = recurring.String
		}
		if lat.Valid {
			e.Latitude = lat.Float64
		}
		if lng.Valid {
			e.Longitude = lng.Float64
		}
		events = append(events, e)
	}

	return events, nil
}

func (s *Service) htmxListEvents(c *gin.Context) {
	year := c.Query("year")
	events, err := s.getEventsQuery(year, "", "", "", "", "", "100", "")
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	s.Renderer.Render(c.Writer, "event-list", events)
}

func (s *Service) htmxSearchEvents(c *gin.Context) {
	q := c.Query("q")
	personID := c.Query("person_id")
	mediaType := c.Query("media")
	tag := c.Query("tag")
	year := c.Query("year")

	events, err := s.getEventsQuery(year, "", q, personID, mediaType, tag, "100", "")
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	s.Renderer.Render(c.Writer, "event-list", events)
}

func (s *Service) htmxReadForm(c *gin.Context) map[string]string {
	data := make(map[string]string)
	body, err := c.GetRawData()
	if err != nil {
		return data
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ParseForm()
	for k := range c.Request.PostForm {
		data[k] = c.Request.PostForm.Get(k)
	}
	bodyStr := strings.TrimSpace(string(body))
	useJSON := false
	if len(body) > 0 {
		if len(data) == 0 {
			useJSON = true
		} else if bodyStr[0] == '{' || bodyStr[0] == '[' {
			useJSON = true
		}
	}
	if useJSON {
		var jsonData map[string]string
		if err := json.Unmarshal(body, &jsonData); err == nil {
			maps.Copy(data, jsonData)
		}
	}
	return data
}

func (s *Service) htmxSaveEvent(c *gin.Context) {
	data := s.htmxReadForm(c)

	idStr := data["id"]
	title := strings.TrimSpace(data["title"])
	if title == "" {
		c.String(http.StatusBadRequest, "Title is required")
		s.audit(c, audit.Entry{Action: "event.save.failure", EntityType: "event", Summary: actorName(c) + " tried to save an event without a title (htmx)", Metadata: audit.Meta("reason", "title_required"), Outcome: audit.OutcomeFailure})
		return
	}

	date := data["date"]
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}

	// Time capsule sealing: an empty value means "not sealed".
	revealAt, err := models.ParseRevealAt(data["reveal_at"])
	if err != nil {
		c.String(http.StatusBadRequest, "reveal_at must be an RFC3339 timestamp")
		return
	}
	if revealAt != "" && !models.IsSealed(revealAt, time.Now()) {
		c.String(http.StatusBadRequest, "reveal_at must be in the future")
		s.audit(c, audit.Entry{Action: "event.save.failure", EntityType: "event", EntityID: data["id"], Summary: actorName(c) + " supplied a past reveal_at for event '" + title + "' (htmx)", Metadata: audit.Meta("reason", "reveal_at_not_future"), Outcome: audit.OutcomeFailure})
		return
	}
	location := data["location"]
	tags := data["tags"]
	mediaType := data["media_type"]
	if mediaType == "" {
		mediaType = "image"
	}
	recurring := data["recurring"]
	startTime := data["start_time"]
	endTime := data["end_time"]
	latStr := data["latitude"]
	lngStr := data["longitude"]
	personName := data["person_name"]

	desc := data["description"]

	id := httpx.ParseIntOrZero(idStr)

	// Re-sealing restarts the cycle; clearing reveal_at opens immediately.
	revealedAt := ""
	if id != 0 {
		var oldRevealAt, oldRevealedAt string
		if err := s.DB.QueryRow(`SELECT COALESCE(reveal_at, ''), COALESCE(revealed_at, '') FROM timeline_events WHERE id = ?`, id).Scan(&oldRevealAt, &oldRevealedAt); err == nil {
			switch {
			case revealAt != "":
				revealedAt = ""
			case oldRevealAt != "" && oldRevealedAt == "":
				revealedAt = models.FormatRevealAt(time.Now())
			default:
				revealedAt = oldRevealedAt
			}
		}
	}

	// Multi-person ids are authoritative when provided via the form.
	personIDs := make([]int, 0, 4)
	seenPerson := map[int]bool{}
	addPerson := func(pid int) {
		if pid > 0 && !seenPerson[pid] {
			seenPerson[pid] = true
			personIDs = append(personIDs, pid)
		}
	}
	for _, v := range c.PostFormArray("person_ids") {
		if pid, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			addPerson(pid)
		}
	}
	if len(personIDs) == 0 && data["person_ids"] != "" {
		for _, v := range strings.Split(data["person_ids"], ",") {
			if pid, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				addPerson(pid)
			}
		}
	}

	if len(personIDs) == 0 && personName != "" {
		var personID int
		s.DB.QueryRow("SELECT id FROM persons WHERE name = ?", personName).Scan(&personID)
		if personID == 0 {
			result, err := s.DB.Exec("INSERT INTO persons (name, color) VALUES (?, ?)", personName, models.DefaultColor)
			if err == nil {
				lid, _ := result.LastInsertId()
				personID = int(lid)
			}
		}
		addPerson(personID)
	}
	if len(personIDs) == 0 && data["person_id"] != "" {
		if pid, err := strconv.Atoi(strings.TrimSpace(data["person_id"])); err == nil {
			addPerson(pid)
		}
	}

	var primaryPerson any
	if len(personIDs) > 0 {
		primaryPerson = personIDs[0]
	}

	eventID := id
	created := id == 0
	if id == 0 {
		result, err := s.DB.Exec(`INSERT INTO timeline_events
			(title, description, event_date, location, media_type, tags, recurring, event_start_time, event_end_time, person_id, reveal_at, revealed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			title, desc, date, location, mediaType, tags, recurring, startTime, endTime, primaryPerson, revealAt, revealedAt)
		if err != nil {
			c.String(http.StatusInternalServerError, "Failed to save event")
			return
		}
		lid, _ := result.LastInsertId()
		eventID = int(lid)
	} else {
		_, err := s.DB.Exec(`UPDATE timeline_events SET
			title=?, description=?, event_date=?, location=?, media_type=?, tags=?, recurring=?, event_start_time=?, event_end_time=?, person_id=?,
			reveal_at=?, revealed_at=?, is_public=CASE WHEN ? != '' THEN 0 ELSE is_public END
			WHERE id=?`,
			title, desc, date, location, mediaType, tags, recurring, startTime, endTime, primaryPerson, revealAt, revealedAt, revealAt, id)
		if err != nil {
			c.String(http.StatusInternalServerError, "Failed to update event")
			return
		}
	}

	if eventID > 0 {
		tx, err := s.DB.Begin()
		if err == nil {
			if err := replaceEventPeople(tx, eventID, personIDs); err != nil {
				tx.Rollback()
			} else if err := tx.Commit(); err != nil {
				// best-effort: association write failed, event row still saved
			}
		}
	}

	if latStr != "" && lngStr != "" {
		lat, err1 := strconv.ParseFloat(latStr, 64)
		lng, err2 := strconv.ParseFloat(lngStr, 64)
		if err1 == nil && err2 == nil && eventID > 0 {
			s.DB.Exec("UPDATE timeline_events SET latitude=?, longitude=? WHERE id=?", lat, lng, eventID)
		}
	}

	events, err := s.getEventsQuery("", "", "", "", "", "", "100", "")
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Header("HX-Trigger", "reloadEvents")
	s.Renderer.Render(c.Writer, "event-list", events)
	action, verb := "event.update", "updated"
	if created {
		action, verb = "event.create", "created"
	}
	s.audit(c, audit.Entry{
		Action: action, EntityType: "event", EntityID: strconv.Itoa(eventID),
		Summary:  fmt.Sprintf("%s %s event #%d (%s) via admin form", actorName(c), verb, eventID, title),
		Metadata: audit.Meta("title", title, "date", date, "location", location, "media_type", mediaType, "tags", tags, "person_ids", personIDs, "sealed", revealAt != "", "channel", "htmx"),
		Outcome:  audit.OutcomeSuccess,
	})
}

func (s *Service) htmxDeleteEvent(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	var title string
	_ = s.DB.QueryRow("SELECT COALESCE(title,'') FROM timeline_events WHERE id=?", id).Scan(&title)
	s.DB.Exec("UPDATE timeline_events SET deleted_at=datetime('now') WHERE id=?", id)

	events, err := s.getEventsQuery("", "", "", "", "", "", "100", "")
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	s.Renderer.Render(c.Writer, "event-list", events)
	s.audit(c, audit.Entry{
		Action: "event.delete", EntityType: "event", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted event #%d (%s) via admin form", actorName(c), id, title),
		Metadata: audit.Meta("title", title, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxEditEventForm(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.String(http.StatusBadRequest, "Invalid ID")
		return
	}

	var e httpx.EventRow
	var personID sql.NullInt64
	var personName, personColor sql.NullString
	var lat, lng sql.NullFloat64
	var desc, startTime, endTime, recurring sql.NullString
	err = s.DB.QueryRow(`SELECT e.id, e.title, e.event_date, e.location, e.media_type, e.media_url, e.is_favorite, e.person_id, e.tags, e.description, e.event_start_time, e.event_end_time, e.recurring, e.latitude, e.longitude,
		p.name, p.color
		FROM timeline_events e LEFT JOIN persons p ON e.person_id = p.id WHERE e.id=?`, id).Scan(
		&e.ID, &e.Title, &e.Date, &e.Location, &e.MediaType, &e.MediaURL, &e.IsFavorite, &personID, &e.Tags, &desc, &startTime, &endTime, &recurring, &lat, &lng, &personName, &personColor)

	if err != nil {
		c.String(http.StatusNotFound, "Event not found")
		return
	}

	if personID.Valid {
		e.PersonID = int(personID.Int64)
	}
	if personName.Valid {
		e.PersonName = personName.String
	}
	if personColor.Valid {
		e.PersonColor = personColor.String
	}
	if desc.Valid {
		e.Description = desc.String
	}
	if startTime.Valid {
		e.StartTime = startTime.String
	}
	if endTime.Valid {
		e.EndTime = endTime.String
	}
	if recurring.Valid {
		e.Recurring = recurring.String
	}
	if lat.Valid {
		e.Latitude = lat.Float64
	}
	if lng.Valid {
		e.Longitude = lng.Float64
	}

	s.Renderer.Render(c.Writer, "event-form", e)
}

func (s *Service) htmxListPersons(c *gin.Context) {
	q := c.Query("q")
	query := `SELECT p.id, p.name, COALESCE(p.avatar_url,''), COALESCE(p.bio,''), COALESCE(p.birth_date,''), COALESCE(p.color,'#B5452B'),
		(SELECT COUNT(DISTINCT ep.event_id) FROM event_people ep WHERE ep.person_id = p.id) as event_count
		FROM persons p`
	args := []any{}
	if q != "" {
		query += " WHERE p.name LIKE ?"
		args = append(args, "%"+q+"%")
	}
	query += " ORDER BY p.name ASC"

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var persons []httpx.PersonRow
	for rows.Next() {
		var p httpx.PersonRow
		if err := rows.Scan(&p.ID, &p.Name, &p.AvatarURL, &p.Bio, &p.BirthDate, &p.Color, &p.EventCount); err == nil {
			persons = append(persons, p)
		}
	}

	s.Renderer.Render(c.Writer, "person-list", persons)
}

func (s *Service) htmxSavePerson(c *gin.Context) {
	data := s.htmxReadForm(c)
	id := httpx.ParseIntOrZero(data["id"])
	name := data["name"]
	bio := data["bio"]
	birthDate := data["birth_date"]
	color := data["color"]
	if color == "" {
		color = models.DefaultColor
	}

	created := id == 0
	if id == 0 {
		if res, err := s.DB.Exec("INSERT INTO persons (name, bio, birth_date, color) VALUES (?, ?, ?, ?)", name, bio, birthDate, color); err == nil {
			if lid, err := res.LastInsertId(); err == nil {
				id = int(lid)
			}
		}
	} else {
		s.DB.Exec("UPDATE persons SET name=?, bio=?, birth_date=?, color=? WHERE id=?", name, bio, birthDate, color, id)
	}

	s.htmxListPersons(c)
	action, verb := "person.update", "updated"
	if created {
		action, verb = "person.create", "created"
	}
	s.audit(c, audit.Entry{
		Action: action, EntityType: "person", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s %s person #%d (%s) via admin form", actorName(c), verb, id, name),
		Metadata: audit.Meta("name", name, "birth_date", birthDate, "color", color, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxDeletePerson(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	var name string
	_ = s.DB.QueryRow("SELECT COALESCE(name,'') FROM persons WHERE id=?", id).Scan(&name)
	s.DB.Exec("UPDATE timeline_events SET person_id = NULL WHERE person_id = ?", id)
	s.DB.Exec("DELETE FROM event_people WHERE person_id=?", id)
	s.DB.Exec("DELETE FROM persons WHERE id=?", id)

	s.htmxDeletePersonAudit(c, id, name)
	s.htmxListPersons(c)
}

func (s *Service) htmxDeletePersonAudit(c *gin.Context, id int, name string) {
	s.audit(c, audit.Entry{
		Action: "person.delete", EntityType: "person", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted person #%d (%s) via admin form", actorName(c), id, name),
		Metadata: audit.Meta("name", name, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxPersonEvents(c *gin.Context) {
	idStr := c.Param("id")
	if _, err := strconv.Atoi(idStr); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	events, err := s.getEventsQuery("", "", "", idStr, "", "", "100", "")
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	s.Renderer.Render(c.Writer, "event-list", events)
}

func (s *Service) htmxListTags(c *gin.Context) {
	rows, err := s.DB.Query(`SELECT name, COUNT(*) as cnt FROM (
		SELECT TRIM(value) as name FROM timeline_events, json_each('["' || REPLACE(tags, ',', '","') || '"]') WHERE tags != '' AND tags IS NOT NULL AND (deleted_at IS NULL OR deleted_at = '')
	) GROUP BY name ORDER BY cnt DESC, name ASC`)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var tags []httpx.TagRow
	for rows.Next() {
		var t httpx.TagRow
		if err := rows.Scan(&t.Name, &t.Count); err == nil && t.Name != "" {
			tags = append(tags, t)
		}
	}

	s.Renderer.Render(c.Writer, "tag-table", tags)
}

func (s *Service) htmxDeleteTag(c *gin.Context) {
	name := c.Param("name")
	s.DB.Exec(`UPDATE timeline_events SET tags = TRIM(REPLACE(REPLACE(',' || tags || ',', ',' || ? || ',', ','), ',', ' ')) WHERE tags LIKE ?`, name, "%"+name+"%")
	s.DB.Exec(`UPDATE timeline_events SET tags = TRIM(REPLACE(tags, ',', '')) WHERE tags LIKE ?`, name)

	s.htmxListTags(c)
	s.audit(c, audit.Entry{
		Action: "tag.delete", EntityType: "tag", EntityID: name,
		Summary:  fmt.Sprintf("%s deleted tag %q via admin form", actorName(c), name),
		Metadata: audit.Meta("name", name, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxRenameTag(c *gin.Context) {
	oldName := c.Param("name")
	newName := c.Query("new_name")
	if newName == "" {
		newName = oldName
	}

	s.DB.Exec(`UPDATE timeline_events SET tags = REPLACE(tags, ?, ?) WHERE tags LIKE ?`, oldName, newName, "%"+oldName+"%")

	s.htmxListTags(c)
	s.audit(c, audit.Entry{
		Action: "tag.rename", EntityType: "tag", EntityID: oldName,
		Summary:  fmt.Sprintf("%s renamed tag %q to %q via admin form", actorName(c), oldName, newName),
		Metadata: audit.Meta("old_name", oldName, "new_name", newName, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxListCollections(c *gin.Context) {
	rows, err := s.DB.Query(`SELECT c.id, c.name, COALESCE(c.description,''), COALESCE(c.color,'#B5452B'),
		(SELECT COUNT(*) FROM collection_events WHERE collection_id = c.id) as event_count
		FROM collections c ORDER BY c.name ASC`)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var collections []httpx.CollectionRow
	for rows.Next() {
		var col httpx.CollectionRow
		if err := rows.Scan(&col.ID, &col.Name, &col.Description, &col.Color, &col.EventCount); err == nil {
			collections = append(collections, col)
		}
	}

	s.Renderer.Render(c.Writer, "collection-list-htmx", collections)
}

func (s *Service) htmxSaveCollection(c *gin.Context) {
	data := s.htmxReadForm(c)
	id := httpx.ParseIntOrZero(data["id"])
	name := data["name"]
	description := data["description"]
	color := data["color"]
	if color == "" {
		color = models.DefaultColor
	}

	created := id == 0
	if id == 0 {
		if res, err := s.DB.Exec("INSERT INTO collections (name, description, color) VALUES (?, ?, ?)", name, description, color); err == nil {
			if lid, err := res.LastInsertId(); err == nil {
				id = int(lid)
			}
		}
	} else {
		s.DB.Exec("UPDATE collections SET name=?, description=?, color=? WHERE id=?", name, description, color, id)
	}

	s.htmxListCollections(c)
	action, verb := "collection.update", "updated"
	if created {
		action, verb = "collection.create", "created"
	}
	s.audit(c, audit.Entry{
		Action: action, EntityType: "collection", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s %s collection #%d (%s) via admin form", actorName(c), verb, id, name),
		Metadata: audit.Meta("name", name, "description", description, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxDeleteCollection(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	var name string
	_ = s.DB.QueryRow("SELECT COALESCE(name,'') FROM collections WHERE id=?", id).Scan(&name)
	s.DB.Exec("DELETE FROM collection_events WHERE collection_id = ?", id)
	s.DB.Exec("DELETE FROM collections WHERE id=?", id)

	s.htmxListCollections(c)
	s.audit(c, audit.Entry{
		Action: "collection.delete", EntityType: "collection", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted collection #%d (%s) via admin form", actorName(c), id, name),
		Metadata: audit.Meta("name", name, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxEditCollectionForm(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.String(http.StatusBadRequest, "Invalid ID")
		return
	}

	if id == 0 {
		s.Renderer.Render(c.Writer, "collection-form", httpx.CollectionRow{Color: models.DefaultColor})
		return
	}

	var col httpx.CollectionRow
	err = s.DB.QueryRow("SELECT id, name, COALESCE(description,''), COALESCE(color,'#B5452B'), 0 FROM collections WHERE id=?", id).Scan(
		&col.ID, &col.Name, &col.Description, &col.Color, &col.EventCount)
	if err != nil {
		c.String(http.StatusNotFound, "Collection not found")
		return
	}

	s.Renderer.Render(c.Writer, "collection-form", col)
}

func (s *Service) htmxListTemplates(c *gin.Context) {
	rows, err := s.DB.Query(`SELECT t.id, t.title, COALESCE(t.tags,''), COALESCE(t.location,''), COALESCE(p.name,'')
		FROM event_templates t LEFT JOIN persons p ON t.person_id = p.id ORDER BY t.title ASC`)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var templates []httpx.TemplateRow
	for rows.Next() {
		var t httpx.TemplateRow
		if err := rows.Scan(&t.ID, &t.Title, &t.Tags, &t.Location, &t.PersonName); err == nil {
			templates = append(templates, t)
		}
	}

	s.Renderer.Render(c.Writer, "template-list-htmx", templates)
}

func (s *Service) htmxSaveTemplate(c *gin.Context) {
	data := s.htmxReadForm(c)
	id := httpx.ParseIntOrZero(data["id"])
	title := data["title"]
	tags := data["tags"]
	location := data["location"]

	created := id == 0
	if id == 0 {
		if res, err := s.DB.Exec("INSERT INTO event_templates (title, tags, location) VALUES (?, ?, ?)", title, tags, location); err == nil {
			if lid, err := res.LastInsertId(); err == nil {
				id = int(lid)
			}
		}
	} else {
		s.DB.Exec("UPDATE event_templates SET title=?, tags=?, location=? WHERE id=?", title, tags, location, id)
	}

	s.htmxListTemplates(c)
	action, verb := "template.update", "updated"
	if created {
		action, verb = "template.create", "created"
	}
	s.audit(c, audit.Entry{
		Action: action, EntityType: "template", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s %s template #%d (%s) via admin form", actorName(c), verb, id, title),
		Metadata: audit.Meta("title", title, "tags", tags, "location", location, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxDeleteTemplate(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	var title string
	_ = s.DB.QueryRow("SELECT COALESCE(title,'') FROM event_templates WHERE id=?", id).Scan(&title)
	s.DB.Exec("DELETE FROM event_templates WHERE id=?", id)

	s.htmxListTemplates(c)
	s.audit(c, audit.Entry{
		Action: "template.delete", EntityType: "template", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted template #%d (%s) via admin form", actorName(c), id, title),
		Metadata: audit.Meta("title", title, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxEditTemplateForm(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.String(http.StatusBadRequest, "Invalid ID")
		return
	}

	if id == 0 {
		s.Renderer.Render(c.Writer, "template-form", httpx.TemplateRow{})
		return
	}

	var t httpx.TemplateRow
	err = s.DB.QueryRow("SELECT id, title, COALESCE(tags,''), COALESCE(location,''), '' FROM event_templates WHERE id=?", id).Scan(
		&t.ID, &t.Title, &t.Tags, &t.Location, &t.PersonName)
	if err != nil {
		c.String(http.StatusNotFound, "Template not found")
		return
	}

	s.Renderer.Render(c.Writer, "template-form", t)
}

func (s *Service) htmxListUsers(c *gin.Context) {
	rows, err := s.DB.Query(`SELECT u.id, u.username, COALESCE(u.display_name,''), COALESCE(u.email,''), COALESCE(u.color,'#B5452B'),
		(SELECT COUNT(*) FROM timeline_events WHERE user_id = u.id) as event_count
		FROM users u ORDER BY u.display_name ASC`)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var users []httpx.UserRow
	for rows.Next() {
		var u httpx.UserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Color, &u.EventCount); err == nil {
			if u.DisplayName == "" {
				u.DisplayName = u.Username
			}
			users = append(users, u)
		}
	}

	s.Renderer.Render(c.Writer, "user-list-htmx", users)
}

func (s *Service) htmxSaveUser(c *gin.Context) {
	data := s.htmxReadForm(c)
	id := httpx.ParseIntOrZero(data["id"])
	username := data["username"]
	displayName := data["display_name"]
	email := data["email"]
	color := data["color"]
	if color == "" {
		color = models.DefaultColor
	}

	created := id == 0
	if id == 0 {
		if res, err := s.DB.Exec("INSERT INTO users (username, display_name, email, color) VALUES (?, ?, ?, ?)", username, displayName, email, color); err == nil {
			if lid, err := res.LastInsertId(); err == nil {
				id = int(lid)
			}
		}
	} else {
		s.DB.Exec("UPDATE users SET username=?, display_name=?, email=?, color=? WHERE id=?", username, displayName, email, color, id)
	}

	s.htmxListUsers(c)
	action, verb := "user.update", "updated"
	if created {
		action, verb = "user.create", "created"
	}
	s.audit(c, audit.Entry{
		Action: action, EntityType: "user", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s %s user #%d (%s) via admin form", actorName(c), verb, id, username),
		Metadata: audit.Meta("username", username, "display_name", displayName, "email", email, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxDeleteUser(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	var username string
	_ = s.DB.QueryRow("SELECT COALESCE(username,'') FROM users WHERE id=?", id).Scan(&username)
	s.DB.Exec("UPDATE timeline_events SET user_id = 0 WHERE user_id = ?", id)
	s.DB.Exec("DELETE FROM users WHERE id=?", id)

	s.htmxListUsers(c)
	s.audit(c, audit.Entry{
		Action: "user.delete", EntityType: "user", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted user #%d (%s) via admin form", actorName(c), id, username),
		Metadata: audit.Meta("username", username, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxEditUserForm(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.String(http.StatusBadRequest, "Invalid ID")
		return
	}

	if id == 0 {
		s.Renderer.Render(c.Writer, "user-form", httpx.UserRow{Color: models.DefaultColor})
		return
	}

	var u httpx.UserRow
	err = s.DB.QueryRow("SELECT id, username, COALESCE(display_name,''), COALESCE(email,''), COALESCE(color,'#B5452B'), 0 FROM users WHERE id=?", id).Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Color, &u.EventCount)
	if err != nil {
		c.String(http.StatusNotFound, "User not found")
		return
	}

	s.Renderer.Render(c.Writer, "user-form", u)
}

func (s *Service) htmxListTrash(c *gin.Context) {
	rows, err := s.DB.Query(`SELECT id, title, event_date, COALESCE(deleted_at,'') FROM timeline_events WHERE deleted_at IS NOT NULL AND deleted_at != '' ORDER BY deleted_at DESC`)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var trash []httpx.TrashRow
	for rows.Next() {
		var t httpx.TrashRow
		if err := rows.Scan(&t.ID, &t.Title, &t.Date, &t.DeletedAt); err == nil {
			trash = append(trash, t)
		}
	}

	s.Renderer.Render(c.Writer, "trash-list-htmx", trash)
}

func (s *Service) htmxRestoreEvent(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	s.DB.Exec("UPDATE timeline_events SET deleted_at=NULL WHERE id=?", id)
	s.htmxListTrash(c)
	s.audit(c, audit.Entry{
		Action: "event.restore", EntityType: "event", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s restored event #%d from trash via admin form", actorName(c), id),
		Metadata: audit.Meta("ids", []int{id}, "restored", 1, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxPermanentDelete(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	var mediaURL, title string
	s.DB.QueryRow("SELECT COALESCE(media_url,''), COALESCE(title,'') FROM timeline_events WHERE id=?", id).Scan(&mediaURL, &title)

	s.DB.Exec("DELETE FROM event_people WHERE event_id=?", id)
	s.DB.Exec("DELETE FROM timeline_events WHERE id=?", id)

	if mediaURL != "" {
		fullPath := filepath.Join(s.Media.MediaPath(), mediaURL)
		go func() {
			os.Remove(fullPath)
			os.Remove(fullPath + ".thumb.jpg")
		}()
	}

	s.htmxListTrash(c)
	s.audit(c, audit.Entry{
		Action: "event.permanent_delete", EntityType: "event", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s permanently deleted event #%d (%s) via admin form", actorName(c), id, title),
		Metadata: audit.Meta("title", title, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) htmxEmptyTrash(c *gin.Context) {
	s.DB.Exec("DELETE FROM event_people WHERE event_id IN (SELECT id FROM timeline_events WHERE deleted_at IS NOT NULL AND deleted_at != '')")
	res, _ := s.DB.Exec("DELETE FROM timeline_events WHERE deleted_at IS NOT NULL AND deleted_at != ''")
	count, _ := res.RowsAffected()
	s.htmxListTrash(c)
	s.audit(c, audit.Entry{
		Action: "event.empty_trash", EntityType: "event",
		Summary:  fmt.Sprintf("%s emptied trash (%d event(s) permanently deleted) via admin form", actorName(c), count),
		Metadata: audit.Meta("permanently_deleted", count, "channel", "htmx"), Outcome: audit.OutcomeSuccess,
	})
}
