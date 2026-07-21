package certsync

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/database"
)

type fakeRuntime struct {
	content string
	err     error
}

func (f *fakeRuntime) RunArgsContextWithTimeout(
	_ context.Context,
	_ time.Duration,
	_ string,
	_ ...string,
) (string, error) {
	return f.content, f.err
}

func TestParseACMECertificatesAndDomainStatuses(t *testing.T) {
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	encoded := makeCertificate(t, []string{"example.com", "*.example.com"}, now.Add(-time.Hour), now.Add(90*24*time.Hour))
	document, err := json.Marshal(map[string]any{
		"letsencrypt": map[string]any{
			"Account":      map[string]any{"Email": "hidden@example.com"},
			"Certificates": []any{map[string]any{"certificate": encoded}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	certificates, err := parseACMECertificates(document)
	if err != nil || len(certificates) != 1 {
		t.Fatalf("certificates = %d, error = %v", len(certificates), err)
	}
	for _, domain := range []string{"example.com", "api.example.com"} {
		if status := statusForDomain(domain, certificates, now); status.State != "active" {
			t.Fatalf("status for %s = %+v", domain, status)
		}
	}
	if status := statusForDomain("deep.api.example.com", certificates, now); status.State != "pending" {
		t.Fatalf("deep wildcard status = %+v", status)
	}
}

func TestCertificateStatusBoundaries(t *testing.T) {
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	expiring := decodeTestCertificate(t, makeCertificate(t, []string{"soon.example.com"}, now.Add(-time.Hour), now.Add(10*24*time.Hour)))
	expired := decodeTestCertificate(t, makeCertificate(t, []string{"old.example.com"}, now.Add(-48*time.Hour), now.Add(-time.Hour)))
	if status := statusForDomain("soon.example.com", expiring, now); status.State != "expiring" {
		t.Fatalf("expiring status = %+v", status)
	}
	if status := statusForDomain("old.example.com", expired, now); status.State != "expired" {
		t.Fatalf("expired status = %+v", status)
	}
}

func TestSyncUpdatesEndpointsAndCreatesMissingCertificateAlert(t *testing.T) {
	db := openCertificateDB(t)
	defer db.Close()
	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	insertCertificateService(t, db)
	if _, err := db.Exec(`INSERT INTO endpoints
		(id, service_id, domain, domain_type, tunnel_type, created_at)
		VALUES ('endpoint-active', 'svc-cert', 'active.example.com', 'custom', 'none', ?),
		('endpoint-missing', 'svc-cert', 'missing.example.com', 'custom', 'none', ?)`,
		now.Add(-time.Hour).Format("2006-01-02 15:04:05"),
		now.Add(-48*time.Hour).Format("2006-01-02 15:04:05"),
	); err != nil {
		t.Fatal(err)
	}
	encoded := makeCertificate(t, []string{"active.example.com"}, now.Add(-time.Hour), now.Add(60*24*time.Hour))
	raw := `{"letsencrypt":{"Certificates":[{"certificate":"` + encoded + `"}]}}`
	manager := newManager(&fakeRuntime{content: raw}, db)
	manager.now = func() time.Time { return now }
	if err := manager.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}

	var activeStatus, expiresAt, missingStatus string
	if err := db.QueryRow("SELECT ssl_status, ssl_expires_at FROM endpoints WHERE id='endpoint-active'").Scan(&activeStatus, &expiresAt); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT ssl_status FROM endpoints WHERE id='endpoint-missing'").Scan(&missingStatus); err != nil {
		t.Fatal(err)
	}
	if activeStatus != "active" || expiresAt == "" || missingStatus != "failed" {
		t.Fatalf("endpoint statuses = active:%s/%s missing:%s", activeStatus, expiresAt, missingStatus)
	}
	var alertCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM alerts WHERE fingerprint='endpoint:endpoint-missing:ssl' AND resolved=0").Scan(&alertCount); err != nil {
		t.Fatal(err)
	}
	if alertCount != 1 {
		t.Fatalf("missing certificate alerts = %d", alertCount)
	}
}

func TestMalformedACMEStorageDoesNotOverwriteEndpointStatus(t *testing.T) {
	db := openCertificateDB(t)
	defer db.Close()
	insertCertificateService(t, db)
	if _, err := db.Exec(`INSERT INTO endpoints
		(id, service_id, domain, domain_type, tunnel_type, ssl_status)
		VALUES ('endpoint-existing', 'svc-cert', 'example.com', 'custom', 'none', 'active')`); err != nil {
		t.Fatal(err)
	}
	manager := newManager(&fakeRuntime{content: "{"}, db)
	if err := manager.Sync(context.Background()); err == nil {
		t.Fatal("expected malformed ACME error")
	}
	var status string
	if err := db.QueryRow("SELECT ssl_status FROM endpoints WHERE id='endpoint-existing'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("status after malformed ACME = %q", status)
	}
}

func makeCertificate(t *testing.T, domains []string, notBefore, notAfter time.Time) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domains[0]},
		DNSNames:     domains,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return base64.StdEncoding.EncodeToString(pemBytes)
}

func decodeTestCertificate(t *testing.T, encoded string) []*x509.Certificate {
	t.Helper()
	certificates, err := decodeCertificate(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return certificates
}

func openCertificateDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "certificates.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func insertCertificateService(t *testing.T, db *database.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, project_source, project_path)
		VALUES ('svc-cert', 'Cert', 'nodejs', '20', 'running', 3000, 'upload', '/tmp/project')`)
	if err != nil {
		t.Fatal(err)
	}
}
