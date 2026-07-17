package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/jobs"
	"github.com/homeserv/homeserv/internal/wsl"
)

func TestJobAPIExposesCriticalStateAndRejectsCancellation(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	job, err := server.jobs.Create(context.Background(), jobs.CreateInput{
		ID:   "critical-job",
		Type: "deploy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.jobs.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if err := server.jobs.EnterCritical(context.Background(), job.ID, "switch", 90, "switching"); err != nil {
		t.Fatal(err)
	}

	res := performJobAPIRequest(t, server, http.MethodGet, "/api/v1/jobs/"+job.ID)
	if res.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200; body=%s", res.Code, res.Body.String())
	}
	var envelope struct {
		Data jobs.Job `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.Cancelable || envelope.Data.Stage != "switch" || envelope.Data.Progress != 90 {
		t.Fatalf("critical job response = %+v", envelope.Data)
	}

	res = performJobAPIRequest(t, server, http.MethodPost, "/api/v1/jobs/"+job.ID+"/cancel")
	if res.Code != http.StatusConflict {
		t.Fatalf("cancel status = %d, want 409; body=%s", res.Code, res.Body.String())
	}
}

func TestNewServerInterruptsStaleDeploymentJobs(t *testing.T) {
	t.Parallel()
	db, err := database.Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path)
		VALUES ('svc-job', 'svc-job', 'nodejs', '20', 'deploying', 3000, 512, 5, 1.0, 'upload', 'C:\\project')`)
	if err != nil {
		t.Fatal(err)
	}
	jobManager := jobs.NewManager(db)
	job, err := jobManager.Create(context.Background(), jobs.CreateInput{
		ID:       "stale-job",
		Type:     "deploy",
		TargetID: "svc-job",
		LockKey:  "deploy:svc-job",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobManager.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := NewServer(db, wsl.NewManager(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	interrupted, err := jobManager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if interrupted.State != jobs.StateInterrupted {
		t.Fatalf("job state = %s, want interrupted", interrupted.State)
	}
	var serviceStatus string
	if err := db.QueryRow("SELECT status FROM services WHERE id = 'svc-job'").Scan(&serviceStatus); err != nil {
		t.Fatal(err)
	}
	if serviceStatus != "error" {
		t.Fatalf("service status = %q, want error", serviceStatus)
	}
}

func TestNewServerKeepsInterruptedSwitchWithActiveRevisionDeploying(t *testing.T) {
	t.Parallel()
	db, err := database.Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, container_id, port,
			memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path)
		VALUES ('svc-active-job', 'svc-active-job', 'nodejs', '20', 'deploying',
			'old-container', 3000, 512, 5, 1.0, 'upload', 'C:\project')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, job_id, image_tag, config_json, state, activated_at)
		VALUES ('rev-active-job', 'svc-active-job', 'stale-active-job',
			'homeserv_svc-active-job:rev-active', '{}', 'active', datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	jobManager := jobs.NewManager(db)
	job, err := jobManager.Create(context.Background(), jobs.CreateInput{
		ID:       "stale-active-job",
		Type:     "deploy",
		TargetID: "svc-active-job",
		LockKey:  "deploy:svc-active-job",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobManager.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := NewServer(db, wsl.NewManager(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	interrupted, err := jobManager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if interrupted.State != jobs.StateInterrupted {
		t.Fatalf("job state = %s, want interrupted", interrupted.State)
	}
	var serviceStatus string
	if err := db.QueryRow("SELECT status FROM services WHERE id = 'svc-active-job'").Scan(&serviceStatus); err != nil {
		t.Fatal(err)
	}
	if serviceStatus != "deploying" {
		t.Fatalf("service status = %q, want deploying for startup reconciliation", serviceStatus)
	}
}

func performJobAPIRequest(t *testing.T, server *Server, method, path string) *httptest.ResponseRecorder {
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
