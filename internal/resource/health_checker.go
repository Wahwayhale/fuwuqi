package resource

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/healthcheck"
	"github.com/homeserv/homeserv/internal/wsl"
)

const (
	maxConcurrentHealthChecks = 4
	hostResourceInterval      = 30 * time.Second
)

var alertSequence atomic.Uint64

type healthRuntime interface {
	RunArgs(string, ...string) (string, error)
	RunArgsContextWithTimeout(context.Context, time.Duration, string, ...string) (string, error)
}

type probeState struct {
	containerID string
	nextCheck   time.Time
	failures    int
}

type monitoredService struct {
	id           string
	containerID  string
	port         int
	autoRestart  bool
	restartCount int
	health       healthcheck.Config
}

type HealthChecker struct {
	wsl     *wsl.Manager
	runtime healthRuntime
	db      *database.DB
	now     func() time.Time

	mu                sync.Mutex
	probeStates       map[string]probeState
	nextResourceCheck time.Time
}

func NewHealthChecker(w *wsl.Manager, db *database.DB) *HealthChecker {
	return &HealthChecker{
		wsl:         w,
		runtime:     w,
		db:          db,
		now:         time.Now,
		probeStates: make(map[string]probeState),
	}
}

func (h *HealthChecker) Start(interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			h.checkAll()
		}
	}()
}

func (h *HealthChecker) checkAll() {
	services, err := h.loadRunningServices()
	if err != nil {
		return
	}

	active := make(map[string]struct{}, len(services))
	var wg sync.WaitGroup
	semaphore := make(chan struct{}, maxConcurrentHealthChecks)
	for _, service := range services {
		service := service
		active[service.id] = struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			h.checkService(service)
		}()
	}
	wg.Wait()
	h.removeInactiveProbeStates(active)

	if h.resourceCheckDue(h.currentTime()) {
		h.checkResources()
	}
}

