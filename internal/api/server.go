package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/autostart"
	"github.com/homeserv/homeserv/internal/backup"
	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/deploy"
	"github.com/homeserv/homeserv/internal/installer"
	"github.com/homeserv/homeserv/internal/jobs"
	"github.com/homeserv/homeserv/internal/project"
	"github.com/homeserv/homeserv/internal/proxy"
	"github.com/homeserv/homeserv/internal/resource"
	"github.com/homeserv/homeserv/internal/tunnel"
	"github.com/homeserv/homeserv/internal/updater"
	"github.com/homeserv/homeserv/internal/wsl"
	"golang.org/x/crypto/bcrypt"
)

type Server struct {
	engine      *gin.Engine
	db          *database.DB
	secret      []byte
	wsl         *wsl.Manager
	container   *container.Manager
	proxy       *proxy.RouteManager
	tunnel      *tunnel.Manager
	resource    *resource.Manager
	installer   *installer.Installer
	deploy      *deploy.Manager
	backup      *backup.Manager
	jobs        *jobs.Manager
	rollbackJob func(context.Context, *jobs.Manager, string, string, string) error
	dataDir     string
	setupMu     sync.Mutex
	loginMu     sync.Mutex
	loginFails  map[string][]time.Time
}

func NewServer(db *database.DB, w *wsl.Manager, dataDir string) (*Server, error) {
	gin.SetMode(gin.ReleaseMode)
	e := gin.New()
	e.Use(securityHeaders(), gin.Recovery())

	secret, err := loadOrCreateJWTSecret(dataDir)
	if err != nil {
		return nil, err
	}

	contMgr := container.NewManager(w)
	jobMgr := jobs.NewManager(db)
	if _, err := jobMgr.InterruptActive(context.Background()); err != nil {
		return nil, fmt.Errorf("recover interrupted jobs: %w", err)
	}
	if _, err := db.Exec(`UPDATE services SET status='error', updated_at=datetime('now')
		WHERE status='deploying' AND NOT EXISTS (
			SELECT 1 FROM deployment_revisions
			WHERE deployment_revisions.service_id = services.id
				AND deployment_revisions.state = 'active'
		)`); err != nil {
		return nil, fmt.Errorf("recover interrupted deployments: %w", err)
	}
	proxyMgr := proxy.NewRouteManager(w)
	tunnelMgr := tunnel.NewManager(w)
	resMgr := resource.NewManager(w)

	s := &Server{
		engine:     e,
		db:         db,
		secret:     secret,
		wsl:        w,
		container:  contMgr,
		proxy:      proxyMgr,
		tunnel:     tunnelMgr,
		resource:   resMgr,
		installer:  installer.NewInstaller(w, dataDir),
		jobs:       jobMgr,
		dataDir:    dataDir,
		loginFails: make(map[string][]time.Time),
	}
	s.deploy = deploy.NewManager(w, contMgr, db)
	s.rollbackJob = s.deploy.RollbackJob
	s.backup = backup.NewManager(w, db)

	s.registerRoutes()
	return s, nil
}

