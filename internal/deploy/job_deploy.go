package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/healthcheck"
	"github.com/homeserv/homeserv/internal/jobs"
	"github.com/homeserv/homeserv/internal/project"
)

const (
	candidateHealthTimeout = 60 * time.Second
	candidateProbeInterval = time.Second
	switchCreateAttempts   = 3
)

type Spec struct {
	ServiceID      string
	ProjectType    string
	RuntimeVersion string
	MemoryMB       int
	DiskGB         int
	CPULimit       float64
	Port           int
	ProjectSource  string
	ProjectPath    string
	GitURL         string
	GitBranch      string
	HealthCheck    healthcheck.Config
}

type serviceDeploymentState struct {
	Status      string
	ContainerID string
	ImageID     string
}

func (m *Manager) DeployJob(ctx context.Context, jobManager *jobs.Manager, jobID string, spec Spec) error {
	if ctx == nil {
		ctx = context.Background()
	}
	state, err := m.loadServiceDeploymentState(spec.ServiceID)
	if err != nil {
		return err
	}
	initialDeployment := state.ContainerID == ""

	environment, err := m.loadRevisionEnvironment(spec.ServiceID)
	if err != nil {
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "environment", err)
	}
	config := newRevisionConfig(spec, environment)
	configJSON, err := config.marshal()
	if err != nil {
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "configuration", err)
	}

	m.addJobProgress(jobManager, spec.ServiceID, jobID, "start", 5, "开始部署服务", "info")
	wslProjectPath, sourceCommit, err := m.prepareProject(ctx, jobManager, jobID, spec)
	if err != nil {
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "prepare", err)
	}
	if err := m.ensureDockerfile(ctx, jobManager, jobID, spec, wslProjectPath); err != nil {
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "dockerfile", err)
	}

	fallback, err := m.ensureFallbackRevision(ctx, state, spec.ServiceID, jobID, configJSON)
	if err != nil {
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "revision", err)
	}

	revision := Revision{
		ID:           revisionID(jobID),
		ServiceID:    spec.ServiceID,
		JobID:        jobID,
		ImageTag:     revisionImageTag(spec.ServiceID, jobID),
		SourceCommit: sourceCommit,
		ConfigJSON:   configJSON,
		State:        RevisionBuilding,
	}
	if err := m.insertRevision(revision); err != nil {
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "revision", err)
	}
	markRevisionFailed := func(message string) {
		_ = m.updateRevision(revision.ID, RevisionFailed, message)
	}

	m.addJobProgress(jobManager, spec.ServiceID, jobID, "build", 35, fmt.Sprintf("正在构建版本镜像 %s", revision.ImageTag), "info")
	buildOut, buildErr := m.container.BuildContext(ctx, wslProjectPath, "", revision.ImageTag)
	if buildErr != nil {
		lines := strings.Split(strings.TrimSpace(buildOut), "\n")
		start := 0
		if len(lines) > 10 {
			start = len(lines) - 10
		}
		err := fmt.Errorf("build image: %w\n%s", buildErr, strings.Join(lines[start:], "\n"))
		markRevisionFailed(err.Error())
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "build", err)
	}
	m.addJobProgress(jobManager, spec.ServiceID, jobID, "build", 65, "版本镜像构建成功", "success")

	healthMessage, err := m.validateCandidate(ctx, jobManager, jobID, revision, config, true)
	if err != nil {
		markRevisionFailed(err.Error())
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "health", err)
	}
	if err := ctx.Err(); err != nil {
		markRevisionFailed(err.Error())
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "canceled", err)
	}
	revision.HealthMessage = healthMessage
	if err := m.enterCriticalSwitch(ctx, jobManager, spec.ServiceID, jobID, "正在切换到新版本"); err != nil {
		markRevisionFailed(err.Error())
		return m.failBeforeSwitch(jobManager, jobID, spec.ServiceID, initialDeployment, "switch", err)
	}

	containerID, oldUnavailable, err := m.switchToRevision(revision, config, state)
	if err != nil {
		markRevisionFailed(err.Error())
		if !oldUnavailable {
			if !initialDeployment {
				_, _ = m.db.Exec("UPDATE services SET status=?, updated_at=datetime('now') WHERE id=?", state.Status, spec.ServiceID)
			} else {
				_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", spec.ServiceID)
			}
			return fmt.Errorf("switch service revision: %w", err)
		}
		if fallback != nil {
			restoredID, restoredStatus, restoreErr := m.restoreRevision(fallback, state.Status, jobID)
			if restoreErr == nil {
				m.addJobProgress(jobManager, spec.ServiceID, jobID, "rollback", 95, "新版本启动失败，旧版本已自动恢复", "warn")
				return fmt.Errorf("switch service revision: %w; restored container %s with status %s", err, restoredID, restoredStatus)
			}
			err = fmt.Errorf("%w; restore previous revision: %v", err, restoreErr)
		}
		_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", spec.ServiceID)
		return fmt.Errorf("switch service revision: %w", err)
	}

	if err := m.activateRevision(revision, containerID, nil); err != nil {
		activationErr := err
		markRevisionFailed("container started but revision activation failed: " + activationErr.Error())
		if fallback != nil {
			if restoreErr := m.restoreRollbackActive(fallback, state.Status, jobID); restoreErr == nil {
				m.addJobProgress(jobManager, spec.ServiceID, jobID, "rollback", 95, "版本激活失败，旧版本已自动恢复", "warn")
				return fmt.Errorf("activate deployment revision: %w; previous revision restored", activationErr)
			} else {
				activationErr = fmt.Errorf("%w; restore previous revision: %v", activationErr, restoreErr)
			}
		} else {
			cleanupCtx, cancel := backgroundCleanupContext()
			_ = m.container.RemoveContext(cleanupCtx, fmt.Sprintf("svc_%s", spec.ServiceID))
			cancel()
		}
		_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", spec.ServiceID)
		return fmt.Errorf("activate deployment revision: %w", activationErr)
	}
	m.addJobProgress(jobManager, spec.ServiceID, jobID, "done", 100, fmt.Sprintf("版本 %s 已激活", revision.ID), "success")
	m.pruneRevisions(spec.ServiceID, 5)
	return nil
}

