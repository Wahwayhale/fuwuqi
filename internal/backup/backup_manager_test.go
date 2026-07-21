package backup

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
)

type fakeBackupRuntime struct {
	mu          sync.Mutex
	checksum    string
	header      string
	failCopy    bool
	failRemove  bool
	runCommands []string
	argCalls    [][]string
}

func (f *fakeBackupRuntime) RunWithTimeout(_ time.Duration, command string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runCommands = append(f.runCommands, command)
	return "", nil
}

func (f *fakeBackupRuntime) RunArgs(executable string, args ...string) (string, error) {
	return f.runArgs(executable, args...)
}

func (f *fakeBackupRuntime) RunArgsWithTimeout(_ time.Duration, executable string, args ...string) (string, error) {
	return f.runArgs(executable, args...)
}

func (f *fakeBackupRuntime) runArgs(executable string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.argCalls = append(f.argCalls, append([]string{executable}, args...))
	if executable == "nerdctl" && len(args) > 0 {
		if f.failCopy && args[0] == "cp" {
			return "", fmt.Errorf("copy failed")
		}
		if f.failRemove && args[0] == "rm" {
			return "", fmt.Errorf("remove failed")
		}
	}
	switch executable {
	case "stat":
		return "1048576\n", nil
	case "sha256sum":
		return f.checksum + "  /backup.sql\n", nil
	case "head":
		return f.header, nil
	default:
		return "ok", nil
	}
}

func (f *fakeBackupRuntime) commandCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runCommands)
}

func (f *fakeBackupRuntime) called(args ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := strings.Join(args, "\x00")
	for _, call := range f.argCalls {
		if strings.Contains(strings.Join(call, "\x00"), want) {
			return true
		}
	}
	return false
}

func TestValidateCron(t *testing.T) {
	for _, expression := range []string{"", "0 3 * * *", "*/15 * * * *"} {
		if err := ValidateCron(expression); err != nil {
			t.Fatalf("ValidateCron(%q): %v", expression, err)
		}
	}
	for _, expression := range []string{"invalid", "0 0 0 * * *", "61 * * * *"} {
		if err := ValidateCron(expression); err == nil {
			t.Fatalf("ValidateCron(%q) succeeded", expression)
		}
	}
}