func (h *HealthChecker) loadRunningServices() ([]monitoredService, error) {
	rows, err := h.db.Query(`SELECT id, container_id, port, auto_restart, restart_count,
		health_check_type, health_check_path, health_check_expected_status,
		health_check_timeout_seconds, health_check_interval_seconds, health_check_failure_threshold
		FROM services WHERE status = 'running' AND container_id != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	services := make([]monitoredService, 0)
	for rows.Next() {
		var service monitoredService
		var autoRestart int
		if err := rows.Scan(
			&service.id, &service.containerID, &service.port, &autoRestart, &service.restartCount,
			&service.health.Type, &service.health.Path, &service.health.ExpectedStatus,
			&service.health.TimeoutSeconds, &service.health.IntervalSeconds,
			&service.health.FailureThreshold,
		); err != nil {
			return nil, err
		}
		service.autoRestart = autoRestart != 0
		service.health = healthcheck.Normalize(service.health)
		services = append(services, service)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return services, nil
}

func (h *HealthChecker) checkService(service monitoredService) {
	running, err := h.isContainerRunning(service.containerID)
	if err != nil {
		return
	}
	if !running {
		h.resetProbeState(service.id)
		h.handleCrash(service.id, service.containerID, service.autoRestart, service.restartCount)
		return
	}

	now := h.currentTime()
	if !h.probeDue(service.id, service.containerID, now, time.Duration(service.health.IntervalSeconds)*time.Second) {
		return
	}

	probeCtx, cancel := context.WithTimeout(context.Background(), time.Duration(service.health.TimeoutSeconds+5)*time.Second)
	defer cancel()
	host, err := h.containerIP(probeCtx, service.containerID)
	if err == nil {
		_, err = healthcheck.Probe(probeCtx, h.runtime, host, service.port, service.health)
	}
	if err == nil {
		h.recordProbeSuccess(service.id)
		h.resolveServiceHealthAlerts(service.id)
		return
	}

	failures, thresholdReached := h.recordProbeFailure(service.id, service.health.FailureThreshold)
	if !thresholdReached {
		return
	}
	h.handleUnhealthy(service, failures, err)
}

func (h *HealthChecker) isContainerRunning(containerID string) (bool, error) {
	out, err := h.runtime.RunArgs("nerdctl", "ps", "-q", "-f", "id="+containerID)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func (h *HealthChecker) containerIP(ctx context.Context, containerID string) (string, error) {
	out, err := h.runtime.RunArgsContextWithTimeout(ctx, 5*time.Second, "nerdctl", "inspect", containerID)
	if err != nil {
		return "", fmt.Errorf("inspect container network: %w", err)
	}
	var documents []struct {
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal([]byte(out), &documents); err != nil || len(documents) == 0 {
		return "", fmt.Errorf("decode container network information")
	}
	networks := documents[0].NetworkSettings.Networks
	if network, ok := networks["homeserv_internal"]; ok && net.ParseIP(network.IPAddress) != nil {
		return network.IPAddress, nil
	}
	names := make([]string, 0, len(networks))
	for name := range networks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if address := networks[name].IPAddress; net.ParseIP(address) != nil {
			return address, nil
		}
	}
	return "", fmt.Errorf("container has no usable IP address")
}

func (h *HealthChecker) handleCrash(serviceID, containerID string, autoRestart bool, restartCount int) {
	if !autoRestart || restartCount >= 3 {
		_, _ = h.db.Exec("UPDATE services SET status='crashed', updated_at=datetime('now') WHERE id=?", serviceID)
		h.addAlert(serviceID, "critical", "service:"+serviceID+":crashed", fmt.Sprintf("服务 %s 崩溃，已停止自动重启（重启次数: %d）", serviceID, restartCount))
		return
	}

	_, err := h.runtime.RunArgs("nerdctl", "start", containerID)
	if err != nil {
		_, _ = h.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", serviceID)
		h.addAlert(serviceID, "critical", "service:"+serviceID+":restart-failed", fmt.Sprintf("服务 %s 重启失败: %v", serviceID, err))
		return
	}

	newCount := restartCount + 1
	_, _ = h.db.Exec("UPDATE services SET restart_count=?, updated_at=datetime('now') WHERE id=?", newCount, serviceID)
	resolveFingerprint := "service:" + serviceID + ":crashed"
	_, _ = h.db.Exec("UPDATE alerts SET resolved=1 WHERE fingerprint=? AND resolved=0", resolveFingerprint)
	h.addAlert(serviceID, "warning", "service:"+serviceID+":auto-restart", fmt.Sprintf("服务 %s 异常退出，已自动重启（第 %d 次）", serviceID, newCount))
}

func (h *HealthChecker) handleUnhealthy(service monitoredService, failures int, probeErr error) {
	fingerprint := "service:" + service.id + ":health-check"
	if !service.autoRestart || service.restartCount >= 3 {
		_, _ = h.db.Exec("UPDATE services SET status='crashed', updated_at=datetime('now') WHERE id=?", service.id)
		h.addAlert(service.id, "critical", fingerprint, fmt.Sprintf(
			"服务 %s 健康检查连续失败 %d 次，已停止自动重启: %v",
			service.id, failures, probeErr,
		))
		return
	}

	if _, err := h.runtime.RunArgs("nerdctl", "restart", service.containerID); err != nil {
		_, _ = h.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", service.id)
		h.addAlert(service.id, "critical", fingerprint, fmt.Sprintf("服务 %s 健康检查失败且重启失败: %v", service.id, err))
		return
	}

	newCount := service.restartCount + 1
	_, _ = h.db.Exec("UPDATE services SET restart_count=?, updated_at=datetime('now') WHERE id=?", newCount, service.id)
	h.resetProbeFailures(service.id)
	h.addAlert(service.id, "warning", fingerprint, fmt.Sprintf(
		"服务 %s 健康检查连续失败 %d 次，已自动重启（第 %d 次）: %v",
		service.id, failures, newCount, probeErr,
	))
}

func (h *HealthChecker) probeDue(serviceID, containerID string, now time.Time, interval time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureProbeStates()
	state, exists := h.probeStates[serviceID]
	if !exists || state.containerID != containerID {
		state = probeState{containerID: containerID}
	}
	if !state.nextCheck.IsZero() && now.Before(state.nextCheck) {
		h.probeStates[serviceID] = state
		return false
	}
	state.nextCheck = now.Add(interval)
	h.probeStates[serviceID] = state
	return true
}

func (h *HealthChecker) recordProbeFailure(serviceID string, threshold int) (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureProbeStates()
	state := h.probeStates[serviceID]
	state.failures++
	h.probeStates[serviceID] = state
	return state.failures, state.failures >= threshold
}

func (h *HealthChecker) recordProbeSuccess(serviceID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.probeStates[serviceID]
	state.failures = 0
	h.ensureProbeStates()
	h.probeStates[serviceID] = state
}

func (h *HealthChecker) resetProbeFailures(serviceID string) {
	h.recordProbeSuccess(serviceID)
}

func (h *HealthChecker) resetProbeState(serviceID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.probeStates, serviceID)
}

func (h *HealthChecker) removeInactiveProbeStates(active map[string]struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for serviceID := range h.probeStates {
		if _, exists := active[serviceID]; !exists {
			delete(h.probeStates, serviceID)
		}
	}
}

func (h *HealthChecker) ensureProbeStates() {
	if h.probeStates == nil {
		h.probeStates = make(map[string]probeState)
	}
}

func (h *HealthChecker) currentTime() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *HealthChecker) resourceCheckDue(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.nextResourceCheck.IsZero() && now.Before(h.nextResourceCheck) {
		return false
	}
	h.nextResourceCheck = now.Add(hostResourceInterval)
	return true
}

func (h *HealthChecker) checkResources() {
	if h.wsl == nil {
		return
	}
	res, err := NewManager(h.wsl).GetHostResources()
	if err != nil {
		return
	}

	if res.MemoryPercent > 90 {
		h.addAlert("", "warning", "host:memory-high", fmt.Sprintf("内存使用率 %.1f%%，接近上限", res.MemoryPercent))
	}
	if res.DiskPercent > 90 {
		h.addAlert("", "warning", "host:disk-high", fmt.Sprintf("磁盘使用率 %.1f%%，接近上限", res.DiskPercent))
	}
}

func (h *HealthChecker) resolveServiceHealthAlerts(serviceID string) {
	fingerprints := []string{
		"service:" + serviceID + ":health-check",
		"service:" + serviceID + ":restart-failed",
		"service:" + serviceID + ":auto-restart",
	}
	for _, fingerprint := range fingerprints {
		_, _ = h.db.Exec("UPDATE alerts SET resolved=1 WHERE fingerprint=? AND resolved=0", fingerprint)
	}
}

func (h *HealthChecker) addAlert(serviceID, level, fingerprint, message string) {
	result, err := h.db.Exec(`UPDATE alerts
		SET level = ?, message = ?, created_at = datetime('now')
		WHERE fingerprint = ? AND resolved = 0`, level, message, fingerprint)
	if err == nil {
		if affected, _ := result.RowsAffected(); affected > 0 {
			return
		}
	}
	id := fmt.Sprintf("%d-%d", time.Now().UnixNano(), alertSequence.Add(1))
	var serviceRef any
	if serviceID != "" {
		serviceRef = serviceID
	}
	_, _ = h.db.Exec(
		"INSERT OR IGNORE INTO alerts (id, service_id, level, message, fingerprint) VALUES (?, ?, ?, ?, ?)",
		id, serviceRef, level, message, fingerprint,
	)
}
