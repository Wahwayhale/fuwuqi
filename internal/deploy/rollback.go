package deploy

import (
	"context"
	"fmt"

	"github.com/homeserv/homeserv/internal/jobs"
)

// RollbackJob validates an immutable revision before replacing the active service
// container. The caller must serialize it with deployments using deploy:<serviceID>.
func (m *Manager) RollbackJob(
	ctx context.Context,
	jobManager *jobs.Manager,
	jobID, serviceID, revisionID string,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.addJobProgress(jobManager, serviceID, jobID, "rollback", 5, "Preparing revision rollback", "info")

	target, err := m.GetRevision(serviceID, revisionID)
	if err != nil {
		return fmt.Errorf("load rollback revision: %w", err)
	}
	if err := validateRollbackTarget(target); err != nil {
		return err
	}
	current, err := m.activeRevision(serviceID)
	if err != nil {
		return err
	}
	if current == nil {
		return fmt.Errorf("rollback requires an active deployment revision")
	}
	if current.ID == target.ID {
		return ErrRevisionAlreadyActive
	}

	targetConfig, err := decodeRevisionConfig(target.ConfigJSON)
	if err != nil {
		return fmt.Errorf("load rollback configuration: %w", err)
	}
	previous, err := m.loadServiceDeploymentState(serviceID)
	if err != nil {
		return err
	}
	exists, err := m.container.ImageExistsContext(ctx, target.ImageTag)
	if err != nil {
		return fmt.Errorf("inspect rollback image %s: %w", target.ImageTag, err)
	}
	if !exists {
		return fmt.Errorf("rollback image %s is unavailable", target.ImageTag)
	}

	healthMessage, err := m.validateCandidate(ctx, jobManager, jobID, *target, targetConfig, false)
	if err != nil {
		return fmt.Errorf("validate rollback candidate: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Re-read both records immediately before the non-cancellable switch window.
	// The jobs lock is the primary serializer; these checks also protect direct callers.
	target, err = m.GetRevision(serviceID, revisionID)
	if err != nil {
		return fmt.Errorf("recheck rollback revision: %w", err)
	}
	if err := validateRollbackTarget(target); err != nil {
		return err
	}
	latestActive, err := m.activeRevision(serviceID)
	if err != nil {
		return err
	}
	if latestActive == nil || latestActive.ID != current.ID {
		return fmt.Errorf("active deployment revision changed during rollback validation")
	}
	targetConfig, err = decodeRevisionConfig(target.ConfigJSON)
	if err != nil {
		return fmt.Errorf("reload rollback configuration: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target.HealthMessage = healthMessage
	runtimeTarget := *target
	runtimeTarget.JobID = jobID

	if err := m.enterCriticalSwitch(ctx, jobManager, serviceID, jobID, "正在切换到选定版本"); err != nil {
		return err
	}
	containerID, oldUnavailable, switchErr := m.switchToRevision(runtimeTarget, targetConfig, previous)
	if switchErr != nil {
		if !oldUnavailable {
			if _, statusErr := m.db.Exec(
				"UPDATE services SET status=?, updated_at=datetime('now') WHERE id=?",
				previous.Status, serviceID,
			); statusErr != nil {
				switchErr = fmt.Errorf("%w; restore service status: %v", switchErr, statusErr)
			}
			return fmt.Errorf("switch rollback revision: %w", switchErr)
		}
		if restoreErr := m.restoreRollbackActive(current, previous.Status, jobID); restoreErr != nil {
			_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", serviceID)
			return fmt.Errorf("switch rollback revision: %w; restore active revision: %v", switchErr, restoreErr)
		}
		m.addJobProgress(jobManager, serviceID, jobID, "restore", 95, "Rollback failed; active revision restored", "warn")
		return fmt.Errorf("switch rollback revision: %w", switchErr)
	}

	if err := m.activateRevision(runtimeTarget, containerID, &targetConfig); err != nil {
		if restoreErr := m.restoreRollbackActive(current, previous.Status, jobID); restoreErr != nil {
			_, _ = m.db.Exec("UPDATE services SET status='error', updated_at=datetime('now') WHERE id=?", serviceID)
			return fmt.Errorf("activate rollback revision: %w; restore active revision: %v", err, restoreErr)
		}
		return fmt.Errorf("activate rollback revision: %w", err)
	}

	if err := m.pruneRevisions(serviceID, 5); err != nil {
		m.addJobProgress(jobManager, serviceID, jobID, "cleanup", 95, "Revision cleanup deferred: "+err.Error(), "warn")
	}
	m.addJobProgress(jobManager, serviceID, jobID, "done", 100, fmt.Sprintf("Revision %s is active", target.ID), "success")
	return nil
}

func validateRollbackTarget(revision *Revision) error {
	if revision == nil {
		return ErrRevisionNotFound
	}
	if revision.State == RevisionActive {
		return ErrRevisionAlreadyActive
	}
	if revision.State != RevisionSuperseded {
		return fmt.Errorf("%w: current state is %s", ErrRevisionNotRollbackable, revision.State)
	}
	return nil
}

func (m *Manager) restoreRollbackActive(current *Revision, previousStatus, jobID string) error {
	restoredID, restoredStatus, err := m.restoreRevision(current, previousStatus, jobID)
	if err != nil {
		return err
	}

	config, err := decodeRevisionConfig(current.ConfigJSON)
	if err != nil {
		return err
	}
	restored := *current
	restored.HealthMessage = "Automatically restored after a failed rollback"
	if err := m.activateRevision(restored, restoredID, &config); err != nil {
		return err
	}
	if restoredStatus == "stopped" {
		if _, err := m.db.Exec(
			"UPDATE services SET status='stopped', updated_at=datetime('now') WHERE id=?",
			current.ServiceID,
		); err != nil {
			return fmt.Errorf("restore stopped service status: %w", err)
		}
	}
	return nil
}
