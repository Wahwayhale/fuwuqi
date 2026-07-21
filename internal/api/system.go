package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/autostart"
	"github.com/homeserv/homeserv/internal/updater"
)

func (s *Server) systemResources(c *gin.Context) {
	// Fast-fail if WSL is not available, don't block the request
	if !s.wsl.IsAvailable() {
		ok(c, gin.H{
			"cpu_percent": 0, "memory_total_mb": 0, "memory_used_mb": 0,
			"memory_percent": 0, "disk_total_gb": 0, "disk_used_gb": 0, "disk_percent": 0,
		})
		return
	}
	res, err := s.resource.GetHostResources()
	if err != nil {
		ok(c, gin.H{
			"cpu_percent": 0, "memory_total_mb": 0, "memory_used_mb": 0,
			"memory_percent": 0, "disk_total_gb": 0, "disk_used_gb": 0, "disk_percent": 0,
		})
		return
	}
	ok(c, res)
}

func (s *Server) runtimeStatus(c *gin.Context) {
	// Fast-fail if WSL is not available
	if !s.wsl.IsAvailable() {
		ok(c, gin.H{
			"wsl2_installed":   false,
			"containerd_ready": false,
			"traefik_ready":    false,
		})
		return
	}
	wsl2Installed, containerdReady, traefikReady := s.installer.CheckRuntimeStatus()
	ok(c, gin.H{
		"wsl2_installed":   wsl2Installed,
		"containerd_ready": containerdReady,
		"traefik_ready":    traefikReady,
	})
}

func (s *Server) runtimeInstall(c *gin.Context) {
	if s.installer.GetState() == "installing" {
		fail(c, http.StatusConflict, "安装正在进行中")
		return
	}
	go func() {
		if err := s.installer.InstallAll(); err != nil {
			s.installer.SetError(err.Error())
		}
	}()
	ok(c, gin.H{"status": "installing"})
}

func (s *Server) checkComponents(c *gin.Context) {
	result := s.installer.CheckAllComponents()
	ok(c, result)
}

func (s *Server) streamInstallProgress(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}

	sent := 0
	flush := func() bool {
		entries := s.installer.GetProgress()
		for i := sent; i < len(entries); i++ {
			data, _ := json.Marshal(entries[i])
			if !writeSSEFrame(c, flusher, "event: progress\ndata: %s\n\n", string(data)) {
				return false
			}
		}
		sent = len(entries)
		return true
	}
	if !flush() {
		return
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			if !flush() {
				return
			}
			state := s.installer.GetState()
			if state == "done" || state == "error" {
				if !flush() {
					return
				}
				status := "complete"
				if state == "error" {
					status = "error"
				}
				writeSSEFrame(c, flusher, "event: done\ndata: {\"status\":\"%s\"}\n\n", status)
				return
			}
		}
	}
}

func (s *Server) systemInfo(c *gin.Context) {
	ok(c, gin.H{
		"version":    updater.GetCurrentVersion(),
		"uptime":     int(time.Since(startTime).Seconds()),
		"start_time": startTime.Format("2006-01-02 15:04:05"),
	})
}

func (s *Server) resolveAlert(c *gin.Context) {
	id := c.Param("id")
	_, err := s.db.Exec("UPDATE alerts SET resolved = 1 WHERE id = ?", id)
	if err != nil {
		fail(c, http.StatusInternalServerError, "resolve failed: "+err.Error())
		return
	}
	ok(c, gin.H{"resolved": true})
}

// --- Autostart ---

func (s *Server) getAutostart(c *gin.Context) {
	ok(c, gin.H{"enabled": autostart.IsEnabled()})
}

func (s *Server) setAutostart(c *gin.Context) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if req.Enabled {
		if err := autostart.Enable(); err != nil {
			fail(c, http.StatusInternalServerError, "enable autostart failed: "+err.Error())
			return
		}
	} else {
		if err := autostart.Disable(); err != nil {
			fail(c, http.StatusInternalServerError, "disable autostart failed: "+err.Error())
			return
		}
	}
	ok(c, gin.H{"enabled": req.Enabled})
}

// --- System Update ---

