package resource

import (
	"fmt"
	"strings"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
)

type HealthChecker struct {
	wsl *wsl.Manager
	db  *database.DB
}

func NewHealthChecker(w *wsl.Manager, db *database.DB) *HealthChecker {
	return &HealthChecker{wsl: w, db: db}
}

func (h *HealthChecker) Start(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			h.checkAll()
		}
	}()
}

func (h *HealthChecker) checkAll() {
	rows, err := h.db.Query("SELECT id, container_id, status, auto_restart, restart_count FROM services WHERE status = 'running' AND container_id != ''")
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var id, containerID, status string
		var autoRestart, restartCount int
		rows.Scan(&id, &containerID, &status, &autoRestart, &restartCount)

		running := h.isContainerRunning(containerID)
		if !running && status == "running" {
			h.handleCrash(id, containerID, autoRestart == 1, restartCount)
		}
	}

	h.checkResources()
}

func (h *HealthChecker) isContainerRunning(containerID string) bool {
	out, err := h.wsl.Run(fmt.Sprintf("nerdctl ps -q -f id=%s 2>/dev/null", containerID))
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) != ""
}

func (h *HealthChecker) handleCrash(serviceID, containerID string, autoRestart bool, restartCount int) {
	if !autoRestart || restartCount >= 3 {
		h.db.Exec("UPDATE services SET status='crashed', updated_at=datetime('now') WHERE id=?", serviceID)
		h.addAlert(serviceID, "critical", fmt.Sprintf("服务 %s 崩溃，已停止自动重启（重启次数: %d）", serviceID, restartCount))
		return
	}

	_, err := h.wsl.Run(fmt.Sprintf("nerdctl start %s 2>/dev/null", containerID))
	if err != nil {
		h.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", serviceID)
		h.addAlert(serviceID, "critical", fmt.Sprintf("服务 %s 重启失败: %v", serviceID, err))
		return
	}

	newCount := restartCount + 1
	h.db.Exec("UPDATE services SET restart_count=?, updated_at=datetime('now') WHERE id=?", newCount, serviceID)
	h.addAlert(serviceID, "warning", fmt.Sprintf("服务 %s 异常退出，已自动重启（第 %d 次）", serviceID, newCount))
}

func (h *HealthChecker) checkResources() {
	res, err := NewManager(h.wsl).GetHostResources()
	if err != nil {
		return
	}

	if res.MemoryPercent > 90 {
		h.addAlert("", "warning", fmt.Sprintf("内存使用率 %.1f%%，接近上限", res.MemoryPercent))
	}
	if res.DiskPercent > 90 {
		h.addAlert("", "warning", fmt.Sprintf("磁盘使用率 %.1f%%，接近上限", res.DiskPercent))
	}
}

func (h *HealthChecker) addAlert(serviceID, level, message string) {
	id := fmt.Sprintf("%d", time.Now().UnixNano())
	h.db.Exec(
		"INSERT INTO alerts (id, service_id, level, message) VALUES (?, ?, ?, ?)",
		id, serviceID, level, message,
	)
}