package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/jobs"
)

func TestListServiceRevisionsRouteLimitsAndRedactsConfig(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertRevisionAPIService(t, db, "svc-revisions")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-01", "failed", `{"secret":"do-not-expose"}`, "2026-01-01 00:00:01")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-02", "superseded", `{"secret":"do-not-expose"}`, "2026-01-01 00:00:02")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-03", "active", `{"secret":"do-not-expose"}`, "2026-01-01 00:00:03")

	res := performRevisionAPIRequest(t, server, http.MethodGet, "/api/v1/services/svc-revisions/revisions?limit=2")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "config_json") || strings.Contains(res.Body.String(), "do-not-expose") {
		t.Fatalf("response exposed revision configuration: %s", res.Body.String())
	}

	var envelope struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data) != 2 {
		t.Fatalf("revision count = %d, want 2", len(envelope.Data))
	}
	if envelope.Data[0].ID != "rev-03" || envelope.Data[1].ID != "rev-02" {
		t.Fatalf("revision order = %q, %q", envelope.Data[0].ID, envelope.Data[1].ID)
	}
}

func TestListServiceRevisionsRejectsMissingServiceAndInvalidLimit(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertRevisionAPIService(t, db, "svc-revisions")

	res := performRevisionAPIRequest(t, server, http.MethodGet, "/api/v1/services/missing/revisions")
	if res.Code != http.StatusNotFound {
		t.Fatalf("missing service status = %d, want 404; body=%s", res.Code, res.Body.String())
	}
	res = performRevisionAPIRequest(t, server, http.MethodGet, "/api/v1/services/svc-revisions/revisions?limit=invalid")
	if res.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status = %d, want 400; body=%s", res.Code, res.Body.String())
	}
}

func TestRollbackRevisionRejectsMissingAndNonRollbackableTargets(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertRevisionAPIService(t, db, "svc-revisions")
	insertRevisionAPIService(t, db, "svc-other")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-active", "active", `{}`, "2026-01-01 00:00:03")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-empty-image", "superseded", `{}`, "2026-01-01 00:00:01")
	if _, err := db.Exec("UPDATE deployment_revisions SET image_tag = '' WHERE id = 'rev-empty-image'"); err != nil {
		t.Fatal(err)
	}
	insertRevisionAPIRevision(t, db, "svc-other", "rev-other", "superseded", `{}`, "2026-01-01 00:00:02")

	tests := []struct {
		name string
		path string
		want int
	}{
		{name: "missing service", path: "/api/v1/services/missing/revisions/rev-active/rollback", want: http.StatusNotFound},
		{name: "revision belongs to another service", path: "/api/v1/services/svc-revisions/revisions/rev-other/rollback", want: http.StatusNotFound},
		{name: "active revision", path: "/api/v1/services/svc-revisions/revisions/rev-active/rollback", want: http.StatusConflict},
		{name: "revision image is unavailable", path: "/api/v1/services/svc-revisions/revisions/rev-empty-image/rollback", want: http.StatusConflict},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			res := performRevisionAPIRequest(t, server, http.MethodPost, test.path)
			if res.Code != test.want {
				t.Fatalf("status = %d, want %d; body=%s", res.Code, test.want, res.Body.String())
			}
		})
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE type = 'rollback'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rollback jobs = %d, want 0", count)
	}
}

func TestRollbackRevisionReturnsConflictWhenDeployLockIsHeld(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertRevisionAPIService(t, db, "svc-revisions")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-old", "superseded", `{}`, "2026-01-01 00:00:01")
	if _, err := server.jobs.Create(context.Background(), jobs.CreateInput{
		ID:       "active-deploy",
		Type:     "deploy",
		TargetID: "svc-revisions",
		LockKey:  "deploy:svc-revisions",
	}); err != nil {
		t.Fatal(err)
	}

	res := performRevisionAPIRequest(t, server, http.MethodPost, "/api/v1/services/svc-revisions/revisions/rev-old/rollback")
	if res.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", res.Code, res.Body.String())
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE type = 'rollback'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rollback jobs = %d, want 0", count)
	}
}