func (s *Server) registerRoutes() {
	v1 := s.engine.Group("/api/v1")

	v1.GET("/auth/status", s.authStatus)
	v1.POST("/auth/setup", s.authSetup)
	v1.POST("/auth/login", s.authLogin)

	auth := v1.Group("/")
	auth.Use(s.authMiddleware(), s.adminMiddleware())
	{
		auth.GET("/services", s.listServices)
		auth.POST("/services", s.createService)
		auth.GET("/services/:id", s.getService)
		auth.GET("/services/:id/revisions", s.listServiceRevisions)
		auth.PUT("/services/:id", s.updateService)
		auth.DELETE("/services/:id", s.deleteService)
		auth.POST("/services/:id/start", s.startService)
		auth.POST("/services/:id/stop", s.stopService)
		auth.POST("/services/:id/restart", s.restartService)
		auth.GET("/services/:id/logs", s.getServiceLogs)
		auth.GET("/services/:id/logs/stream", s.streamServiceLogs)
		auth.GET("/services/:id/deploy/stream", s.streamDeployProgress)
		auth.GET("/services/:id/stats", s.getServiceStats)
		auth.GET("/services/:id/env", s.listEnvVars)
		auth.POST("/services/:id/env", s.createEnvVar)
		auth.PUT("/services/:id/env/:varId", s.updateEnvVar)
		auth.DELETE("/services/:id/env/:varId", s.deleteEnvVar)
		auth.PUT("/services/:id/webhook", s.updateWebhook)
		auth.POST("/services/:id/endpoints", s.createEndpoint)
		auth.POST("/services/:id/revisions/:revisionId/rollback", s.rollbackServiceRevision)

		auth.POST("/projects/upload", s.uploadProject)
		auth.POST("/projects/git", s.gitImport)
		auth.POST("/projects/scan", s.scanProject)

		auth.GET("/databases", s.listDatabases)
		auth.POST("/databases", s.createDatabase)
		auth.DELETE("/databases/:id", s.deleteDatabase)
		auth.POST("/databases/:id/backup", s.backupDatabase)
		auth.POST("/databases/:id/restore", s.restoreDatabase)
		auth.GET("/databases/:id/backups", s.listBackups)
		auth.DELETE("/databases/:id/backups/:backupId", s.deleteBackup)
		auth.PUT("/databases/:id/backup-config", s.updateBackupConfig)

		auth.GET("/endpoints", s.listEndpoints)
		auth.DELETE("/endpoints/:id", s.deleteEndpoint)
		auth.GET("/network/status", s.networkStatus)
		auth.POST("/network/tunnel/start", s.startTunnel)
		auth.POST("/network/tunnel/stop", s.stopTunnel)
		auth.POST("/network/firewall/open", s.openFirewall)

		auth.GET("/system/info", s.systemInfo)
		auth.GET("/system/resources", s.systemResources)
		auth.GET("/system/alerts", s.listAlerts)
		auth.POST("/system/alerts/:id/resolve", s.resolveAlert)
		auth.GET("/system/runtime/status", s.runtimeStatus)
		auth.POST("/system/runtime/install", s.runtimeInstall)
		auth.GET("/system/components/check", s.checkComponents)
		auth.GET("/system/components/install/stream", s.streamInstallProgress)
		auth.GET("/system/autostart", s.getAutostart)
		auth.POST("/system/autostart", s.setAutostart)
		auth.GET("/system/update/check", s.checkUpdate)
		auth.GET("/system/update/status", s.updateStatus)
		auth.POST("/system/update/apply", s.applyUpdate)
		auth.GET("/system/export", s.exportData)
		auth.POST("/system/import", s.importData)

		auth.GET("/jobs", s.listJobs)
		auth.GET("/jobs/:jobId", s.getJob)
		auth.POST("/jobs/:jobId/cancel", s.cancelJob)

		// Webhook (public, verified by signature)
		v1.POST("/webhooks/github/:serviceId", s.handleWebhook)

		// FRP tunnel management
		auth.GET("/network/frp/status", s.frpStatus)
		auth.POST("/network/frp/start", s.frpStart)
		auth.POST("/network/frp/stop", s.frpStop)
	}
}

// RecoverServices restarts containers for services that were running before restart.
func (s *Server) RecoverServices() {
	s.deploy.RecoverServices()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.engine.ServeHTTP(w, r)
}

func ok(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": data})
}

func fail(c *gin.Context, code int, msg string) {
	c.JSON(code, gin.H{"code": -1, "message": msg})
}