func (m *Manager) loadServiceDeploymentState(serviceID string) (serviceDeploymentState, error) {
	var state serviceDeploymentState
	if err := m.db.QueryRow(
		"SELECT status, container_id, image_id FROM services WHERE id = ?", serviceID,
	).Scan(&state.Status, &state.ContainerID, &state.ImageID); err != nil {
		return state, fmt.Errorf("load service before deployment: %w", err)
	}
	return state, nil
}

func (m *Manager) prepareProject(
	ctx context.Context,
	jobManager *jobs.Manager,
	jobID string,
	spec Spec,
) (string, string, error) {
	wslProjectPath := spec.ProjectPath
	if spec.ProjectSource == "upload" {
		m.addJobProgress(jobManager, spec.ServiceID, jobID, "prepare", 10, "正在复制项目文件到 WSL2", "info")
		wslProjectPath = fmt.Sprintf("/var/lib/homeserv/projects/%s", spec.ServiceID)
		linuxSource, err := m.wsl.WindowsPathContext(ctx, spec.ProjectPath)
		if err == nil {
			_, err = m.wsl.RunArgsContext(ctx, "mkdir", "-p", wslProjectPath)
		}
		if err == nil {
			_, err = m.wsl.RunArgsContext(ctx, "cp", "-a", path.Join(linuxSource, "."), wslProjectPath+"/")
		}
		if err != nil {
			return "", "", fmt.Errorf("copy project files: %w", err)
		}
		m.addJobProgress(jobManager, spec.ServiceID, jobID, "prepare", 20, "项目文件已就绪", "success")
		return wslProjectPath, "", nil
	}

	if spec.ProjectSource == "git" && spec.GitURL != "" {
		m.addJobProgress(jobManager, spec.ServiceID, jobID, "prepare", 10, fmt.Sprintf("正在同步 Git 分支 %s", spec.GitBranch), "info")
		wslProjectPath = fmt.Sprintf("/var/lib/homeserv/projects/%s", spec.ServiceID)
		_, repoErr := m.wsl.RunArgsContext(ctx, "test", "-d", path.Join(wslProjectPath, ".git"))
		var err error
		if repoErr == nil {
			_, err = m.wsl.RunArgsContext(ctx, "git", "-C", wslProjectPath, "remote", "set-url", "origin", spec.GitURL)
			if err == nil {
				_, err = m.wsl.RunArgsContextWithTimeout(ctx, 5*time.Minute, "git", "-C", wslProjectPath, "fetch", "--prune", "origin", spec.GitBranch)
			}
			if err == nil {
				_, err = m.wsl.RunArgsContext(ctx, "git", "-C", wslProjectPath, "reset", "--hard", "FETCH_HEAD")
			}
		} else {
			_, err = m.wsl.RunArgsContextWithTimeout(ctx, 5*time.Minute, "git", "clone", "--branch", spec.GitBranch, "--single-branch", "--", spec.GitURL, wslProjectPath)
		}
		if err != nil {
			return "", "", fmt.Errorf("sync Git repository: %w", err)
		}
		commitOut, commitErr := m.wsl.RunArgsContext(ctx, "git", "-C", wslProjectPath, "rev-parse", "HEAD")
		if commitErr != nil {
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			commitOut = ""
		}
		m.addJobProgress(jobManager, spec.ServiceID, jobID, "prepare", 20, "Git 仓库同步完成", "success")
		return wslProjectPath, strings.TrimSpace(commitOut), nil
	}
	return wslProjectPath, "", nil
}

