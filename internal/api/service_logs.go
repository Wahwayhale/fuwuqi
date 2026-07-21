package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	defaultServiceLogLimit = 200
	maxServiceLogLimit     = 1000
	maxServiceLogQuery     = 256
)

type serviceLogItem struct {
	ID          int64  `json:"id"`
	ContainerID string `json:"container_id"`
	Message     string `json:"message"`
	LoggedAt    string `json:"logged_at"`
}

func (s *Server) getServiceLogHistory(c *gin.Context) {
	serviceID := strings.TrimSpace(c.Param("id"))
	var exists int
	if err := s.db.QueryRow("SELECT 1 FROM services WHERE id = ?", serviceID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		fail(c, http.StatusNotFound, "service not found")
		return
	} else if err != nil {
		fail(c, http.StatusInternalServerError, "check service failed")
		return
	}

	query := strings.TrimSpace(c.Query("q"))
	if len(query) > maxServiceLogQuery {
		fail(c, http.StatusBadRequest, "log search query is too long")
		return
	}
	limit := defaultServiceLogLimit
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxServiceLogLimit {
			fail(c, http.StatusBadRequest, "log limit must be between 1 and 1000")
			return
		}
		limit = parsed
	}
	var beforeID int64
	if raw := strings.TrimSpace(c.Query("before_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			fail(c, http.StatusBadRequest, "before_id must be a positive integer")
			return
		}
		beforeID = parsed
	}

	where := []string{"service_id = ?"}
	args := []any{serviceID}
	if query != "" {
		where = append(where, "instr(lower(message), lower(?)) > 0")
		args = append(args, query)
	}
	if beforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, beforeID)
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(`SELECT id, container_id, message, logged_at FROM service_logs
		WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "query service logs failed")
		return
	}
	defer rows.Close()

	items := make([]serviceLogItem, 0, limit+1)
	for rows.Next() {
		var item serviceLogItem
		if err := rows.Scan(&item.ID, &item.ContainerID, &item.Message, &item.LoggedAt); err != nil {
			fail(c, http.StatusInternalServerError, "scan service logs failed")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		fail(c, http.StatusInternalServerError, "query service logs failed")
		return
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	var nextBeforeID int64
	if len(items) > 0 {
		nextBeforeID = items[len(items)-1].ID
	}
	for left, right := 0, len(items)-1; left < right; left, right = left+1, right-1 {
		items[left], items[right] = items[right], items[left]
	}
	ok(c, gin.H{
		"items":          items,
		"has_more":       hasMore,
		"next_before_id": nextBeforeID,
	})
}