func TestReloadAutoBackupRegistersEnabledDatabases(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "backup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO databases
		(id, name, db_type, db_version, container_id, internal_host, internal_port, volume_path,
		password_hash, backup_enabled, backup_cron, status)
		VALUES ('db-1', 'db-1', 'postgresql', '16', 'container-1', 'db-1', 5432, '/tmp/db-1', '', 1, '0 3 * * *', 'running')`); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(wsl.NewManager(), db)
	if err := manager.StartAutoBackup(); err != nil {
		t.Fatal(err)
	}
	defer manager.StopAutoBackup()
	if manager.scheduler == nil || len(manager.scheduler.Entries()) != 1 {
		t.Fatalf("scheduler entries = %d, want 1", len(manager.scheduler.Entries()))
	}
}

func TestBackupStoresChecksumAndVerifiedStatus(t *testing.T) {
	db := openBackupTestDB(t)
	defer db.Close()
	insertBackupTestDatabase(t, db, "db-backup")
	runtime := &fakeBackupRuntime{
		checksum: strings.Repeat("a", 64),
		header:   "-- MySQL dump\nCREATE DATABASE test;\n",
	}
	manager := newManager(runtime, db)
	manager.now = func() time.Time { return time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC) }
	if err := manager.Backup("db-backup"); err != nil {
		t.Fatal(err)
	}
	var checksum, verificationStatus string
	if err := db.QueryRow("SELECT checksum_sha256, verification_status FROM backups WHERE database_id='db-backup'").Scan(&checksum, &verificationStatus); err != nil {
		t.Fatal(err)
	}
	if checksum != strings.Repeat("a", 64) || verificationStatus != "verified" {
		t.Fatalf("backup checksum/status = %q/%q", checksum, verificationStatus)
	}
}

func TestBackupsCreatedAtSameInstantUseDistinctFiles(t *testing.T) {
	db := openBackupTestDB(t)
	defer db.Close()
	insertBackupTestDatabase(t, db, "db-distinct-paths")
	runtime := &fakeBackupRuntime{
		checksum: strings.Repeat("a", 64),
		header:   "-- MySQL dump\nCREATE DATABASE test;\n",
	}
	manager := newManager(runtime, db)
	fixedTime := time.Date(2026, 7, 17, 12, 0, 0, 123, time.UTC)
	manager.now = func() time.Time { return fixedTime }
	if err := manager.Backup("db-distinct-paths"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Backup("db-distinct-paths"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT file_path FROM backups WHERE database_id='db-distinct-paths' ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	paths := make(map[string]struct{})
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		paths[path] = struct{}{}
	}
	if len(paths) != 2 {
		t.Fatalf("distinct backup paths = %d, want 2", len(paths))
	}
}

func TestRestoreRejectsChecksumMismatchBeforeProductionCommand(t *testing.T) {
	db := openBackupTestDB(t)
	defer db.Close()
	insertBackupTestDatabase(t, db, "db-restore")
	insertBackupRecord(t, db, "db-restore", strings.Repeat("a", 64))
	runtime := &fakeBackupRuntime{
		checksum: strings.Repeat("b", 64),
		header:   "-- MySQL dump\nCREATE DATABASE test;\n",
	}
	manager := newManager(runtime, db)
	if err := manager.Restore("db-restore", "backup-1"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("restore error = %v", err)
	}
	if got := runtime.commandCount(); got != 0 {
		t.Fatalf("production restore commands = %d, want 0", got)
	}
	var status string
	if err := db.QueryRow("SELECT verification_status FROM backups WHERE id='backup-1'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("verification status = %q", status)
	}
}

func TestRecoveryDrillUsesDisposableContainerAndRecordsPassed(t *testing.T) {
	db := openBackupTestDB(t)
	defer db.Close()
	insertBackupTestDatabase(t, db, "db-drill")
	insertBackupRecord(t, db, "db-drill", strings.Repeat("a", 64))
	runtime := &fakeBackupRuntime{
		checksum: strings.Repeat("a", 64),
		header:   "-- MySQL dump\nCREATE DATABASE test;\n",
	}
	manager := newManager(runtime, db)
	manager.sleep = func(time.Duration) {}
	if err := manager.Drill("db-drill", "backup-1"); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.QueryRow("SELECT drill_status FROM backups WHERE id='backup-1'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "passed" {
		t.Fatalf("drill status = %q", status)
	}
	if !runtime.called("nerdctl", "run", "-d") || !runtime.called("nerdctl", "rm", "-f") {
		t.Fatalf("drill runtime calls = %#v", runtime.argCalls)
	}
}

func TestRecoveryDrillCleanupFailureIsRecordedAsFailed(t *testing.T) {
	db := openBackupTestDB(t)
	defer db.Close()
	insertBackupTestDatabase(t, db, "db-drill-cleanup")
	insertBackupRecord(t, db, "db-drill-cleanup", strings.Repeat("a", 64))
	runtime := &fakeBackupRuntime{
		checksum:   strings.Repeat("a", 64),
		header:     "-- MySQL dump\nCREATE DATABASE test;\n",
		failRemove: true,
	}
	manager := newManager(runtime, db)
	manager.sleep = func(time.Duration) {}
	if err := manager.Drill("db-drill-cleanup", "backup-1"); err == nil || !strings.Contains(err.Error(), "clean up") {
		t.Fatalf("drill error = %v", err)
	}
	var status string
	if err := db.QueryRow("SELECT drill_status FROM backups WHERE id='backup-1'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("drill status = %q, want failed", status)
	}
}

func TestRedisRestoreRestartsProductionContainerAfterCopyFailure(t *testing.T) {
	db := openBackupTestDB(t)
	defer db.Close()
	insertBackupTestDatabase(t, db, "db-redis")
	if _, err := db.Exec("UPDATE databases SET db_type='redis', db_version='7' WHERE id='db-redis'"); err != nil {
		t.Fatal(err)
	}
	insertBackupRecord(t, db, "db-redis", strings.Repeat("a", 64))
	runtime := &fakeBackupRuntime{
		checksum: strings.Repeat("a", 64),
		header:   "REDIS",
		failCopy: true,
	}
	manager := newManager(runtime, db)
	if err := manager.Restore("db-redis", "backup-1"); err == nil || !strings.Contains(err.Error(), "copy Redis") {
		t.Fatalf("restore error = %v", err)
	}
	if !runtime.called("nerdctl", "stop", "container-1") || !runtime.called("nerdctl", "start", "container-1") {
		t.Fatalf("Redis recovery calls = %#v", runtime.argCalls)
	}
}

func openBackupTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "backup-manager.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func insertBackupTestDatabase(t *testing.T, db *database.DB, id string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO databases
		(id, name, db_type, db_version, container_id, internal_host, internal_port,
		volume_path, password_hash, status)
		VALUES (?, ?, 'mysql', '8.0', 'container-1', ?, 3306, '/tmp/db', 'hash', 'running')`,
		id, id, "host-"+id,
	)
	if err != nil {
		t.Fatal(err)
	}
}

func insertBackupRecord(t *testing.T, db *database.DB, databaseID, checksum string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO backups
		(id, database_id, file_path, file_size_mb, status, checksum_sha256)
		VALUES ('backup-1', ?, '/tmp/backup.sql', 1, 'success', ?)`, databaseID, checksum)
	if err != nil {
		t.Fatal(fmt.Errorf("insert backup: %w", err))
	}
}
