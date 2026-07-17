package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/jobs"
)

// --- Background Jobs ---

func (s *Server) listJobs(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			fail(c, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if parsed > 100 {
			parsed = 100
		}
		limit = parsed
	}

	options := jobs.ListOptions{
		Limit:    limit,
		Type:     strings.TrimSpace(c.Query("type")),
		TargetID: strings.TrimSpace(c.Query("target_id")),
	}
	if raw := c.Query("active"); raw != "" {
		active, err := strconv.ParseBool(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "active must be true or false")
			return
		}
		options.Active = &active
	}

	items, err := s.jobs.List(c.Request.Context(), options)
	if err != nil {
		fail(c, http.StatusInternalServerError, "list jobs failed: "+err.Error())
		return
	}
	activeCount, err := s.jobs.CountActive(c.Request.Context())
	if err != nil {
		fail(c, http.StatusInternalServerError, "count active jobs failed: "+err.Error())
		return
	}
	ok(c, gin.H{"items": items, "active_count": activeCount})
}

func (s *Server) getJob(c *gin.Context) {
	job, err := s.jobs.Get(c.Request.Context(), c.Param("jobId"))
	if errors.Is(err, jobs.ErrNotFound) {
		fail(c, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "get job failed: "+err.Error())
		return
	}
	ok(c, job)
}

func (s *Server) cancelJob(c *gin.Context) {
	job, err := s.jobs.Cancel(c.Request.Context(), c.Param("jobId"))
	if errors.Is(err, jobs.ErrNotFound) {
		fail(c, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, jobs.ErrInvalidTransition) {
		fail(c, http.StatusConflict, "job can no longer be canceled")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "cancel job failed: "+err.Error())
		return
	}
	ok(c, job)
}