func writeSSEFrame(c *gin.Context, flusher http.Flusher, format string, args ...any) bool {
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if _, err := fmt.Fprintf(c.Writer, format, args...); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func (s *Server) uploadProject(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadBytes+(1<<20))
	file, err := c.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, "no file uploaded")
		return
	}
	if file.Size > maxUploadBytes {
		fail(c, http.StatusRequestEntityTooLarge, "archive exceeds 256 MB limit")
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}

	filename := filepath.Base(file.Filename)
	lowerName := strings.ToLower(filename)
	if !strings.HasSuffix(lowerName, ".zip") && !strings.HasSuffix(lowerName, ".tar.gz") &&
		!strings.HasSuffix(lowerName, ".tgz") && !strings.HasSuffix(lowerName, ".tar") {
		fail(c, http.StatusBadRequest, "unsupported file format, use .zip or .tar.gz")
		return
	}

	uploadDir := filepath.Join(s.dataDir, "projects", "uploads", generateID())
	projectDir := filepath.Join(uploadDir, "project")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		fail(c, http.StatusInternalServerError, "create upload directory failed")
		return
	}
	archivePath := filepath.Join(uploadDir, "source"+filepath.Ext(lowerName))
	if strings.HasSuffix(lowerName, ".tar.gz") {
		archivePath = filepath.Join(uploadDir, "source.tar.gz")
	}
	if err := c.SaveUploadedFile(file, archivePath); err != nil {
		os.RemoveAll(uploadDir)
		fail(c, http.StatusInternalServerError, "save file failed")
		return
	}
	defer os.Remove(archivePath)

	if err := extractArchive(archivePath, projectDir); err != nil {
		os.RemoveAll(uploadDir)
		fail(c, http.StatusBadRequest, "extract file failed: "+err.Error())
		return
	}
	projectDir = detectProjectRoot(projectDir)

	result, err := project.Scan(projectDir)
	if err != nil {
		fail(c, http.StatusInternalServerError, "scan project failed: "+err.Error())
		return
	}

	ok(c, gin.H{
		"project_dir": projectDir,
		"type":        string(result.Type),
		"version":     result.RuntimeVersion,
		"port":        result.Port,
		"confidence":  result.Confidence,
	})
}

