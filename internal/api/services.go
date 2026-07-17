package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/deploy"
	"github.com/homeserv/homeserv/internal/jobs"
)

func (s *Server) startService(c *gin.Context) {
	id := c.Param("id")
	if s.rejectActiveDeploy(c, id) {
		return
	}
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID == "" {
		fail(c, http.StatusBadRequest, "service has no container")
		return
	}
	if err := s.container.Start(containerID); err != nil {
		fail(c, http.StatusInternalServerError, "start failed: "+err.Error())
		return
	}
	s.db.Exec("UPDATE services SET status='running', updated_at=datetime('now') WHERE id=?", id)
	ok(c, gin.H{"status": "running"})
}

func (s *Server) stopService(c *gin.Context) {
	id := c.Param("id")
	if s.rejectActiveDeploy(c, id) {
		return
	}
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID == "" {
		fail(c, http.StatusBadRequest, "service has no container")
		return
	}
	if err := s.container.Stop(containerID); err != nil {
		fail(c, http.StatusInternalServerError, "stop failed: "+err.Error())
		return
	}
	s.db.Exec("UPDATE services SET status='stopped', updated_at=datetime('now') WHERE id=?", id)
	ok(c, gin.H{"status": "stopped"})
}

func (s *Server) restartService(c *gin.Context) {
	id := c.Param("id")
	if s.rejectActiveDeploy(c, id) {
		return
	}
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID == "" {
		fail(c, http.StatusBadRequest, "service has no container")
		return
	}
	if err := s.container.Restart(containerID); err != nil {
		fail(c, http.StatusInternalServerError, "restart failed: "+err.Error())
		return
	}
	s.db.Exec("UPDATE services SET status='running', updated_at=datetime('now') WHERE id=?", id)
	ok(c, gin.H{"status": "running"})
}

func (s *Server) deleteService(c *gin.Context) {
	id := c.Param("id")
	if s.rejectActiveDeploy(c, id) {
		return
	}
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID != "" {
		s.container.Remove(containerID)
	}
	s.proxy.UnregisterRoute(id)
	s.db.Exec("DELETE FROM services WHERE id=?", id)
	ok(c, gin.H{"deleted": true})
}

