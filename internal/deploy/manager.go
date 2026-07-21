package deploy

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/securestore"
	"github.com/homeserv/homeserv/internal/wsl"
)

type ProgressEntry struct {
	Time    time.Time `json:"time"`
	Step    string    `json:"step"`
	Message string    `json:"message"`
	Level   string    `json:"level"`
}

type containerRuntime interface {
	BuildContext(context.Context, string, string, string) (string, error)
	Create(container.CreateOpts) (string, error)
	CreateContext(context.Context, container.CreateOpts) (string, error)
	Start(string) error
	Remove(string) error
	RemoveContext(context.Context, string) error
	IsRunning(string) bool
	IsRunningContext(context.Context, string) (bool, error)
	GetPublishedPortContext(context.Context, string, int) (int, error)
	GetImageContext(context.Context, string) (string, error)
	ImageExistsContext(context.Context, string) (bool, error)
	TagImageContext(context.Context, string, string) error
	RemoveImageContext(context.Context, string) error
}

type wslRuntime interface {
	RunContextWithTimeout(context.Context, time.Duration, string) (string, error)
	RunArgsContext(context.Context, string, ...string) (string, error)
	RunArgsContextWithTimeout(context.Context, time.Duration, string, ...string) (string, error)
	WindowsPathContext(context.Context, string) (string, error)
	WriteFileContext(context.Context, string, []byte, uint32) error
}

type Manager struct {
	wsl       wslRuntime
	container containerRuntime
	db        *database.DB
	progress  map[string][]ProgressEntry
	secrets   *securestore.Protector
	mu        sync.RWMutex
}

func NewManager(w *wsl.Manager, c *container.Manager, db *database.DB, secrets *securestore.Protector) *Manager {
	return &Manager{
		wsl:       w,
		container: c,
		db:        db,
		secrets:   secrets,
		progress:  make(map[string][]ProgressEntry),
	}
}

func (m *Manager) GetProgress(serviceID string) []ProgressEntry {
	m.mu.RLock()
	entries := m.progress[serviceID]
	m.mu.RUnlock()
	if len(entries) > 0 {
		result := make([]ProgressEntry, len(entries))
		copy(result, entries)
		return result
	}

	rows, err := m.db.Query(
		"SELECT step, message, level, created_at FROM deploy_logs WHERE service_id = ? ORDER BY id ASC",
		serviceID,
	)
	if err != nil {
		return []ProgressEntry{}
	}
	defer rows.Close()

	result := make([]ProgressEntry, 0)
	for rows.Next() {
		var step, message, level, createdAt string
		if err := rows.Scan(&step, &message, &level, &createdAt); err != nil {
			return []ProgressEntry{}
		}
		parsed, _ := time.Parse("2006-01-02 15:04:05", createdAt)
		result = append(result, ProgressEntry{Time: parsed, Step: step, Message: message, Level: level})
	}
	return result
}

func (m *Manager) addProgress(serviceID, step, message, level string) {
	now := time.Now()
	entry := ProgressEntry{Time: now, Step: step, Message: message, Level: level}
	m.mu.Lock()
	m.progress[serviceID] = append(m.progress[serviceID], entry)
	m.mu.Unlock()

	_, _ = m.db.Exec(
		"INSERT INTO deploy_logs (service_id, step, message, level, created_at) VALUES (?, ?, ?, ?, ?)",
		serviceID, step, message, level, now.Format("2006-01-02 15:04:05"),
	)
}

type interruptedRevision struct {
	ID        string
	ServiceID string
	JobID     string
	State     string
}

type interruptedSwitch struct {
	ServiceID    string
	ServiceName  string
	OldContainer string
	Active       Revision
}

type runningService struct {
	ID          string
	ContainerID string
	Name        string
}

// RecoverServices reconciles interrupted deployments and restarts services that
// were running before the process restarted.
func (m *Manager) RecoverServices() {
	m.cleanupInterruptedRevisions()
	m.recoverInterruptedSwitches()
	m.recoverRunningServices()
}

