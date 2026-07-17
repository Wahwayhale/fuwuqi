package database

import (
	"path/filepath"
	"testing"
)

func TestForeignKeysCascadeServiceData(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path)
		VALUES ('svc', 'svc', 'nodejs', '20', 'stopped', 3000, 512, 5, 1.0, 'upload', 'C:\\project')`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO environment_variables (id, service_id, key, value) VALUES ('env', 'svc', 'KEY', 'value')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM services WHERE id = 'svc'"); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM environment_variables WHERE service_id = 'svc'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("environment variables remaining after service delete: %d", count)
	}
}

func TestJobsActiveLockIsUnique(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`INSERT INTO jobs (id, type, target_id, state, lock_key)
		VALUES ('job-1', 'deploy', 'svc', 'queued', 'deploy:svc')`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (id, type, target_id, state, lock_key)
		VALUES ('job-2', 'deploy', 'svc', 'running', 'deploy:svc')`); err == nil {
		t.Fatal("expected active job lock conflict")
	}
	if _, err := db.Exec("UPDATE jobs SET state = 'succeeded' WHERE id = 'job-1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (id, type, target_id, state, lock_key)
		VALUES ('job-2', 'deploy', 'svc', 'queued', 'deploy:svc')`); err != nil {
		t.Fatalf("terminal job should release active lock: %v", err)
	}
}

func TestMigrateAddsCancelableToExistingJobsTable(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE jobs (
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
		created_at DATETIME NOT NULL DEFAULT (datetime('now')),
		started_at DATETIME,
		finished_at DATETIME,
		updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (id, type, state) VALUES ('legacy-job', 'deploy', 'running')`); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		t.Fatalf("second migration failed: %v", err)
	}

	var cancelable int
	if err := db.QueryRow("SELECT cancelable FROM jobs WHERE id = 'legacy-job'").Scan(&cancelable); err != nil {
		t.Fatal(err)
	}
	if cancelable != 1 {
		t.Fatalf("legacy job cancelable = %d, want 1", cancelable)
	}
}

func TestDeploymentRevisionsActiveIsUniquePerService(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}

	insertTestService(t, db, "svc", "svc")
	insertTestService(t, db, "svc-2", "svc-2")
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, image_tag, state) VALUES ('rev-1', 'svc', 'app:rev-1', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, image_tag, state) VALUES ('rev-3', 'svc-2', 'app:rev-3', 'active')`); err != nil {
		t.Fatalf("another service should allow its own active revision: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, image_tag, state) VALUES ('rev-2', 'svc', 'app:rev-2', 'active')`); err == nil {
		t.Fatal("expected a second active revision for the same service to fail")
	}
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, image_tag, state) VALUES ('rev-2', 'svc', 'app:rev-2', 'candidate')`); err != nil {
		t.Fatalf("non-active revision should not conflict: %v", err)
	}
	if _, err := db.Exec("UPDATE deployment_revisions SET state = 'superseded' WHERE id = 'rev-1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE deployment_revisions SET state = 'active' WHERE id = 'rev-2'"); err != nil {
		t.Fatalf("active revision should be replaceable after the old one is released: %v", err)
	}
}

func TestDeploymentRevisionsCascadeOnServiceDelete(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}

	insertTestService(t, db, "svc", "svc")
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, image_tag, state) VALUES ('rev', 'svc', 'app:rev', 'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM services WHERE id = 'svc'"); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM deployment_revisions WHERE service_id = 'svc'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deployment revisions remaining after service delete: %d", count)
	}
}

func TestMigratePromotesNonAdminUsersToAdmin(t *testing.T) {
	t.Parallel()
	db, err := Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}

	// Accounts created outside the setup flow (older builds, manual inserts)
	// can carry a non-admin role, which the login role check rejects.
	if _, err := db.Exec(`INSERT INTO users (id, username, password_hash, role)
		VALUES ('u-legacy', 'legacy', 'hash', 'user')`); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(); err != nil {
		t.Fatalf("re-migration failed: %v", err)
	}

	var role string
	if err := db.QueryRow("SELECT role FROM users WHERE id = 'u-legacy'").Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != "admin" {
		t.Fatalf("legacy user role = %q, want admin after migration", role)
	}
}

func insertTestService(t *testing.T, db *DB, id, name string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path)
		VALUES (?, ?, 'nodejs', '20', 'stopped', 3000, 512, 5, 1.0, 'upload', 'C:\\project')`, id, name)
	if err != nil {
		t.Fatal(err)
	}
}
