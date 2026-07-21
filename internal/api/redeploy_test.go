package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homeserv/homeserv/internal/jobs"
)

func TestRedeployServiceCreatesDeploymentJob(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	projectPath := insertRedeployService(t, server, "svc-redeploy")
	if _, err := os.Stat(projectPath); err != nil {
		t.Fatal(err)
	}

	res := performAuthorizedRequest(t, server, http.MethodPost, "/api/v1/services/svc-redeploy/redeploy")
	if res.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), `"job_id"`) {
		t.Fatalf("response missing job id: %s", res.Body.String())
	}
	items, err := server.jobs.List(context.Background(), jobs.ListOptions{TargetID: "svc-redeploy", Type: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].LockKey != "deploy:svc-redeploy" {
		t.Fatalf("jobs = %+v", items)
	}
	_, _ = server.jobs.Cancel(context.Background(), items[0].ID)
}

func TestRedeployServiceRejectsActiveDeployment(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertRedeployService(t, server, "svc-busy")
	job, err := server.jobs.Create(context.Background(), jobs.CreateInput{
		Type: "deploy", TargetID: "svc-busy", LockKey: "deploy:svc-busy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.jobs.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}

	res := performAuthorizedRequest(t, server, http.MethodPost, "/api/v1/services/svc-busy/redeploy")
	if res.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", res.Code, res.Body.String())
	}
	items, err := server.jobs.List(context.Background(), jobs.ListOptions{TargetID: "svc-busy", Type: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("deploy jobs = %d, want 1", len(items))
	}
}

func TestRedeployServiceRejectsMissingUploadAndUnknownService(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	projectPath := insertRedeployService(t, server, "svc-missing")
	if err := os.RemoveAll(projectPath); err != nil {
		t.Fatal(err)
	}

	res := performAuthorizedRequest(t, server, http.MethodPost, "/api/v1/services/svc-missing/redeploy")
	if res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing upload status = %d, want 422: %s", res.Code, res.Body.String())
	}
	res = performAuthorizedRequest(t, server, http.MethodPost, "/api/v1/services/does-not-exist/redeploy")
	if res.Code != http.StatusNotFound {
		t.Fatalf("unknown service status = %d, want 404: %s", res.Code, res.Body.String())
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("jobs = %d, want 0", count)
	}
}

func insertRedeployService(t *testing.T, server *Server, id string) string {
	t.Helper()
	projectPath := filepath.Join(server.dataDir, "projects", "uploads", id, "project")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatal(err)
	}
	_, err := server.db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb,
		disk_limit_gb, cpu_limit, project_source, project_path, git_branch)
		VALUES (?, ?, 'nodejs', '20', 'running', 3000, 512, 5, 1, 'upload', ?, 'main')`,
		id, id, projectPath)
	if err != nil {
		t.Fatal(err)
	}
	return projectPath
}

func performAuthorizedRequest(t *testing.T, server *Server, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	server.ServeHTTP(res, req)
	return res
}
