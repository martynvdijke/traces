package events

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"traces/internal/audit"
	"traces/internal/httpx"
	"traces/internal/models"
)

func (s *Service) GetCollections(c *gin.Context) {
	rows, err := s.DB.Query(`SELECT c.id, c.name, c.description, c.color, c.created_at,
		(SELECT COUNT(*) FROM collection_events ce WHERE ce.collection_id = c.id) as event_count
		FROM collections c ORDER BY c.name`)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	defer rows.Close()
	collections := make([]models.Collection, 0)
	for rows.Next() {
		var col models.Collection
		if err := rows.Scan(&col.ID, &col.Name, &col.Description, &col.Color, &col.CreatedAt, &col.EventCount); err == nil {
			collections = append(collections, col)
		}
	}
	c.JSON(http.StatusOK, collections)
}

func (s *Service) SaveCollection(c *gin.Context) {
	var col models.Collection
	if err := c.ShouldBindJSON(&col); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		s.audit(c, audit.Entry{Action: "collection.save.failure", EntityType: "collection", Summary: actorName(c) + " sent an invalid collection payload", Metadata: audit.Meta("reason", "invalid_request"), Outcome: audit.OutcomeFailure})
		return
	}
	if col.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Name is required"})
		s.audit(c, audit.Entry{Action: "collection.save.failure", EntityType: "collection", Summary: actorName(c) + " tried to save a collection without a name", Metadata: audit.Meta("reason", "name_required"), Outcome: audit.OutcomeFailure})
		return
	}
	if col.Color == "" {
		col.Color = models.DefaultColor
	}
	created := col.ID == 0
	if col.ID == 0 {
		result, err := s.DB.Exec("INSERT INTO collections (name, description, color) VALUES (?, ?, ?)", col.Name, col.Description, col.Color)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
		id, _ := result.LastInsertId()
		col.ID = int(id)
	} else {
		_, err := s.DB.Exec("UPDATE collections SET name=?, description=?, color=? WHERE id=?", col.Name, col.Description, col.Color, col.ID)
		if err != nil {
			httpx.ServerError(c, err)
			return
		}
	}
	col.CreatedAt = time.Now().Format(time.RFC3339)
	c.JSON(http.StatusOK, col)
	verb, action := "updated", "collection.update"
	if created {
		verb, action = "created", "collection.create"
	}
	s.audit(c, audit.Entry{
		Action: action, EntityType: "collection", EntityID: strconv.Itoa(col.ID),
		Summary:  fmt.Sprintf("%s %s collection #%d (%s)", actorName(c), verb, col.ID, col.Name),
		Metadata: audit.Meta("name", col.Name, "description", col.Description), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) DeleteCollection(c *gin.Context) {
	idStr := c.Query("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid collection ID"})
		return
	}
	var name string
	_ = s.DB.QueryRow("SELECT name FROM collections WHERE id = ?", id).Scan(&name)
	s.DB.Exec("DELETE FROM collection_events WHERE collection_id=?", id)
	_, err = s.DB.Exec("DELETE FROM collections WHERE id=?", id)
	if err != nil {
		httpx.ServerError(c, err)
		s.audit(c, audit.Entry{Action: "collection.delete.failure", EntityType: "collection", EntityID: strconv.Itoa(id), Summary: actorName(c) + " failed to delete collection #" + strconv.Itoa(id), Metadata: audit.Meta("name", name, "reason", "store_failed"), Outcome: audit.OutcomeFailure})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	s.audit(c, audit.Entry{
		Action: "collection.delete", EntityType: "collection", EntityID: strconv.Itoa(id),
		Summary:  fmt.Sprintf("%s deleted collection #%d (%s)", actorName(c), id, name),
		Metadata: audit.Meta("name", name), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) GetCollectionEvents(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid collection ID"})
		return
	}
	query := `SELECT e.id, e.title, e.description, e.event_date, e.location, e.media_type, e.media_url, e.thumbnail, e.media_caption, e.tags, e.sort_order, e.is_public, e.is_favorite, e.created_at, e.person_id, e.latitude, e.longitude, e.recurring, e.weather_data, e.user_id, e.event_start_time, e.event_end_time,
		p.id, p.name, p.avatar_url, p.bio, p.birth_date, p.color, p.created_at
		FROM timeline_events e
		LEFT JOIN persons p ON e.person_id = p.id
		INNER JOIN collection_events ce ON ce.event_id = e.id
		WHERE (e.deleted_at IS NULL OR e.deleted_at = '') AND ce.collection_id = ?` + models.RevealVisibleSQL("e") + `
		ORDER BY e.event_date ASC`
	rows, err := s.DB.Query(query, id)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	defer rows.Close()
	evs := ScanEventsWithPerson(rows)
	AttachPeople(s.DB, evs)
	c.JSON(http.StatusOK, evs)
}

func (s *Service) AddEventToCollection(c *gin.Context) {
	colIDStr := c.Param("id")
	colID, err := strconv.Atoi(colIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid collection ID"})
		return
	}
	var input struct {
		EventID int `json:"event_id"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	_, err = s.DB.Exec("INSERT OR IGNORE INTO collection_events (collection_id, event_id) VALUES (?, ?)", colID, input.EventID)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	s.audit(c, audit.Entry{
		Action: "collection.event.add", EntityType: "collection", EntityID: strconv.Itoa(colID),
		Summary:  fmt.Sprintf("%s added event #%d to collection #%d", actorName(c), input.EventID, colID),
		Metadata: audit.Meta("collection_id", colID, "event_id", input.EventID), Outcome: audit.OutcomeSuccess,
	})
}

func (s *Service) RemoveEventFromCollection(c *gin.Context) {
	colIDStr := c.Param("id")
	colID, err := strconv.Atoi(colIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid collection ID"})
		return
	}
	eventIDStr := c.Query("event_id")
	eventID, err := strconv.Atoi(eventIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid event ID"})
		return
	}
	_, err = s.DB.Exec("DELETE FROM collection_events WHERE collection_id=? AND event_id=?", colID, eventID)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
	s.audit(c, audit.Entry{
		Action: "collection.event.remove", EntityType: "collection", EntityID: strconv.Itoa(colID),
		Summary:  fmt.Sprintf("%s removed event #%d from collection #%d", actorName(c), eventID, colID),
		Metadata: audit.Meta("collection_id", colID, "event_id", eventID), Outcome: audit.OutcomeSuccess,
	})
}
