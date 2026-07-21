package certsync

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
)

const (
	acmeStoragePath   = "/var/lib/homeserv/traefik/acme.json"
	expiringThreshold = 30 * 24 * time.Hour
	pendingGrace      = 24 * time.Hour
)

var alertSequence atomic.Uint64

type runtime interface {
	RunArgsContextWithTimeout(context.Context, time.Duration, string, ...string) (string, error)
}

type endpoint struct {
	id        string
	domain    string
	createdAt time.Time
}

type Status struct {
	State     string
	ExpiresAt *time.Time
}

type Manager struct {
	db      *database.DB
	runtime runtime
	now     func() time.Time
	syncMu  sync.Mutex
}

func NewManager(w *wsl.Manager, db *database.DB) *Manager {
	return newManager(w, db)
}

func newManager(r runtime, db *database.DB) *Manager {
	return &Manager{db: db, runtime: r, now: time.Now}
}

func (m *Manager) Start(interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	go func() {
		_ = m.Sync(context.Background())
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			_ = m.Sync(context.Background())
		}
	}()
}

func (m *Manager) Sync(ctx context.Context) error {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}

	raw, err := m.runtime.RunArgsContextWithTimeout(ctx, 10*time.Second, "cat", acmeStoragePath)
	if err != nil {
		m.addAlert("warning", "host:traefik-acme-read", "无法读取 Traefik ACME 证书存储: "+err.Error())
		return fmt.Errorf("read Traefik ACME storage: %w", err)
	}
	certificates, err := parseACMECertificates([]byte(raw))
	if err != nil {
		m.addAlert("critical", "host:traefik-acme-parse", "Traefik ACME 证书存储格式损坏: "+err.Error())
		return fmt.Errorf("parse Traefik ACME storage: %w", err)
	}
	m.resolveAlert("host:traefik-acme-read")
	m.resolveAlert("host:traefik-acme-parse")

	endpoints, err := m.loadEndpoints()
	if err != nil {
		return err
	}
	now := m.currentTime()
	for _, endpoint := range endpoints {
		status := statusForDomain(endpoint.domain, certificates, now)
		if status.State == "pending" && !endpoint.createdAt.IsZero() && now.Sub(endpoint.createdAt) >= pendingGrace {
			status.State = "failed"
		}
		if err := m.updateEndpoint(endpoint, status); err != nil {
			return err
		}
		m.updateEndpointAlert(endpoint, status)
	}
	return nil
}