func (s *Server) updateService(c *gin.Context) {
	id := c.Param("id")
	if s.rejectActiveDeploy(c, id) {
		return
	}
	var req struct {
		Name          *string  `json:"name"`
		MemoryLimitMB *int     `json:"memory_limit_mb"`
		DiskLimitGB   *int     `json:"disk_limit_gb"`
		CPULimit      *float64 `json:"cpu_limit"`
		Port          *int     `json:"port"`
		AutoRestart   *bool    `json:"auto_restart"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if req.Name == nil && req.MemoryLimitMB == nil && req.DiskLimitGB == nil &&
		req.CPULimit == nil && req.Port == nil && req.AutoRestart == nil {
		fail(c, http.StatusBadRequest, "no fields to update")
		return
	}

	var current struct {
		name          string
		memoryLimitMB int
		diskLimitGB   int
		cpuLimit      float64
		port          int
		autoRestart   int
		containerID   string
	}
	err := s.db.QueryRow(
		"SELECT name, memory_limit_mb, disk_limit_gb, cpu_limit, port, auto_restart, container_id FROM services WHERE id = ?",
		id,
	).Scan(
		&current.name, &current.memoryLimitMB, &current.diskLimitGB, &current.cpuLimit,
		&current.port, &current.autoRestart, &current.containerID,
	)
	if err == sql.ErrNoRows {
		fail(c, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "load service failed")
		return
	}

	nextName := current.name
	nextMemory := current.memoryLimitMB
	nextDisk := current.diskLimitGB
	nextCPU := current.cpuLimit
	nextPort := current.port
	if req.Name != nil {
		nextName = strings.TrimSpace(*req.Name)
		if err := validateServiceName(nextName); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.MemoryLimitMB != nil {
		nextMemory = *req.MemoryLimitMB
	}
	if req.DiskLimitGB != nil {
		nextDisk = *req.DiskLimitGB
	}
	if req.CPULimit != nil {
		nextCPU = *req.CPULimit
	}
	if req.Port != nil {
		nextPort = *req.Port
	}
	if err := validatePort(nextPort); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateServiceResources(nextMemory, nextDisk, nextCPU); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	portChanged := nextPort != current.port
	diskChanged := nextDisk != current.diskLimitGB
	if current.containerID != "" && (portChanged || diskChanged) {
		fail(c, http.StatusConflict, "port and disk limits are immutable for an existing container; redeploy the service to change them")
		return
	}
	if nextName != current.name {
		var exists int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM services WHERE name = ? AND id != ?", nextName, id).Scan(&exists); err != nil {
			fail(c, http.StatusInternalServerError, "validate service name failed")
			return
		}
		if exists > 0 {
			fail(c, http.StatusConflict, "service name already exists")
			return
		}
	}

	resourcesChanged := nextMemory != current.memoryLimitMB || nextCPU != current.cpuLimit
	resourcesApplied := false
	if current.containerID != "" && resourcesChanged {
		if err := s.container.UpdateResources(current.containerID, nextMemory, nextCPU); err != nil {
			fail(c, http.StatusInternalServerError, "apply resource limits failed: "+err.Error())
			return
		}
		resourcesApplied = true
	}

	updates := []string{}
	args := []any{}
	if req.Name != nil {
		updates = append(updates, "name = ?")
		args = append(args, nextName)
	}
	if req.MemoryLimitMB != nil {
		updates = append(updates, "memory_limit_mb = ?")
		args = append(args, nextMemory)
	}
	if req.DiskLimitGB != nil {
		updates = append(updates, "disk_limit_gb = ?")
		args = append(args, nextDisk)
	}
	if req.CPULimit != nil {
		updates = append(updates, "cpu_limit = ?")
		args = append(args, nextCPU)
	}
	if req.Port != nil {
		updates = append(updates, "port = ?")
		args = append(args, nextPort)
	}
	if req.AutoRestart != nil {
		updates = append(updates, "auto_restart = ?")
		args = append(args, boolToInt(*req.AutoRestart))
	}
	updates = append(updates, "updated_at = datetime('now')")
	args = append(args, id)

	query := "UPDATE services SET " + strings.Join(updates, ", ") + " WHERE id = ?"
	_, err = s.db.Exec(query, args...)
	if err != nil {
		if resourcesApplied {
			if rollbackErr := s.container.UpdateResources(current.containerID, current.memoryLimitMB, current.cpuLimit); rollbackErr != nil {
				fail(c, http.StatusInternalServerError, "database update failed and resource rollback failed: "+rollbackErr.Error())
				return
			}
		}
		fail(c, http.StatusInternalServerError, "update failed: "+err.Error())
		return
	}

	ok(c, gin.H{
		"updated":           true,
		"need_restart":      false,
		"resources_applied": resourcesApplied,
		"message":           "configuration updated",
	})
}

func (s *Server) getServiceLogs(c *gin.Context) {
	id := c.Param("id")
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID == "" {
		ok(c, gin.H{"logs": ""})
		return
	}
	logs, err := s.container.Logs(containerID, 100)
	if err != nil {
		ok(c, gin.H{"logs": ""})
		return
	}
	ok(c, gin.H{"logs": logs})
}

// streamServiceLogs sends real-time container logs via Server-Sent Events.
func (s *Server) streamServiceLogs(c *gin.Context) {
	id := c.Param("id")
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID == "" {
		c.SSEvent("error", "service has no container")
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.SSEvent("error", "streaming not supported")
		return
	}

	if !writeSSEFrame(c, flusher, "event: connected\ndata: {\"container_id\":\"%s\"}\n\n", containerID) {
		return
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	sent := ""
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			current, err := s.container.StreamLogs(containerID, 200)
			if err != nil {
				if !writeSSEFrame(c, flusher, "event: error\ndata: %q\n\n", err.Error()) {
					return
				}
				continue
			}
			if current == sent {
				if !writeSSEFrame(c, flusher, ": heartbeat\n\n") {
					return
				}
				continue
			}
			if !writeSSEFrame(c, flusher, "event: logs\ndata: %s\n\n", jsonEscape(current)) {
				return
			}
			sent = current
		}
	}
}

// streamDeployProgress sends deployment progress via SSE.
func (s *Server) streamDeployProgress(c *gin.Context) {
	id := c.Param("id")
	jobID := strings.TrimSpace(c.Query("job_id"))
	if jobID != "" {
		job, err := s.jobs.Get(c.Request.Context(), jobID)
		if errors.Is(err, jobs.ErrNotFound) || (err == nil && (job.Type != "deploy" || job.TargetID != id)) {
			fail(c, http.StatusNotFound, "deployment job not found")
			return
		}
		if err != nil {
			fail(c, http.StatusInternalServerError, "load deployment job failed")
			return
		}
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}

	// Send current progress
	sent := 0
	flush := func() bool {
		entries := s.deploy.GetJobProgress(id, jobID)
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

	// Check if deployment is done
	checkDone := func() (bool, string) {
		if jobID != "" {
			job, err := s.jobs.Get(c.Request.Context(), jobID)
			if err != nil {
				return true, "failed"
			}
			switch job.State {
			case jobs.StateSucceeded, jobs.StateFailed, jobs.StateCanceled, jobs.StateInterrupted:
				return true, string(job.State)
			default:
				return false, string(job.State)
			}
		}
		var status string
		s.db.QueryRow("SELECT status FROM services WHERE id = ?", id).Scan(&status)
		return status == "running" || status == "error", status
	}

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			if !flush() {
				return
			}
			done, state := checkDone()
			if done {
				if !flush() {
					return
				}
				writeSSEFrame(c, flusher, "event: done\ndata: {\"status\":%q}\n\n", state)
				return
			}
		}
	}
}

func (s *Server) getServiceStats(c *gin.Context) {
	id := c.Param("id")
	var containerID string
	s.db.QueryRow("SELECT container_id FROM services WHERE id = ?", id).Scan(&containerID)
	if containerID == "" {
		ok(c, gin.H{"cpu": 0, "memory": 0})
		return
	}
	stats, err := s.resource.GetContainerResources(containerID)
	if err != nil {
		ok(c, gin.H{"cpu": 0, "memory": 0})
		return
	}
	// Return with field names the frontend expects
	ok(c, gin.H{"cpu": stats.CPUPercent, "memory": stats.MemoryMB})
}

func (s *Server) updateWebhook(c *gin.Context) {
	id := c.Param("id")
	if s.rejectActiveDeploy(c, id) {
		return
	}
	var req struct {
		WebhookSecret string `json:"webhook_secret"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if req.WebhookSecret != "" && len(req.WebhookSecret) < 32 {
		fail(c, http.StatusBadRequest, "webhook secret must be at least 32 characters")
		return
	}
	_, err := s.db.Exec("UPDATE services SET webhook_secret = ?, updated_at = datetime('now') WHERE id = ?", req.WebhookSecret, id)
	if err != nil {
		fail(c, http.StatusInternalServerError, "update webhook failed: "+err.Error())
		return
	}
	ok(c, gin.H{"updated": true, "webhook_secret_set": req.WebhookSecret != ""})
}

func jsonEscape(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Sprintf("%q", s)
	}
	return string(b)
}

