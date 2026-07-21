package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/backup"
	"github.com/homeserv/homeserv/internal/container"
	"golang.org/x/crypto/bcrypt"
)

func (s *Server) listDatabases(c *gin.Context) {
	rows, err := s.db.Query(`SELECT id, name, db_type, db_version, internal_host, internal_port,
		disk_limit_gb, disk_used_mb, disk_quota_status, COALESCE(disk_checked_at, ''),
		backup_enabled, backup_cron, backup_retention, status, created_at
		FROM databases ORDER BY created_at DESC`)
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var dbs []gin.H
	for rows.Next() {
		var id, name, dbType, dbVersion, internalHost, quotaStatus, checkedAt, backupCron, status, createdAt string
		var internalPort, diskLimitGB, backupEnabled, backupRetention int
		var diskUsedMB float64
		if err := rows.Scan(
			&id, &name, &dbType, &dbVersion, &internalHost, &internalPort, &diskLimitGB,
			&diskUsedMB, &quotaStatus, &checkedAt, &backupEnabled, &backupCron,
			&backupRetention, &status, &createdAt,
		); err != nil {
			fail(c, http.StatusInternalServerError, "scan databases failed")
			return
		}
		dbs = append(dbs, gin.H{
			"id": id, "name": name, "db_type": dbType, "db_version": dbVersion,
			"internal_host": internalHost, "internal_port": internalPort,
			"disk_limit_gb": diskLimitGB, "backup_enabled": backupEnabled == 1,
			"disk_used_mb": diskUsedMB, "disk_quota_status": quotaStatus,
			"disk_checked_at": checkedAt,
			"backup_cron":     backupCron, "backup_retention": backupRetention,
			"status": status, "created_at": createdAt,
		})
	}
	if dbs == nil {
		dbs = []gin.H{}
	}
	ok(c, dbs)
}

