package deploy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/healthcheck"
	"github.com/homeserv/homeserv/internal/securestore"
)

const (
	defaultSwitchTimeout = 2 * time.Minute

	RevisionBuilding   = "building"
	RevisionCandidate  = "candidate"
	RevisionActive     = "active"
	RevisionSuperseded = "superseded"
	RevisionFailed     = "failed"
)

var (
	ErrRevisionNotFound        = errors.New("deployment revision not found")
	ErrRevisionAlreadyActive   = errors.New("deployment revision is already active")
	ErrRevisionNotRollbackable = errors.New("deployment revision cannot be rolled back")
)

type Revision struct {
	ID            string  `json:"id"`
	ServiceID     string  `json:"service_id"`
	JobID         string  `json:"job_id"`
	ImageTag      string  `json:"image_tag"`
	SourceCommit  string  `json:"source_commit"`
	State         string  `json:"state"`
	HealthMessage string  `json:"health_message"`
	CreatedAt     string  `json:"created_at"`
	ActivatedAt   *string `json:"activated_at"`
	ConfigJSON    string  `json:"-"`
}

type revisionConfig struct {
	ProjectType    string             `json:"project_type"`
	RuntimeVersion string             `json:"runtime_version"`
	MemoryMB       int                `json:"memory_mb"`
	DiskGB         int                `json:"disk_gb"`
	CPULimit       float64            `json:"cpu_limit"`
	Port           int                `json:"port"`
	ProjectSource  string             `json:"project_source"`
	ProjectPath    string             `json:"project_path"`
	GitURL         string             `json:"git_url"`
	GitBranch      string             `json:"git_branch"`
	EnvVars        []revisionEnv      `json:"env_vars"`
	Network        string             `json:"network"`
	HealthCheck    healthcheck.Config `json:"health_check"`
}

type revisionEnv struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	IsSecret bool   `json:"is_secret"`
}

func newRevisionConfig(spec Spec, envVars []revisionEnv) revisionConfig {
	envCopy := make([]revisionEnv, len(envVars))
	copy(envCopy, envVars)
	return revisionConfig{
		ProjectType:    spec.ProjectType,
		RuntimeVersion: spec.RuntimeVersion,
		MemoryMB:       spec.MemoryMB,
		DiskGB:         spec.DiskGB,
		CPULimit:       spec.CPULimit,
		Port:           spec.Port,
		ProjectSource:  spec.ProjectSource,
		ProjectPath:    spec.ProjectPath,
		GitURL:         spec.GitURL,
		GitBranch:      spec.GitBranch,
		EnvVars:        envCopy,
		Network:        "homeserv_internal",
		HealthCheck:    healthcheck.Normalize(spec.HealthCheck),
	}
}

func (c revisionConfig) marshal() (string, error) {
	encoded, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode revision configuration: %w", err)
	}
	return string(encoded), nil
}

func decodeRevisionConfig(raw string) (revisionConfig, error) {
	var config revisionConfig
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return config, fmt.Errorf("decode revision configuration: %w", err)
	}
	if config.Port <= 0 || config.MemoryMB <= 0 || config.CPULimit <= 0 {
		return config, fmt.Errorf("revision configuration is incomplete")
	}
	if config.Network == "" {
		config.Network = "homeserv_internal"
	}
	if config.EnvVars == nil {
		config.EnvVars = []revisionEnv{}
	}
	config.HealthCheck = healthcheck.Normalize(config.HealthCheck)
	if err := healthcheck.Validate(config.HealthCheck); err != nil {
		return config, fmt.Errorf("revision health check is invalid: %w", err)
	}
	return config, nil
}

