package api

import (
	"net/http"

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
	storedValue := req.Value
	if req.IsSecret {
		var err error
		storedValue, err = s.secrets.Encrypt("env", req.Value)
		if err != nil {
			fail(c, http.StatusInternalServerError, "encrypt env var failed")
			return
		}
	}
	_, err := s.db.Exec(
		"INSERT INTO environment_variables (id, service_id, key, value, is_secret) VALUES (?, ?, ?, ?, ?)",
		id, serviceID, req.Key, storedValue, boolToInt(req.IsSecret),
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
	hasUpdate := false
	if req.Key != "" {
		if err := validateEnvKey(req.Key); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		hasUpdate = true
	}
	if req.Value != "" {
		hasUpdate = true
	}
	if req.IsSecret != nil {
		hasUpdate = true
	}
	if !hasUpdate {
		fail(c, http.StatusBadRequest, "no fields to update")
		return
	}

	serviceID := c.Param("id")
	var currentKey, currentValue string
	var currentSecret int
	if err := s.db.QueryRow(
		"SELECT key, value, is_secret FROM environment_variables WHERE id = ? AND service_id = ?",
		varID, serviceID,
	).Scan(&currentKey, &currentValue, &currentSecret); err != nil {
		fail(c, http.StatusNotFound, "environment variable not found")
		return
	}

	plaintext := currentValue
	if currentSecret != 0 {
		var err error
		plaintext, err = s.secrets.Decrypt("env", currentValue)
		if err != nil {
			fail(c, http.StatusInternalServerError, "decrypt env var failed")
			return
		}
	}
	nextKey := currentKey
	if req.Key != "" {
		nextKey = req.Key
	}
	if req.Value != "" {
		plaintext = req.Value
	}
	nextSecret := currentSecret != 0
	if req.IsSecret != nil {
		nextSecret = *req.IsSecret
	}
	storedValue := plaintext
	if nextSecret {
		var err error
		storedValue, err = s.secrets.Encrypt("env", plaintext)
		if err != nil {
			fail(c, http.StatusInternalServerError, "encrypt env var failed")
			return
		}
	}

	result, err := s.db.Exec(
		"UPDATE environment_variables SET key = ?, value = ?, is_secret = ? WHERE id = ? AND service_id = ?",
		nextKey, storedValue, boolToInt(nextSecret), varID, serviceID,
	)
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