func (s *Server) enqueueDeployment(ctx context.Context, spec deploy.Spec, message string) (*jobs.Job, error) {
	job, err := s.jobs.Create(ctx, jobs.CreateInput{
		Type:     "deploy",
		TargetID: spec.ServiceID,
		Stage:    "queued",
		Message:  message,
		LockKey:  "deploy:" + spec.ServiceID,
	})
	if err != nil {
		return nil, err
	}
	if err := s.jobs.Start(context.Background(), job.ID); err != nil {
		_, _ = s.jobs.Cancel(context.Background(), job.ID)
		return nil, err
	}

	go func() {
		_ = s.jobs.Execute(context.Background(), job.ID, "部署完成", func(jobCtx context.Context) error {
			return s.deploy.DeployJob(jobCtx, s.jobs, job.ID, spec)
		})
	}()
	return s.jobs.Get(context.Background(), job.ID)
}

func (s *Server) rejectActiveDeploy(c *gin.Context, serviceID string) bool {
	active, err := s.jobs.HasActiveLock(c.Request.Context(), "deploy:"+serviceID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "check deployment state failed: "+err.Error())
		return true
	}
	if active {
		fail(c, http.StatusConflict, "service deployment is in progress")
		return true
	}
	return false
}

func (s *Server) listServices(c *gin.Context) {
	rows, err := s.db.Query(`SELECT id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, container_id, auto_restart, restart_count, created_at FROM services ORDER BY created_at DESC`)
	if err != nil {
		fail(c, http.StatusInternalServerError, "query services failed")
		return
	}
	defer rows.Close()

	var services []gin.H
	for rows.Next() {
		var id, name, projectType, runtimeVersion, status, containerID, createdAt string
		var port, memLimit, diskLimit, autoRestart, restartCount int
		var cpuLimit float64
		rows.Scan(&id, &name, &projectType, &runtimeVersion, &status, &port, &memLimit, &diskLimit, &cpuLimit, &containerID, &autoRestart, &restartCount, &createdAt)
		services = append(services, gin.H{
			"id": id, "name": name, "project_type": projectType,
			"runtime_version": runtimeVersion, "status": status,
			"port": port, "memory_limit_mb": memLimit, "disk_limit_gb": diskLimit,
			"cpu_limit": cpuLimit, "container_id": containerID,
			"auto_restart": autoRestart == 1, "restart_count": restartCount,
			"created_at": createdAt,
		})
	}
	if services == nil {
		services = []gin.H{}
	}
	ok(c, services)
}

