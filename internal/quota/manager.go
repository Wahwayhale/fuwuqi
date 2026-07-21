package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
)

const (
	warningRatio   = 0.8
	measureTimeout = 20 * time.Second
)

var alertSequence atomic.Uint64

type runtime interface {
	RunArgsContextWithTimeout(context.Context, time.Duration, string, ...string) (string, error)
}

type target struct {
	id          string
	kind        string
	containerID string
	volumePath  string
	limitGB     int
}

type Manager struct {
	db      *database.DB
	runtime runtime
	now     func() time.Time
	syncMu  sync.Mutex
}

func NewManager(w *wsl.Manager, db *database.DB) *Manager {
	return newManager(w, db)
}

func newManager(r runtime, db *database.DB) *Manager {
	return &Manager{db: db, runtime: r, now: time.Now}
}

func (m *Manager) Start(interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	go func() {
		m.Sync(context.Background())
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			m.Sync(context.Background())
		}
	}()
}

func (m *Manager) Sync(ctx context.Context) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	targets, err := m.loadTargets()
	if err != nil {
		return
	}

	var wg sync.WaitGroup
	semaphore := make(chan struct{}, 4)
	for _, item := range targets {
		item := item
		wg.Add(1)
		go func() {
			defer wg.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			m.measureAndStore(ctx, item)
		}()
	}
	wg.Wait()
}

func (m *Manager) loadTargets() ([]target, error) {
	targets := make([]target, 0)
	rows, err := m.db.Query("SELECT id, container_id, disk_limit_gb FROM services WHERE container_id != ''")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var item target
		item.kind = "service"
		if err := rows.Scan(&item.id, &item.containerID, &item.limitGB); err != nil {
			rows.Close()
			return nil, err
		}
		targets = append(targets, item)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	rows, err = m.db.Query("SELECT id, volume_path, disk_limit_gb FROM databases WHERE volume_path != ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item target
		item.kind = "database"
		if err := rows.Scan(&item.id, &item.volumePath, &item.limitGB); err != nil {
			return nil, err
		}
		targets = append(targets, item)
	}
	return targets, rows.Err()
}

func (m *Manager) measureAndStore(ctx context.Context, item target) {
	var usedMB float64
	var err error
	if item.kind == "service" {
		usedMB, err = m.measureContainer(ctx, item.containerID)
	} else {
		usedMB, err = m.measureVolume(ctx, item.volumePath)
	}
	if err != nil {
		m.storeUnknown(item, err)
		return
	}
	status := quotaStatus(usedMB, item.limitGB)
	table := tableForKind(item.kind)
	_, err = m.db.Exec(fmt.Sprintf(`UPDATE %s SET disk_used_mb=?, disk_quota_status=?,
		disk_checked_at=? WHERE id=?`, table), usedMB, status, m.currentTime().UTC().Format(time.RFC3339), item.id)
	if err != nil {
		return
	}
	m.updateAlert(item, usedMB, status)
}

func (m *Manager) measureContainer(ctx context.Context, containerID string) (float64, error) {
	out, err := m.runtime.RunArgsContextWithTimeout(ctx, measureTimeout, "nerdctl", "inspect", "--size", containerID)
	if err != nil {
		return 0, err
	}
	var documents []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &documents); err != nil || len(documents) == 0 {
		return 0, fmt.Errorf("decode container size")
	}
	for key, raw := range documents[0] {
		if !strings.EqualFold(key, "SizeRw") {
			continue
		}
		var bytes int64
		if err := json.Unmarshal(raw, &bytes); err != nil || bytes < 0 {
			return 0, fmt.Errorf("invalid container writable size")
		}
		return float64(bytes) / (1024 * 1024), nil
	}
	return 0, fmt.Errorf("container runtime did not report writable size")
}

func (m *Manager) measureVolume(ctx context.Context, volumePath string) (float64, error) {
	out, err := m.runtime.RunArgsContextWithTimeout(ctx, measureTimeout, "du", "-sk", volumePath)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return 0, fmt.Errorf("volume size output is empty")
	}
	kilobytes, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || kilobytes < 0 {
		return 0, fmt.Errorf("invalid volume size output")
	}
	return float64(kilobytes) / 1024, nil
}

func quotaStatus(usedMB float64, limitGB int) string {
	if limitGB <= 0 || usedMB < 0 {
		return "unknown"
	}
	limitMB := float64(limitGB) * 1024
	if usedMB >= limitMB {
		return "exceeded"
	}
	if usedMB >= limitMB*warningRatio {
		return "warning"
	}
	return "ok"
}

func (m *Manager) storeUnknown(item target, measureErr error) {
	table := tableForKind(item.kind)
	_, _ = m.db.Exec(fmt.Sprintf(`UPDATE %s SET disk_quota_status='unknown',
		disk_checked_at=? WHERE id=?`, table), m.currentTime().UTC().Format(time.RFC3339), item.id)
	fingerprint := item.kind + ":" + item.id + ":disk-quota-check"
	m.upsertAlert(serviceReference(item), "warning", fingerprint, fmt.Sprintf("%s %s 磁盘用量检查失败: %v", kindLabel(item.kind), item.id, measureErr))
}

func (m *Manager) updateAlert(item target, usedMB float64, status string) {
	checkFingerprint := item.kind + ":" + item.id + ":disk-quota-check"
	m.resolveAlert(checkFingerprint)
	fingerprint := item.kind + ":" + item.id + ":disk-quota"
	switch status {
	case "ok":
		m.resolveAlert(fingerprint)
	case "warning":
		m.upsertAlert(serviceReference(item), "warning", fingerprint, fmt.Sprintf(
			"%s %s 磁盘用量 %.1f MB，已达到 %d GB 软配额的 80%%",
			kindLabel(item.kind), item.id, usedMB, item.limitGB,
		))
	case "exceeded":
		m.upsertAlert(serviceReference(item), "critical", fingerprint, fmt.Sprintf(
			"%s %s 磁盘用量 %.1f MB，已超过 %d GB 软配额",
			kindLabel(item.kind), item.id, usedMB, item.limitGB,
		))
	}
}

func (m *Manager) upsertAlert(serviceID any, level, fingerprint, message string) {
	result, err := m.db.Exec(`UPDATE alerts SET level=?, message=?, created_at=datetime('now')
		WHERE fingerprint=? AND resolved=0`, level, message, fingerprint)
	if err == nil {
		if affected, _ := result.RowsAffected(); affected > 0 {
			return
		}
	}
	id := fmt.Sprintf("%d-quota-%d", time.Now().UnixNano(), alertSequence.Add(1))
	_, _ = m.db.Exec(`INSERT OR IGNORE INTO alerts
		(id, service_id, level, message, fingerprint) VALUES (?, ?, ?, ?, ?)`,
		id, serviceID, level, message, fingerprint,
	)
}

func (m *Manager) resolveAlert(fingerprint string) {
	_, _ = m.db.Exec("UPDATE alerts SET resolved=1 WHERE fingerprint=? AND resolved=0", fingerprint)
}

func serviceReference(item target) any {
	if item.kind == "service" {
		return item.id
	}
	return nil
}

func tableForKind(kind string) string {
	if kind == "service" {
		return "services"
	}
	return "databases"
}

func kindLabel(kind string) string {
	if kind == "service" {
		return "服务"
	}
	return "数据库"
}

func (m *Manager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}