func (m *Manager) loadEndpoints() ([]endpoint, error) {
	rows, err := m.db.Query("SELECT id, domain, created_at FROM endpoints")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]endpoint, 0)
	for rows.Next() {
		var item endpoint
		var createdAt string
		if err := rows.Scan(&item.id, &item.domain, &createdAt); err != nil {
			return nil, err
		}
		item.createdAt = parseDatabaseTime(createdAt)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (m *Manager) updateEndpoint(endpoint endpoint, status Status) error {
	var expiresAt any
	if status.ExpiresAt != nil {
		expiresAt = status.ExpiresAt.UTC().Format(time.RFC3339)
	}
	_, err := m.db.Exec(
		"UPDATE endpoints SET ssl_status = ?, ssl_expires_at = ? WHERE id = ?",
		status.State, expiresAt, endpoint.id,
	)
	return err
}

func (m *Manager) updateEndpointAlert(endpoint endpoint, status Status) {
	fingerprint := "endpoint:" + endpoint.id + ":ssl"
	switch status.State {
	case "active", "pending":
		m.resolveAlert(fingerprint)
	case "expiring":
		m.addEndpointAlert(endpoint.id, "warning", fingerprint, fmt.Sprintf(
			"域名 %s 的 SSL 证书将在 %s 到期",
			endpoint.domain, status.ExpiresAt.Local().Format("2006-01-02"),
		))
	case "expired":
		m.addEndpointAlert(endpoint.id, "critical", fingerprint, fmt.Sprintf("域名 %s 的 SSL 证书已过期", endpoint.domain))
	case "failed":
		m.addEndpointAlert(endpoint.id, "warning", fingerprint, fmt.Sprintf("域名 %s 尚未获得有效 SSL 证书", endpoint.domain))
	}
}

func statusForDomain(domain string, certificates []*x509.Certificate, now time.Time) Status {
	var best *x509.Certificate
	for _, certificate := range certificates {
		if certificate.VerifyHostname(domain) != nil {
			continue
		}
		if best == nil || certificate.NotAfter.After(best.NotAfter) {
			best = certificate
		}
	}
	if best == nil {
		return Status{State: "pending"}
	}
	expiresAt := best.NotAfter.UTC()
	if now.Before(best.NotBefore) {
		return Status{State: "failed", ExpiresAt: &expiresAt}
	}
	if !now.Before(best.NotAfter) {
		return Status{State: "expired", ExpiresAt: &expiresAt}
	}
	if best.NotAfter.Sub(now) <= expiringThreshold {
		return Status{State: "expiring", ExpiresAt: &expiresAt}
	}
	return Status{State: "active", ExpiresAt: &expiresAt}
}

func parseACMECertificates(raw []byte) ([]*x509.Certificate, error) {
	if strings.TrimSpace(string(raw)) == "" {
		return []*x509.Certificate{}, nil
	}
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	encodedCertificates := make([]string, 0)
	collectEncodedCertificates(document, &encodedCertificates)
	certificates := make([]*x509.Certificate, 0)
	var parseErrors []error
	for _, encoded := range encodedCertificates {
		parsed, err := decodeCertificate(encoded)
		if err != nil {
			parseErrors = append(parseErrors, err)
			continue
		}
		certificates = append(certificates, parsed...)
	}
	if len(certificates) == 0 && len(parseErrors) > 0 {
		return nil, errors.Join(parseErrors...)
	}
	return certificates, nil
}

func collectEncodedCertificates(value any, target *[]string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if strings.EqualFold(key, "certificates") {
				collectCertificateArray(child, target)
			}
			collectEncodedCertificates(child, target)
		}
	case []any:
		for _, child := range typed {
			collectEncodedCertificates(child, target)
		}
	}
}

func collectCertificateArray(value any, target *[]string) {
	items, ok := value.([]any)
	if !ok {
		return
	}
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		for key, value := range object {
			if strings.EqualFold(key, "certificate") {
				if encoded, ok := value.(string); ok && encoded != "" {
					*target = append(*target, encoded)
				}
			}
		}
	}
}

func decodeCertificate(encoded string) ([]*x509.Certificate, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		data = []byte(encoded)
	}
	certificates := make([]*x509.Certificate, 0)
	remaining := data
	for {
		block, rest := pem.Decode(remaining)
		if block == nil {
			break
		}
		remaining = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certificates = append(certificates, certificate)
	}
	if len(certificates) > 0 {
		return certificates, nil
	}
	certificates, err = x509.ParseCertificates(data)
	if err != nil {
		return nil, err
	}
	return certificates, nil
}

func parseDatabaseTime(value string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func (m *Manager) addAlert(level, fingerprint, message string) {
	m.upsertAlert(nil, level, fingerprint, message)
}

func (m *Manager) addEndpointAlert(endpointID, level, fingerprint, message string) {
	var serviceID string
	if err := m.db.QueryRow("SELECT service_id FROM endpoints WHERE id = ?", endpointID).Scan(&serviceID); err != nil {
		return
	}
	m.upsertAlert(serviceID, level, fingerprint, message)
}

func (m *Manager) upsertAlert(serviceID any, level, fingerprint, message string) {
	result, err := m.db.Exec(`UPDATE alerts SET level=?, message=?, created_at=datetime('now')
		WHERE fingerprint=? AND resolved=0`, level, message, fingerprint)
	if err == nil {
		if affected, _ := result.RowsAffected(); affected > 0 {
			return
		}
	}
	id := fmt.Sprintf("%d-cert-%d", time.Now().UnixNano(), alertSequence.Add(1))
	_, _ = m.db.Exec(`INSERT OR IGNORE INTO alerts
		(id, service_id, level, message, fingerprint) VALUES (?, ?, ?, ?, ?)`,
		id, serviceID, level, message, fingerprint,
	)
}

func (m *Manager) resolveAlert(fingerprint string) {
	_, _ = m.db.Exec("UPDATE alerts SET resolved=1 WHERE fingerprint=? AND resolved=0", fingerprint)
}

func (m *Manager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}
