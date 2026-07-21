package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/homeserv/homeserv/internal/proxy"
)

func TestDeleteEndpointCleansRoutesAndResolvesOnlyItsSSLAlert(t *testing.T) {
	server, db := newSecurityTestServer(t)
	defer db.Close()
	insertUpdateTestService(t, db, "container-stopped")
	if _, err := db.Exec("UPDATE services SET status='stopped' WHERE id='svc-update'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO endpoints
		(id, service_id, domain, domain_type, tunnel_type, ssl_status)
		VALUES ('endpoint-a', 'svc-update', 'a.example.com', 'custom', 'cloudflare', 'failed'),
		       ('endpoint-b', 'svc-update', 'b.example.com', 'custom', 'cloudflare', 'failed')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO alerts
		(id, service_id, level, message, fingerprint)
		VALUES ('alert-a', 'svc-update', 'warning', 'a failed', 'endpoint:endpoint-a:ssl'),
		       ('alert-b', 'svc-update', 'warning', 'b failed', 'endpoint:endpoint-b:ssl')`); err != nil {
		t.Fatal(err)
	}

	routeDir := t.TempDir()
	server.proxy = proxy.NewRouteManagerAtDir(server.wsl, routeDir)
	for _, endpoint := range []struct {
		id     string
		domain string
	}{{"endpoint-a", "a.example.com"}, {"endpoint-b", "b.example.com"}} {
		if err := server.proxy.RegisterEndpoint(endpoint.id, endpoint.domain, "http://10.0.0.2:3000"); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"svc-update.yaml", "svc-update-http.yaml"} {
		if err := os.WriteFile(filepath.Join(routeDir, name), []byte("legacy"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	response := performAuthorizedRequest(t, server, http.MethodDelete, "/api/v1/endpoints/endpoint-a")
	if response.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", response.Code, response.Body.String())
	}
	var endpointACount, endpointBCount, alertAResolved, alertBResolved int
	if err := db.QueryRow("SELECT COUNT(*) FROM endpoints WHERE id='endpoint-a'").Scan(&endpointACount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM endpoints WHERE id='endpoint-b'").Scan(&endpointBCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT resolved FROM alerts WHERE id='alert-a'").Scan(&alertAResolved); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT resolved FROM alerts WHERE id='alert-b'").Scan(&alertBResolved); err != nil {
		t.Fatal(err)
	}
	if endpointACount != 0 || endpointBCount != 1 || alertAResolved != 1 || alertBResolved != 0 {
		t.Fatalf("endpoint/alert state = %d %d %d %d", endpointACount, endpointBCount, alertAResolved, alertBResolved)
	}
	entries, err := os.ReadDir(routeDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("stopped service retained route files: %v", entries)
	}
}