func (s *Server) createService(c *gin.Context) {
	var req struct {
		Name           string  `json:"name" binding:"required"`
		ProjectSource  string  `json:"project_source" binding:"required"`
		ProjectType    string  `json:"project_type" binding:"required"`
		RuntimeVersion string  `json:"runtime_version"`
		MemoryLimitMB  int     `json:"memory_limit_mb"`
		DiskLimitGB    int     `json:"disk_limit_gb"`
		CPULimit       float64 `json:"cpu_limit"`
		Port           int     `json:"port"`
		GitURL         string  `json:"git_url"`
		GitBranch      string  `json:"git_branch"`
		ProjectPath    string  `json:"project_path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if req.MemoryLimitMB == 0 {
		req.MemoryLimitMB = 512
	}
	if req.DiskLimitGB == 0 {
		req.DiskLimitGB = 5
	}
	if req.CPULimit == 0 {
		req.CPULimit = 1.0
	}
	if req.Port == 0 {
		req.Port = 3000
	}
	if req.RuntimeVersion == "" {
		req.RuntimeVersion = "latest"
	}
	if req.GitBranch == "" {
		req.GitBranch = "main"
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateServiceName(req.Name); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if req.ProjectSource != "upload" && req.ProjectSource != "git" {
		fail(c, http.StatusBadRequest, "project source must be upload or git")
		return
	}
	if err := validateProjectType(req.ProjectType); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRuntimeVersion(req.RuntimeVersion); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validatePort(req.Port); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateServiceResources(req.MemoryLimitMB, req.DiskLimitGB, req.CPULimit); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if req.ProjectSource == "git" {
		if err := validateGitURL(req.GitURL); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		if err := validateGitBranch(req.GitBranch); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}

	id := generateID()
	projectPath := req.ProjectPath
	if req.ProjectSource == "git" {
		projectPath = "/var/lib/homeserv/projects/" + id
	} else {
		uploadRoot := filepath.Join(s.dataDir, "projects", "uploads")
		if projectPath == "" || !pathWithinRoot(uploadRoot, projectPath) {
			fail(c, http.StatusBadRequest, "invalid uploaded project path")
			return
		}
	}

	_, err := s.db.Exec(
		`INSERT INTO services (id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch)
		VALUES (?, ?, ?, ?, 'deploying', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.Name, req.ProjectType, req.RuntimeVersion, req.Port, req.MemoryLimitMB, req.DiskLimitGB, req.CPULimit, req.ProjectSource, projectPath, req.GitURL, req.GitBranch,
	)
	if err != nil {
		fail(c, http.StatusInternalServerError, "create service failed: "+err.Error())
		return
	}

	job, err := s.enqueueDeployment(c.Request.Context(), deploy.Spec{
		ServiceID:      id,
		ProjectType:    req.ProjectType,
		RuntimeVersion: req.RuntimeVersion,
		MemoryMB:       req.MemoryLimitMB,
		DiskGB:         req.DiskLimitGB,
		CPULimit:       req.CPULimit,
		Port:           req.Port,
		ProjectSource:  req.ProjectSource,
		ProjectPath:    projectPath,
		GitURL:         req.GitURL,
		GitBranch:      req.GitBranch,
	}, "等待部署 "+req.Name)
	if err != nil {
		_, _ = s.db.Exec("DELETE FROM services WHERE id = ?", id)
		if errors.Is(err, jobs.ErrActiveJob) {
			fail(c, http.StatusConflict, err.Error())
			return
		}
		fail(c, http.StatusInternalServerError, "create deployment job failed: "+err.Error())
		return
	}

	ok(c, gin.H{"id": id, "job_id": job.ID, "status": "deploying"})
}

func (s *Server) getService(c *gin.Context) {
	id := c.Param("id")
	var id2, name, projectType, runtimeVersion, status, containerID, imageID, projectSource, projectPath, gitURL, gitBranch, createdAt, updatedAt, webhookSecret string
	var port, memLimit, diskLimit, restartCount int
	var cpuLimit float64
	var autoRestart int
	err := s.db.QueryRow(
		"SELECT id, name, project_type, runtime_version, status, container_id, image_id, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch, auto_restart, restart_count, created_at, updated_at, webhook_secret FROM services WHERE id = ?",
		id,
	).Scan(&id2, &name, &projectType, &runtimeVersion, &status, &containerID, &imageID, &port, &memLimit, &diskLimit, &cpuLimit, &projectSource, &projectPath, &gitURL, &gitBranch, &autoRestart, &restartCount, &createdAt, &updatedAt, &webhookSecret)
	if err != nil {
		fail(c, http.StatusNotFound, "service not found")
		return
	}
	webhookURL := ""
	if webhookSecret != "" {
		webhookURL = fmt.Sprintf("/api/v1/webhooks/github/%s", id2)
	}
	ok(c, gin.H{
		"id": id2, "name": name, "project_type": projectType,
		"runtime_version": runtimeVersion, "status": status,
		"container_id": containerID, "image_id": imageID,
		"port": port, "memory_limit_mb": memLimit, "disk_limit_gb": diskLimit,
		"cpu_limit": cpuLimit, "project_source": projectSource,
		"project_path": projectPath, "git_url": gitURL, "git_branch": gitBranch,
		"auto_restart": autoRestart == 1, "restart_count": restartCount,
		"created_at": createdAt, "updated_at": updatedAt,
		// Never serialize the webhook secret; the UI only needs to know whether one is set.
		"webhook_secret_set": webhookSecret != "",
		"webhook_url":        webhookURL,
	})
}