func (s *Server) checkUpdate(c *gin.Context) {
	info, err := updater.CheckUpdate(c.Request.Context())
	if err == updater.ErrUpdateInProgress {
		fail(c, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		fail(c, http.StatusBadGateway, "check update failed: "+err.Error())
		return
	}
	ok(c, info)
}

func (s *Server) updateStatus(c *gin.Context) {
	ok(c, updater.GetStatus())
}

func (s *Server) applyUpdate(c *gin.Context) {
	status, err := updater.ApplyUpdate()
	if err == updater.ErrUpdateInProgress {
		fail(c, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "start update failed: "+err.Error())
		return
	}
	ok(c, status)
}

// --- Data Import/Export ---

// maskedSecretExportValue replaces is_secret environment variable values in
// exports so plaintext secrets never leave the app in a downloadable file.
// Importers skip variables carrying this sentinel; secrets must be re-entered.
const maskedSecretExportValue = "__HOMESERV_MASKED__"

func (s *Server) exportData(c *gin.Context) {
	data := gin.H{
		"version":     updater.GetCurrentVersion(),
		"exported_at": time.Now().Format("2006-01-02 15:04:05"),
	}

	// Export services
	var services []gin.H
	rows, err := s.db.Query(`SELECT id, name, project_type, runtime_version, port, memory_limit_mb,
		disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch,
		health_check_type, health_check_path, health_check_expected_status,
		health_check_timeout_seconds, health_check_interval_seconds, health_check_failure_threshold
		FROM services`)
	if err != nil {
		fail(c, http.StatusInternalServerError, "export services failed")
		return
	}
	for rows.Next() {
		var id, name, pt, rv, ps, pp, gu, gb, healthType, healthPath string
		var port, mem, disk, expectedStatus, timeoutSeconds, intervalSeconds, failureThreshold int
		var cpu float64
		if err := rows.Scan(
			&id, &name, &pt, &rv, &port, &mem, &disk, &cpu, &ps, &pp, &gu, &gb,
			&healthType, &healthPath, &expectedStatus, &timeoutSeconds, &intervalSeconds,
			&failureThreshold,
		); err != nil {
			rows.Close()
			fail(c, http.StatusInternalServerError, "export services failed")
			return
		}
		services = append(services, gin.H{
			"id": id, "name": name, "project_type": pt, "runtime_version": rv,
			"port": port, "memory_limit_mb": mem, "disk_limit_gb": disk,
			"cpu_limit": cpu, "project_source": ps, "project_path": pp, "git_url": gu, "git_branch": gb,
			"health_check_type": healthType, "health_check_path": healthPath,
			"health_check_expected_status":   expectedStatus,
			"health_check_timeout_seconds":   timeoutSeconds,
			"health_check_interval_seconds":  intervalSeconds,
			"health_check_failure_threshold": failureThreshold,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		fail(c, http.StatusInternalServerError, "export services failed")
		return
	}
	rows.Close()
	if services == nil {
		services = []gin.H{}
	}
	data["services"] = services

	// Export databases
	var dbs []gin.H
	rows, err = s.db.Query("SELECT id, name, db_type, db_version, internal_port, disk_limit_gb, backup_enabled, backup_cron, backup_retention FROM databases")
	if err != nil {
		fail(c, http.StatusInternalServerError, "export databases failed")
		return
	}
	for rows.Next() {
		var id, name, dt, dv, backupCron string
		var port, disk, backupEnabled, backupRetention int
		if err := rows.Scan(&id, &name, &dt, &dv, &port, &disk, &backupEnabled, &backupCron, &backupRetention); err != nil {
			rows.Close()
			fail(c, http.StatusInternalServerError, "export databases failed")
			return
		}
		dbs = append(dbs, gin.H{
			"id": id, "name": name, "db_type": dt, "db_version": dv,
			"internal_port": port, "disk_limit_gb": disk,
			"backup_enabled": backupEnabled != 0, "backup_cron": backupCron,
			"backup_retention": backupRetention,
		})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		fail(c, http.StatusInternalServerError, "export databases failed")
		return
	}
	rows.Close()
	if dbs == nil {
		dbs = []gin.H{}
	}
	data["databases"] = dbs

	// Export environment_variables (secret values masked)
	var envVars []gin.H
	rows, err = s.db.Query("SELECT id, service_id, key, value, is_secret FROM environment_variables")
	if err != nil {
		fail(c, http.StatusInternalServerError, "export environment variables failed")
		return
	}
	for rows.Next() {
		var id, sid, k, v string
		var isSec int
		if err := rows.Scan(&id, &sid, &k, &v, &isSec); err != nil {
			rows.Close()
			fail(c, http.StatusInternalServerError, "export environment variables failed")
			return
		}
		if isSec != 0 {
			v = maskedSecretExportValue
		}
		envVars = append(envVars, gin.H{"id": id, "service_id": sid, "key": k, "value": v, "is_secret": isSec != 0})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		fail(c, http.StatusInternalServerError, "export environment variables failed")
		return
	}
	rows.Close()
	if envVars == nil {
		envVars = []gin.H{}
	}
	data["environment_variables"] = envVars

	// Export endpoints
	var endpoints []gin.H
	rows, err = s.db.Query("SELECT id, service_id, domain, domain_type, tunnel_type FROM endpoints")
	if err != nil {
		fail(c, http.StatusInternalServerError, "export endpoints failed")
		return
	}
	for rows.Next() {
		var id, sid, dom, dt, tt string
		if err := rows.Scan(&id, &sid, &dom, &dt, &tt); err != nil {
			rows.Close()
			fail(c, http.StatusInternalServerError, "export endpoints failed")
			return
		}
		endpoints = append(endpoints, gin.H{"id": id, "service_id": sid, "domain": dom, "domain_type": dt, "tunnel_type": tt})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		fail(c, http.StatusInternalServerError, "export endpoints failed")
		return
	}
	rows.Close()
	if endpoints == nil {
		endpoints = []gin.H{}
	}
	data["endpoints"] = endpoints

	c.Header("Content-Disposition", `attachment; filename="homeserv-export.json"`)
	ok(c, data)
}

func (s *Server) listAlerts(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, COALESCE(service_id, ''), level, message, resolved, created_at FROM alerts WHERE resolved = 0 ORDER BY created_at DESC LIMIT 50")
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var alerts []gin.H
	for rows.Next() {
		var id, serviceID, level, message, createdAt string
		var resolved int
		rows.Scan(&id, &serviceID, &level, &message, &resolved, &createdAt)
		alerts = append(alerts, gin.H{
			"id": id, "service_id": serviceID, "level": level,
			"message": message, "resolved": resolved == 1, "created_at": createdAt,
		})
	}
	if alerts == nil {
		alerts = []gin.H{}
	}
	ok(c, alerts)
}
