package database

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
}

func Open(dbPath string) (*DB, error) {
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &DB{db}, nil
}

func (db *DB) Migrate() error {
	migrations := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'admin',
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS services (
			id TEXT PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			project_type TEXT NOT NULL,
			runtime_version TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'deploying',
			container_id TEXT DEFAULT '',
			image_id TEXT DEFAULT '',
			port INTEGER NOT NULL DEFAULT 3000,
			memory_limit_mb INTEGER NOT NULL DEFAULT 512,
			disk_limit_gb INTEGER NOT NULL DEFAULT 5,
			cpu_limit REAL NOT NULL DEFAULT 1.0,
			project_source TEXT NOT NULL,
			project_path TEXT NOT NULL,
			git_url TEXT DEFAULT '',
			git_branch TEXT DEFAULT 'main',
			auto_restart INTEGER NOT NULL DEFAULT 1,
			restart_count INTEGER NOT NULL DEFAULT 0,
			health_check_type TEXT NOT NULL DEFAULT 'tcp',
			health_check_path TEXT NOT NULL DEFAULT '/',
			health_check_expected_status INTEGER NOT NULL DEFAULT 200,
			health_check_timeout_seconds INTEGER NOT NULL DEFAULT 3,
			health_check_interval_seconds INTEGER NOT NULL DEFAULT 30,
			health_check_failure_threshold INTEGER NOT NULL DEFAULT 3,
			disk_used_mb REAL NOT NULL DEFAULT 0,
			disk_quota_status TEXT NOT NULL DEFAULT 'unknown',
			disk_checked_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS environment_variables (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			is_secret INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS endpoints (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			domain TEXT UNIQUE NOT NULL,
			domain_type TEXT NOT NULL,
			tunnel_type TEXT NOT NULL,
			ssl_status TEXT NOT NULL DEFAULT 'pending',
			ssl_expires_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`ALTER TABLE endpoints ADD COLUMN created_at DATETIME NOT NULL DEFAULT ''`,
		`UPDATE endpoints SET created_at = datetime('now') WHERE created_at = ''`,
		`CREATE TABLE IF NOT EXISTS databases (
			id TEXT PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			db_type TEXT NOT NULL,
			db_version TEXT NOT NULL,
			container_id TEXT DEFAULT '',
			internal_host TEXT NOT NULL,
			internal_port INTEGER NOT NULL,
			disk_limit_gb INTEGER NOT NULL DEFAULT 5,
			volume_path TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			backup_enabled INTEGER NOT NULL DEFAULT 0,
			backup_cron TEXT DEFAULT '',
			backup_retention INTEGER NOT NULL DEFAULT 7,
			disk_used_mb REAL NOT NULL DEFAULT 0,
			disk_quota_status TEXT NOT NULL DEFAULT 'unknown',
			disk_checked_at DATETIME,
			status TEXT NOT NULL DEFAULT 'creating',
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS backups (
			id TEXT PRIMARY KEY,
			database_id TEXT NOT NULL REFERENCES databases(id) ON DELETE CASCADE,
			file_path TEXT NOT NULL,
			file_size_mb REAL NOT NULL,
			status TEXT NOT NULL,
			checksum_sha256 TEXT NOT NULL DEFAULT '',
			verification_status TEXT NOT NULL DEFAULT 'pending',
			verified_at DATETIME,
			verification_error TEXT NOT NULL DEFAULT '',
			drill_status TEXT NOT NULL DEFAULT 'not_run',
			drill_checked_at DATETIME,
			drill_error TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`ALTER TABLE backups ADD COLUMN checksum_sha256 TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE backups ADD COLUMN verification_status TEXT NOT NULL DEFAULT 'pending'`,
		`ALTER TABLE backups ADD COLUMN verified_at DATETIME`,
		`ALTER TABLE backups ADD COLUMN verification_error TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE backups ADD COLUMN drill_status TEXT NOT NULL DEFAULT 'not_run'`,
		`ALTER TABLE backups ADD COLUMN drill_checked_at DATETIME`,
		`ALTER TABLE backups ADD COLUMN drill_error TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS alerts (
			id TEXT PRIMARY KEY,
			service_id TEXT DEFAULT NULL REFERENCES services(id) ON DELETE SET NULL,
			level TEXT NOT NULL,
			message TEXT NOT NULL,
			fingerprint TEXT NOT NULL DEFAULT '',
			resolved INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`ALTER TABLE alerts ADD COLUMN fingerprint TEXT NOT NULL DEFAULT ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_alerts_unresolved_fingerprint
			ON alerts(fingerprint) WHERE resolved = 0 AND fingerprint != ''`,
		// Phase 1: deploy logs + webhook secret
		`ALTER TABLE services ADD COLUMN webhook_secret TEXT DEFAULT ''`,
		`ALTER TABLE services ADD COLUMN health_check_type TEXT NOT NULL DEFAULT 'tcp'`,
		`ALTER TABLE services ADD COLUMN health_check_path TEXT NOT NULL DEFAULT '/'`,
		`ALTER TABLE services ADD COLUMN health_check_expected_status INTEGER NOT NULL DEFAULT 200`,
		`ALTER TABLE services ADD COLUMN health_check_timeout_seconds INTEGER NOT NULL DEFAULT 3`,
		`ALTER TABLE services ADD COLUMN health_check_interval_seconds INTEGER NOT NULL DEFAULT 30`,
		`ALTER TABLE services ADD COLUMN health_check_failure_threshold INTEGER NOT NULL DEFAULT 3`,
		`ALTER TABLE services ADD COLUMN disk_used_mb REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE services ADD COLUMN disk_quota_status TEXT NOT NULL DEFAULT 'unknown'`,
		`ALTER TABLE services ADD COLUMN disk_checked_at DATETIME`,
		`ALTER TABLE databases ADD COLUMN disk_used_mb REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE databases ADD COLUMN disk_quota_status TEXT NOT NULL DEFAULT 'unknown'`,
		`ALTER TABLE databases ADD COLUMN disk_checked_at DATETIME`,
		`CREATE TABLE IF NOT EXISTS deploy_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			service_id TEXT NOT NULL,
			step TEXT NOT NULL,
			message TEXT NOT NULL,
			level TEXT NOT NULL DEFAULT 'info',
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		// Phase 2: add level column to deploy_logs if missing (for upgrades)
		`ALTER TABLE deploy_logs ADD COLUMN level TEXT NOT NULL DEFAULT 'info'`,
		`ALTER TABLE deploy_logs ADD COLUMN job_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_deploy_logs_job_id ON deploy_logs(job_id, id)`,
		`CREATE TABLE IF NOT EXISTS service_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			container_id TEXT NOT NULL,
			source_key TEXT NOT NULL,
			message TEXT NOT NULL,
			logged_at TEXT NOT NULL,
			logged_at_unix_nano INTEGER NOT NULL,
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_service_logs_source
			ON service_logs(container_id, source_key)`,
		`CREATE INDEX IF NOT EXISTS idx_service_logs_service_id
			ON service_logs(service_id, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_service_logs_retention
			ON service_logs(logged_at_unix_nano)`,
		`CREATE TABLE IF NOT EXISTS jobs (
			id TEXT PRIMARY KEY,
			type TEXT NOT NULL,
			target_id TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL,
			stage TEXT NOT NULL DEFAULT '',
			progress INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			lock_key TEXT NOT NULL DEFAULT '',
			cancel_requested INTEGER NOT NULL DEFAULT 0,
			cancelable INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			started_at DATETIME,
			finished_at DATETIME,
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`ALTER TABLE jobs ADD COLUMN cancelable INTEGER NOT NULL DEFAULT 1`,
		`CREATE INDEX IF NOT EXISTS idx_jobs_state_updated ON jobs(state, updated_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_jobs_target ON jobs(type, target_id, created_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_active_lock ON jobs(lock_key)
			WHERE lock_key != '' AND state IN ('queued', 'running')`,
		`CREATE TABLE IF NOT EXISTS deployment_revisions (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			job_id TEXT NOT NULL DEFAULT '',
			image_tag TEXT NOT NULL,
			source_commit TEXT NOT NULL DEFAULT '',
			config_json TEXT NOT NULL DEFAULT '{}',
			state TEXT NOT NULL,
			health_message TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			activated_at DATETIME
		)`,
		`CREATE INDEX IF NOT EXISTS idx_deployment_revisions_service_created
			ON deployment_revisions(service_id, created_at DESC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_deployment_revisions_active_service
			ON deployment_revisions(service_id) WHERE state = 'active'`,
		// Phase 5: settings table
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`INSERT OR IGNORE INTO settings (key, value) VALUES ('autostart', '0')`,
		`INSERT OR IGNORE INTO settings (key, value) VALUES ('version', '0.3.0')`,
		// Single-admin product: the login flow requires the admin role, so any
		// non-admin account (created by older builds or manual inserts) is
		// permanently locked out otherwise. Promote them; idempotent.
		`UPDATE users SET role = 'admin' WHERE role != 'admin'`,
	}
	// Ignore "duplicate column" errors for ALTER TABLE
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil {
			if !strings.Contains(err.Error(), "duplicate column") {
				return fmt.Errorf("run migration: %w\nSQL: %s", err, m)
			}
		}
	}
	return nil
}

func (db *DB) GetSetting(key string) (string, error) {
	var val string
	err := db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&val)
	return val, err
}

func (db *DB) SetSetting(key, val string) error {
	_, err := db.Exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = ?", key, val, val)
	return err
}