func (m *Manager) ensureDockerfile(
	ctx context.Context,
	jobManager *jobs.Manager,
	jobID string,
	spec Spec,
	wslProjectPath string,
) error {
	m.addJobProgress(jobManager, spec.ServiceID, jobID, "dockerfile", 25, "正在检查 Dockerfile", "info")
	_, err := m.wsl.RunArgsContext(ctx, "test", "-f", path.Join(wslProjectPath, "Dockerfile"))
	if err == nil {
		m.addJobProgress(jobManager, spec.ServiceID, jobID, "dockerfile", 30, "使用项目自带 Dockerfile", "info")
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	scanResult := &project.ScanResult{Type: project.ProjectType(spec.ProjectType), RuntimeVersion: spec.RuntimeVersion}
	content := project.GenerateDockerfile(scanResult, spec.Port)
	if content == "" {
		return fmt.Errorf("unsupported project type %s", spec.ProjectType)
	}
	if _, err := m.wsl.RunArgsContext(ctx, "mkdir", "-p", wslProjectPath); err != nil {
		return fmt.Errorf("create project directory: %w", err)
	}
	if err := m.wsl.WriteFileContext(ctx, path.Join(wslProjectPath, "Dockerfile"), []byte(content), 0644); err != nil {
		return fmt.Errorf("write Dockerfile: %w", err)
	}
	m.addJobProgress(jobManager, spec.ServiceID, jobID, "dockerfile", 30, "Dockerfile 生成完成", "success")
	return nil
}

func (m *Manager) ensureFallbackRevision(
	ctx context.Context,
	state serviceDeploymentState,
	serviceID, jobID, configJSON string,
) (*Revision, error) {
	active, err := m.activeRevision(serviceID)
	if err != nil {
		return nil, err
	}
	if active != nil {
		imageTag := strings.TrimSpace(active.ImageTag)
		if imageTag == "" {
			return nil, fmt.Errorf("active revision %s has no rollback image", active.ID)
		}
		exists, err := m.container.ImageExistsContext(ctx, imageTag)
		if err != nil {
			return nil, fmt.Errorf("inspect active rollback image %s: %w", imageTag, err)
		}
		if !exists {
			return nil, fmt.Errorf("active rollback image %s is unavailable", imageTag)
		}
		return active, nil
	}
	if state.ContainerID == "" {
		return nil, nil
	}
	containerImage, _ := m.container.GetImageContext(ctx, state.ContainerID)
	candidates := []string{
		strings.TrimSpace(containerImage),
		strings.TrimSpace(state.ImageID),
		fmt.Sprintf("homeserv_%s:latest", serviceID),
	}
	seen := make(map[string]struct{}, len(candidates))
	for _, imageTag := range candidates {
		if imageTag == "" {
			continue
		}
		if _, duplicate := seen[imageTag]; duplicate {
			continue
		}
		seen[imageTag] = struct{}{}
		exists, err := m.container.ImageExistsContext(ctx, imageTag)
		if err != nil {
			return nil, fmt.Errorf("inspect legacy rollback image %s: %w", imageTag, err)
		}
		if exists {
			return m.ensureLegacyRevision(ctx, serviceID, jobID, imageTag, configJSON)
		}
	}
	return nil, fmt.Errorf("previous deployment has no available image for automatic recovery")
}

func (m *Manager) validateCandidate(
	ctx context.Context,
	jobManager *jobs.Manager,
	jobID string,
	revision Revision,
	config revisionConfig,
	persistState bool,
) (string, error) {
	name := fmt.Sprintf("svc_%s_candidate_%s", revision.ServiceID, shortID(jobID))
	cleanup := func() {
		cleanupCtx, cancel := backgroundCleanupContext()
		defer cancel()
		_ = m.container.RemoveContext(cleanupCtx, name)
	}

	m.addJobProgress(jobManager, revision.ServiceID, jobID, "health", 70, "正在启动候选容器", "info")
	opts, err := config.createOpts(m.secrets, name, revision.ImageTag, revision.ServiceID, revision.ID, jobID, true)
	if err != nil {
		return "", err
	}
	candidateID, err := m.container.CreateContext(ctx, opts)
	if err != nil {
		cleanup()
		return "", fmt.Errorf("start candidate container: %w", err)
	}
	if persistState {
		_ = m.updateRevision(revision.ID, RevisionCandidate, "Candidate container started")
	}
	publishedPort, err := m.container.GetPublishedPortContext(ctx, candidateID, config.Port)
	if err != nil {
		cleanup()
		return "", err
	}
	healthMessage, err := m.waitCandidateHealthy(ctx, candidateID, publishedPort, config.HealthCheck)
	if err != nil {
		cleanup()
		return "", err
	}
	cleanupCtx, cancel := backgroundCleanupContext()
	removeErr := m.container.RemoveContext(cleanupCtx, name)
	cancel()
	if removeErr != nil && !isMissingContainerError(removeErr) {
		return "", fmt.Errorf("remove candidate container: %w", removeErr)
	}
	if persistState {
		_ = m.updateRevision(revision.ID, RevisionCandidate, healthMessage)
	} else {
		_ = m.updateRevisionHealth(revision.ID, healthMessage)
	}
	m.addJobProgress(jobManager, revision.ServiceID, jobID, "health", 80, "候选容器健康检查通过", "success")
	return healthMessage, nil
}

func (m *Manager) waitCandidateHealthy(ctx context.Context, containerID string, publishedPort int, config healthcheck.Config) (string, error) {
	deadline := time.NewTimer(candidateHealthTimeout)
	defer deadline.Stop()
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		running, err := m.container.IsRunningContext(ctx, containerID)
		if err != nil {
			return "", err
		}
		if !running {
			return "", fmt.Errorf("candidate container exited before becoming healthy")
		}
		message, probeErr := healthcheck.Probe(ctx, m.wsl, "127.0.0.1", publishedPort, config)
		lastErr = probeErr
		if lastErr == nil {
			return message, nil
		}
		timer := time.NewTimer(candidateProbeInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-deadline.C:
			timer.Stop()
			return "", fmt.Errorf("candidate health check timed out: %w", lastErr)
		case <-timer.C:
		}
	}
}

