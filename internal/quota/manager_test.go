package quota

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/database"
)

type fakeRuntime struct {
	mu             sync.Mutex
	containerBytes int64
	volumeKB       int64
	err            error
}

func (f *fakeRuntime) RunArgsContextWithTimeout(
	_ context.Context,
	_ time.Duration,
	executable string,
	_ ...string,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	if executable == "nerdctl" {
		return fmt.Sprintf(`[{"SizeRw":%d}]`, f.containerBytes), nil
	}
	return fmt.Sprintf("%d\t/var/lib/homeserv/volumes/db_test\n", f.volumeKB), nil
}

func (f *fakeRuntime) setUsage(containerBytes, volumeKB int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.containerBytes = containerBytes
	f.volumeKB = volumeKB
}

func TestQuotaStatusBoundaries(t *testing.T) {
	if got := quotaStatus(819.1, 1); got != "ok" {
		t.Fatalf("below warning = %q", got)
	}
	if got := quotaStatus(819.2, 1); got != "warning" {
		t.Fatalf("warning boundary = %q", got)
	}
	if got := quotaStatus(1024, 1); got != "exceeded" {
		t.Fatalf("exceeded boundary = %q", got)
	}
}

func TestSyncMeasuresServiceAndDatabaseAndResolvesAlerts(t *testing.T) {
	db := openQuotaDB(t)
	defer db.Close()
	insertQuotaTargets(t, db)
	runtime := &fakeRuntime{
		containerBytes: 900 * 1024 * 1024,
		volumeKB:       1100 * 1024,
	}
	manager := newManager(runtime, db)
	manager.now = func() time.Time { return time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC) }
	manager.Sync(context.Background())

	var serviceStatus, databaseStatus string
	var serviceUsed, databaseUsed float64
	if err := db.QueryRow("SELECT disk_used_mb, disk_quota_status FROM services WHERE id='svc-quota'").Scan(&serviceUsed, &serviceStatus); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT disk_used_mb, disk_quota_status FROM databases WHERE id='db-quota'").Scan(&databaseUsed, &databaseStatus); err != nil {
		t.Fatal(err)
	}
	if serviceUsed != 900 || serviceStatus != "warning" || databaseUsed != 1100 || databaseStatus != "exceeded" {
		t.Fatalf("quota state = service %.1f/%s database %.1f/%s", serviceUsed, serviceStatus, databaseUsed, databaseStatus)
	}
	var unresolved int
	if err := db.QueryRow("SELECT COUNT(*) FROM alerts WHERE resolved=0 AND fingerprint LIKE '%:disk-quota'").Scan(&unresolved); err != nil {
		t.Fatal(err)
	}
	if unresolved != 2 {
		t.Fatalf("unresolved quota alerts = %d, want 2", unresolved)
	}

	runtime.setUsage(100*1024*1024, 100*1024)
	manager.Sync(context.Background())
	if err := db.QueryRow("SELECT COUNT(*) FROM alerts WHERE resolved=0 AND fingerprint LIKE '%:disk-quota'").Scan(&unresolved); err != nil {
		t.Fatal(err)
	}
	if unresolved != 0 {
		t.Fatalf("unresolved quota alerts after recovery = %d", unresolved)
	}
}

func TestMeasurementFailureMarksUnknownWithoutResettingUsage(t *testing.T) {
	db := openQuotaDB(t)
	defer db.Close()
	insertQuotaTargets(t, db)
	if _, err := db.Exec("UPDATE services SET disk_used_mb=321, disk_quota_status='warning' WHERE id='svc-quota'"); err != nil {
		t.Fatal(err)
	}
	manager := newManager(&fakeRuntime{err: fmt.Errorf("runtime unavailable")}, db)
	manager.Sync(context.Background())

	var used float64
	var status string
	if err := db.QueryRow("SELECT disk_used_mb, disk_quota_status FROM services WHERE id='svc-quota'").Scan(&used, &status); err != nil {
		t.Fatal(err)
	}
	if used != 321 || status != "unknown" {
		t.Fatalf("failed measurement state = %.1f/%s", used, status)
	}
}

func openQuotaDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "quota.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func insertQuotaTargets(t *testing.T, db *database.DB) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, container_id, port,
		disk_limit_gb, project_source, project_path)
		VALUES ('svc-quota', 'Quota Service', 'nodejs', '20', 'running', 'container-1',
		3000, 1, 'upload', '/tmp/project')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO databases
		(id, name, db_type, db_version, internal_host, internal_port, disk_limit_gb,
		volume_path, password_hash, status)
		VALUES ('db-quota', 'Quota DB', 'postgresql', '16', 'db-quota', 5432, 1,
		'/var/lib/homeserv/volumes/db_test', 'hash', 'running')`); err != nil {
		t.Fatal(err)
	}
}
