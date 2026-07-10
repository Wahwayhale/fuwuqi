package api

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-contrib/cors"
	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/installer"
	"github.com/homeserv/homeserv/internal/project"
	"github.com/homeserv/homeserv/internal/proxy"
	"github.com/homeserv/homeserv/internal/resource"
	"github.com/homeserv/homeserv/internal/tunnel"
	"github.com/homeserv/homeserv/internal/wsl"
	"golang.org/x/crypto/bcrypt"
)

type Server struct {
	engine    *gin.Engine
	db        *database.DB
	secret    []byte
	wsl       *wsl.Manager
	container *container.Manager
	proxy     *proxy.RouteManager
	tunnel    *tunnel.Manager
	resource  *resource.Manager
	installer *installer.Installer
}

func NewServer(db *database.DB, w *wsl.Manager) *Server {
	gin.SetMode(gin.ReleaseMode)
	e := gin.New()
	e.Use(gin.Recovery())
	e.Use(cors.New(cors.Config{
		AllowAllOrigins:  true,
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization"},
		ExposeHeaders:    []string{"Content-Length"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	contMgr := container.NewManager(w)
	proxyMgr := proxy.NewRouteManager(w)
	tunnelMgr := tunnel.NewManager(w)
	resMgr := resource.NewManager(w)

	s := &Server{
		engine:    e,
		db:        db,
		secret:    []byte("homeserv-secret-change-me"),
		wsl:       w,
		container: contMgr,
		proxy:     proxyMgr,
		tunnel:    tunnelMgr,
		resource:  resMgr,
		installer: installer.NewInstaller(w, ""),
	}

	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	v1 := s.engine.Group("/api/v1")

	v1.GET("/auth/status", s.authStatus)
	v1.POST("/auth/setup", s.authSetup)
	v1.POST("/auth/login", s.authLogin)

	auth := v1.Group("/")
	auth.Use(s.authMiddleware())
	{
		auth.GET("/services", s.listServices)
		auth.POST("/services", s.createService)
		auth.GET("/services/:id", s.getService)
		auth.PUT("/services/:id", s.updateService)
		auth.DELETE("/services/:id", s.deleteService)
		auth.POST("/services/:id/start", s.startService)
		auth.POST("/services/:id/stop", s.stopService)
		auth.POST("/services/:id/restart", s.restartService)
		auth.GET("/services/:id/logs", s.getServiceLogs)
		auth.GET("/services/:id/logs/stream", s.streamServiceLogs)
		auth.GET("/services/:id/stats", s.getServiceStats)
		auth.GET("/services/:id/env", s.listEnvVars)
		auth.POST("/services/:id/env", s.createEnvVar)
		auth.PUT("/services/:id/env/:varId", s.updateEnvVar)
		auth.DELETE("/services/:id/env/:varId", s.deleteEnvVar)

		auth.POST("/projects/upload", s.uploadProject)
		auth.POST("/projects/git", s.gitImport)
		auth.POST("/projects/scan", s.scanProject)

		auth.GET("/databases", s.listDatabases)
		auth.POST("/databases", s.createDatabase)
		auth.DELETE("/databases/:id", s.deleteDatabase)
		auth.POST("/databases/:id/backup", s.backupDatabase)
		auth.POST("/databases/:id/restore", s.restoreDatabase)
		auth.GET("/databases/:id/backups", s.listBackups)

		auth.GET("/endpoints", s.listEndpoints)
		auth.POST("/endpoints", s.createEndpoint)
		auth.DELETE("/endpoints/:id", s.deleteEndpoint)
		auth.GET("/network/status", s.networkStatus)
		auth.POST("/network/tunnel/start", s.startTunnel)
		auth.POST("/network/tunnel/stop", s.stopTunnel)
		auth.POST("/network/firewall/open", s.openFirewall)

		auth.GET("/system/info", s.systemInfo)
		auth.GET("/system/resources", s.systemResources)
		auth.GET("/system/alerts", s.listAlerts)
		auth.GET("/system/runtime/status", s.runtimeStatus)
		auth.POST("/system/runtime/install", s.runtimeInstall)
	}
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

func (s *Server) uploadProject(c *gin.Context) {
	file, err := c.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, "no file uploaded")
		return
	}

	tmpDir := filepath.Join(os.TempDir(), "homeserv-upload")
	os.MkdirAll(tmpDir, 0755)

	dst := filepath.Join(tmpDir, file.Filename)
	if err := c.SaveUploadedFile(file, dst); err != nil {
		fail(c, http.StatusInternalServerError, "save file failed")
		return
	}

	ext := filepath.Ext(file.Filename)
	if ext != ".zip" && ext != ".gz" && ext != ".tar" {
		fail(c, http.StatusBadRequest, "unsupported file format, use .zip or .tar.gz")
		return
	}

	projectDir := filepath.Join(tmpDir, "project_"+generateID())
	os.MkdirAll(projectDir, 0755)

	if ext == ".zip" {
		if err := unzip(dst, projectDir); err != nil {
			fail(c, http.StatusInternalServerError, "extract file failed: "+err.Error())
			return
		}
	} else {
		s.wsl.Run(fmt.Sprintf("mkdir -p %s && tar xzf /mnt/c%s -C %s --strip-components=1", projectDir, filepath.ToSlash(dst), projectDir))
	}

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

	projectDir := fmt.Sprintf("/var/lib/homeserv/projects/%s", generateID())
	_, err := s.wsl.Run(fmt.Sprintf("git clone -b %s %s %s", req.Branch, req.URL, projectDir))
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
	var req struct {
		Name          string  `json:"name"`
		MemoryLimitMB int     `json:"memory_limit_mb"`
		DiskLimitGB   int     `json:"disk_limit_gb"`
		CPULimit      float64 `json:"cpu_limit"`
		Port          int     `json:"port"`
		AutoRestart   *bool   `json:"auto_restart"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	updates := []string{}
	args := []any{}
	if req.Name != "" {
		updates = append(updates, "name = ?")
		args = append(args, req.Name)
	}
	if req.MemoryLimitMB > 0 {
		updates = append(updates, "memory_limit_mb = ?")
		args = append(args, req.MemoryLimitMB)
	}
	if req.DiskLimitGB > 0 {
		updates = append(updates, "disk_limit_gb = ?")
		args = append(args, req.DiskLimitGB)
	}
	if req.CPULimit > 0 {
		updates = append(updates, "cpu_limit = ?")
		args = append(args, req.CPULimit)
	}
	if req.Port > 0 {
		updates = append(updates, "port = ?")
		args = append(args, req.Port)
	}
	if req.AutoRestart != nil {
		updates = append(updates, "auto_restart = ?")
		args = append(args, boolToInt(*req.AutoRestart))
	}
	if len(updates) == 0 {
		fail(c, http.StatusBadRequest, "no fields to update")
		return
	}
	updates = append(updates, "updated_at = datetime('now')")
	args = append(args, id)

	query := "UPDATE services SET " + strings.Join(updates, ", ") + " WHERE id = ?"
	_, err := s.db.Exec(query, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "update failed: "+err.Error())
		return
	}

	var containerID, status string
	s.db.QueryRow("SELECT container_id, status FROM services WHERE id = ?", id).Scan(&containerID, &status)
	needRestart := false
	if containerID != "" && status == "running" {
		if req.MemoryLimitMB > 0 || req.CPULimit > 0 || req.Port > 0 {
			needRestart = true
		}
	}

	restartHint := ""
	if needRestart {
		restartHint = "资源变更需重启服务生效"
	}
	ok(c, gin.H{
		"updated":      true,
		"need_restart": needRestart,
		"message":      "配置已更新",
		"restart_hint": restartHint,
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

	fmt.Fprintf(c.Writer, "event: connected\ndata: {\"container_id\":\"%s\"}\n\n", containerID)
	flusher.Flush()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	sent := ""
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			s.wsl.SetTimeout(10 * time.Second)
			current, err := s.container.StreamLogs(containerID, 200)
			s.wsl.SetTimeout(60 * time.Second)
			if err != nil {
				fmt.Fprintf(c.Writer, "event: error\ndata: %q\n\n", err.Error())
				flusher.Flush()
				continue
			}
			if current == sent {
				fmt.Fprintf(c.Writer, ": heartbeat\n\n")
				flusher.Flush()
				continue
			}
			fmt.Fprintf(c.Writer, "event: logs\ndata: %s\n\n", jsonEscape(current))
			flusher.Flush()
			sent = current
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
	ok(c, stats)
}

func (s *Server) networkStatus(c *gin.Context) {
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
	res, err := s.resource.GetHostResources()
	if err != nil {
		ok(c, gin.H{"cpu": 0, "memory": 0, "disk": 0})
		return
	}
	ok(c, res)
}

func (s *Server) runtimeStatus(c *gin.Context) {
	wsl2Installed, containerdReady, traefikReady := s.installer.CheckRuntimeStatus()
	ok(c, gin.H{
		"wsl2_installed":    wsl2Installed,
		"containerd_ready":  containerdReady,
		"traefik_ready":     traefikReady,
	})
}

func (s *Server) runtimeInstall(c *gin.Context) {
	go func() {
		s.installer.InstallAll()
	}()
	ok(c, gin.H{"status": "installing"})
}

func (s *Server) listDatabases(c *gin.Context) {
	rows, err := s.db.Query("SELECT id, name, db_type, db_version, internal_host, internal_port, disk_limit_gb, status, created_at FROM databases ORDER BY created_at DESC")
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var dbs []gin.H
	for rows.Next() {
		var id, name, dbType, dbVersion, internalHost, status, createdAt string
		var internalPort, diskLimitGB int
		rows.Scan(&id, &name, &dbType, &dbVersion, &internalHost, &internalPort, &diskLimitGB, &status, &createdAt)
		dbs = append(dbs, gin.H{
			"id": id, "name": name, "db_type": dbType, "db_version": dbVersion,
			"internal_host": internalHost, "internal_port": internalPort,
			"disk_limit_gb": diskLimitGB, "status": status, "created_at": createdAt,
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
		Password    string `json:"password" binding:"required,min=6"`
		DiskLimitGB int    `json:"disk_limit_gb"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	if req.DiskLimitGB == 0 {
		req.DiskLimitGB = 5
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
	s.container.CreateVolume("db_" + id)

	envVars := map[string]string{}
	switch req.DBType {
	case "mysql":
		envVars["MYSQL_ROOT_PASSWORD"] = req.Password
	case "postgresql":
		envVars["POSTGRES_PASSWORD"] = req.Password
	case "mongodb":
		envVars["MONGO_INITDB_ROOT_PASSWORD"] = req.Password
	}

	containerID, err := s.container.Create(container.CreateOpts{
		Name:     "db_" + id,
		Image:    image,
		Port:     port,
		MemoryMB: 256,
		CPULimit: 0.5,
		EnvVars:  envVars,
		Volumes:  map[string]string{volumePath: "/var/lib/" + req.DBType},
		Network:  "homeserv_internal",
	})
	if err != nil {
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
		fail(c, http.StatusInternalServerError, "save database failed: "+err.Error())
		return
	}

	ok(c, gin.H{
		"id": id, "name": req.Name, "db_type": req.DBType,
		"internal_host": internalHost, "internal_port": port,
		"status": "running",
		"connection_url": fmt.Sprintf("%s://root:%s@%s:%d", req.DBType, req.Password, internalHost, port),
	})
}

func (s *Server) deleteDatabase(c *gin.Context) {
	id := c.Param("id")
	var containerID string
	s.db.QueryRow("SELECT container_id FROM databases WHERE id = ?", id).Scan(&containerID)
	if containerID != "" {
		s.container.Remove(containerID)
	}
	s.db.Exec("DELETE FROM databases WHERE id = ?", id)
	ok(c, gin.H{"deleted": true})
}

func (s *Server) backupDatabase(c *gin.Context)  { ok(c, gin.H{"message": "not implemented"}) }
func (s *Server) restoreDatabase(c *gin.Context) { ok(c, gin.H{"message": "not implemented"}) }
func (s *Server) listBackups(c *gin.Context)     { ok(c, []gin.H{}) }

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
	var req struct {
		Key      string `json:"key" binding:"required"`
		Value    string `json:"value" binding:"required"`
		IsSecret bool   `json:"is_secret"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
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
	ok(c, gin.H{"id": id, "service_id": serviceID, "key": req.Key, "value": displayValue, "is_secret": req.IsSecret})
}

func (s *Server) updateEnvVar(c *gin.Context) {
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
	args = append(args, varID)
	query := "UPDATE environment_variables SET " + strings.Join(updates, ", ") + " WHERE id = ?"
	_, err := s.db.Exec(query, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "update env var failed: "+err.Error())
		return
	}
	ok(c, gin.H{"updated": true})
}

func (s *Server) deleteEnvVar(c *gin.Context) {
	varID := c.Param("varId")
	_, err := s.db.Exec("DELETE FROM environment_variables WHERE id = ?", varID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete env var failed: "+err.Error())
		return
	}
	ok(c, gin.H{"deleted": true})
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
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
	var req struct {
		ServiceID string `json:"service_id" binding:"required"`
		Domain    string `json:"domain" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	var containerID string
	var port int
	s.db.QueryRow("SELECT container_id, port FROM services WHERE id = ?", req.ServiceID).Scan(&containerID, &port)
	if containerID == "" {
		fail(c, http.StatusBadRequest, "service has no running container")
		return
	}

	containerIP, err := s.container.GetContainerIP(containerID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "get container IP failed: "+err.Error())
		return
	}

	backendURL := fmt.Sprintf("http://%s:%d", containerIP, port)
	if err := s.proxy.RegisterRoute(req.ServiceID, req.Domain, backendURL); err != nil {
		fail(c, http.StatusInternalServerError, "register route failed: "+err.Error())
		return
	}

	if err := s.proxy.RegisterHTTPRoute(req.ServiceID, req.Domain, backendURL); err != nil {
		fail(c, http.StatusInternalServerError, "register HTTP route failed: "+err.Error())
		return
	}

	id := generateID()
	tunnelType := "cloudflare"
	_, err = s.db.Exec(
		"INSERT INTO endpoints (id, service_id, domain, domain_type, tunnel_type, ssl_status) VALUES (?, ?, ?, 'custom', ?, 'pending')",
		id, req.ServiceID, req.Domain, tunnelType,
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

func (s *Server) systemInfo(c *gin.Context)        { ok(c, gin.H{"version": "0.1.0", "uptime": 0}) }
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
	rows, err := s.db.Query("SELECT id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, created_at FROM services ORDER BY created_at DESC")
	if err != nil {
		fail(c, http.StatusInternalServerError, "query services failed")
		return
	}
	defer rows.Close()

	var services []gin.H
	for rows.Next() {
		var id, name, projectType, runtimeVersion, status, createdAt string
		var port, memLimit, diskLimit int
		rows.Scan(&id, &name, &projectType, &runtimeVersion, &status, &port, &memLimit, &diskLimit, &createdAt)
		services = append(services, gin.H{
			"id": id, "name": name, "project_type": projectType,
			"runtime_version": runtimeVersion, "status": status,
			"port": port, "memory_limit_mb": memLimit, "disk_limit_gb": diskLimit,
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

	id := generateID()
	projectPath := "/var/lib/homeserv/projects/" + id

	_, err := s.db.Exec(
		`INSERT INTO services (id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch)
		VALUES (?, ?, ?, ?, 'deploying', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.Name, req.ProjectType, req.RuntimeVersion, req.Port, req.MemoryLimitMB, req.DiskLimitGB, req.CPULimit, req.ProjectSource, projectPath, req.GitURL, req.GitBranch,
	)
	if err != nil {
		fail(c, http.StatusInternalServerError, "create service failed: "+err.Error())
		return
	}

	ok(c, gin.H{"id": id, "status": "deploying"})
}

func (s *Server) getService(c *gin.Context) {
	id := c.Param("id")
	var id2, name, projectType, runtimeVersion, status, containerID, imageID, projectSource, projectPath, gitURL, gitBranch, createdAt, updatedAt string
	var port, memLimit, diskLimit, restartCount int
	var cpuLimit float64
	var autoRestart int
	err := s.db.QueryRow(
		"SELECT id, name, project_type, runtime_version, status, container_id, image_id, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch, auto_restart, restart_count, created_at, updated_at FROM services WHERE id = ?",
		id,
	).Scan(&id2, &name, &projectType, &runtimeVersion, &status, &containerID, &imageID, &port, &memLimit, &diskLimit, &cpuLimit, &projectSource, &projectPath, &gitURL, &gitBranch, &autoRestart, &restartCount, &createdAt, &updatedAt)
	if err != nil {
		fail(c, http.StatusNotFound, "service not found")
		return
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
	})
}

func unzip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()

	for _, f := range r.File {
		fpath := filepath.Join(dest, f.Name)

		if f.FileInfo().IsDir() {
			os.MkdirAll(fpath, 0755)
			continue
		}

		os.MkdirAll(filepath.Dir(fpath), 0755)

		outFile, err := os.OpenFile(fpath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			outFile.Close()
			return err
		}

		_, err = io.Copy(outFile, rc)
		outFile.Close()
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
