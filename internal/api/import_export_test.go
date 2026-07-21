package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/healthcheck"
)

func TestHealthCheckConfigurationSurvivesExportImportRoundTrip(t *testing.T) {
	source, sourceDB := newSecurityTestServer(t)
	defer sourceDB.Close()
	insertWebhookService(t, sourceDB, "svc-health-export", "main", "")
	if _, err := sourceDB.Exec(`UPDATE services SET
		health_check_type='http', health_check_path='/ready?deep=1',
		health_check_expected_status=204, health_check_timeout_seconds=7,
		health_check_interval_seconds=45, health_check_failure_threshold=4
		WHERE id='svc-health-export'`); err != nil {
		t.Fatal(err)
	}

	exportResponse := httptest.NewRecorder()
	exportRequest := httptest.NewRequest(http.MethodGet, "/api/v1/system/export", nil)
	exportRequest.Header.Set("Authorization", "Bearer "+adminToken(t, source))
	source.ServeHTTP(exportResponse, exportRequest)
	if exportResponse.Code != http.StatusOK {
		t.Fatalf("export status = %d: %s", exportResponse.Code, exportResponse.Body.String())
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(exportResponse.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data) == 0 {
		t.Fatal("export response has no data")
	}

	target, targetDB := newSecurityTestServer(t)
	defer targetDB.Close()
	importResponse := httptest.NewRecorder()
	importRequest := httptest.NewRequest(http.MethodPost, "/api/v1/system/import", strings.NewReader(string(envelope.Data)))
	importRequest.Header.Set("Authorization", "Bearer "+adminToken(t, target))
	importRequest.Header.Set("Content-Type", "application/json")
	target.ServeHTTP(importResponse, importRequest)
	if importResponse.Code != http.StatusOK {
		t.Fatalf("import exported data status = %d: %s", importResponse.Code, importResponse.Body.String())
	}

	assertStoredHealthCheck(t, targetDB, "svc-health-export", healthcheck.Config{
		Type:             healthcheck.TypeHTTP,
		Path:             "/ready?deep=1",
		ExpectedStatus:   204,
		TimeoutSeconds:   7,
		IntervalSeconds:  45,
		FailureThreshold: 4,
	})
}

func TestLegacyImportDefaultsHealthCheckConfiguration(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	payload := `{
		"services":[{
			"id":"svc-legacy-health","name":"svc-legacy-health","project_type":"nodejs",
			"runtime_version":"20","port":3000,"memory_limit_mb":512,"disk_limit_gb":5,
			"cpu_limit":1,"project_source":"upload","project_path":"C:\\imports\\svc-legacy-health"
		}]
	}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/system/import", strings.NewReader(payload))
	request.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	request.Header.Set("Content-Type", "application/json")
	server.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("legacy import status = %d: %s", response.Code, response.Body.String())
	}
	assertStoredHealthCheck(t, db, "svc-legacy-health", healthcheck.DefaultConfig())
}

func assertStoredHealthCheck(t *testing.T, db *database.DB, serviceID string, want healthcheck.Config) {
	t.Helper()
	var got healthcheck.Config
	if err := db.QueryRow(`SELECT health_check_type, health_check_path,
		health_check_expected_status, health_check_timeout_seconds,
		health_check_interval_seconds, health_check_failure_threshold
		FROM services WHERE id = ?`, serviceID).Scan(
		&got.Type, &got.Path, &got.ExpectedStatus, &got.TimeoutSeconds,
		&got.IntervalSeconds, &got.FailureThreshold,
	); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("health check = %+v, want %+v", got, want)
	}
}