func (m *Manager) switchToRevision(
	revision Revision,
	config revisionConfig,
	previous serviceDeploymentState,
) (string, bool, error) {
	switchCtx, cancel := context.WithTimeout(context.Background(), defaultSwitchTimeout)
	defer cancel()
	if _, err := m.db.Exec("UPDATE services SET status='deploying', updated_at=datetime('now') WHERE id=?", revision.ServiceID); err != nil {
		return "", false, fmt.Errorf("mark service as deploying: %w", err)
	}
	name := fmt.Sprintf("svc_%s", revision.ServiceID)
	if err := m.container.RemoveContext(switchCtx, name); err != nil && !isMissingContainerError(err) {
		return "", false, fmt.Errorf("remove previous service container: %w", err)
	}
	opts, err := config.createOpts(m.secrets, name, revision.ImageTag, revision.ServiceID, revision.ID, revision.JobID, false)
	if err != nil {
		return "", false, err
	}
	containerID, err := m.createFixedContainer(switchCtx, opts)
	if err != nil {
		return "", true, err
	}
	cleanupFailedContainer := func() {
		cleanupCtx, cleanupCancel := backgroundCleanupContext()
		defer cleanupCancel()
		_ = m.container.RemoveContext(cleanupCtx, name)
	}
	running, err := m.container.IsRunningContext(switchCtx, containerID)
	if err != nil {
		cleanupFailedContainer()
		return "", true, err
	}
	if !running {
		cleanupFailedContainer()
		return "", true, fmt.Errorf("new service container is not running")
	}
	return containerID, true, nil
}

