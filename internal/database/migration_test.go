package database

import (
	"path/filepath"
	"testing"
)

func TestMigrateUpgradesLegacySchemaWithoutLosingRows(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	legacySchema := []string{
		`CREATE TABLE services (
			id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, project_type TEXT NOT NULL,
			runtime_version TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'deploying',
			container_id TEXT DEFAULT '', image_id TEXT DEFAULT '', port INTEGER NOT NULL DEFAULT 3000,
			memory_limit_mb INTEGER NOT NULL DEFAULT 512, disk_limit_gb INTEGER NOT NULL DEFAULT 5,
			cpu_limit REAL NOT NULL DEFAULT 1.0, project_source TEXT NOT NULL,
			project_path TEXT NOT NULL, git_url TEXT DEFAULT '', git_branch TEXT DEFAULT 'main',
			auto_restart INTEGER NOT NULL DEFAULT 1, restart_count INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE endpoints (
			id TEXT PRIMARY KEY, service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			domain TEXT UNIQUE NOT NULL, domain_type TEXT NOT NULL, tunnel_type TEXT NOT NULL,
			ssl_status TEXT NOT NULL DEFAULT 'pending', ssl_expires_at DATETIME
		)`,
		`CREATE TABLE databases (
			id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, db_type TEXT NOT NULL,
			db_version TEXT NOT NULL, container_id TEXT DEFAULT '', internal_host TEXT NOT NULL,
			internal_port INTEGER NOT NULL, disk_limit_gb INTEGER NOT NULL DEFAULT 5,
			volume_path TEXT NOT NULL, password_hash TEXT NOT NULL,
			backup_enabled INTEGER NOT NULL DEFAULT 0, backup_cron TEXT DEFAULT '',
			backup_retention INTEGER NOT NULL DEFAULT 7, status TEXT NOT NULL DEFAULT 'creating',
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE backups (
			id TEXT PRIMARY KEY, database_id TEXT NOT NULL REFERENCES databases(id) ON DELETE CASCADE,
			file_path TEXT NOT NULL, file_size_mb REAL NOT NULL, status TEXT NOT NULL,
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE alerts (
			id TEXT PRIMARY KEY, service_id TEXT DEFAULT NULL REFERENCES services(id) ON DELETE SET NULL,
			level TEXT NOT NULL, message TEXT NOT NULL, resolved INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
	}
	for _, statement := range legacySchema {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, project_source, project_path)
		VALUES ('legacy-service', 'Legacy Service', 'nodejs', '20', 'stopped', 'upload', '/legacy')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO endpoints
		(id, service_id, domain, domain_type, tunnel_type)
		VALUES ('legacy-endpoint', 'legacy-service', 'legacy.example.com', 'custom', 'none')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO databases
		(id, name, db_type, db_version, internal_host, internal_port, volume_path, password_hash, status)
		VALUES ('legacy-db', 'Legacy DB', 'postgresql', '16', 'legacy-db', 5432, '/legacy-db', 'hash', 'stopped')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO backups
		(id, database_id, file_path, file_size_mb, status)
		VALUES ('legacy-backup', 'legacy-db', '/legacy-backup.sql', 1, 'success')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO alerts
		(id, service_id, level, message) VALUES ('legacy-alert', 'legacy-service', 'warning', 'legacy')`); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		t.Fatalf("second migration must be idempotent: %v", err)
	}

	var healthType, healthPath, quotaStatus string
	var expectedStatus, timeoutSeconds, intervalSeconds, failureThreshold int
	var diskUsedMB float64
	if err := db.QueryRow(`SELECT health_check_type, health_check_path,
		health_check_expected_status, health_check_timeout_seconds,
		health_check_interval_seconds, health_check_failure_threshold,
		disk_used_mb, disk_quota_status FROM services WHERE id='legacy-service'`).Scan(
		&healthType, &healthPath, &expectedStatus, &timeoutSeconds,
		&intervalSeconds, &failureThreshold, &diskUsedMB, &quotaStatus,
	); err != nil {
		t.Fatal(err)
	}
	if healthType != "tcp" || healthPath != "/" || expectedStatus != 200 ||
		timeoutSeconds != 3 || intervalSeconds != 30 || failureThreshold != 3 ||
		diskUsedMB != 0 || quotaStatus != "unknown" {
		t.Fatalf("legacy service defaults are incorrect")
	}

	var endpointCreatedAt string
	if err := db.QueryRow("SELECT created_at FROM endpoints WHERE id='legacy-endpoint'").Scan(&endpointCreatedAt); err != nil {
		t.Fatal(err)
	}
	if endpointCreatedAt == "" {
		t.Fatal("legacy endpoint created_at was not backfilled")
	}

	if err := db.QueryRow("SELECT disk_used_mb, disk_quota_status FROM databases WHERE id='legacy-db'").Scan(&diskUsedMB, &quotaStatus); err != nil {
		t.Fatal(err)
	}
	if diskUsedMB != 0 || quotaStatus != "unknown" {
		t.Fatalf("legacy database quota defaults = %.1f/%s", diskUsedMB, quotaStatus)
	}

	var checksum, verificationStatus, drillStatus string
	if err := db.QueryRow(`SELECT checksum_sha256, verification_status, drill_status
		FROM backups WHERE id='legacy-backup'`).Scan(&checksum, &verificationStatus, &drillStatus); err != nil {
		t.Fatal(err)
	}
	if checksum != "" || verificationStatus != "pending" || drillStatus != "not_run" {
		t.Fatalf("legacy backup defaults = %q/%q/%q", checksum, verificationStatus, drillStatus)
	}

	var fingerprint string
	if err := db.QueryRow("SELECT fingerprint FROM alerts WHERE id='legacy-alert'").Scan(&fingerprint); err != nil {
		t.Fatal(err)
	}
	if fingerprint != "" {
		t.Fatalf("legacy alert fingerprint = %q", fingerprint)
	}
	var serviceLogTable string
	if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='service_logs'").Scan(&serviceLogTable); err != nil {
		t.Fatal(err)
	}
}
