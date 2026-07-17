package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/homeserv/homeserv/internal/database"
)

func TestUpdateServiceRejectsImmutableFieldsForExistingContainer(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertUpdateTestService(t, db, "container123")

	token, err := server.generateToken("admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/services/svc-update", strings.NewReader("{\"port\":4000}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", res.Code, res.Body.String())
	}

	var port int
	if err := db.QueryRow("SELECT port FROM services WHERE id = 'svc-update'").Scan(&port); err != nil {
		t.Fatal(err)
	}
	if port != 3000 {
		t.Fatalf("port = %d, want 3000", port)
	}
}

func TestUpdateServiceWithoutContainerPersistsResources(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertUpdateTestService(t, db, "")

	token, err := server.generateToken("admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/services/svc-update", strings.NewReader("{\"memory_limit_mb\":1024,\"cpu_limit\":2}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", res.Code, res.Body.String())
	}

	var memory int
	var cpu float64
	if err := db.QueryRow("SELECT memory_limit_mb, cpu_limit FROM services WHERE id = 'svc-update'").Scan(&memory, &cpu); err != nil {
		t.Fatal(err)
	}
	if memory != 1024 || cpu != 2 {
		t.Fatalf("resources = %d MB / %v CPU, want 1024 / 2", memory, cpu)
	}
}

func insertUpdateTestService(t *testing.T, db *database.DB, containerID string) {
	t.Helper()
	_, err := db.Exec(
		"INSERT INTO services "+
			"(id, name, project_type, runtime_version, status, container_id, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path) "+
			"VALUES ('svc-update', 'Update Test', 'nodejs', '20', 'running', ?, 3000, 512, 5, 1, 'upload', 'C:\\project')",
		containerID,
	)
	if err != nil {
		t.Fatal(err)
	}
}
