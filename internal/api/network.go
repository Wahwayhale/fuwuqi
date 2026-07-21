package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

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

func (s *Server) listEndpoints(c *gin.Context) {
	rows, err := s.db.Query(`SELECT id, service_id, domain, domain_type, tunnel_type,
		ssl_status, COALESCE(ssl_expires_at, '') FROM endpoints ORDER BY created_at DESC`)
	if err != nil {
		ok(c, []gin.H{})
		return
	}
	defer rows.Close()

	var endpoints []gin.H
	for rows.Next() {
		var id, serviceID, domain, domainType, tunnelType, sslStatus, sslExpiresAt string
		if err := rows.Scan(&id, &serviceID, &domain, &domainType, &tunnelType, &sslStatus, &sslExpiresAt); err != nil {
			fail(c, http.StatusInternalServerError, "scan endpoints failed")
			return
		}
		endpoints = append(endpoints, gin.H{
			"id": id, "service_id": serviceID, "domain": domain,
			"domain_type": domainType, "tunnel_type": tunnelType, "ssl_status": sslStatus,
			"ssl_expires_at": sslExpiresAt,
		})
	}
	if endpoints == nil {
		endpoints = []gin.H{}
	}
	ok(c, endpoints)
}

func (s *Server) syncEndpointCertificates(c *gin.Context) {
	if err := s.certificates.Sync(c.Request.Context()); err != nil {
		fail(c, http.StatusBadGateway, err.Error())
		return
	}
	ok(c, gin.H{"synced": true})
}

func (s *Server) createEndpoint(c *gin.Context) {
	serviceID := c.Param("id")
	if s.rejectActiveDeploy(c, serviceID) {
		return
	}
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

	var status, containerID string
	if err := s.db.QueryRow("SELECT status, container_id FROM services WHERE id = ?", serviceID).Scan(&status, &containerID); err == sql.ErrNoRows {
		fail(c, http.StatusNotFound, "service not found")
		return
	} else if err != nil {
		fail(c, http.StatusInternalServerError, "load service failed")
		return
	}
	if status != "running" || containerID == "" {
		fail(c, http.StatusBadRequest, "服务还没有运行中的容器")
		return
	}
	var existingID string
	if err := s.db.QueryRow("SELECT id FROM endpoints WHERE domain = ?", req.Domain).Scan(&existingID); err == nil {
		fail(c, http.StatusConflict, "domain already exists")
		return
	} else if err != sql.ErrNoRows {
		fail(c, http.StatusInternalServerError, "check domain failed")
		return
	}

	id := generateID()
	tunnelType := "cloudflare"
	_, err := s.db.Exec(
		"INSERT INTO endpoints (id, service_id, domain, domain_type, tunnel_type, ssl_status) VALUES (?, ?, ?, 'custom', ?, 'pending')",
		id, serviceID, req.Domain, tunnelType,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: endpoints.domain") {
			fail(c, http.StatusConflict, "domain already exists")
			return
		}
		fail(c, http.StatusInternalServerError, "save endpoint failed: "+err.Error())
		return
	}
	if err := s.syncServiceEndpointRoutes(serviceID); err != nil {
		_, _ = s.db.Exec("DELETE FROM endpoints WHERE id = ?", id)
		_ = s.proxy.UnregisterRoute(id)
		_ = s.syncServiceEndpointRoutes(serviceID)
		fail(c, http.StatusInternalServerError, "register route failed: "+err.Error())
		return
	}
	go func() { _ = s.certificates.Sync(context.Background()) }()

	ok(c, gin.H{"id": id, "domain": req.Domain, "ssl_status": "pending"})
}

func (s *Server) deleteEndpoint(c *gin.Context) {
	id := c.Param("id")
	var serviceID string
	if err := s.db.QueryRow("SELECT service_id FROM endpoints WHERE id = ?", id).Scan(&serviceID); err == sql.ErrNoRows {
		ok(c, gin.H{"deleted": false})
		return
	} else if err != nil {
		fail(c, http.StatusInternalServerError, "load endpoint failed")
		return
	}
	if s.rejectActiveDeploy(c, serviceID) {
		return
	}
	if err := s.syncServiceEndpointRoutesExcept(serviceID, id); err != nil {
		fail(c, http.StatusInternalServerError, "update routes failed: "+err.Error())
		return
	}
	tx, err := s.db.BeginTx(c.Request.Context(), nil)
	if err != nil {
		_ = s.syncServiceEndpointRoutes(serviceID)
		fail(c, http.StatusInternalServerError, "begin endpoint deletion failed")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM endpoints WHERE id = ?", id); err != nil {
		_ = s.syncServiceEndpointRoutes(serviceID)
		fail(c, http.StatusInternalServerError, "delete endpoint failed: "+err.Error())
		return
	}
	if _, err := tx.Exec("UPDATE alerts SET resolved=1 WHERE fingerprint=? AND resolved=0", "endpoint:"+id+":ssl"); err != nil {
		_ = s.syncServiceEndpointRoutes(serviceID)
		fail(c, http.StatusInternalServerError, "resolve endpoint alerts failed: "+err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		_ = s.syncServiceEndpointRoutes(serviceID)
		fail(c, http.StatusInternalServerError, "commit endpoint deletion failed: "+err.Error())
		return
	}
	ok(c, gin.H{"deleted": true})
}

var startTime = time.Now()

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
