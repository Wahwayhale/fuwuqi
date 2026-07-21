package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/deploy"
	"github.com/homeserv/homeserv/internal/healthcheck"
	"github.com/homeserv/homeserv/internal/jobs"
)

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
	webhookSecret, err = s.secrets.Decrypt("webhook", webhookSecret)
	if err != nil {
		fail(c, http.StatusInternalServerError, "decrypt webhook secret failed")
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
	var health healthcheck.Config
	if err := s.db.QueryRow(
		`SELECT project_type, runtime_version, port, memory_limit_mb, disk_limit_gb, cpu_limit,
			health_check_type, health_check_path, health_check_expected_status,
			health_check_timeout_seconds, health_check_interval_seconds, health_check_failure_threshold
			FROM services WHERE id = ?`,
		serviceID,
	).Scan(
		&projectType, &runtimeVersion, &port, &memMB, &diskGB, &cpuLimit,
		&health.Type, &health.Path, &health.ExpectedStatus, &health.TimeoutSeconds,
		&health.IntervalSeconds, &health.FailureThreshold,
	); err != nil {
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
		HealthCheck:    healthcheck.Normalize(health),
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