func (c revisionConfig) createOpts(
	protector *securestore.Protector,
	name, imageTag, serviceID, revisionID, jobID string,
	randomPort bool,
) (container.CreateOpts, error) {
	envVars := make(map[string]string, len(c.EnvVars))
	for _, item := range c.EnvVars {
		value := item.Value
		if item.IsSecret {
			var err error
			value, err = protector.Decrypt("env", value)
			if err != nil {
				return container.CreateOpts{}, fmt.Errorf("decrypt environment variable %s: %w", item.Key, err)
			}
		}
		envVars[item.Key] = value
	}
	return container.CreateOpts{
		Name:              name,
		Image:             imageTag,
		Port:              c.Port,
		MemoryMB:          c.MemoryMB,
		DiskGB:            c.DiskGB,
		CPULimit:          c.CPULimit,
		EnvVars:           envVars,
		Network:           c.Network,
		PublishRandomPort: randomPort,
		Labels: map[string]string{
			"homeserv.managed":     "true",
			"homeserv.service_id":  serviceID,
			"homeserv.revision_id": revisionID,
			"homeserv.job_id":      jobID,
		},
	}, nil
}

// ProtectStoredRevisionSecrets rewrites legacy plaintext revision snapshots.
func (m *Manager) ProtectStoredRevisionSecrets() error {
	if m.secrets == nil {
		return nil
	}
	rows, err := m.db.Query("SELECT id, config_json FROM deployment_revisions")
	if err != nil {
		return fmt.Errorf("list revision secrets: %w", err)
	}
	type update struct {
		id     string
		config string
	}
	updates := make([]update, 0)
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("scan revision secrets: %w", err)
		}
		var config revisionConfig
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			rows.Close()
			return fmt.Errorf("decode revision %s secrets: %w", id, err)
		}
		changed := false
		for index := range config.EnvVars {
			item := &config.EnvVars[index]
			if !item.IsSecret || securestore.IsEncrypted(item.Value) {
				continue
			}
			item.Value, err = m.secrets.Encrypt("env", item.Value)
			if err != nil {
				rows.Close()
				return fmt.Errorf("encrypt revision %s secret: %w", id, err)
			}
			changed = true
		}
		if changed {
			encoded, err := json.Marshal(config)
			if err != nil {
				rows.Close()
				return fmt.Errorf("encode revision %s secrets: %w", id, err)
			}
			updates = append(updates, update{id: id, config: string(encoded)})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("list revision secrets: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close revision secrets: %w", err)
	}

	tx, err := m.db.Begin()
	if err != nil {
		return fmt.Errorf("begin revision secret migration: %w", err)
	}
	defer tx.Rollback()
	for _, item := range updates {
		if _, err := tx.Exec("UPDATE deployment_revisions SET config_json = ? WHERE id = ?", item.config, item.id); err != nil {
			return fmt.Errorf("update revision %s secrets: %w", item.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revision secret migration: %w", err)
	}
	return nil
}

func (m *Manager) ListRevisions(serviceID string, limit int) ([]Revision, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := m.db.Query(`SELECT id, service_id, job_id, image_tag, source_commit,
		state, health_message, created_at, activated_at, config_json
		FROM deployment_revisions WHERE service_id = ?
		ORDER BY created_at DESC, id DESC LIMIT ?`, serviceID, limit)
	if err != nil {
		return nil, fmt.Errorf("list deployment revisions: %w", err)
	}
	defer rows.Close()

	revisions := make([]Revision, 0)
	for rows.Next() {
		revision, err := scanRevision(rows)
		if err != nil {
			return nil, fmt.Errorf("scan deployment revision: %w", err)
		}
		revisions = append(revisions, *revision)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list deployment revisions: %w", err)
	}
	return revisions, nil
}

func (m *Manager) GetRevision(serviceID, revisionID string) (*Revision, error) {
	revision, err := scanRevision(m.db.QueryRow(`SELECT id, service_id, job_id, image_tag, source_commit,
		state, health_message, created_at, activated_at, config_json
		FROM deployment_revisions WHERE service_id = ? AND id = ?`, serviceID, revisionID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRevisionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get deployment revision: %w", err)
	}
	return revision, nil
}

func (m *Manager) activeRevision(serviceID string) (*Revision, error) {
	revision, err := scanRevision(m.db.QueryRow(`SELECT id, service_id, job_id, image_tag, source_commit,
		state, health_message, created_at, activated_at, config_json
		FROM deployment_revisions WHERE service_id = ? AND state = 'active'`, serviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get active deployment revision: %w", err)
	}
	return revision, nil
}

func (m *Manager) insertRevision(revision Revision) error {
	_, err := m.db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, job_id, image_tag, source_commit, config_json, state, health_message)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		revision.ID, revision.ServiceID, revision.JobID, revision.ImageTag,
		revision.SourceCommit, revision.ConfigJSON, revision.State, revision.HealthMessage,
	)
	if err != nil {
		return fmt.Errorf("insert deployment revision: %w", err)
	}
	return nil
}

func (m *Manager) updateRevision(revisionID, state, healthMessage string) error {
	result, err := m.db.Exec(`UPDATE deployment_revisions
		SET state = ?, health_message = ? WHERE id = ?`, state, healthMessage, revisionID)
	if err != nil {
		return fmt.Errorf("update deployment revision: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update deployment revision: %w", err)
	}
	if affected == 0 {
		return ErrRevisionNotFound
	}
	return nil
}

func (m *Manager) activateRevision(revision Revision, containerID string, restoredConfig *revisionConfig) error {
	tx, err := m.db.Begin()
	if err != nil {
		return fmt.Errorf("begin revision activation: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`UPDATE deployment_revisions SET state = ?
		WHERE service_id = ? AND state = ? AND id != ?`,
		RevisionSuperseded, revision.ServiceID, RevisionActive, revision.ID,
	); err != nil {
		return fmt.Errorf("supersede previous revision: %w", err)
	}
	result, err := tx.Exec(`UPDATE deployment_revisions
		SET state = ?, health_message = ?, activated_at = datetime('now')
		WHERE service_id = ? AND id = ?`,
		RevisionActive, revision.HealthMessage, revision.ServiceID, revision.ID,
	)
	if err != nil {
		return fmt.Errorf("activate deployment revision: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("activate deployment revision: %w", err)
	}
	if affected == 0 {
		return ErrRevisionNotFound
	}
	if _, err := tx.Exec(`UPDATE services SET container_id = ?, image_id = ?, status = 'running',
		restart_count = 0, updated_at = datetime('now') WHERE id = ?`,
		containerID, revision.ImageTag, revision.ServiceID,
	); err != nil {
		return fmt.Errorf("save active service revision: %w", err)
	}
	if restoredConfig != nil {
		if _, err := tx.Exec(`UPDATE services SET project_type = ?, runtime_version = ?, port = ?,
			memory_limit_mb = ?, disk_limit_gb = ?, cpu_limit = ?, project_source = ?,
			project_path = ?, git_url = ?, git_branch = ?, health_check_type = ?,
			health_check_path = ?, health_check_expected_status = ?, health_check_timeout_seconds = ?,
			health_check_interval_seconds = ?, health_check_failure_threshold = ?,
			updated_at = datetime('now') WHERE id = ?`,
			restoredConfig.ProjectType, restoredConfig.RuntimeVersion, restoredConfig.Port,
			restoredConfig.MemoryMB, restoredConfig.DiskGB, restoredConfig.CPULimit,
			restoredConfig.ProjectSource, restoredConfig.ProjectPath, restoredConfig.GitURL,
			restoredConfig.GitBranch, restoredConfig.HealthCheck.Type,
			restoredConfig.HealthCheck.Path, restoredConfig.HealthCheck.ExpectedStatus,
			restoredConfig.HealthCheck.TimeoutSeconds, restoredConfig.HealthCheck.IntervalSeconds,
			restoredConfig.HealthCheck.FailureThreshold, revision.ServiceID,
		); err != nil {
			return fmt.Errorf("restore service revision configuration: %w", err)
		}
		if _, err := tx.Exec("DELETE FROM environment_variables WHERE service_id = ?", revision.ServiceID); err != nil {
			return fmt.Errorf("clear current revision environment: %w", err)
		}
		for index, item := range restoredConfig.EnvVars {
			isSecret := 0
			if item.IsSecret {
				isSecret = 1
			}
			if _, err := tx.Exec(`INSERT INTO environment_variables (id, service_id, key, value, is_secret)
				VALUES (?, ?, ?, ?, ?)`,
				fmt.Sprintf("%s-env-%d", revision.ID, index), revision.ServiceID,
				item.Key, item.Value, isSecret,
			); err != nil {
				return fmt.Errorf("restore revision environment: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revision activation: %w", err)
	}
	return nil
}

func (m *Manager) loadRevisionEnvironment(serviceID string) ([]revisionEnv, error) {
	rows, err := m.db.Query(`SELECT key, value, is_secret FROM environment_variables
		WHERE service_id = ? ORDER BY key, id`, serviceID)
	if err != nil {
		return nil, fmt.Errorf("load revision environment: %w", err)
	}
	defer rows.Close()

	items := make([]revisionEnv, 0)
	for rows.Next() {
		var item revisionEnv
		var isSecret int
		if err := rows.Scan(&item.Key, &item.Value, &isSecret); err != nil {
			return nil, fmt.Errorf("scan revision environment: %w", err)
		}
		item.IsSecret = isSecret != 0
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load revision environment: %w", err)
	}
	return items, nil
}

func (m *Manager) updateRevisionHealth(revisionID, healthMessage string) error {
	result, err := m.db.Exec(`UPDATE deployment_revisions SET health_message = ? WHERE id = ?`, healthMessage, revisionID)
	if err != nil {
		return fmt.Errorf("update revision health: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update revision health: %w", err)
	}
	if affected == 0 {
		return ErrRevisionNotFound
	}
	return nil
}

func (m *Manager) ensureLegacyRevision(
	ctx context.Context, serviceID, jobID, sourceImage, configJSON string,
) (*Revision, error) {
	active, err := m.activeRevision(serviceID)
	if err != nil || active != nil {
		return active, err
	}
	sourceImage = strings.TrimSpace(sourceImage)
	if sourceImage == "" {
		return nil, nil
	}
	id := "legacy-" + shortID(jobID)
	imageTag := legacyRevisionImageTag(serviceID, jobID)
	if err := m.container.TagImageContext(ctx, sourceImage, imageTag); err != nil {
		return nil, fmt.Errorf("preserve legacy deployment image %s as %s: %w", sourceImage, imageTag, err)
	}
	cleanupImage := func() error {
		cleanupCtx, cancel := backgroundCleanupContext()
		defer cancel()
		return m.container.RemoveImageContext(cleanupCtx, imageTag)
	}
	exists, err := m.container.ImageExistsContext(ctx, imageTag)
	if err != nil {
		cleanupErr := cleanupImage()
		return nil, errors.Join(
			fmt.Errorf("verify preserved legacy image %s: %w", imageTag, err),
			cleanupErr,
		)
	}
	if !exists {
		cleanupErr := cleanupImage()
		return nil, errors.Join(
			fmt.Errorf("preserved legacy image %s is unavailable", imageTag),
			cleanupErr,
		)
	}
	revision := Revision{
		ID:            id,
		ServiceID:     serviceID,
		JobID:         jobID,
		ImageTag:      imageTag,
		ConfigJSON:    configJSON,
		State:         RevisionActive,
		HealthMessage: "Imported from the pre-revision deployment",
	}
	_, err = m.db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, job_id, image_tag, config_json, state, health_message, activated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, datetime('now'))`,
		revision.ID, revision.ServiceID, revision.JobID, revision.ImageTag,
		revision.ConfigJSON, revision.State, revision.HealthMessage,
	)
	if err != nil {
		cleanupErr := cleanupImage()
		return nil, errors.Join(
			fmt.Errorf("insert legacy deployment revision: %w", err),
			cleanupErr,
		)
	}
	return &revision, nil
}

func (m *Manager) pruneRevisions(serviceID string, retain int) error {
	if retain < 0 {
		return fmt.Errorf("revision retention must not be negative")
	}
	ctx, cancel := backgroundCleanupContext()
	defer cancel()

	rows, err := m.db.QueryContext(ctx, `SELECT id, image_tag, state
		FROM deployment_revisions WHERE service_id = ?
		ORDER BY created_at DESC, id DESC LIMIT -1 OFFSET ?`, serviceID, retain)
	if err != nil {
		return fmt.Errorf("list stale deployment revisions: %w", err)
	}
	type staleRevision struct {
		id       string
		imageTag string
	}
	stale := make([]staleRevision, 0)
	for rows.Next() {
		var revision staleRevision
		var state string
		if err := rows.Scan(&revision.id, &revision.imageTag, &state); err != nil {
			rows.Close()
			return fmt.Errorf("scan stale deployment revision: %w", err)
		}
		if state == RevisionSuperseded || state == RevisionFailed {
			stale = append(stale, revision)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("list stale deployment revisions: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close stale deployment revisions: %w", err)
	}

	var cleanupErrors []error
	for _, revision := range stale {
		exists, err := m.container.ImageExistsContext(ctx, revision.imageTag)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("inspect stale revision image %s: %w", revision.imageTag, err))
			continue
		}
		if exists {
			if err := m.container.RemoveImageContext(ctx, revision.imageTag); err != nil {
				stillExists, inspectErr := m.container.ImageExistsContext(ctx, revision.imageTag)
				if inspectErr != nil {
					cleanupErrors = append(cleanupErrors, fmt.Errorf(
						"remove stale revision image %s: %w; verify removal: %v",
						revision.imageTag, err, inspectErr,
					))
					continue
				}
				if stillExists {
					cleanupErrors = append(cleanupErrors, fmt.Errorf("remove stale revision image %s: %w", revision.imageTag, err))
					continue
				}
			}
		}

		result, err := m.db.ExecContext(ctx, `DELETE FROM deployment_revisions
			WHERE service_id = ? AND id = ? AND state IN (?, ?)`,
			serviceID, revision.id, RevisionSuperseded, RevisionFailed,
		)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("delete stale deployment revision %s: %w", revision.id, err))
			continue
		}
		affected, err := result.RowsAffected()
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("confirm stale deployment revision deletion %s: %w", revision.id, err))
			continue
		}
		if affected == 0 {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("stale deployment revision %s changed state before deletion", revision.id))
		}
	}
	return errors.Join(cleanupErrors...)
}

func shortID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if len(id) > 12 {
		id = id[:12]
	}
	if id == "" {
		return "unknown"
	}
	return id
}

type revisionScanner interface {
	Scan(dest ...any) error
}

func scanRevision(scanner revisionScanner) (*Revision, error) {
	var revision Revision
	var activatedAt sql.NullString
	if err := scanner.Scan(
		&revision.ID, &revision.ServiceID, &revision.JobID, &revision.ImageTag,
		&revision.SourceCommit, &revision.State, &revision.HealthMessage,
		&revision.CreatedAt, &activatedAt, &revision.ConfigJSON,
	); err != nil {
		return nil, err
	}
	if activatedAt.Valid {
		revision.ActivatedAt = &activatedAt.String
	}
	return &revision, nil
}

func revisionImageTag(serviceID, jobID string) string {
	return fmt.Sprintf("homeserv_%s:rev-%s", serviceID, shortID(jobID))
}

func legacyRevisionImageTag(serviceID, jobID string) string {
	return fmt.Sprintf("homeserv_%s:legacy-%s", serviceID, shortID(jobID))
}

func revisionID(jobID string) string {
	return "rev-" + shortID(jobID)
}

func backgroundCleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*defaultSwitchTimeout)
}
