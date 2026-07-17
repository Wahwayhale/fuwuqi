package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
	"golang.org/x/crypto/bcrypt"
)

func TestManagementRoutesRequireAdmin(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()

	userToken, err := server.generateToken("reader", "user")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("user token status = %d, want 403", res.Code)
	}

	adminToken, err := server.generateToken("admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res = httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("admin token status = %d, want 200", res.Code)
	}
}

func TestRegisterRouteIsNotExposed(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"username":"user","password":"password"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("register route status = %d, want 404", res.Code)
	}
}

func TestLoginRejectsNonAdminAccount(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	hash, err := bcrypt.GenerateFromPassword([]byte("long-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO users (id, username, password_hash, role) VALUES ('user', 'user', ?, 'user')", string(hash)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"user","password":"long-password"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("non-admin login status = %d, want 403", res.Code)
	}
}

func TestJWTRejectsUnexpectedAlgorithm(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	claims := Claims{Username: "admin", Role: "admin"}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString(server.secret)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("unexpected algorithm status = %d, want 401", res.Code)
	}
}

func TestWebhookRequiresSignature(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertWebhookService(t, db, "svc-missing-signature", "main", strings.Repeat("s", 32))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/svc-missing-signature", strings.NewReader(`{"ref":"refs/heads/main"}`))
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature status = %d, want 401", res.Code)
	}
}

func TestWebhookRejectsWrongBranch(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	secret := strings.Repeat("s", 32)
	insertWebhookService(t, db, "svc-wrong-branch", "main", secret)
	body := `{"ref":"refs/heads/dev"}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github/svc-wrong-branch", strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", signature)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("wrong branch status = %d, want 400", res.Code)
	}
}

func TestCrossOriginHeadersAreNotEnabled(t *testing.T) {
	t.Parallel()
	server, db := newSecurityTestServer(t)
	defer db.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	req.Header.Set("Origin", "https://example.invalid")
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if origin := res.Header().Get("Access-Control-Allow-Origin"); origin != "" {
		t.Fatalf("unexpected CORS origin header: %q", origin)
	}
}

func TestDatabaseConnectionURLs(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"mysql":      "mysql://root:p%40ss@db:3306",
		"postgresql": "postgresql://postgres:p%40ss@db:5432/postgres",
		"redis":      "redis://:p%40ss@db:6379/0",
		"mongodb":    "mongodb://root:p%40ss@db:27017/admin?authSource=admin",
	}
	ports := map[string]int{"mysql": 3306, "postgresql": 5432, "redis": 6379, "mongodb": 27017}
	for dbType, want := range tests {
		if got := databaseConnectionURL(dbType, "p@ss", "db", ports[dbType]); got != want {
			t.Fatalf("%s URL = %q, want %q", dbType, got, want)
		}
	}
}

func newSecurityTestServer(t *testing.T) (*Server, *database.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := database.Open(filepath.Join(dir, "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	server, err := NewServer(db, wsl.NewManager(), dir)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	return server, db
}

func insertWebhookService(t *testing.T, db *database.DB, id, branch, secret string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path, git_url, git_branch, webhook_secret)
		VALUES (?, ?, 'nodejs', '20', 'stopped', 3000, 512, 5, 1.0, 'git', ?, 'https://github.com/example/repo.git', ?, ?)`,
		id, id, "/var/lib/homeserv/projects/"+id, branch, secret)
	if err != nil {
		t.Fatal(err)
	}
}