func TestRollbackRevisionCreatesAndRunsPersistentJob(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertRevisionAPIService(t, db, "svc-revisions")
	insertRevisionAPIRevision(t, db, "svc-revisions", "rev-old", "superseded", `{}`, "2026-01-01 00:00:01")

	type rollbackCall struct {
		jobID      string
		serviceID  string
		revisionID string
	}
	calls := make(chan rollbackCall, 1)
	server.rollbackJob = func(_ context.Context, _ *jobs.Manager, jobID, serviceID, revisionID string) error {
		calls <- rollbackCall{jobID: jobID, serviceID: serviceID, revisionID: revisionID}
		return nil
	}

	res := performRevisionAPIRequest(t, server, http.MethodPost, "/api/v1/services/svc-revisions/revisions/rev-old/rollback")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	var envelope struct {
		Data struct {
			JobID  string     `json:"job_id"`
			Status jobs.State `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.JobID == "" || envelope.Data.Status != jobs.StateRunning {
		t.Fatalf("response job = %+v, want non-empty running job", envelope.Data)
	}

	select {
	case call := <-calls:
		if call.jobID != envelope.Data.JobID || call.serviceID != "svc-revisions" || call.revisionID != "rev-old" {
			t.Fatalf("rollback call = %+v", call)
		}
	case <-time.After(time.Second):
		t.Fatal("rollback worker was not called")
	}

	deadline := time.Now().Add(time.Second)
	var job *jobs.Job
	for time.Now().Before(deadline) {
		var err error
		job, err = server.jobs.Get(context.Background(), envelope.Data.JobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.State == jobs.StateSucceeded {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job == nil || job.State != jobs.StateSucceeded {
		t.Fatalf("job state = %v, want succeeded", job)
	}
	if job.Type != "rollback" || job.TargetID != "svc-revisions" || job.LockKey != "deploy:svc-revisions" {
		t.Fatalf("persisted job = %+v", job)
	}
}

func TestParseRevisionLimit(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "", want: defaultRevisionLimit},
		{raw: "5", want: 5},
		{raw: "101", want: maxRevisionLimit},
		{raw: "0", wantErr: true},
		{raw: "invalid", wantErr: true},
	}
	for _, test := range tests {
		got, err := parseRevisionLimit(test.raw)
		if (err != nil) != test.wantErr {
			t.Fatalf("parseRevisionLimit(%q) error = %v, wantErr %v", test.raw, err, test.wantErr)
		}
		if err == nil && got != test.want {
			t.Fatalf("parseRevisionLimit(%q) = %d, want %d", test.raw, got, test.want)
		}
	}
}

func performRevisionAPIRequest(t *testing.T, server *Server, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	token, err := server.generateToken("admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	return res
}

func insertRevisionAPIService(t *testing.T, db *database.DB, id string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb,
		disk_limit_gb, cpu_limit, project_source, project_path)
		VALUES (?, ?, 'nodejs', '20', 'running', 3000, 512, 5, 1.0, 'upload', ?)`,
		id, id, "C:\\projects\\"+id)
	if err != nil {
		t.Fatal(err)
	}
}

func insertRevisionAPIRevision(
	t *testing.T,
	db *database.DB,
	serviceID, revisionID, state, configJSON, createdAt string,
) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, job_id, image_tag, source_commit, config_json, state,
		health_message, created_at, activated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'healthy', ?,
			CASE WHEN ? = 'active' THEN ? ELSE NULL END)`,
		revisionID, serviceID, "job-"+revisionID, "image:"+revisionID,
		"commit-"+revisionID, configJSON, state, createdAt, state, createdAt)
	if err != nil {
		t.Fatal(err)
	}
}
