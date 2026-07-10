package database

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
}

func Open(dbPath string) (*DB, error) {
	db, err := sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=5000")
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
			ssl_expires_at DATETIME
		)`,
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
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS alerts (
			id TEXT PRIMARY KEY,
			service_id TEXT DEFAULT '' REFERENCES services(id) ON DELETE SET NULL,
			level TEXT NOT NULL,
			message TEXT NOT NULL,
			resolved INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS runtime_state (
			id TEXT PRIMARY KEY DEFAULT 'singleton',
			wsl2_installed INTEGER NOT NULL DEFAULT 0,
			containerd_ready INTEGER NOT NULL DEFAULT 0,
			traefik_ready INTEGER NOT NULL DEFAULT 0,
			runtime_version TEXT DEFAULT '',
			last_check DATETIME
		)`,
		`INSERT OR IGNORE INTO runtime_state (id) VALUES ('singleton')`,
	}

	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil {
			return fmt.Errorf("run migration: %w\nSQL: %s", err, m)
		}
	}
	return nil
}