func (m *Manager) cleanupInterruptedRevisions() {
	rows, err := m.db.Query(`SELECT id, service_id, job_id, state
		FROM deployment_revisions WHERE state IN (?, ?)`, RevisionBuilding, RevisionCandidate)
	if err != nil {
		return
	}

	interrupted := make([]interruptedRevision, 0)
	for rows.Next() {
		var revision interruptedRevision
		if err := rows.Scan(&revision.ID, &revision.ServiceID, &revision.JobID, &revision.State); err != nil {
			continue
		}
		interrupted = append(interrupted, revision)
	}
	_ = rows.Close()

	for _, revision := range interrupted {
		candidateName := fmt.Sprintf("svc_%s_candidate_%s", revision.ServiceID, shortID(revision.JobID))
		ctx, cancel := context.WithTimeout(context.Background(), defaultSwitchTimeout)
		removeErr := m.container.RemoveContext(ctx, candidateName)
		cancel()
		if removeErr != nil && !isMissingContainerError(removeErr) {
			m.addProgress(revision.ServiceID, "recover", fmt.Sprintf(
				"Could not clean interrupted candidate %s: %v", candidateName, removeErr,
			), "error")
			continue
		}

		result, err := m.db.Exec(`UPDATE deployment_revisions
			SET state = ?, health_message = ?
			WHERE id = ? AND state IN (?, ?)`,
			RevisionFailed, "Interrupted deployment cleaned up during startup",
			revision.ID, RevisionBuilding, RevisionCandidate,
		)
		if err != nil {
			m.addProgress(revision.ServiceID, "recover", fmt.Sprintf(
				"Could not mark interrupted revision %s as failed: %v", revision.ID, err,
			), "error")
			continue
		}
		affected, err := result.RowsAffected()
		if err == nil && affected > 0 {
			m.addProgress(revision.ServiceID, "recover", fmt.Sprintf(
				"Cleaned interrupted %s revision %s", revision.State, revision.ID,
			), "warn")
		}
	}
}

func (m *Manager) recoverInterruptedSwitches() {
	rows, err := m.db.Query(`SELECT services.id, services.name, services.container_id,
		deployment_revisions.id, deployment_revisions.job_id,
		deployment_revisions.image_tag, deployment_revisions.config_json,
		deployment_revisions.health_message
		FROM services
		JOIN deployment_revisions ON deployment_revisions.service_id = services.id
			AND deployment_revisions.state = ?
		WHERE services.status = ?`, RevisionActive, "deploying")
	if err != nil {
		return
	}

	services := make([]interruptedSwitch, 0)
	for rows.Next() {
		var service interruptedSwitch
		if err := rows.Scan(
			&service.ServiceID,
			&service.ServiceName,
			&service.OldContainer,
			&service.Active.ID,
			&service.Active.JobID,
			&service.Active.ImageTag,
			&service.Active.ConfigJSON,
			&service.Active.HealthMessage,
		); err != nil {
			continue
		}
		service.Active.ServiceID = service.ServiceID
		service.Active.State = RevisionActive
		services = append(services, service)
	}
	_ = rows.Close()

	for _, service := range services {
		m.recoverInterruptedSwitch(service)
	}
}

func (m *Manager) recoverInterruptedSwitch(service interruptedSwitch) {
	config, err := decodeRevisionConfig(service.Active.ConfigJSON)
	if err != nil {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("decode active revision: %w", err))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultSwitchTimeout)
	defer cancel()
	imageTag := strings.TrimSpace(service.Active.ImageTag)
	if imageTag == "" {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf(
			"active revision %s for service %s has no recovery image",
			service.Active.ID, service.ServiceID,
		))
		return
	}
	exists, err := m.container.ImageExistsContext(ctx, imageTag)
	if err != nil {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf(
			"inspect active image %s for service %s revision %s: %w",
			imageTag, service.ServiceID, service.Active.ID, err,
		))
		return
	}
	if !exists {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf(
			"active image %s is unavailable for service %s revision %s",
			imageTag, service.ServiceID, service.Active.ID,
		))
		return
	}

	canonicalName := fmt.Sprintf("svc_%s", service.ServiceID)
	if err := m.container.RemoveContext(ctx, canonicalName); err != nil && !isMissingContainerError(err) {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("remove interrupted service container: %w", err))
		return
	}
	if service.OldContainer != "" && service.OldContainer != canonicalName {
		if err := m.container.RemoveContext(ctx, service.OldContainer); err != nil && !isMissingContainerError(err) {
			m.markRecoveryFailed(service.ServiceID, fmt.Errorf("remove referenced service container: %w", err))
			return
		}
	}

	result, err := m.db.Exec(`UPDATE services SET container_id='', updated_at=datetime('now')
		WHERE id=? AND status='deploying' AND container_id=?`,
		service.ServiceID, service.OldContainer,
	)
	if err != nil {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("clear interrupted container reference: %w", err))
		return
	}
	affected, err := result.RowsAffected()
	if err != nil {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("confirm interrupted container cleanup: %w", err))
		return
	}
	if affected == 0 {
		return
	}

	m.addProgress(service.ServiceID, "recover", fmt.Sprintf(
		"Recovering interrupted deployment for %s", service.ServiceName,
	), "info")
	opts, err := config.createOpts(m.secrets,
		canonicalName,
		service.Active.ImageTag,
		service.ServiceID,
		service.Active.ID,
		service.Active.JobID,
		false,
	)
	if err != nil {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("decrypt active revision environment: %w", err))
		return
	}
	containerID, err := m.createFixedContainer(ctx, opts)
	if err != nil {
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("recreate active revision: %w", err))
		return
	}
	cleanupContainer := func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), defaultSwitchTimeout)
		defer cleanupCancel()
		_ = m.container.RemoveContext(cleanupCtx, canonicalName)
	}

	running, err := m.container.IsRunningContext(ctx, containerID)
	if err != nil {
		cleanupContainer()
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("inspect recovered revision: %w", err))
		return
	}
	if !running {
		cleanupContainer()
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("recovered revision is not running"))
		return
	}
	if err := m.activateRevision(service.Active, containerID, &config); err != nil {
		cleanupContainer()
		m.markRecoveryFailed(service.ServiceID, fmt.Errorf("activate recovered revision: %w", err))
		return
	}
	m.addProgress(service.ServiceID, "recover", "Interrupted deployment recovered", "success")
}