func (s *Server) gitImport(c *gin.Context) {
	var req struct {
		URL    string `json:"url" binding:"required"`
		Branch string `json:"branch"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if req.Branch == "" {
		req.Branch = "main"
	}
	if err := validateGitURL(req.URL); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateGitBranch(req.Branch); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	projectDir := fmt.Sprintf("/var/lib/homeserv/projects/%s", generateID())
	_, err := s.wsl.RunArgsWithTimeout(5*time.Minute, "git", "clone", "--branch", req.Branch, "--single-branch", "--", req.URL, projectDir)
	if err != nil {
		fail(c, http.StatusInternalServerError, "git clone failed: "+err.Error())
		return
	}

	result, err := project.Scan(fmt.Sprintf(`\\wsl$\HomeServ%s`, projectDir))
	if err != nil {
		result = &project.ScanResult{Type: project.TypeUnknown}
	}

	ok(c, gin.H{
		"project_dir": projectDir,
		"type":        string(result.Type),
		"version":     result.RuntimeVersion,
		"port":        result.Port,
	})
}

func (s *Server) scanProject(c *gin.Context) {
	var req struct {
		Path string `json:"path" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	result, err := project.Scan(req.Path)
	if err != nil {
		fail(c, http.StatusInternalServerError, "scan failed: "+err.Error())
		return
	}

	ok(c, result)
}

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

func (s *Server) networkStatus(c *gin.Context) {
	// Fast-fail if WSL is not available
	if !s.wsl.IsAvailable() {
		ok(c, gin.H{
			"has_ipv6_public": false, "ipv6_address": "",
			"cloudflare_ready": false, "tunnel_active": false,
			"tunnel_type": "", "tunnel_domain": "", "firewall_open": false,
		})
		return
	}
	status := s.tunnel.GetNetworkStatus()
	ok(c, status)
}

func (s *Server) startTunnel(c *gin.Context) {
	result, err := s.tunnel.StartQuickTunnel()
	if err != nil {
		fail(c, http.StatusInternalServerError, "start tunnel failed: "+err.Error())
		return
	}
	ok(c, result)
}

func (s *Server) stopTunnel(c *gin.Context) {
	if err := s.tunnel.StopTunnel(); err != nil {
		fail(c, http.StatusInternalServerError, "stop tunnel failed: "+err.Error())
		return
	}
	ok(c, gin.H{"stopped": true})
}

func (s *Server) openFirewall(c *gin.Context) {
	if err := s.tunnel.OpenFirewall(); err != nil {
		fail(c, http.StatusInternalServerError, "open firewall failed: "+err.Error())
		return
	}
	ok(c, gin.H{"opened": true})
}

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

func (s *Server) listDatabases(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, name, db_type, db_version, internal_host, internal_port, disk_limit_gb, backup_enabled, backup_cron, backup_retention, status, created_at FROM databases ORDER BY created_at DESC")
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var dbs []gin.H
	for rows.Next() {
		var id, name, dbType, dbVersion, internalHost, backupCron, status, createdAt string
		var internalPort, diskLimitGB, backupEnabled, backupRetention int
		if err := rows.Scan(&id, &name, &dbType, &dbVersion, &internalHost, &internalPort, &diskLimitGB, &backupEnabled, &backupCron, &backupRetention, &status, &createdAt); err != nil {
			fail(c, http.StatusInternalServerError, "scan databases failed")
			return
		}
		dbs = append(dbs, gin.H{
			"id": id, "name": name, "db_type": dbType, "db_version": dbVersion,
			"internal_host": internalHost, "internal_port": internalPort,
			"disk_limit_gb": diskLimitGB, "backup_enabled": backupEnabled == 1,
			"backup_cron": backupCron, "backup_retention": backupRetention,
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
	backups, _ := s.backup.ListBackups(id)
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

func (s *Server) updateBackupConfig(c *gin.Context) {
	id := c.Param("id")
	var req struct {
		BackupEnabled   *bool  `json:"backup_enabled"`
		BackupCron      string `json:"backup_cron"`
		BackupRetention *int   `json:"backup_retention"`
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
	if req.BackupCron != "" {
		updates = append(updates, "backup_cron = ?")
		args = append(args, req.BackupCron)
	}
	if req.BackupRetention != nil && *req.BackupRetention > 0 {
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
	_, err := s.db.Exec(query, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "update failed: "+err.Error())
		return
	}
	ok(c, gin.H{"updated": true})
}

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

func (s *Server) listEndpoints(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, service_id, domain, domain_type, tunnel_type, ssl_status FROM endpoints ORDER BY created_at DESC")
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var endpoints []gin.H
	for rows.Next() {
		var id, serviceID, domain, domainType, tunnelType, sslStatus string
		rows.Scan(&id, &serviceID, &domain, &domainType, &tunnelType, &sslStatus)
		endpoints = append(endpoints, gin.H{
			"id": id, "service_id": serviceID, "domain": domain,
			"domain_type": domainType, "tunnel_type": tunnelType, "ssl_status": sslStatus,
		})
	}
	if endpoints == nil {
		endpoints = []gin.H{}
	}
	ok(c, endpoints)
}

func (s *Server) createEndpoint(c *gin.Context) {
	serviceID := c.Param("id")
	var req struct {
		Domain string `json:"domain" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	req.Domain = strings.ToLower(strings.TrimSpace(req.Domain))
	if err := validateHostname(req.Domain); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	var containerID string
	var port int
	s.db.QueryRow("SELECT container_id, port FROM services WHERE id = ?", serviceID).Scan(&containerID, &port)
	if containerID == "" {
		fail(c, http.StatusBadRequest, "服务还没有运行中的容器")
		return
	}

	containerIP, err := s.container.GetContainerIP(containerID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "get container IP failed: "+err.Error())
		return
	}

	backendURL := fmt.Sprintf("http://%s:%d", containerIP, port)
	if err := s.proxy.RegisterRoute(serviceID, req.Domain, backendURL); err != nil {
		fail(c, http.StatusInternalServerError, "register route failed: "+err.Error())
		return
	}

	if err := s.proxy.RegisterHTTPRoute(serviceID, req.Domain, backendURL); err != nil {
		fail(c, http.StatusInternalServerError, "register HTTP route failed: "+err.Error())
		return
	}

	id := generateID()
	tunnelType := "cloudflare"
	_, err = s.db.Exec(
		"INSERT INTO endpoints (id, service_id, domain, domain_type, tunnel_type, ssl_status) VALUES (?, ?, ?, 'custom', ?, 'pending')",
		id, serviceID, req.Domain, tunnelType,
	)
	if err != nil {
		fail(c, http.StatusInternalServerError, "save endpoint failed: "+err.Error())
		return
	}

	ok(c, gin.H{"id": id, "domain": req.Domain, "ssl_status": "pending"})
}

func (s *Server) deleteEndpoint(c *gin.Context) {
	id := c.Param("id")
	var serviceID string
	s.db.QueryRow("SELECT service_id FROM endpoints WHERE id = ?", id).Scan(&serviceID)
	s.proxy.UnregisterRoute(serviceID)
	s.db.Exec("DELETE FROM endpoints WHERE id = ?", id)
	ok(c, gin.H{"deleted": true})
}

var startTime = time.Now()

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

// --- Background Jobs ---

func (s *Server) listJobs(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			fail(c, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if parsed > 100 {
			parsed = 100
		}
		limit = parsed
	}

	options := jobs.ListOptions{
		Limit:    limit,
		Type:     strings.TrimSpace(c.Query("type")),
		TargetID: strings.TrimSpace(c.Query("target_id")),
	}
	if raw := c.Query("active"); raw != "" {
		active, err := strconv.ParseBool(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "active must be true or false")
			return
		}
		options.Active = &active
	}

	items, err := s.jobs.List(c.Request.Context(), options)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list jobs failed: "+err.Error())
		return
	}
	activeCount, err := s.jobs.CountActive(c.Request.Context())
	if err != nil {
		fail(c, http.StatusInternalServerError, "count active jobs failed: "+err.Error())
		return
	}
	ok(c, gin.H{"items": items, "active_count": activeCount})
}

func (s *Server) getJob(c *gin.Context) {
	job, err := s.jobs.Get(c.Request.Context(), c.Param("jobId"))
	if errors.Is(err, jobs.ErrNotFound) {
		fail(c, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "get job failed: "+err.Error())
		return
	}
	ok(c, job)
}

func (s *Server) cancelJob(c *gin.Context) {
	job, err := s.jobs.Cancel(c.Request.Context(), c.Param("jobId"))
	if errors.Is(err, jobs.ErrNotFound) {
		fail(c, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, jobs.ErrInvalidTransition) {
		fail(c, http.StatusConflict, "job can no longer be canceled")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "cancel job failed: "+err.Error())
		return
	}
	ok(c, job)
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
		"version":     "0.2.0",
		"exported_at": time.Now().Format("2006-01-02 15:04:05"),
	}

	// Export services
	var services []gin.H
	rows, _ := s.db.Query("SELECT id, name, project_type, runtime_version, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch FROM services")
	for rows.Next() {
		var id, name, pt, rv, ps, pp, gu, gb string
		var port, mem, disk int
		var cpu float64
		rows.Scan(&id, &name, &pt, &rv, &port, &mem, &disk, &cpu, &ps, &pp, &gu, &gb)
		services = append(services, gin.H{
			"id": id, "name": name, "project_type": pt, "runtime_version": rv,
			"port": port, "memory_limit_mb": mem, "disk_limit_gb": disk,
			"cpu_limit": cpu, "project_source": ps, "project_path": pp, "git_url": gu, "git_branch": gb,
		})
	}
	rows.Close()
	if services == nil {
		services = []gin.H{}
	}
	data["services"] = services

	// Export databases
	var dbs []gin.H
	rows, _ = s.db.Query("SELECT id, name, db_type, db_version, internal_port, disk_limit_gb FROM databases")
	for rows.Next() {
		var id, name, dt, dv string
		var port, disk int
		rows.Scan(&id, &name, &dt, &dv, &port, &disk)
		dbs = append(dbs, gin.H{
			"id": id, "name": name, "db_type": dt, "db_version": dv,
			"internal_port": port, "disk_limit_gb": disk,
		})
	}
	rows.Close()
	if dbs == nil {
		dbs = []gin.H{}
	}
	data["databases"] = dbs

	// Export environment_variables (secret values masked)
	var envVars []gin.H
	rows, _ = s.db.Query("SELECT id, service_id, key, value, is_secret FROM environment_variables")
	for rows.Next() {
		var id, sid, k, v string
		var isSec int
		rows.Scan(&id, &sid, &k, &v, &isSec)
		if isSec != 0 {
			v = maskedSecretExportValue
		}
		envVars = append(envVars, gin.H{"id": id, "service_id": sid, "key": k, "value": v, "is_secret": isSec})
	}
	rows.Close()
	if envVars == nil {
		envVars = []gin.H{}
	}
	data["environment_variables"] = envVars

	// Export endpoints
	var endpoints []gin.H
	rows, _ = s.db.Query("SELECT id, service_id, domain, domain_type, tunnel_type FROM endpoints")
	for rows.Next() {
		var id, sid, dom, dt, tt string
		rows.Scan(&id, &sid, &dom, &dt, &tt)
		endpoints = append(endpoints, gin.H{"id": id, "service_id": sid, "domain": dom, "domain_type": dt, "tunnel_type": tt})
	}
	rows.Close()
	if endpoints == nil {
		endpoints = []gin.H{}
	}
	data["endpoints"] = endpoints

	c.Header("Content-Disposition", `attachment; filename="homeserv-export.json"`)
	ok(c, data)
}

func (s *Server) importData(c *gin.Context) {
	var data struct {
		Services  []gin.H `json:"services"`
		Databases []gin.H `json:"databases"`
		EnvVars   []gin.H `json:"environment_variables"`
		Endpoints []gin.H `json:"endpoints"`
	}
	if err := c.ShouldBindJSON(&data); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	stats := gin.H{"services": 0, "databases": 0, "env_vars": 0, "endpoints": 0}

	for _, svc := range data.Services {
		id, _ := svc["id"].(string)
		if id == "" {
			id = generateID()
		}
		name, _ := svc["name"].(string)
		pt, _ := svc["project_type"].(string)
		rv, _ := svc["runtime_version"].(string)
		port, _ := svc["port"].(float64)
		mem, _ := svc["memory_limit_mb"].(float64)
		disk, _ := svc["disk_limit_gb"].(float64)
		cpu, _ := svc["cpu_limit"].(float64)
		ps, _ := svc["project_source"].(string)
		pp, _ := svc["project_path"].(string)
		gu, _ := svc["git_url"].(string)
		gb, _ := svc["git_branch"].(string)
		result, err := s.db.Exec(
			`INSERT OR IGNORE INTO services (id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch)
			VALUES (?, ?, ?, ?, 'stopped', ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, name, pt, rv, int(port), int(mem), int(disk), cpu, ps, pp, gu, gb,
		)
		if err == nil {
			if inserted, _ := result.RowsAffected(); inserted > 0 {
				stats["services"] = stats["services"].(int) + 1
			}
		}
	}

	for _, db := range data.Databases {
		id, _ := db["id"].(string)
		if id == "" {
			id = generateID()
		}
		name, _ := db["name"].(string)
		dt, _ := db["db_type"].(string)
		dv, _ := db["db_version"].(string)
		port, _ := db["internal_port"].(float64)
		disk, _ := db["disk_limit_gb"].(float64)
		result, err := s.db.Exec(
			`INSERT OR IGNORE INTO databases (id, name, db_type, db_version, internal_host, internal_port, disk_limit_gb, volume_path, password_hash, status)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', '', 'stopped')`,
			id, name, dt, dv, "imported_"+id, int(port), int(disk),
		)
		if err == nil {
			if inserted, _ := result.RowsAffected(); inserted > 0 {
				stats["databases"] = stats["databases"].(int) + 1
			}
		}
	}

	for _, ev := range data.EnvVars {
		id, _ := ev["id"].(string)
		if id == "" {
			id = generateID()
		}
		sid, _ := ev["service_id"].(string)
		k, _ := ev["key"].(string)
		v, _ := ev["value"].(string)
		if v == maskedSecretExportValue {
			// Masked secrets from an export carry no value; skip instead of
			// persisting the sentinel as a real variable.
			continue
		}
		isSec, _ := ev["is_secret"].(float64)
		result, err := s.db.Exec("INSERT OR IGNORE INTO environment_variables (id, service_id, key, value, is_secret) VALUES (?, ?, ?, ?, ?)",
			id, sid, k, v, int(isSec))
		if err == nil {
			if inserted, _ := result.RowsAffected(); inserted > 0 {
				stats["env_vars"] = stats["env_vars"].(int) + 1
			}
		}
	}

	for _, ep := range data.Endpoints {
		id, _ := ep["id"].(string)
		if id == "" {
			id = generateID()
		}
		sid, _ := ep["service_id"].(string)
		dom, _ := ep["domain"].(string)
		dt, _ := ep["domain_type"].(string)
		tt, _ := ep["tunnel_type"].(string)
		result, err := s.db.Exec("INSERT OR IGNORE INTO endpoints (id, service_id, domain, domain_type, tunnel_type, ssl_status) VALUES (?, ?, ?, ?, ?, 'pending')",
			id, sid, dom, dt, tt)
		if err == nil {
			if inserted, _ := result.RowsAffected(); inserted > 0 {
				stats["endpoints"] = stats["endpoints"].(int) + 1
			}
		}
	}

	ok(c, stats)
}

// --- Webhook ---

func (s *Server) handleWebhook(c *gin.Context) {
	serviceID := c.Param("serviceId")
	signature := c.GetHeader("X-Hub-Signature-256")

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		fail(c, http.StatusBadRequest, "read body failed")
		return
	}

	var gitURL, gitBranch, webhookSecret string
	err = s.db.QueryRow("SELECT git_url, git_branch, webhook_secret FROM services WHERE id = ?", serviceID).
		Scan(&gitURL, &gitBranch, &webhookSecret)
	if err != nil {
		fail(c, http.StatusNotFound, "service not found")
		return
	}
	if gitURL == "" {
		fail(c, http.StatusBadRequest, "service has no git url")
		return
	}
	if webhookSecret == "" || signature == "" || !strings.HasPrefix(signature, "sha256=") {
		fail(c, http.StatusUnauthorized, "invalid signature")
		return
	}
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write(body)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(signature), []byte(expectedSig)) {
		fail(c, http.StatusUnauthorized, "invalid signature")
		return
	}
	// Parse GitHub push event
	var event struct {
		Ref        string `json:"ref"`
		Repository struct {
			CloneURL string `json:"clone_url"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		fail(c, http.StatusBadRequest, "invalid webhook payload")
		return
	}
	branch := strings.TrimPrefix(event.Ref, "refs/heads/")
	if branch == "" || branch != gitBranch {
		fail(c, http.StatusBadRequest, "webhook branch does not match service branch")
		return
	}

	projectPath := fmt.Sprintf("/var/lib/homeserv/projects/%s", serviceID)
	var projectType, runtimeVersion string
	var port, memMB, diskGB int
	var cpuLimit float64
	if err := s.db.QueryRow(
		"SELECT project_type, runtime_version, port, memory_limit_mb, disk_limit_gb, cpu_limit FROM services WHERE id = ?",
		serviceID,
	).Scan(&projectType, &runtimeVersion, &port, &memMB, &diskGB, &cpuLimit); err != nil {
		fail(c, http.StatusInternalServerError, "load deployment configuration failed")
		return
	}
	job, err := s.enqueueDeployment(c.Request.Context(), deploy.Spec{
		ServiceID:      serviceID,
		ProjectType:    projectType,
		RuntimeVersion: runtimeVersion,
		MemoryMB:       memMB,
		DiskGB:         diskGB,
		CPULimit:       cpuLimit,
		Port:           port,
		ProjectSource:  "git",
		ProjectPath:    projectPath,
		GitURL:         gitURL,
		GitBranch:      branch,
	}, "Webhook 触发重新部署")
	if errors.Is(err, jobs.ErrActiveJob) {
		fail(c, http.StatusConflict, "deployment already in progress")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "create deployment job failed: "+err.Error())
		return
	}

	ok(c, gin.H{"status": "redeploying", "branch": gitBranch, "job_id": job.ID})
}

// --- FRP Tunnel ---

func (s *Server) frpStatus(c *gin.Context) {
	if !s.wsl.IsAvailable() {
		ok(c, gin.H{"active": false, "installed": false})
		return
	}
	out, err := s.wsl.Run("pgrep -f frpc 2>/dev/null")
	active := err == nil && strings.TrimSpace(out) != ""
	ok(c, gin.H{
		"active":    active,
		"installed": s.isFRPInstalled(),
	})
}

func (s *Server) isFRPInstalled() bool {
	out, err := s.wsl.Run("which frpc 2>/dev/null")
	return err == nil && strings.TrimSpace(out) != ""
}

func (s *Server) frpStart(c *gin.Context) {
	var req struct {
		ServerAddr string `json:"server_addr"`
		ServerPort int    `json:"server_port"`
		Token      string `json:"token"`
		LocalPort  int    `json:"local_port"`
		RemotePort int    `json:"remote_port"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if req.LocalPort == 0 {
		req.LocalPort = 80
	}
	if req.RemotePort == 0 {
		req.RemotePort = 80
	}
	req.ServerAddr = strings.TrimSpace(req.ServerAddr)
	if err := validateHostname(req.ServerAddr); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	for _, port := range []int{req.ServerPort, req.LocalPort, req.RemotePort} {
		if err := validatePort(port); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	if len(req.Token) > 256 || strings.ContainsRune(req.Token, '\x00') {
		fail(c, http.StatusBadRequest, "invalid FRP token")
		return
	}

	// Check if frpc is installed
	out, _ := s.wsl.RunArgs("which", "frpc")
	if strings.TrimSpace(out) == "" {
		fail(c, http.StatusBadRequest, "frpc 未安装，请先在环境检测页面安装")
		return
	}

	// Generate frpc config (TOML format for FRP v0.52+)
	tokenLine := ""
	if req.Token != "" {
		tokenLine = fmt.Sprintf("token = %s\n", strconv.Quote(req.Token))
	}
	config := fmt.Sprintf(`serverAddr = %s
serverPort = %d
%s
[[proxies]]
name = "homeserv-web"
type = "tcp"
localIP = "127.0.0.1"
localPort = %d
remotePort = %d
`, strconv.Quote(req.ServerAddr), req.ServerPort, tokenLine, req.LocalPort, req.RemotePort)

	if err := s.wsl.WriteFile("/etc/homeserv/frpc.toml", []byte(config), 0600); err != nil {
		fail(c, http.StatusInternalServerError, "write config failed: "+err.Error())
		return
	}

	_, err := s.wsl.Run("nohup frpc -c /etc/homeserv/frpc.toml > /var/log/frpc.log 2>&1 &")
	if err != nil {
		fail(c, http.StatusInternalServerError, "start frpc failed: "+err.Error())
		return
	}
	ok(c, gin.H{"status": "started"})
}

func (s *Server) frpStop(c *gin.Context) {
	s.wsl.Run("pkill -f frpc 2>/dev/null")
	ok(c, gin.H{"stopped": true})
}
func (s *Server) listAlerts(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, service_id, level, message, resolved, created_at FROM alerts WHERE resolved = 0 ORDER BY created_at DESC LIMIT 50")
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