func (s *Server) createDatabase(c *gin.Context) {
	var req struct {
		Name        string `json:"name" binding:"required"`
		DBType      string `json:"db_type" binding:"required"`
		DBVersion   string `json:"db_version"`
		Password    string `json:"password" binding:"required,min=10,max=128"`
		DiskLimitGB int    `json:"disk_limit_gb"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if req.DiskLimitGB == 0 {
		req.DiskLimitGB = 5
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 64 || strings.ContainsAny(req.Name, "\r\n\t") {
		fail(c, http.StatusBadRequest, "invalid database name")
		return
	}
	if req.DiskLimitGB < 1 || req.DiskLimitGB > 1024 {
		fail(c, http.StatusBadRequest, "invalid disk limit")
		return
	}

	allowed := map[string]bool{"mysql": true, "postgresql": true, "redis": true, "mongodb": true}
	if !allowed[req.DBType] {
		fail(c, http.StatusBadRequest, "unsupported database type: "+req.DBType)
		return
	}

	defaultVersions := map[string]string{
		"mysql":      "8.0",
		"postgresql": "16",
		"redis":      "7",
		"mongodb":    "7",
	}
	if req.DBVersion == "" {
		req.DBVersion = defaultVersions[req.DBType]
	}
	if err := validateRuntimeVersion(req.DBVersion); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	defaultPorts := map[string]int{
		"mysql":      3306,
		"postgresql": 5432,
		"redis":      6379,
		"mongodb":    27017,
	}
	port := defaultPorts[req.DBType]

	images := map[string]string{
		"mysql":      fmt.Sprintf("mysql:%s", req.DBVersion),
		"postgresql": fmt.Sprintf("postgres:%s", req.DBVersion),
		"redis":      fmt.Sprintf("redis:%s", req.DBVersion),
		"mongodb":    fmt.Sprintf("mongo:%s", req.DBVersion),
	}
	image := images[req.DBType]

	id := generateID()
	volumePath := fmt.Sprintf("/var/lib/homeserv/volumes/db_%s", id)
	if _, err := s.wsl.RunArgs("mkdir", "-p", volumePath); err != nil {
		fail(c, http.StatusInternalServerError, "create database volume failed: "+err.Error())
		return
	}

	envVars := map[string]string{}
	var command []string
	volumeTargets := map[string]string{
		"mysql": "/var/lib/mysql", "postgresql": "/var/lib/postgresql/data",
		"redis": "/data", "mongodb": "/data/db",
	}
	switch req.DBType {
	case "mysql":
		envVars["MYSQL_ROOT_PASSWORD"] = req.Password
	case "postgresql":
		envVars["POSTGRES_PASSWORD"] = req.Password
	case "redis":
		envVars["REDIS_PASSWORD"] = req.Password
		command = []string{"redis-server", "--appendonly", "yes", "--requirepass", req.Password}
	case "mongodb":
		envVars["MONGO_INITDB_ROOT_USERNAME"] = "root"
		envVars["MONGO_INITDB_ROOT_PASSWORD"] = req.Password
	}

	containerID, err := s.container.Create(container.CreateOpts{
		Name:     "db_" + id,
		Image:    image,
		Port:     0,
		MemoryMB: 256,
		CPULimit: 0.5,
		EnvVars:  envVars,
		Volumes:  map[string]string{volumePath: volumeTargets[req.DBType]},
		Network:  "homeserv_internal",
		Command:  command,
	})
	if err != nil {
		s.wsl.RunArgs("rm", "-rf", "--", volumePath)
		fail(c, http.StatusInternalServerError, "create database container failed: "+err.Error())
		return
	}

	internalHost := "db_" + id
	hash, _ := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)

	_, err = s.db.Exec(
		`INSERT INTO databases (id, name, db_type, db_version, container_id, internal_host, internal_port, disk_limit_gb, volume_path, password_hash, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'running')`,
		id, req.Name, req.DBType, req.DBVersion, containerID, internalHost, port, req.DiskLimitGB, volumePath, string(hash),
	)
	if err != nil {
		s.container.Remove(containerID)
		s.wsl.RunArgs("rm", "-rf", "--", volumePath)
		fail(c, http.StatusInternalServerError, "save database failed: "+err.Error())
		return
	}

	ok(c, gin.H{
		"id": id, "name": req.Name, "db_type": req.DBType,
		"internal_host": internalHost, "internal_port": port,
		"status":         "running",
		"connection_url": databaseConnectionURL(req.DBType, req.Password, internalHost, port),
	})
}

func (s *Server) deleteDatabase(c *gin.Context) {
	id := c.Param("id")
	var containerID, volumePath string
	if err := s.db.QueryRow("SELECT container_id, volume_path FROM databases WHERE id = ?", id).Scan(&containerID, &volumePath); err != nil {
		fail(c, http.StatusNotFound, "database not found")
		return
	}
	if containerID != "" {
		if err := s.container.Remove(containerID); err != nil {
			fail(c, http.StatusInternalServerError, "remove database container failed: "+err.Error())
			return
		}
	}
	if strings.HasPrefix(volumePath, "/var/lib/homeserv/volumes/db_") {
		if _, err := s.wsl.RunArgs("rm", "-rf", "--", volumePath); err != nil {
			fail(c, http.StatusInternalServerError, "remove database data failed: "+err.Error())
			return
		}
	}
	if _, err := s.db.Exec("DELETE FROM databases WHERE id = ?", id); err != nil {
		fail(c, http.StatusInternalServerError, "delete database record failed")
		return
	}
	ok(c, gin.H{"deleted": true})
}

func databaseConnectionURL(dbType, password, host string, port int) string {
	u := &url.URL{Scheme: dbType, Host: fmt.Sprintf("%s:%d", host, port)}
	switch dbType {
	case "mysql":
		u.User = url.UserPassword("root", password)
	case "postgresql":
		u.User = url.UserPassword("postgres", password)
		u.Path = "/postgres"
	case "redis":
		u.User = url.UserPassword("", password)
		u.Path = "/0"
	case "mongodb":
		u.User = url.UserPassword("root", password)
		u.Path = "/admin"
		u.RawQuery = "authSource=admin"
	}
	return u.String()
}

func (s *Server) backupDatabase(c *gin.Context) {
	id := c.Param("id")
	if err := s.backup.Backup(id); err != nil {
		fail(c, http.StatusInternalServerError, "backup failed: "+err.Error())
		return
	}
	ok(c, gin.H{"status": "success"})
}

func (s *Server) restoreDatabase(c *gin.Context) {
	id := c.Param("id")
	var req struct {
		BackupID string `json:"backup_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.backup.Restore(id, req.BackupID); err != nil {
		fail(c, http.StatusInternalServerError, "restore failed: "+err.Error())
		return
	}
	ok(c, gin.H{"status": "restored"})
}

