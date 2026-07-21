package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/securestore"
	"github.com/homeserv/homeserv/internal/wsl"
)

func TestNewServerMigratesLegacySecrets(t *testing.T) {
	dir := t.TempDir()
	db, err := database.Open(filepath.Join(dir, "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	insertWebhookService(t, db, "svc-secret", "main", "legacy-webhook-secret-value-123456")
	if _, err := db.Exec(`INSERT INTO environment_variables
		(id, service_id, key, value, is_secret) VALUES ('env-secret', 'svc-secret', 'TOKEN', 'legacy-env-secret', 1)`); err != nil {
		t.Fatal(err)
	}
	config := `{"project_type":"nodejs","runtime_version":"20","memory_mb":512,"disk_gb":5,"cpu_limit":1,"port":3000,"project_source":"git","project_path":"/var/lib/homeserv/projects/svc-secret","git_url":"https://github.com/example/repo.git","git_branch":"main","env_vars":[{"key":"TOKEN","value":"legacy-revision-secret","is_secret":true}],"network":"homeserv_internal"}`
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, image_tag, config_json, state) VALUES ('rev-legacy', 'svc-secret', 'image:legacy', ?, 'active')`, config); err != nil {
		t.Fatal(err)
	}

	server, err := NewServer(db, wsl.NewManager(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var envValue, webhookValue, revisionConfig string
	if err := db.QueryRow("SELECT value FROM environment_variables WHERE id = 'env-secret'").Scan(&envValue); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT webhook_secret FROM services WHERE id = 'svc-secret'").Scan(&webhookValue); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT config_json FROM deployment_revisions WHERE id = 'rev-legacy'").Scan(&revisionConfig); err != nil {
		t.Fatal(err)
	}
	for label, value := range map[string]string{
		"environment": envValue,
		"webhook":     webhookValue,
	} {
		if !securestore.IsEncrypted(value) {
			t.Fatalf("%s secret was not encrypted: %q", label, value)
		}
	}
	if strings.Contains(revisionConfig, "legacy-revision-secret") || !strings.Contains(revisionConfig, "enc:v1:") {
		t.Fatalf("revision secret was not protected: %s", revisionConfig)
	}
	if plaintext, err := server.secrets.Decrypt("env", envValue); err != nil || plaintext != "legacy-env-secret" {
		t.Fatalf("decrypt migrated env = %q, %v", plaintext, err)
	}
}

func TestImportRollsBackOnUnknownReference(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	payload := `{
		"services":[{"id":"svc-rollback","name":"svc-rollback","project_type":"nodejs","runtime_version":"20","port":3000,"memory_limit_mb":512,"disk_limit_gb":5,"cpu_limit":1,"project_source":"upload","project_path":"C:\\\\imports\\\\svc-rollback"}],
		"endpoints":[{"id":"ep-1","service_id":"missing-service","domain":"app.example.com","domain_type":"custom","tunnel_type":"cloudflare"}]
	}`
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/import", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	req.Header.Set("Content-Type", "application/json")
	server.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", res.Code, res.Body.String())
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM services WHERE id = 'svc-rollback'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("service survived rolled back import")
	}
}

func TestImportEncryptsSecretEnvironmentValues(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	payload := `{
		"services":[{"id":"svc-encrypted","name":"svc-encrypted","project_type":"nodejs","runtime_version":"20","port":3000,"memory_limit_mb":512,"disk_limit_gb":5,"cpu_limit":1,"project_source":"upload","project_path":"C:\\\\imports\\\\svc-encrypted"}],
		"environment_variables":[{"id":"env-encrypted","service_id":"svc-encrypted","key":"TOKEN","value":"imported-secret","is_secret":true}]
	}`
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/import", strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	req.Header.Set("Content-Type", "application/json")
	server.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
	}
	var stored string
	if err := db.QueryRow("SELECT value FROM environment_variables WHERE id = 'env-encrypted'").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !securestore.IsEncrypted(stored) || strings.Contains(stored, "imported-secret") {
		t.Fatalf("imported secret stored as %q", stored)
	}
}