func (m *Manager) recoverRunningServices() {
	rows, err := m.db.Query("SELECT id, container_id, name FROM services WHERE status = 'running' AND container_id != ''")
	if err != nil {
		return
	}

	services := make([]runningService, 0)
	for rows.Next() {
		var service runningService
		if err := rows.Scan(&service.ID, &service.ContainerID, &service.Name); err != nil {
			continue
		}
		services = append(services, service)
	}
	_ = rows.Close()

	for _, service := range services {
		id, containerID, name := service.ID, service.ContainerID, service.Name
		if m.container.IsRunning(containerID) {
			continue
		}

		m.addProgress(id, "recover", fmt.Sprintf("正在恢复服务 %s", name), "info")
		if err := m.container.Start(containerID); err == nil {
			m.addProgress(id, "recover", "服务已恢复运行", "success")
			continue
		}

		m.addProgress(id, "recover", "原容器不可用，正在重新创建", "warn")
		var port, memoryMB int
		var cpuLimit float64
		if err := m.db.QueryRow(
			"SELECT port, memory_limit_mb, cpu_limit FROM services WHERE id = ?", id,
		).Scan(&port, &memoryMB, &cpuLimit); err != nil {
			m.markRecoveryFailed(id, fmt.Errorf("load service configuration: %w", err))
			continue
		}
		envVars, err := m.loadEnvironmentVariables(id)
		if err != nil {
			m.markRecoveryFailed(id, fmt.Errorf("load environment variables: %w", err))
			continue
		}
		imageTag, err := m.recoveryImageTag(id)
		if err != nil {
			m.markRecoveryFailed(id, fmt.Errorf("load recovery image: %w", err))
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), defaultSwitchTimeout)
		exists, inspectErr := m.container.ImageExistsContext(ctx, imageTag)
		cancel()
		if inspectErr != nil {
			m.markRecoveryFailed(id, fmt.Errorf("inspect recovery image %s for service %s: %w", imageTag, id, inspectErr))
			continue
		}
		if !exists {
			m.markRecoveryFailed(id, fmt.Errorf("recovery image %s is unavailable for service %s", imageTag, id))
			continue
		}
		if err := m.container.Remove(containerID); err != nil && !isMissingContainerError(err) {
			m.markRecoveryFailed(id, fmt.Errorf("remove unavailable service container %s: %w", containerID, err))
			continue
		}

		newContainerID, err := m.container.Create(container.CreateOpts{
			Name:     fmt.Sprintf("svc_%s", id),
			Image:    imageTag,
			Port:     port,
			MemoryMB: memoryMB,
			CPULimit: cpuLimit,
			EnvVars:  envVars,
			Network:  "homeserv_internal",
		})
		if err != nil {
			m.markRecoveryFailed(id, err)
			continue
		}
		if _, err := m.db.Exec(
			"UPDATE services SET container_id=?, image_id=?, updated_at=datetime('now') WHERE id=?",
			newContainerID, imageTag, id,
		); err != nil {
			_ = m.container.Remove(newContainerID)
			m.markRecoveryFailed(id, fmt.Errorf("save recovered container: %w", err))
			continue
		}
		m.addProgress(id, "recover", "服务恢复成功", "success")
	}
}

func (m *Manager) recoveryImageTag(serviceID string) (string, error) {
	active, err := m.activeRevision(serviceID)
	if err != nil {
		return "", err
	}
	if active != nil {
		return active.ImageTag, nil
	}
	return fmt.Sprintf("homeserv_%s:latest", serviceID), nil
}

func (m *Manager) markRecoveryFailed(serviceID string, err error) {
	_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", serviceID)
	m.addProgress(serviceID, "recover", fmt.Sprintf("服务恢复失败: %v", err), "error")
}

func (m *Manager) loadEnvironmentVariables(serviceID string) (map[string]string, error) {
	rows, err := m.db.Query("SELECT key, value, is_secret FROM environment_variables WHERE service_id = ?", serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	envVars := make(map[string]string)
	for rows.Next() {
		var key, value string
		var isSecret int
		if err := rows.Scan(&key, &value, &isSecret); err != nil {
			return nil, err
		}
		if isSecret != 0 {
			value, err = m.secrets.Decrypt("env", value)
			if err != nil {
				return nil, fmt.Errorf("decrypt environment variable %s: %w", key, err)
			}
		}
		envVars[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return envVars, nil
}