func (s *Server) listBackups(c *gin.Context) {
	id := c.Param("id")
	backups, err := s.backup.ListBackups(id)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list backups failed: "+err.Error())
		return
	}
	ok(c, backups)
}

// GetBackupManager returns the backup manager for external use.
func (s *Server) GetBackupManager() *backup.Manager {
	return s.backup
}

func (s *Server) deleteBackup(c *gin.Context) {
	backupID := c.Param("backupId")
	if err := s.backup.DeleteBackup(backupID); err != nil {
		fail(c, http.StatusInternalServerError, "delete backup failed: "+err.Error())
		return
	}
	ok(c, gin.H{"deleted": true})
}

func (s *Server) verifyBackup(c *gin.Context) {
	databaseID := c.Param("id")
	backupID := c.Param("backupId")
	if err := s.backup.Verify(databaseID, backupID); err != nil {
		fail(c, http.StatusUnprocessableEntity, "backup verification failed: "+err.Error())
		return
	}
	ok(c, gin.H{"verification_status": "verified"})
}

func (s *Server) drillBackup(c *gin.Context) {
	databaseID := c.Param("id")
	backupID := c.Param("backupId")
	if err := s.backup.Drill(databaseID, backupID); err != nil {
		fail(c, http.StatusUnprocessableEntity, "backup recovery drill failed: "+err.Error())
		return
	}
	ok(c, gin.H{"drill_status": "passed"})
}

func (s *Server) updateBackupConfig(c *gin.Context) {
	id := c.Param("id")
	var req struct {
		BackupEnabled   *bool   `json:"backup_enabled"`
		BackupCron      *string `json:"backup_cron"`
		BackupRetention *int    `json:"backup_retention"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	updates := []string{}
	args := []any{}
	if req.BackupEnabled != nil {
		updates = append(updates, "backup_enabled = ?")
		args = append(args, boolToInt(*req.BackupEnabled))
	}
	if req.BackupCron != nil {
		if err := backup.ValidateCron(*req.BackupCron); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		updates = append(updates, "backup_cron = ?")
		args = append(args, strings.TrimSpace(*req.BackupCron))
	}
	if req.BackupRetention != nil {
		if *req.BackupRetention < 1 || *req.BackupRetention > 3650 {
			fail(c, http.StatusBadRequest, "backup retention must be between 1 and 3650 days")
			return
		}
		updates = append(updates, "backup_retention = ?")
		args = append(args, *req.BackupRetention)
	}
	if len(updates) == 0 {
		fail(c, http.StatusBadRequest, "no fields to update")
		return
	}
	updates = append(updates, "updated_at = datetime('now')")
	args = append(args, id)
	query := "UPDATE databases SET " + strings.Join(updates, ", ") + " WHERE id = ?"
	result, err := s.db.Exec(query, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "update failed: "+err.Error())
		return
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		fail(c, http.StatusNotFound, "database not found")
		return
	}
	if err := s.backup.ReloadAutoBackup(); err != nil {
		fail(c, http.StatusInternalServerError, "reload backup schedule failed: "+err.Error())
		return
	}
	ok(c, gin.H{"updated": true})
}
