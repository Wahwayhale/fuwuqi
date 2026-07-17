package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/deploy"
	"github.com/homeserv/homeserv/internal/jobs"
)

const (
	defaultRevisionLimit = 20
	maxRevisionLimit     = 100
)

func (s *Server) listServiceRevisions(c *gin.Context) {
	serviceID := strings.TrimSpace(c.Param("id"))
	exists, err := s.serviceExists(c.Request.Context(), serviceID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "check service failed: "+err.Error())
		return
	}
	if !exists {
		fail(c, http.StatusNotFound, "service not found")
		return
	}

	limit, err := parseRevisionLimit(c.Query("limit"))
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	revisions, err := s.deploy.ListRevisions(serviceID, limit)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list deployment revisions failed: "+err.Error())
		return
	}
	ok(c, revisions)
}

func (s *Server) rollbackServiceRevision(c *gin.Context) {
	serviceID := strings.TrimSpace(c.Param("id"))
	revisionID := strings.TrimSpace(c.Param("revisionId"))
	exists, err := s.serviceExists(c.Request.Context(), serviceID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "check service failed: "+err.Error())
		return
	}
	if !exists {
		fail(c, http.StatusNotFound, "service not found")
		return
	}

	revision, err := s.deploy.GetRevision(serviceID, revisionID)
	if errors.Is(err, deploy.ErrRevisionNotFound) {
		fail(c, http.StatusNotFound, "deployment revision not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "get deployment revision failed: "+err.Error())
		return
	}
	if revision.State != deploy.RevisionSuperseded {
		fail(c, http.StatusConflict, "deployment revision cannot be rolled back from state "+revision.State)
		return
	}
	if strings.TrimSpace(revision.ImageTag) == "" {
		fail(c, http.StatusConflict, "deployment revision has no rollback image")
		return
	}

	job, err := s.enqueueRollback(c.Request.Context(), serviceID, revisionID)
	if errors.Is(err, jobs.ErrActiveJob) {
		fail(c, http.StatusConflict, "service deployment is in progress")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "create rollback job failed: "+err.Error())
		return
	}
	ok(c, gin.H{"job_id": job.ID, "status": job.State})
}

func (s *Server) enqueueRollback(ctx context.Context, serviceID, revisionID string) (*jobs.Job, error) {
	job, err := s.jobs.Create(ctx, jobs.CreateInput{
		Type:     "rollback",
		TargetID: serviceID,
		Stage:    "queued",
		Message:  "Rollback queued",
		LockKey:  "deploy:" + serviceID,
	})
	if err != nil {
		return nil, err
	}
	if err := s.jobs.Start(context.Background(), job.ID); err != nil {
		_, _ = s.jobs.Cancel(context.Background(), job.ID)
		return nil, err
	}
	started, err := s.jobs.Get(context.Background(), job.ID)
	if err != nil {
		return nil, err
	}

	go func() {
		_ = s.jobs.Execute(context.Background(), job.ID, "Rollback completed", func(jobCtx context.Context) error {
			return s.rollbackJob(jobCtx, s.jobs, job.ID, serviceID, revisionID)
		})
	}()
	return started, nil
}

func (s *Server) serviceExists(ctx context.Context, serviceID string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, "SELECT 1 FROM services WHERE id = ?", serviceID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func parseRevisionLimit(raw string) (int, error) {
	if raw == "" {
		return defaultRevisionLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		return 0, errors.New("limit must be a positive integer")
	}
	if limit > maxRevisionLimit {
		limit = maxRevisionLimit
	}
	return limit, nil
}
