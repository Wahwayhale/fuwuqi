package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestGetServiceMasksWebhookSecret(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	secret := strings.Repeat("x", 32)
	insertWebhookService(t, db, "svc-masked", "main", secret)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services/svc-masked", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	server.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("get service status = %d, want 200", res.Code)
	}
	body := res.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("response leaks webhook secret: %s", body)
	}
	if !strings.Contains(body, `"webhook_secret_set":true`) {
		t.Fatalf("response missing webhook_secret_set flag: %s", body)
	}
	if !strings.Contains(body, `"webhook_url":"/api/v1/webhooks/github/svc-masked"`) {
		t.Fatalf("response missing webhook_url: %s", body)
	}
}

func TestUpdateWebhookDoesNotEchoSecret(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertWebhookService(t, db, "svc-noecho", "main", "")
	secret := strings.Repeat("y", 32)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/services/svc-noecho/webhook",
		strings.NewReader(fmt.Sprintf(`{"webhook_secret":%q}`, secret)))
	req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	req.Header.Set("Content-Type", "application/json")
	server.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("update webhook status = %d, want 200: %s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("response echoes webhook secret: %s", body)
	}
	if !strings.Contains(body, `"webhook_secret_set":true`) {
		t.Fatalf("response missing webhook_secret_set flag: %s", body)
	}
}

func TestExportMasksSecretEnvVars(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertWebhookService(t, db, "svc-export", "main", "")
	if _, err := db.Exec(`INSERT INTO environment_variables (id, service_id, key, value, is_secret)
		VALUES ('env-plain', 'svc-export', 'APP_ENV', 'production', 0),
		       ('env-secret', 'svc-export', 'API_TOKEN', 'super-secret-value', 1)`); err != nil {
		t.Fatal(err)
	}

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/export", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
	server.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("export status = %d, want 200", res.Code)
	}
	body := res.Body.String()
	if strings.Contains(body, "super-secret-value") {
		t.Fatalf("export leaks secret env value: %s", body)
	}
	if !strings.Contains(body, maskedSecretExportValue) {
		t.Fatalf("export missing masked sentinel: %s", body)
	}
	if !strings.Contains(body, "production") {
		t.Fatalf("export lost plain env value: %s", body)
	}
}

func TestImportSkipsMaskedSecretsAndCountsOnlyInserts(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()

	payload := fmt.Sprintf(`{
		"services": [{"id":"svc-import","name":"svc-import","project_type":"nodejs","runtime_version":"20","port":3000,"memory_limit_mb":512,"disk_limit_gb":5,"cpu_limit":1,"project_source":"upload","project_path":"C:\\\\imports\\\\svc-import"}],
		"environment_variables": [
			{"id":"env-1","service_id":"svc-import","key":"PLAIN","value":"visible","is_secret":0},
			{"id":"env-2","service_id":"svc-import","key":"TOKEN","value":%q,"is_secret":1}
		]
	}`, maskedSecretExportValue)

	doImport := func() string {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/system/import", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+adminToken(t, server))
		req.Header.Set("Content-Type", "application/json")
		server.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("import status = %d, want 200: %s", res.Code, res.Body.String())
		}
		return res.Body.String()
	}

	first := doImport()
	if !strings.Contains(first, `"services":1`) || !strings.Contains(first, `"env_vars":1`) {
		t.Fatalf("first import stats = %s, want 1 service and 1 env var (masked skipped)", first)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM environment_variables WHERE service_id = 'svc-import'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("imported env vars = %d, want 1 (masked value skipped)", count)
	}

	second := doImport()
	if !strings.Contains(second, `"services":0`) || !strings.Contains(second, `"env_vars":0`) {
		t.Fatalf("second import stats = %s, want all zeros (duplicates not counted)", second)
	}
}

func TestLoginRateLimitedAfterRepeatedFailures(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users (id, username, password_hash, role) VALUES ('admin', 'admin', ?, 'admin')", string(hash)); err != nil {
		t.Fatal(err)
	}

	login := func(username, password string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, username, password)))
		req.Header.Set("Content-Type", "application/json")
		server.ServeHTTP(res, req)
		return res
	}

	for i := 0; i < loginMaxFailures; i++ {
		if res := login("admin", "wrong-password"); res.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, res.Code)
		}
	}
	res := login("admin", "wrong-password")
	if res.Code != http.StatusTooManyRequests {
		t.Fatalf("locked attempt status = %d, want 429", res.Code)
	}
	if res.Header().Get("Retry-After") == "" {
		t.Fatal("locked response missing Retry-After header")
	}
	// Even the correct password is rejected while locked.
	if res := login("admin", "correct-password"); res.Code != http.StatusTooManyRequests {
		t.Fatalf("locked correct-password status = %d, want 429", res.Code)
	}
}

func TestLoginUnknownUserCountsTowardRateLimit(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()

	login := func() *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
			strings.NewReader(`{"username":"ghost","password":"wrong-password"}`))
		req.Header.Set("Content-Type", "application/json")
		server.ServeHTTP(res, req)
		return res
	}

	for i := 0; i < loginMaxFailures; i++ {
		if res := login(); res.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, res.Code)
		}
	}
	if res := login(); res.Code != http.StatusTooManyRequests {
		t.Fatalf("unknown-user locked status = %d, want 429", res.Code)
	}
}

func TestSecurityHeadersPresent(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	server.ServeHTTP(res, req)

	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	}
	for header, value := range want {
		if got := res.Header().Get(header); got != value {
			t.Fatalf("%s = %q, want %q", header, got, value)
		}
	}
	csp := res.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
}

func adminToken(t *testing.T, server *Server) string {
	t.Helper()
	token, err := server.generateToken("admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	return token
}