func (m *Manager) createFixedContainer(ctx context.Context, opts container.CreateOpts) (string, error) {
	var lastErr error
	for attempt := 1; attempt <= switchCreateAttempts; attempt++ {
		containerID, err := m.container.CreateContext(ctx, opts)
		if err == nil {
			return containerID, nil
		}
		lastErr = err
		cleanupCtx, cancel := backgroundCleanupContext()
		_ = m.container.RemoveContext(cleanupCtx, opts.Name)
		cancel()
		if !isPortInUseError(err) || attempt == switchCreateAttempts {
			break
		}
		timer := time.NewTimer(time.Duration(attempt) * 250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	return "", fmt.Errorf("create fixed-port service container: %w", lastErr)
}

func (m *Manager) restoreRevision(
	revision *Revision,
	previousStatus, jobID string,
) (string, string, error) {
	config, err := decodeRevisionConfig(revision.ConfigJSON)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultSwitchTimeout)
	defer cancel()
	exists, err := m.container.ImageExistsContext(ctx, revision.ImageTag)
	if err != nil {
		return "", "", err
	}
	if !exists {
		return "", "", fmt.Errorf("fallback image %s is unavailable", revision.ImageTag)
	}
	name := fmt.Sprintf("svc_%s", revision.ServiceID)
	if err := m.container.RemoveContext(ctx, name); err != nil && !isMissingContainerError(err) {
		return "", "", err
	}
	opts, err := config.createOpts(m.secrets, name, revision.ImageTag, revision.ServiceID, revision.ID, jobID, false)
	if err != nil {
		return "", "", err
	}
	containerID, err := m.createFixedContainer(ctx, opts)
	if err != nil {
		return "", "", err
	}
	status := "running"
	if previousStatus == "stopped" {
		if _, err := m.wsl.RunArgsContext(ctx, "nerdctl", "stop", containerID); err != nil {
			return "", "", fmt.Errorf("restore stopped service state: %w", err)
		}
		status = "stopped"
	}
	if _, err := m.db.Exec(`UPDATE services SET container_id=?, image_id=?, status=?, updated_at=datetime('now') WHERE id=?`,
		containerID, revision.ImageTag, status, revision.ServiceID); err != nil {
		return "", "", fmt.Errorf("save restored revision: %w", err)
	}
	_ = m.updateRevisionHealth(revision.ID, "Automatically restored after a failed deployment")
	return containerID, status, nil
}

func (m *Manager) failBeforeSwitch(
	jobManager *jobs.Manager,
	jobID, serviceID string,
	initialDeployment bool,
	stage string,
	err error,
) error {
	m.addJobProgress(jobManager, serviceID, jobID, stage, 0, err.Error(), "error")
	if initialDeployment {
		_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", serviceID)
	}
	return err
}

func isMissingContainerError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such container") || strings.Contains(message, "not found")
}

func isPortInUseError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "address already in use") ||
		strings.Contains(message, "port is already allocated") ||
		strings.Contains(message, "bind: address in use")
}

func (m *Manager) addJobProgress(
	jobManager *jobs.Manager,
	serviceID, jobID, step string,
	progress int,
	message, level string,
) {
	now := time.Now()
	entry := ProgressEntry{Time: now, Step: step, Message: message, Level: level}
	m.mu.Lock()
	m.progress[jobID] = append(m.progress[jobID], entry)
	m.mu.Unlock()

	_, _ = m.db.Exec(
		"INSERT INTO deploy_logs (service_id, job_id, step, message, level, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		serviceID, jobID, step, message, level, now.Format("2006-01-02 15:04:05"),
	)
	if jobManager != nil {
		_ = jobManager.UpdateProgress(context.Background(), jobID, step, progress, message)
	}
}

func (m *Manager) enterCriticalSwitch(
	ctx context.Context,
	jobManager *jobs.Manager,
	serviceID, jobID, message string,
) error {
	if jobManager != nil {
		if err := jobManager.EnterCritical(context.Background(), jobID, "switch", 85, message); err != nil {
			if errors.Is(err, jobs.ErrInvalidTransition) {
				job, getErr := jobManager.Get(context.Background(), jobID)
				if getErr == nil && job.CancelRequested {
					return context.Canceled
				}
			}
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("enter non-cancelable switch window: %w", err)
		}
	}
	m.addJobProgress(nil, serviceID, jobID, "switch", 85, message, "info")
	return nil
}

func (m *Manager) GetJobProgress(serviceID, jobID string) []ProgressEntry {
	if jobID == "" {
		return m.GetProgress(serviceID)
	}
	m.mu.RLock()
	entries := m.progress[jobID]
	m.mu.RUnlock()
	if len(entries) > 0 {
		result := make([]ProgressEntry, len(entries))
		copy(result, entries)
		return result
	}

	rows, err := m.db.Query(
		"SELECT step, message, level, created_at FROM deploy_logs WHERE service_id = ? AND job_id = ? ORDER BY id ASC",
		serviceID, jobID,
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
