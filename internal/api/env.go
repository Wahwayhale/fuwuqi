package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// --- Environment Variable Management ---

func (s *Server) listEnvVars(c *gin.Context) {
	serviceID := c.Param("id")
	rows, err := s.db.Query("SELECT id, service_id, key, value, is_secret FROM environment_variables WHERE service_id = ? ORDER BY key", serviceID)
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var vars []gin.H
	for rows.Next() {
		var id, svcID, key, value string
		var isSecret int
		rows.Scan(&id, &svcID, &key, &value, &isSecret)
		displayValue := value
		if isSecret == 1 {
			displayValue = "******"
		}
		vars = append(vars, gin.H{
			"id": id, "service_id": svcID, "key": key,
			"value": displayValue, "is_secret": isSecret == 1,
		})
	}
	if vars == nil {
		vars = []gin.H{}
	}
	ok(c, vars)
}

func (s *Server) createEnvVar(c *gin.Context) {
	serviceID := c.Param("id")
	if s.rejectActiveDeploy(c, serviceID) {
		return
	}
	var req struct {
		Key      string `json:"key" binding:"required"`
		Value    string `json:"value" binding:"required"`
		IsSecret bool   `json:"is_secret"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateEnvKey(req.Key); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	id := generateID()
	_, err := s.db.Exec(
		"INSERT INTO environment_variables (id, service_id, key, value, is_secret) VALUES (?, ?, ?, ?, ?)",
		id, serviceID, req.Key, req.Value, boolToInt(req.IsSecret),
	)
	if err != nil {
		fail(c, http.StatusInternalServerError, "create env var failed: "+err.Error())
		return
	}
	displayValue := req.Value
	if req.IsSecret {
		displayValue = "******"
	}
	ok(c, gin.H{"id": id, "service_id": serviceID, "key": req.Key, "value": displayValue, "is_secret": req.IsSecret, "needs_redeploy": true})
}

func (s *Server) updateEnvVar(c *gin.Context) {
	if s.rejectActiveDeploy(c, c.Param("id")) {
		return
	}
	varID := c.Param("varId")
	var req struct {
		Key      string `json:"key"`
		Value    string `json:"value"`
		IsSecret *bool  `json:"is_secret"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	updates := []string{}
	args := []any{}
	if req.Key != "" {
		if err := validateEnvKey(req.Key); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		updates = append(updates, "key = ?")
		args = append(args, req.Key)
	}
	if req.Value != "" {
		updates = append(updates, "value = ?")
		args = append(args, req.Value)
	}
	if req.IsSecret != nil {
		updates = append(updates, "is_secret = ?")
		args = append(args, boolToInt(*req.IsSecret))
	}
	if len(updates) == 0 {
		fail(c, http.StatusBadRequest, "no fields to update")
		return
	}
	args = append(args, varID, c.Param("id"))
	query := "UPDATE environment_variables SET " + strings.Join(updates, ", ") + " WHERE id = ? AND service_id = ?"
	result, err := s.db.Exec(query, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "update env var failed: "+err.Error())
		return
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		fail(c, http.StatusNotFound, "environment variable not found")
		return
	}
	ok(c, gin.H{"updated": true, "needs_redeploy": true})
}

func (s *Server) deleteEnvVar(c *gin.Context) {
	if s.rejectActiveDeploy(c, c.Param("id")) {
		return
	}
	varID := c.Param("varId")
	result, err := s.db.Exec("DELETE FROM environment_variables WHERE id = ? AND service_id = ?", varID, c.Param("id"))
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete env var failed: "+err.Error())
		return
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		fail(c, http.StatusNotFound, "environment variable not found")
		return
	}
	ok(c, gin.H{"deleted": true, "needs_redeploy": true})
}
