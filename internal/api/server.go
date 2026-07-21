package api

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/backup"
	"github.com/homeserv/homeserv/internal/certsync"
	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/deploy"
	"github.com/homeserv/homeserv/internal/installer"
	"github.com/homeserv/homeserv/internal/jobs"
	"github.com/homeserv/homeserv/internal/proxy"
	"github.com/homeserv/homeserv/internal/quota"
	"github.com/homeserv/homeserv/internal/resource"
	"github.com/homeserv/homeserv/internal/securestore"
	"github.com/homeserv/homeserv/internal/servicelog"
	"github.com/homeserv/homeserv/internal/tunnel"
	"github.com/homeserv/homeserv/internal/wsl"
)

type Server struct {
	engine       *gin.Engine
	db           *database.DB
	secret       []byte
	wsl          *wsl.Manager
	container    *container.Manager
	proxy        *proxy.RouteManager
	tunnel       *tunnel.Manager
	resource     *resource.Manager
	installer    *installer.Installer
	deploy       *deploy.Manager
	backup       *backup.Manager
	certificates *certsync.Manager
	diskQuota    *quota.Manager
	jobs         *jobs.Manager
	secrets      *securestore.Protector
	serviceLogs  *servicelog.Manager
	rollbackJob  func(context.Context, *jobs.Manager, string, string, string) error
	dataDir      string
	setupMu      sync.Mutex
	loginMu      sync.Mutex
	loginFails   map[string][]time.Time
}

func NewServer(db *database.DB, w *wsl.Manager, dataDir string) (*Server, error) {
	gin.SetMode(gin.ReleaseMode)
	e := gin.New()
	e.Use(securityHeaders(), gin.Recovery())

	secret, err := loadOrCreateJWTSecret(dataDir)
	if err != nil {
		return nil, err
	}
	secretProtector, err := securestore.LoadOrCreate(dataDir)
	if err != nil {
		return nil, fmt.Errorf("initialize secret storage: %w", err)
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
		secrets:    secretProtector,
		dataDir:    dataDir,
		loginFails: make(map[string][]time.Time),
	}
	s.deploy = deploy.NewManager(w, contMgr, db, secretProtector)
	s.rollbackJob = func(ctx context.Context, jobManager *jobs.Manager, jobID, serviceID, revisionID string) error {
		if err := s.deploy.RollbackJob(ctx, jobManager, jobID, serviceID, revisionID); err != nil {
			return err
		}
		return s.syncServiceEndpointRoutes(serviceID)
	}
	s.backup = backup.NewManager(w, db)
	s.certificates = certsync.NewManager(w, db)
	s.diskQuota = quota.NewManager(w, db)
	s.serviceLogs = servicelog.NewManager(w, db)
	if err := s.migrateStoredSecrets(); err != nil {
		return nil, fmt.Errorf("migrate stored secrets: %w", err)
	}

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
		auth.POST("/services/:id/redeploy", s.redeployService)
		auth.GET("/services/:id/logs", s.getServiceLogs)
		auth.GET("/services/:id/logs/history", s.getServiceLogHistory)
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
		auth.POST("/databases/:id/backups/:backupId/verify", s.verifyBackup)
		auth.POST("/databases/:id/backups/:backupId/drill", s.drillBackup)
		auth.PUT("/databases/:id/backup-config", s.updateBackupConfig)

		auth.GET("/endpoints", s.listEndpoints)
		auth.POST("/endpoints/sync", s.syncEndpointCertificates)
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
func (s *Server) RecoverServices() error {
	s.deploy.RecoverServices()
	return s.syncAllServiceEndpointRoutes()
}

func (s *Server) GetServiceLogManager() *servicelog.Manager {
	return s.serviceLogs
}

func (s *Server) GetCertificateManager() *certsync.Manager {
	return s.certificates
}

func (s *Server) GetDiskQuotaManager() *quota.Manager {
	return s.diskQuota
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
